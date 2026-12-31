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
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Kinds that only a sync check reports. Verify cannot see them: an ordinary
// change may delete a block on purpose, and with the block gone its file
// still matches upstream.
const (
	// KindDroppedBlock is a fork block the sync lost, typically by resolving
	// a conflict with upstream's side.
	KindDroppedBlock Kind = "dropped-block"
	// KindDuplicatedBlock is a fork block the sync left twice, typically by
	// resolving a conflict with both sides.
	KindDuplicatedBlock Kind = "duplicated-block"
	// KindTrimmedBlock is a fork block that lost lines in the sync with
	// nothing in their place, typically by resolving a conflict inside it
	// with upstream's side.
	KindTrimmedBlock Kind = "trimmed-block"
	// KindDroppedFile is a file only the fork has that the sync deletes,
	// typically by resolving a modify/delete conflict as a delete. Such a
	// file has no markers, so no block check sees it go.
	KindDroppedFile Kind = "dropped-file"
	// KindLostUpstreamChange is a line upstream added in the sync that is
	// missing where an unchanged fork block stands, typically after
	// resolving a conflict with the fork's side. Verify cannot tell it from a
	// line the block removes on purpose.
	KindLostUpstreamChange Kind = "lost-upstream-change"
	// KindProtectedPath is a change to the checker or its configuration in a
	// sync, which would let the sync change the rules that judge it.
	KindProtectedPath Kind = "protected-path"

	// KindMovedBlock is a block that left its file unchanged, as when
	// upstream moves the code it changes.
	KindMovedBlock Kind = "moved-block"
	// KindModifiedBlock is a block whose content the sync changed.
	KindModifiedBlock Kind = "modified-block"
	// KindAbsorbedBlock is a dropped block whose content upstream added.
	KindAbsorbedBlock Kind = "absorbed-block"
	// KindAcknowledgedDrop is a block the sync drops with a DropTrailer.
	KindAcknowledgedDrop Kind = "acknowledged-drop"
	// KindMovedFile is a file only the fork has that the sync renames.
	KindMovedFile Kind = "moved-file"
	// KindDroppedExemptFiles groups the fork-only files under one exempt
	// rule that the sync deletes, such as vendored code a dependency bump
	// regenerates.
	KindDroppedExemptFiles Kind = "dropped-exempt-files"
	// KindAddedBlock is a block the sync adds.
	KindAddedBlock Kind = "added-block"
	// KindReplacedUpstream is a block the sync changed that now stands in
	// place of lines upstream added in the sync.
	KindReplacedUpstream Kind = "replaced-upstream"
)

// DropTrailer is the commit message trailer that acknowledges a block or a
// fork-only file a sync drops on purpose, or lines it removes from a block.
// Its value is the block's path and 1-based position in that file before
// the sync, as in "Drop-Fork-Block: cmd/main.go#2", or the file's path.
const DropTrailer = "Drop-Fork-Block"

// ProtectedPaths hold the checker and its configuration. A sync may change
// only the upstream pin, and may remove manifest entries but not add them.
var ProtectedPaths = []string{"internal/forkmarkers", "hack/fork"}

// SyncResult is the outcome of VerifySync.
type SyncResult struct {
	// Base is the fork commit before the sync.
	Base string
	// BasePin is the upstream commit Base had merged.
	BasePin string
	// Blocks counts the fork blocks at Base.
	Blocks int
	// Failures must be fixed before the sync merges.
	Failures []Finding
	// Review lists changes a reviewer should confirm; they do not fail.
	Review []Finding
}

