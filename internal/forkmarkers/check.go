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
	"fmt"
	"slices"
	"strings"
)

// Kind classifies a finding.
type Kind string

const (
	// KindStructure is an unbalanced or nested marker, a marker that is not a
	// comment, or a leftover merge conflict line.
	KindStructure Kind = "structure"
	// KindUnmarkedAddition is a line in a shared file that is neither
	// upstream content nor inside a marker block.
	KindUnmarkedAddition Kind = "unmarked-addition"
	// KindUnmarkedRemoval is upstream content missing from a shared file
	// where no marker block stands.
	KindUnmarkedRemoval Kind = "unmarked-removal"
	// KindNoCommentSyntax is a changed shared file whose type cannot hold
	// marker comments.
	KindNoCommentSyntax Kind = "no-comment-syntax"
	// KindEmptyBlock is a block with nothing in it, which tells a reader
	// that the fork removed something but not what.
	KindEmptyBlock Kind = "empty-block"
	// KindMissingFile is an upstream file the fork deleted without saying so.
	KindMissingFile Kind = "missing-file"
	// KindManifest is a problem with the ownership manifest or upstream pin.
	KindManifest Kind = "manifest"
)

// Finding is one verification failure.
type Finding struct {
	Path    string
	Line    int
	Kind    Kind
	Message string
}

func (f Finding) String() string {
	loc := f.Path
	if f.Line > 0 {
		loc = fmt.Sprintf("%s:%d", f.Path, f.Line)
	}
	if loc == "" {
		return fmt.Sprintf("[%s] %s", f.Kind, f.Message)
	}
	return fmt.Sprintf("%s: [%s] %s", loc, f.Kind, f.Message)
}

// maxQuoted bounds how many lines a finding quotes.
const maxQuoted = 6

func quote(lines []string) string {
	var b strings.Builder
	for i, l := range lines {
		if i == maxQuoted {
			fmt.Fprintf(&b, "\n\t  ... %d more", len(lines)-maxQuoted)
			break
		}
		b.WriteString("\n\t| ")
		b.WriteString(l)
	}
	return b.String()
}

// CheckFile compares a shared file at head against its upstream version.
// upstreamRef names the upstream revision in messages.
func CheckFile(p string, upstream, head []byte, owner, upstreamRef string) []Finding {
	headLines := splitLines(head)
	findings := conflictLines(p, headLines)
	blocks, structural := ParseBlocks(p, headLines, owner)
	findings = append(findings, structural...)
	if len(structural) > 0 {
		return findings
	}
	if _, ok := StyleFor(p); !ok {
		if string(upstream) != string(head) {
			findings = append(findings, Finding{
				Path: p, Kind: KindNoCommentSyntax,
				Message: fmt.Sprintf("differs from upstream %s, but this file type cannot hold marker comments. List it under exempt in the ownership manifest with a reason, or restore the upstream version", upstreamRef),
			})
		}
		return findings
	}
	s := strip(headLines, blocks)
	base := splitLines(upstream)
	cmpBase, cmp := comparable(p, base), s
	cmp.lines = comparable(p, s.lines)
	if blocksCover(cmpBase, cmp) {
		return findings
	}
	before := len(findings)
	for _, h := range diffHunks(cmpBase, cmp.lines) {
		if h.B2 > h.B1 {
			first, last := s.headLine[h.B1]+1, s.headLine[h.B2-1]+1
			msg := fmt.Sprintf("lines %d-%d are not upstream content and are outside %q markers:%s", first, last, owner, quote(s.lines[h.B1:h.B2]))
			if h.A2 > h.A1 {
				msg += fmt.Sprintf("\n\tThey replace upstream lines %d-%d of %s:%s", h.A1+1, h.A2, upstreamRef, quote(base[h.A1:h.A2]))
			}
			msg += fmt.Sprintf("\n\tIf the fork owns this change, wrap it in %q markers (`go run ./internal/forkmarkers/cmd/forkmarkers wrap %s`). If an upstream sync left stale lines behind, take upstream's version.", owner, p)
			findings = append(findings, Finding{Path: p, Line: first, Kind: KindUnmarkedAddition, Message: msg})
			continue
		}
		if coveredByBlock(cmpBase, h, s.blockAt) {
			continue
		}
		line := len(headLines) + 1
		if h.B1 < len(s.headLine) {
			line = s.headLine[h.B1] + 1
		}
		findings = append(findings, Finding{
			Path: p, Line: line, Kind: KindUnmarkedRemoval,
			Message: fmt.Sprintf("upstream lines %d-%d of %s are missing here and no %q block stands in their place:%s\n\tIf an upstream sync dropped them, restore them. If the fork removes them on purpose, put a %q block where they were, holding a comment that says what was removed and why.", h.A1+1, h.A2, upstreamRef, owner, quote(base[h.A1:h.A2]), owner),
		})
	}
	if len(findings) == before {
		findings = append(findings, Finding{
			Path: p, Kind: KindUnmarkedRemoval,
			Message: fmt.Sprintf("outside %q blocks this file does not match upstream %s; compare it with `git diff %s -- %s`", owner, upstreamRef, upstreamRef, p),
		})
	}
	return findings
}

