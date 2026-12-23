// Copyright 2026 The Agent Substrate Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package forkmarkers

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Repo is a fork checkout to verify. Worktree files are read with the os
// package, so `go test` caching notices edits to them.
type Repo struct {
	Root     string
	Manifest *Manifest
	// Pin is the upstream commit the fork last merged.
	Pin string
}

// OpenRepo loads the manifest and upstream pin of the checkout at root.
func OpenRepo(root string) (*Repo, error) {
	data, err := os.ReadFile(filepath.Join(root, ManifestPath))
	if err != nil {
		return nil, err
	}
	m, err := ParseManifest(data)
	if err != nil {
		return nil, err
	}
	pin, err := readPin(filepath.Join(root, PinPath))
	if err != nil {
		return nil, err
	}
	r := &Repo{Root: root, Manifest: m, Pin: pin}
	if _, err := r.git("cat-file", "-e", pin+"^{commit}"); err != nil {
		return nil, fmt.Errorf("upstream commit %s from %s is not in this clone. Fetch full history (actions/checkout needs fetch-depth: 0) or fetch the upstream remote", pin, PinPath)
	}
	return r, nil
}

func readPin(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return parsePin(data)
}

func parsePin(data []byte) (string, error) {
	var pin string
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if pin != "" {
			return "", fmt.Errorf("%s must hold exactly one commit", PinPath)
		}
		pin = l
	}
	if len(pin) != 40 && len(pin) != 64 {
		return "", fmt.Errorf("%s must hold a full commit hash, got %q", PinPath, pin)
	}
	if _, err := hex.DecodeString(pin); err != nil {
		return "", fmt.Errorf("%s must hold a full commit hash, got %q", PinPath, pin)
	}
	return pin, nil
}

// Verify checks the worktree against the pinned upstream commit.
func (r *Repo) Verify() ([]Finding, error) {
	m := r.Manifest
	ref := r.Pin[:12]
	var findings []Finding

	merged, err := r.isAncestor(r.Pin, "HEAD")
	if err != nil {
		return nil, err
	}
	// During a sync, before it is committed, the pin names the commit being
	// merged.
	if merging, err := r.git("rev-parse", "-q", "--verify", "MERGE_HEAD"); err == nil && !merged {
		if merged, err = r.isAncestor(r.Pin, merging); err != nil {
			return nil, err
		}
	}
	if !merged {
		findings = append(findings, Finding{
			Path: PinPath, Kind: KindManifest,
			Message: fmt.Sprintf("upstream commit %s is not an ancestor of HEAD. Set it to the %s commit this branch last merged", ref, m.Upstream),
		})
	}

	exempt := rulePaths(m.Exempt)
	for _, b := range m.Backports {
		if _, err := r.git("merge-base", "--is-ancestor", b.UpstreamCommit, r.Pin); err == nil {
			findings = append(findings, Finding{
				Path: ManifestPath, Kind: KindManifest,
				Message: fmt.Sprintf("backport of %s is now in upstream %s; delete its entry and resolve any remaining differences", b.UpstreamCommit, ref),
			})
			continue
		}
		exempt = append(exempt, b.Paths...)
	}
	removed := rulePaths(m.Removed)
	embedded := rulePaths(m.Embedded)
	syntax := func(p string, content []byte) []Finding {
		if f := CheckSyntax(p, content, m.Owner, matchAny(embedded, p)); len(f) > 0 {
			return f
		}
		return EmptyBlocks(p, content, m.Owner)
	}

	format, err := r.git("rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	upstream, err := r.lsTree(r.Pin)
	if err != nil {
		return nil, err
	}
	tracked, err := r.lsFiles()
	if err != nil {
		return nil, err
	}
	// Let `go test` caching notice files being added or removed: git rewrites
	// its index when they are.
	if index, err := r.git("rev-parse", "--path-format=absolute", "--git-path", "index"); err == nil {
		_, _ = os.Stat(index)
	}

	for _, pat := range m.patterns() {
		used := false
		for p := range upstream {
			if matchGlob(pat, p) {
				used = true
				break
			}
		}
		for _, p := range tracked {
			if used {
				break
			}
			used = matchGlob(pat, p)
		}
		if !used {
			findings = append(findings, Finding{
				Path: ManifestPath, Kind: KindManifest,
				Message: fmt.Sprintf("pattern %q matches no file; remove it", pat),
			})
		}
	}

	present := map[string]bool{}
	type pending struct {
		path string
		head []byte
	}
	var changed []pending
	for _, p := range tracked {
		if matchAny(exempt, p) {
			continue
		}
		info, err := os.Lstat(filepath.Join(r.Root, filepath.FromSlash(p)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		present[p] = true
		if !info.Mode().IsRegular() {
			continue
		}
		content, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(p)))
		if err != nil {
			return nil, err
		}
		up, shared := upstream[p]
		if shared && blobHash(format, content) == up {
			continue
		}
		if bytes.IndexByte(content, 0) >= 0 {
			if shared {
				findings = append(findings, Finding{
					Path: p, Kind: KindNoCommentSyntax,
					Message: fmt.Sprintf("binary file differs from upstream %s. List it under exempt in %s with a reason, or restore the upstream version", ref, ManifestPath),
				})
			}
			continue
		}
		if shared {
			changed = append(changed, pending{path: p, head: content})
			continue
		}
		// A file upstream does not have belongs to the fork; only its
		// markers' structure is checked.
		findings = append(findings, conflictLines(p, splitLines(content))...)
		if bytes.Contains(content, []byte(" "+m.Owner+" ---")) {
			_, structural := ParseBlocks(p, splitLines(content), m.Owner)
			findings = append(findings, structural...)
			findings = append(findings, syntax(p, content)...)
		}
	}

	for p := range upstream {
		if matchAny(exempt, p) {
			continue
		}
		switch {
		case !present[p] && !matchAny(removed, p):
			findings = append(findings, Finding{
				Path: p, Kind: KindMissingFile,
				Message: fmt.Sprintf("upstream %s has this file but the fork does not. If an upstream sync lost it, restore it with `git checkout %s -- %s`. If the fork deletes it on purpose, list it under removed in %s", ref, ref, p, ManifestPath),
			})
		case present[p] && matchAny(removed, p):
			findings = append(findings, Finding{
				Path: p, Kind: KindManifest,
				Message: fmt.Sprintf("listed under removed in %s but present; remove the entry or the file", ManifestPath),
			})
		}
	}

	oids := make([]string, len(changed))
	for i, c := range changed {
		oids[i] = upstream[c.path]
	}
	blobs, err := r.catBlobs(oids)
	if err != nil {
		return nil, err
	}
	for i, c := range changed {
		findings = append(findings, CheckFile(c.path, blobs[i], c.head, m.Owner, ref)...)
		findings = append(findings, syntax(c.path, c.head)...)
	}

	sortFindings(findings)
	return findings, nil
}

// UpstreamContent returns a file's content at the pinned upstream commit.
func (r *Repo) UpstreamContent(p string) ([]byte, error) {
	out, err := r.gitBytes("cat-file", "blob", r.Pin+":"+p)
	if err != nil {
		return nil, fmt.Errorf("%s is not in upstream %s: %w", p, r.Pin[:12], err)
	}
	return out, nil
}

// ChangedSharedFiles lists tracked, non-exempt files that exist upstream and
// differ from it.
func (r *Repo) ChangedSharedFiles() ([]string, error) {
	out, err := r.git("diff", "--name-only", "--diff-filter=M", "-z", r.Pin, "--")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" && !matchAny(rulePaths(r.Manifest.Exempt), p) {
			files = append(files, p)
		}
	}
	return files, nil
}