// VerifySync compares the worktree, as the result of an upstream sync, with
// the fork before it: the merge base of baseRev and HEAD. It checks that the
// pin moved forward, that the checker and its configuration did not change,
// and that every fork block and every file only the fork has survived. Run Verify as well; VerifySync does not
// repeat the parity check.
func (r *Repo) VerifySync(baseRev string) (*SyncResult, error) {
	base, err := r.git("merge-base", baseRev, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("find the fork commit before the sync: %w", err)
	}
	res := &SyncResult{Base: base}
	data, err := r.gitBytes("cat-file", "blob", base+":"+PinPath)
	if err != nil {
		return nil, fmt.Errorf("fork commit %s has no %s to compare the sync against", base[:12], PinPath)
	}
	if res.BasePin, err = parsePin(data); err != nil {
		return nil, fmt.Errorf("fork commit %s: %w", base[:12], err)
	}

	if err := r.checkPinMoved(res); err != nil {
		return nil, err
	}
	if err := r.checkProtected(res); err != nil {
		return nil, err
	}
	acked, err := r.droppedOnPurpose(base)
	if err != nil {
		return nil, err
	}
	if err := r.checkBlocks(res, acked); err != nil {
		return nil, err
	}
	if err := r.checkFiles(res, acked); err != nil {
		return nil, err
	}
	if err := r.checkReplaced(res); err != nil {
		return nil, err
	}
	sortFindings(res.Failures)
	sortFindings(res.Review)
	return res, nil
}

func (r *Repo) checkPinMoved(res *SyncResult) error {
	fail := func(format string, args ...any) {
		res.Failures = append(res.Failures, Finding{Path: PinPath, Kind: KindManifest, Message: fmt.Sprintf(format, args...)})
	}
	switch ok, err := r.isAncestor(res.BasePin, r.Pin); {
	case err != nil:
		return err
	case res.BasePin == r.Pin:
		fail("still names %s, which the fork had already merged. Set it to the %s commit this sync merges", r.Pin[:12], r.Manifest.Upstream)
	case !ok:
		fail("%s does not descend from %s, the upstream commit the fork had merged. A sync moves forward along %s", r.Pin[:12], res.BasePin[:12], r.Manifest.Upstream)
	}
	if merging, err := r.git("rev-parse", "-q", "--verify", "MERGE_HEAD"); err == nil && merging != r.Pin {
		fail("names %s, but the merge in progress is of %s", r.Pin[:12], merging[:12])
	}
	return nil
}

func (r *Repo) checkProtected(res *SyncResult) error {
	out, err := r.git(append([]string{"diff", "--name-only", "-z", res.Base, "--"}, ProtectedPaths...)...)
	if err != nil {
		return err
	}
	for _, p := range strings.Split(out, "\x00") {
		switch p {
		case "", PinPath:
		case ManifestPath:
			old, err := r.gitBytes("cat-file", "blob", res.Base+":"+ManifestPath)
			if err != nil {
				return err
			}
			oldM, err := ParseManifest(old)
			if err != nil {
				return fmt.Errorf("fork commit %s: %w", res.Base[:12], err)
			}
			for _, a := range manifestAdditions(oldM, r.Manifest) {
				res.Failures = append(res.Failures, Finding{
					Path: p, Kind: KindProtectedPath,
					Message: fmt.Sprintf("the sync adds %s. A sync may only remove entries; add it in its own pull request first", a),
				})
			}
		default:
			res.Failures = append(res.Failures, Finding{
				Path: p, Kind: KindProtectedPath,
				Message: fmt.Sprintf("changed since %s. A sync must not change the checker; restore it with `git checkout %s -- %s` and land the change in its own pull request first", res.Base[:12], res.Base[:12], p),
			})
		}
	}
	return nil
}

// manifestAdditions describes what m adds to old. Removing entries only
// makes the check stricter, so a sync may do it, as when upstream now has a
// backport.
func manifestAdditions(old, m *Manifest) []string {
	var added []string
	if m.Owner != old.Owner {
		added = append(added, fmt.Sprintf("owner %q", m.Owner))
	}
	if m.Upstream != old.Upstream {
		added = append(added, fmt.Sprintf("upstream %q", m.Upstream))
	}
	section := func(name string, old, m []PathRule) {
		have := rulePaths(old)
		for _, p := range rulePaths(m) {
			if !slices.Contains(have, p) {
				added = append(added, fmt.Sprintf("%s path %q", name, p))
			}
		}
	}
	section("exempt", old.Exempt, m.Exempt)
	section("removed", old.Removed, m.Removed)
	section("embedded", old.Embedded, m.Embedded)
	have := map[string]bool{}
	for _, b := range old.Backports {
		for _, p := range b.Paths {
			have[b.UpstreamCommit+"\x00"+p] = true
		}
	}
	for _, b := range m.Backports {
		for _, p := range b.Paths {
			if !have[b.UpstreamCommit+"\x00"+p] {
				added = append(added, fmt.Sprintf("backport %s path %q", b.UpstreamCommit, p))
			}
		}
	}
	return added
}

