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

// Command forkmarkers checks and maintains the fork's ownership markers.
//
//	forkmarkers check            report fork changes outside marker blocks
//	forkmarkers sync [-base REV] check an upstream sync against the fork before it
//	forkmarkers wrap [path...]   wrap unmarked fork changes in marker blocks
//
// Run it from anywhere inside the repository.
//
// The command lives under internal/forkmarkers, not cmd/, because it shares
// the internal/forkmarkers package with the repository test, and Go only lets
// packages under internal/'s parent import it. It is a development tool, not
// a shipped binary.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"go.ate.dev/substrate/internal/forkmarkers"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		var exit exitError
		if errors.As(err, &exit) {
			os.Exit(int(exit))
		}
		fmt.Fprintln(os.Stderr, "forkmarkers:", err)
		os.Exit(2)
	}
}

type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

const usage = `usage:
  forkmarkers check            report fork changes outside marker blocks
  forkmarkers sync [-base REV] check an upstream sync: everything check does,
                               plus that every fork block survived and the
                               checker did not change since the fork commit
                               REV shares with HEAD (default: HEAD during a
                               merge)
  forkmarkers wrap [-gap N] [path...]
                               wrap unmarked fork changes in marker blocks
                               (all changed shared files when no path is given)
`

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitError(2)
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	repo, err := forkmarkers.OpenRepo(root)
	if err != nil {
		return err
	}
	switch args[0] {
	case "check":
		return check(repo, stdout)
	case "sync":
		return syncCheck(repo, args[1:], stdout, stderr)
	case "wrap":
		return wrap(repo, args[1:], stdout, stderr)
	default:
		fmt.Fprint(stderr, usage)
		return exitError(2)
	}
}

func check(repo *forkmarkers.Repo, stdout io.Writer) error {
	findings, err := repo.Verify()
	if err != nil {
		return err
	}
	for _, f := range findings {
		fmt.Fprintln(stdout, f)
	}
	if len(findings) > 0 {
		fmt.Fprintf(stdout, "\n%d finding(s) against upstream %s.\n", len(findings), repo.Pin[:12])
		return exitError(1)
	}
	fmt.Fprintf(stdout, "ok: fork changes against upstream %s are all marked\n", repo.Pin[:12])
	return nil
}

func syncCheck(repo *forkmarkers.Repo, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	base := fs.String("base", "", "the fork branch the sync merges into, such as origin/main (default: HEAD during a merge)")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return exitError(2)
	}
	if *base == "" {
		if !mergeInProgress(repo.Root) {
			fmt.Fprintln(stderr, "forkmarkers sync: no merge in progress; name the fork branch with -base")
			return exitError(2)
		}
		*base = "HEAD"
	}
	findings, err := repo.Verify()
	if err != nil {
		return err
	}
	res, err := repo.VerifySync(*base)
	if err != nil {
		return err
	}
	failures := append(findings, res.Failures...)
	for _, f := range failures {
		fmt.Fprintln(stdout, f)
	}
	if len(res.Review) > 0 {
		if len(failures) > 0 {
			fmt.Fprintln(stdout)
		}
		fmt.Fprintf(stdout, "Review (%d, not failures):\n", len(res.Review))
		for _, f := range res.Review {
			fmt.Fprintln(stdout, f)
		}
	}
	fmt.Fprintf(stdout, "\nSync from upstream %s to %s, compared with fork commit %s and its %d %s block(s).\n",
		res.BasePin[:12], repo.Pin[:12], res.Base[:12], res.Blocks, repo.Manifest.Owner)
	if len(failures) > 0 {
		fmt.Fprintf(stdout, "%d finding(s).\n", len(failures))
		return exitError(1)
	}
	fmt.Fprintln(stdout, "ok")
	return nil
}

func mergeInProgress(root string) bool {
	cmd := exec.Command("git", "rev-parse", "-q", "--verify", "MERGE_HEAD")
	cmd.Dir = root
	return cmd.Run() == nil
}

func wrap(repo *forkmarkers.Repo, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("wrap", flag.ContinueOnError)
	fs.SetOutput(stderr)
	gap := fs.Int("gap", 0, "merge blocks separated by at most this many lines")
	if err := fs.Parse(args); err != nil {
		return exitError(2)
	}
	paths := fs.Args()
	if len(paths) == 0 {
		var err error
		if paths, err = repo.ChangedSharedFiles(); err != nil {
			return err
		}
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		for i, p := range paths {
			rel, err := repoRelative(repo.Root, cwd, p)
			if err != nil {
				return err
			}
			paths[i] = rel
		}
	}
	var failed bool
	for _, p := range paths {
		if _, ok := forkmarkers.StyleFor(p); !ok {
			fmt.Fprintf(stderr, "skip %s: file type cannot hold marker comments\n", p)
			continue
		}
		upstream, err := repo.UpstreamContent(p)
		if err != nil {
			fmt.Fprintf(stderr, "skip %s: %v\n", p, err)
			continue
		}
		file := filepath.Join(repo.Root, filepath.FromSlash(p))
		head, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		out, err := forkmarkers.Wrap(p, upstream, head, repo.Manifest.Owner, *gap)
		if err != nil {
			fmt.Fprintln(stderr, err)
			failed = true
			continue
		}
		if bytes.Equal(out, head) {
			continue
		}
		info, err := os.Stat(file)
		if err != nil {
			return err
		}
		if err := os.WriteFile(file, out, info.Mode().Perm()); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "wrapped", p)
		for _, f := range forkmarkers.EmptyBlocks(p, out, repo.Manifest.Owner) {
			fmt.Fprintf(stdout, "  %s:%d: says nothing about what it removes; add a comment inside\n", p, f.Line)
		}
	}
	if failed {
		return exitError(1)
	}
	return nil
}

func repoRoot() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("not inside a git repository: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// repoRelative returns p, given relative to cwd, as a slash-separated path
// relative to root. Symlinks are resolved first: git reports root with them
// resolved, while cwd may go through one (macOS's /var -> /private/var).
func repoRelative(root, cwd, p string) (string, error) {
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, p)
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	dir, base := filepath.Split(abs)
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		abs = filepath.Join(d, base)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside the repository", p)
	}
	return filepath.ToSlash(rel), nil
}