func (r *Repo) lsTree(commit string) (map[string]string, error) {
	out, err := r.git("ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, entry := range strings.Split(out, "\x00") {
		meta, p, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		// Skip symlinks and submodules.
		if len(fields) != 3 || fields[1] != "blob" || fields[0] == "120000" {
			continue
		}
		files[p] = fields[2]
	}
	return files, nil
}

func (r *Repo) lsFiles() ([]string, error) {
	out, err := r.git("ls-files", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			files = append(files, p)
		}
	}
	return files, nil
}

func (r *Repo) catBlobs(oids []string) ([][]byte, error) {
	if len(oids) == 0 {
		return nil, nil
	}
	cmd := exec.Command("git", "cat-file", "--batch")
	cmd.Dir = r.Root
	cmd.Stdin = strings.NewReader(strings.Join(oids, "\n") + "\n")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	br := bufio.NewReader(stdout)
	blobs := make([][]byte, len(oids))
	for i := range oids {
		header, err := br.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("git cat-file: %w: %s", err, stderr.String())
		}
		fields := strings.Fields(header)
		if len(fields) != 3 {
			return nil, fmt.Errorf("git cat-file: unexpected header %q", header)
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil, err
		}
		blobs[i] = make([]byte, size)
		if _, err := io.ReadFull(br, blobs[i]); err != nil {
			return nil, err
		}
		if _, err := br.Discard(1); err != nil {
			return nil, err
		}
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git cat-file: %w: %s", err, stderr.String())
	}
	return blobs, nil
}

func blobHash(format string, content []byte) string {
	var h hash.Hash
	if format == "sha256" {
		h = sha256.New()
	} else {
		h = sha1.New()
	}
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

func (r *Repo) git(args ...string) (string, error) {
	out, err := r.gitBytes(args...)
	return strings.TrimSuffix(string(out), "\n"), err
}

func (r *Repo) gitBytes(args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