// syncBlock is a fork block with the content used to match it across a sync.
type syncBlock struct {
	path    string
	ordinal int // 1-based position in its file
	line    int // 1-based line of the start marker
	body    []string
	// norm is body as compared: whitespace trimmed and blank lines dropped,
	// so that re-indenting the code around a block does not change it.
	norm []string
	key  string
}

func fileBlocks(p string, content []byte, owner string) []syncBlock {
	lines := splitLines(content)
	blocks, _ := ParseBlocks(p, lines, owner)
	out := make([]syncBlock, len(blocks))
	for i, b := range blocks {
		body := lines[b.Start+1 : b.End]
		norm := normalizeBody(p, body)
		out[i] = syncBlock{path: p, ordinal: i + 1, line: b.Start + 1, body: body, norm: norm, key: strings.Join(norm, "\n")}
	}
	return out
}

func normalizeBody(p string, lines []string) []string {
	var norm []string
	for _, l := range comparable(p, lines) {
		if l = strings.TrimSpace(l); l != "" {
			norm = append(norm, l)
		}
	}
	return norm
}

func (b syncBlock) id() string { return fmt.Sprintf("%s#%d", b.path, b.ordinal) }

func (r *Repo) checkBlocks(res *SyncResult, acked map[string]bool) error {
	owner := r.Manifest.Owner
	start := "--- " + kindStart + " " + owner + " ---"

	var before []syncBlock
	paths, err := r.grepFiles(start, res.Base)
	if err != nil {
		return err
	}
	specs := make([]string, len(paths))
	for i, p := range paths {
		specs[i] = res.Base + ":" + p
	}
	blobs, err := r.catBlobs(specs)
	if err != nil {
		return err
	}
	for i, p := range paths {
		before = append(before, fileBlocks(p, blobs[i], owner)...)
	}
	res.Blocks = len(before)

	var after []syncBlock
	if paths, err = r.grepFiles(start, ""); err != nil {
		return err
	}
	for _, p := range paths {
		content, err := r.readFile(p)
		if err != nil {
			return err
		}
		after = append(after, fileBlocks(p, content, owner)...)
	}

	m := matchBlocks(before, after)

	for _, d := range m.duplicated {
		h, orig := after[d[0]], after[d[1]]
		res.Failures = append(res.Failures, Finding{
			Path: h.path, Line: h.line, Kind: KindDuplicatedBlock,
			Message: fmt.Sprintf("repeats the block at line %d, which the fork had once. A conflict resolution kept both sides; delete one copy", orig.line),
		})
	}
	for _, mv := range m.moved {
		b, h := before[mv[0]], after[mv[1]]
		res.Review = append(res.Review, Finding{
			Path: h.path, Line: h.line, Kind: KindMovedBlock,
			Message: fmt.Sprintf("moved here from %s (line %d before the sync). Check that it still changes the code it was written for", b.path, b.line),
		})
	}
	for _, md := range m.modified {
		b, h := before[md[0]], after[md[1]]
		from := ""
		if b.path != h.path {
			from = fmt.Sprintf(" and moved from %s", b.path)
		}
		lost, err := r.trimmedLines(b, h, res.BasePin)
		if err != nil {
			return err
		}
		if len(lost) > 0 && !acked[b.id()] {
			res.Failures = append(res.Failures, Finding{
				Path: h.path, Line: h.line, Kind: KindTrimmedBlock,
				Message: fmt.Sprintf("lost lines during the sync%s with nothing in their place (block %d, line %d before):%s\n\tA conflict resolved inside the block with upstream's side drops fork lines. Restore them from `git show %s:%s`. If the sync removes them on purpose, add `%s: %s` to the merge commit message", from, b.ordinal, b.line, quote(lost), res.Base[:12], b.path, DropTrailer, b.id()),
			})
			continue
		}
		res.Review = append(res.Review, Finding{
			Path: h.path, Line: h.line, Kind: KindModifiedBlock,
			Message: fmt.Sprintf("changed during the sync%s (line %d before). Check that the change only adapts fork code to upstream:%s", from, b.line, quoteDiff(b.body, h.body)),
		})
	}
	for _, i := range m.unmatchedBefore {
		b := before[i]
		switch {
		case acked[b.id()]:
			res.Review = append(res.Review, Finding{
				Path: b.path, Kind: KindAcknowledgedDrop,
				Message: fmt.Sprintf("block %d (line %d before the sync) is dropped on purpose by a %s trailer:%s", b.ordinal, b.line, DropTrailer, quote(b.body)),
			})
		case r.absorbed(b, res.BasePin):
			res.Review = append(res.Review, Finding{
				Path: b.path, Kind: KindAbsorbedBlock,
				Message: fmt.Sprintf("block %d (line %d before the sync) is gone and upstream added its content in this sync. Check that upstream's version covers the fork's change:%s", b.ordinal, b.line, quote(b.body)),
			})
		default:
			res.Failures = append(res.Failures, Finding{
				Path: b.path, Kind: KindDroppedBlock,
				Message: fmt.Sprintf("block %d (line %d before the sync) is gone:%s\n\tA conflict resolved with upstream's side drops fork blocks. Restore it from `git show %s:%s`, next to the code it changes. If the sync drops it on purpose, add `%s: %s` to the merge commit message", b.ordinal, b.line, quote(b.body), res.Base[:12], b.path, DropTrailer, b.id()),
			})
		}
	}
	for _, i := range m.unmatchedAfter {
		h := after[i]
		res.Review = append(res.Review, Finding{
			Path: h.path, Line: h.line, Kind: KindAddedBlock,
			Message: "added during the sync. Check that it only adapts fork code to upstream" + quote(h.body),
		})
	}
	return nil
}