// blocksCover reports whether upstream can be produced from the stripped
// file by putting back, where each block stood, some run of upstream lines
// (possibly none). The segments between blocks must then occur in upstream in
// order, the first as a prefix and the last as a suffix. Leftmost matching of
// each middle segment is optimal, as in wildcard matching.
func blocksCover(base []string, s stripped) bool {
	var segs [][]string
	prev := 0
	for _, at := range s.blockAt {
		segs = append(segs, s.lines[prev:at])
		prev = at
	}
	segs = append(segs, s.lines[prev:])
	if len(segs) == 1 {
		return slices.Equal(base, segs[0])
	}
	first, last := segs[0], segs[len(segs)-1]
	if len(first)+len(last) > len(base) || !slices.Equal(base[:len(first)], first) || !slices.Equal(base[len(base)-len(last):], last) {
		return false
	}
	pos, limit := len(first), len(base)-len(last)
	for _, seg := range segs[1 : len(segs)-1] {
		i := indexRun(base[pos:limit], seg)
		if i < 0 {
			return false
		}
		pos += i + len(seg)
	}
	return true
}

func indexRun(haystack, needle []string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if slices.Equal(haystack[i:i+len(needle)], needle) {
			return i
		}
	}
	return -1
}

// coveredByBlock reports whether the deletion h could stand where a block
// was stripped. A deletion of repeated lines can slide; any equivalent
// position counts.
func coveredByBlock(base []string, h hunk, blockAt []int) bool {
	return coveringBlock(base, h, blockAt) >= 0
}

// coveringBlock returns the index of the first block that the deletion h
// could stand in place of, or -1.
func coveringBlock(base []string, h hunk, blockAt []int) int {
	lo, hi := h.B1, h.B1
	for a1, a2 := h.A1, h.A2; a1 > 0 && base[a1-1] == base[a2-1]; a1, a2 = a1-1, a2-1 {
		lo--
	}
	for a1, a2 := h.A1, h.A2; a2 < len(base) && base[a1] == base[a2]; a1, a2 = a1+1, a2+1 {
		hi++
	}
	for i, at := range blockAt {
		if at >= lo && at <= hi {
			return i
		}
	}
	return -1
}

// EmptyBlocks reports owner's blocks that hold no lines. A block that only
// removes upstream lines must say what it removed and why in a comment, since
// the removed lines are visible only in upstream.
func EmptyBlocks(p string, content []byte, owner string) []Finding {
	blocks, structural := ParseBlocks(p, splitLines(content), owner)
	if len(structural) > 0 {
		return nil
	}
	var findings []Finding
	for _, b := range blocks {
		if b.End == b.Start+1 {
			findings = append(findings, Finding{
				Path: p, Line: b.Start + 1, Kind: KindEmptyBlock,
				Message: fmt.Sprintf("empty %q block; add a comment inside it saying which upstream lines the fork removes here and why", owner),
			})
		}
	}
	return findings
}

func conflictLines(p string, lines []string) []Finding {
	var findings []Finding
	for i, l := range lines {
		if strings.HasPrefix(l, "<<<<<<< ") || strings.HasPrefix(l, ">>>>>>> ") || l == "<<<<<<<" || l == ">>>>>>>" {
			findings = append(findings, Finding{
				Path: p, Line: i + 1, Kind: KindStructure,
				Message: "leftover merge conflict marker; finish resolving the conflict",
			})
		}
	}
	return findings
}