// checkReplaced finds blocks that stand in place of lines upstream added in
// the sync. Verify lets a block replace upstream lines, which is how the fork
// removes them, so a conflict resolved with the fork's side passes it.
func (r *Repo) checkReplaced(res *SyncResult) error {
	owner := r.Manifest.Owner
	paths, err := r.grepFiles("--- "+kindStart+" "+owner+" ---", "")
	if err != nil {
		return err
	}
	for _, p := range paths {
		if _, ok := StyleFor(p); !ok {
			continue
		}
		next, err := r.gitBytes("cat-file", "blob", r.Pin+":"+p)
		if err != nil {
			continue // not an upstream file
		}
		prev, _ := r.gitBytes("cat-file", "blob", res.BasePin+":"+p)
		nextLines := splitLines(next)
		cmpNext := comparable(p, nextLines)
		added := map[int]bool{}
		for _, h := range diffHunks(comparable(p, splitLines(prev)), cmpNext) {
			for k := h.B1; k < h.B2; k++ {
				added[k] = true
			}
		}
		if len(added) == 0 {
			continue
		}

		content, err := r.readFile(p)
		if err != nil {
			return err
		}
		lines := splitLines(content)
		blocks, structural := ParseBlocks(p, lines, owner)
		if len(structural) > 0 {
			continue // Verify reports it
		}
		s := strip(lines, blocks)
		var before map[string]bool
		for _, h := range diffHunks(cmpNext, comparable(p, s.lines)) {
			if h.B2 > h.B1 {
				continue
			}
			bi := coveringBlock(cmpNext, h, s.blockAt)
			if bi < 0 {
				continue
			}
			var lost []string
			first := 0
			for k := h.A1; k < h.A2; k++ {
				if added[k] {
					if lost == nil {
						first = k + 1
					}
					lost = append(lost, nextLines[k])
				}
			}
			if lost == nil {
				continue
			}
			if before == nil {
				if before, err = r.baseBlockKeys(res.Base, p); err != nil {
					return err
				}
			}
			b := fileBlocks(p, content, owner)[bi]
			if before[b.key] {
				res.Failures = append(res.Failures, Finding{
					Path: p, Line: b.line, Kind: KindLostUpstreamChange,
					Message: fmt.Sprintf("upstream %s added lines from line %d of its version that are missing here, where this block stands:%s\n\tA conflict resolved with the fork's side drops upstream changes. Restore them next to the block. If the fork replaces them on purpose, say so in a comment inside the block", r.Pin[:12], first, quote(lost)),
				})
				continue
			}
			res.Review = append(res.Review, Finding{
				Path: p, Line: b.line, Kind: KindReplacedUpstream,
				Message: fmt.Sprintf("stands in place of lines upstream %s added from line %d of its version. Check that the fork replaces them on purpose:%s", r.Pin[:12], first, quote(lost)),
			})
		}
	}
	return nil
}

// baseBlockKeys returns the keys of p's blocks at the fork commit base.
func (r *Repo) baseBlockKeys(base, p string) (map[string]bool, error) {
	keys := map[string]bool{}
	content, err := r.gitBytes("cat-file", "blob", base+":"+p)
	if err != nil {
		return keys, nil
	}
	for _, b := range fileBlocks(p, content, r.Manifest.Owner) {
		keys[b.key] = true
	}
	return keys, nil
}

// minSimilarity is how alike two block bodies must be, as a fraction of
// their lines in common, to count as one block that the sync modified.
const minSimilarity = 0.5

type blockMatch struct {
	// pairs of indices into before and after
	moved, modified [][2]int
	// pairs of indices into after: the extra copy and the block it repeats
	duplicated                      [][2]int
	unmatchedBefore, unmatchedAfter []int
}

// matchBlocks pairs blocks across a sync: first unchanged blocks in the same
// file, then unchanged blocks in another file, then the most similar
// remaining blocks, preferring the same file.
func matchBlocks(before, after []syncBlock) blockMatch {
	var m blockMatch
	pairOf := make([]int, len(before))
	used := make([]bool, len(after))
	for i := range pairOf {
		pairOf[i] = -1
	}
	type fileKey struct{ path, key string }
	inFile := map[fileKey][]int{}
	byKey := map[string][]int{}
	for j, h := range after {
		inFile[fileKey{h.path, h.key}] = append(inFile[fileKey{h.path, h.key}], j)
		byKey[h.key] = append(byKey[h.key], j)
	}
	take := func(i int, cands []int) bool {
		for _, j := range cands {
			if !used[j] {
				used[j], pairOf[i] = true, j
				return true
			}
		}
		return false
	}

	kept := map[fileKey]int{}
	for i, b := range before {
		if take(i, inFile[fileKey{b.path, b.key}]) {
			kept[fileKey{b.path, b.key}] = pairOf[i]
		}
	}
	for fk, orig := range kept {
		for _, j := range inFile[fk] {
			if !used[j] {
				used[j] = true
				m.duplicated = append(m.duplicated, [2]int{j, orig})
			}
		}
	}
	for i, b := range before {
		if pairOf[i] < 0 && take(i, byKey[b.key]) {
			m.moved = append(m.moved, [2]int{i, pairOf[i]})
		}
	}

	type cand struct {
		i, j     int
		sameFile bool
		sim      float64
	}
	var cands []cand
	for i, b := range before {
		if pairOf[i] >= 0 {
			continue
		}
		for j, h := range after {
			if used[j] {
				continue
			}
			if s := similarity(b.norm, h.norm); s >= minSimilarity {
				cands = append(cands, cand{i, j, b.path == h.path, s})
			}
		}
	}
	sort.SliceStable(cands, func(x, y int) bool {
		if cands[x].sameFile != cands[y].sameFile {
			return cands[x].sameFile
		}
		return cands[x].sim > cands[y].sim
	})
	for _, c := range cands {
		if pairOf[c.i] < 0 && !used[c.j] {
			pairOf[c.i], used[c.j] = c.j, true
			m.modified = append(m.modified, [2]int{c.i, c.j})
		}
	}

	for i := range before {
		if pairOf[i] < 0 {
			m.unmatchedBefore = append(m.unmatchedBefore, i)
		}
	}
	for j := range after {
		if !used[j] {
			m.unmatchedAfter = append(m.unmatchedAfter, j)
		}
	}
	return m
}