// Wrap returns head with every unmarked difference from upstream enclosed in
// owner's markers: added lines are wrapped, and removed upstream lines get an
// empty block where they were. Blocks closer than gap lines are merged. It
// returns head unchanged when there is nothing to wrap.
func Wrap(p string, upstream, head []byte, owner string, gap int) ([]byte, error) {
	style, ok := StyleFor(p)
	if !ok {
		return nil, fmt.Errorf("%s: file type cannot hold marker comments", p)
	}
	headLines := splitLines(head)
	blocks, structural := ParseBlocks(p, headLines, owner)
	if len(structural) > 0 {
		return nil, fmt.Errorf("%s", structural[0])
	}
	s := strip(headLines, blocks)
	base := comparable(p, splitLines(upstream))
	cmp := s
	cmp.lines = comparable(p, s.lines)
	if blocksCover(base, cmp) {
		return head, nil
	}

	n := len(headLines)
	startBefore := make([]string, n+1)
	hasStart := make([]bool, n+1)
	endAfter := make([]string, n)
	hasEnd := make([]bool, n)
	emptyBefore := make([]string, n+1)
	hasEmpty := make([]bool, n+1)
	drop := make([]bool, n)
	changed := false

	for _, h := range diffHunks(base, cmp.lines) {
		// Start an inserted run after, not on, a blank line when the run
		// can slide: gofmt separates a declaration from a following comment
		// with a blank line, and this placement already has one.
		for h.A1 == h.A2 && h.B2 < len(s.lines) && strings.TrimSpace(cmp.lines[h.B1]) == "" && cmp.lines[h.B1] == cmp.lines[h.B2] {
			h.A1, h.A2, h.B1, h.B2 = h.A1+1, h.A2+1, h.B1+1, h.B2+1
		}
		if h.B2 > h.B1 {
			first, last := s.headLine[h.B1], s.headLine[h.B2-1]
			indent := leadingSpace(headLines[first])
			hasStart[first], startBefore[first] = true, indent
			hasEnd[last], endAfter[last] = true, indent
			for i := first + 1; i < last; i++ {
				if m, ok := parseMarker(headLines[i]); ok && m.owner == owner {
					drop[i] = true
				}
			}
			changed = true
			continue
		}
		if coveredByBlock(base, h, s.blockAt) {
			continue
		}
		at := n
		if h.B1 < len(s.headLine) {
			at = s.headLine[h.B1]
		}
		indent := ""
		if at < n {
			indent = leadingSpace(headLines[at])
		} else if n > 0 {
			indent = leadingSpace(headLines[n-1])
		}
		hasEmpty[at], emptyBefore[at] = true, indent
		changed = true
	}
	if !changed {
		return head, nil
	}

	var out []string
	for i := 0; i <= n; i++ {
		if hasEmpty[i] {
			out = append(out, style.Marker(emptyBefore[i], kindStart, owner), style.Marker(emptyBefore[i], kindEnd, owner))
		}
		if i == n {
			break
		}
		if hasStart[i] {
			out = append(out, style.Marker(startBefore[i], kindStart, owner))
		}
		if !drop[i] {
			out = append(out, headLines[i])
		}
		if hasEnd[i] {
			out = append(out, style.Marker(endAfter[i], kindEnd, owner))
		}
	}
	out = mergeBlocks(out, owner, gap)
	result := joinLines(out)
	if len(result) > 0 && len(head) > 0 && head[len(head)-1] != '\n' {
		result = result[:len(result)-1]
	}
	return result, nil
}

// mergeBlocks joins owner's blocks separated by at most gap lines.
func mergeBlocks(lines []string, owner string, gap int) []string {
	for {
		merged := false
		for i := 0; i < len(lines); i++ {
			m, ok := parseMarker(lines[i])
			if !ok || m.owner != owner || m.kind != kindEnd {
				continue
			}
			for j := i + 1; j <= i+1+gap && j < len(lines); j++ {
				n, ok := parseMarker(lines[j])
				if !ok || n.owner != owner {
					continue
				}
				if n.kind == kindStart {
					lines = append(lines[:j], lines[j+1:]...)
					lines = append(lines[:i], lines[i+1:]...)
					merged = true
				}
				break
			}
			if merged {
				break
			}
		}
		if !merged {
			return lines
		}
	}
}

func leadingSpace(s string) string {
	return s[:len(s)-len(strings.TrimLeft(s, " \t"))]
}