// similarity is the fraction of lines a and b have in common.
func similarity(a, b []string) float64 {
	if len(a)+len(b) == 0 {
		return 1
	}
	eq := 0
	for _, o := range myers(a, b) {
		if o == opEq {
			eq++
		}
	}
	return 2 * float64(eq) / float64(len(a)+len(b))
}

// quoteDiff quotes the lines that differ between two block bodies.
func quoteDiff(a, b []string) string {
	var lines []string
	x, y := 0, 0
	// Diff the trimmed lines so re-indentation is not reported, but quote
	// the original ones.
	for _, o := range myers(trimmed(a), trimmed(b)) {
		switch o {
		case opEq:
			x++
			y++
		case opDel:
			lines = append(lines, "- "+a[x])
			x++
		case opIns:
			lines = append(lines, "+ "+b[y])
			y++
		}
	}
	return quote(lines)
}

func trimmed(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimSpace(l)
	}
	return out
}

// trimmedLines returns the lines of b that h lost with nothing in their
// place, other than lines upstream added to the file in this sync, which the
// fork no longer needs to carry. Lines that were edited, as when a block
// adapts to an upstream rename, are not returned.
func (r *Repo) trimmedLines(b, h syncBlock, oldPin string) ([]string, error) {
	var lost, run []string
	replaced := false
	flush := func() {
		if !replaced {
			lost = append(lost, run...)
		}
		run, replaced = nil, false
	}
	x := 0
	for _, o := range myers(b.norm, h.norm) {
		switch o {
		case opEq:
			flush()
			x++
		case opDel:
			run = append(run, b.norm[x])
			x++
		case opIns:
			replaced = true
		}
	}
	flush()
	if len(lost) == 0 {
		return nil, nil
	}
	lines := func(pin string) map[string]bool {
		set := map[string]bool{}
		if content, err := r.gitBytes("cat-file", "blob", pin+":"+b.path); err == nil {
			for _, l := range normalizeBody(b.path, splitLines(content)) {
				set[l] = true
			}
		}
		return set
	}
	now, before := lines(r.Pin), lines(oldPin)
	var out []string
	for _, l := range lost {
		if !now[l] || before[l] {
			out = append(out, l)
		}
	}
	return out, nil
}

// checkFiles finds files only the fork has, those absent from the upstream
// commit it had merged, that the sync deletes or renames. They hold no
// markers, so checkBlocks cannot see them go.
func (r *Repo) checkFiles(res *SyncResult, acked map[string]bool) error {
	out, err := r.git("diff", "--name-status", "-z", "-M", "--no-ext-diff", res.Base, "--")
	if err != nil {
		return err
	}
	renamed := map[string]string{}
	var gone []string
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields) && fields[i] != ""; {
		status, from := fields[i], fields[i+1]
		switch status[0] {
		case 'R', 'C':
			if status[0] == 'R' {
				renamed[from] = fields[i+2]
				gone = append(gone, from)
			}
			i += 3
		case 'D':
			gone = append(gone, from)
			i += 2
		default:
			i += 2
		}
	}
	upstream, err := r.existingAt(res.BasePin, gone)
	if err != nil {
		return err
	}
	exemptGone := make([][]string, len(r.Manifest.Exempt))
	for _, p := range gone {
		if upstream[p] {
			continue
		}
		if rule := exemptRule(r.Manifest.Exempt, p); rule >= 0 {
			exemptGone[rule] = append(exemptGone[rule], p)
			continue
		}
		switch to, ok := renamed[p]; {
		case ok:
			res.Review = append(res.Review, Finding{
				Path: to, Kind: KindMovedFile,
				Message: fmt.Sprintf("only the fork has this file, and the sync moved it here from %s. Check that the move follows upstream", p),
			})
		case acked[p]:
			res.Review = append(res.Review, Finding{
				Path: p, Kind: KindAcknowledgedDrop,
				Message: fmt.Sprintf("only the fork has this file, and a %s trailer deletes it on purpose", DropTrailer),
			})
		default:
			res.Failures = append(res.Failures, Finding{
				Path: p, Kind: KindDroppedFile,
				Message: fmt.Sprintf("only the fork has this file, and the sync deletes it. A modify/delete conflict resolved as a delete drops fork files. Restore it with `git checkout %s -- %s`. If the sync deletes it on purpose, add `%s: %s` to the merge commit message", res.Base[:12], p, DropTrailer, p),
			})
		}
	}
	for i, paths := range exemptGone {
		if len(paths) == 0 {
			continue
		}
		rule := r.Manifest.Exempt[i]
		shown := paths
		more := ""
		if len(shown) > 5 {
			shown, more = shown[:5], fmt.Sprintf("\n\t  ... %d more", len(paths)-5)
		}
		res.Review = append(res.Review, Finding{
			Path: strings.Join(rule.Paths, ", "), Kind: KindDroppedExemptFiles,
			Message: fmt.Sprintf("the sync deletes %d file(s) only the fork has, exempt because: %s Check that they are regenerated, not lost:%s%s", len(paths), rule.Reason, quote(shown), more),
		})
	}
	return nil
}

// existingAt reports which of paths exist at commit.
func (r *Repo) existingAt(commit string, paths []string) (map[string]bool, error) {
	found := map[string]bool{}
	for len(paths) > 0 {
		n := min(len(paths), 500)
		args := append([]string{"--literal-pathspecs", "ls-tree", "-r", "--name-only", "-z", commit, "--"}, paths[:n]...)
		out, err := r.git(args...)
		if err != nil {
			return nil, err
		}
		for _, p := range strings.Split(out, "\x00") {
			if p != "" {
				found[p] = true
			}
		}
		paths = paths[n:]
	}
	return found, nil
}

func exemptRule(rules []PathRule, p string) int {
	for i, rule := range rules {
		if matchAny(rule.Paths, p) {
			return i
		}
	}
	return -1
}

// absorbed reports whether upstream added b's content in the sync: it is in
// the file at the new pin but was not at the old one. Content upstream
// already had, such as a common line, does not count.
func (r *Repo) absorbed(b syncBlock, oldPin string) bool {
	if len(b.norm) == 0 {
		return false
	}
	has := func(pin string) bool {
		content, err := r.gitBytes("cat-file", "blob", pin+":"+b.path)
		return err == nil && indexRun(normalizeBody(b.path, splitLines(content)), b.norm) >= 0
	}
	return has(r.Pin) && !has(oldPin)
}

// droppedOnPurpose collects DropTrailer values from the commits since base,
// and from the message of a merge in progress.
func (r *Repo) droppedOnPurpose(base string) (map[string]bool, error) {
	out, err := r.git("log", "--format=%(trailers:key="+DropTrailer+",valueonly)", base+"..HEAD")
	if err != nil {
		return nil, err
	}
	values := strings.Split(out, "\n")
	if msgPath, err := r.git("rev-parse", "--path-format=absolute", "--git-path", "MERGE_MSG"); err == nil {
		if msg, err := os.ReadFile(msgPath); err == nil {
			for _, l := range strings.Split(string(msg), "\n") {
				if v, ok := strings.CutPrefix(l, DropTrailer+":"); ok {
					values = append(values, v)
				}
			}
		}
	}
	acked := map[string]bool{}
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			acked[v] = true
		}
	}
	return acked, nil
}

// grepFiles lists the files containing s at commit, or in the worktree when
// commit is empty.
func (r *Repo) grepFiles(s, commit string) ([]string, error) {
	args := []string{"grep", "-l", "-z", "-F", "-e", s}
	if commit != "" {
		args = append(args, commit)
	}
	out, err := r.git(args...)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil, nil
		}
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p == "" {
			continue
		}
		if commit != "" {
			p = strings.TrimPrefix(p, commit+":")
		}
		paths = append(paths, p)
	}
	return paths, nil
}

func (r *Repo) readFile(p string) ([]byte, error) {
	content, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(p)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return content, err
}

func (r *Repo) isAncestor(a, b string) (bool, error) {
	_, err := r.git("merge-base", "--is-ancestor", a, b)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

func sortFindings(findings []Finding) {
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Path != findings[j].Path {
			return findings[i].Path < findings[j].Path
		}
		return findings[i].Line < findings[j].Line
	})
}
