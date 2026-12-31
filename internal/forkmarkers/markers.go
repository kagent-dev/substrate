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

// Package forkmarkers verifies that a fork's changes to files it shares with
// its upstream are confined to ownership marker blocks:
//
//	// --- Start Kagent ---
//	fork-only lines
//	// --- End Kagent ---
//
// Removing every block owned by the fork from a shared file must leave the
// upstream file at the recorded upstream commit, except that upstream lines
// may be missing exactly where a block now stands (the block replaced them).
package forkmarkers

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// CommentStyle is how a file type spells a single-line comment.
type CommentStyle struct {
	Prefix string
	Suffix string
}

var (
	slashStyle = CommentStyle{Prefix: "//"}
	hashStyle  = CommentStyle{Prefix: "#"}
	dashStyle  = CommentStyle{Prefix: "--"}
	htmlStyle  = CommentStyle{Prefix: "<!--", Suffix: "-->"}
)

var styleByExt = map[string]CommentStyle{
	".go":    slashStyle,
	".proto": slashStyle,
	".js":    slashStyle,
	".ts":    slashStyle,
	".rs":    slashStyle,
	".c":     slashStyle,
	".h":     slashStyle,
	".yaml":  hashStyle,
	".yml":   hashStyle,
	".sh":    hashStyle,
	".bash":  hashStyle,
	".py":    hashStyle,
	".toml":  hashStyle,
	".cfg":   hashStyle,
	".conf":  hashStyle,
	".mk":    hashStyle,
	".sql":   dashStyle,
	".md":    htmlStyle,
	".html":  htmlStyle,
}

var styleByName = map[string]CommentStyle{
	"Dockerfile":     hashStyle,
	"Makefile":       hashStyle,
	".gitignore":     hashStyle,
	".dockerignore":  hashStyle,
	".helmignore":    hashStyle,
	".gitattributes": hashStyle,
}

// StyleFor returns the comment style for a slash-separated repository path.
// A trailing ".tmpl" is ignored, so "job.yaml.tmpl" uses YAML comments.
func StyleFor(p string) (CommentStyle, bool) {
	base := path.Base(p)
	if s, ok := styleByName[base]; ok {
		return s, true
	}
	base = strings.TrimSuffix(base, ".tmpl")
	if strings.HasPrefix(base, "Dockerfile") {
		return hashStyle, true
	}
	s, ok := styleByExt[path.Ext(base)]
	return s, ok
}

// Marker renders a start or end marker line for owner.
func (s CommentStyle) Marker(indent, kind, owner string) string {
	line := fmt.Sprintf("%s%s --- %s %s ---", indent, s.Prefix, kind, owner)
	if s.Suffix != "" {
		line += " " + s.Suffix
	}
	return line
}

const (
	kindStart = "Start"
	kindEnd   = "End"
)

// markerRE accepts any supported comment syntax so that a marker written in
// the wrong syntax is still found and balanced.
var markerRE = regexp.MustCompile(`^(\s*)(?://|#|--|<!--)\s*--- (Start|End) ([A-Za-z][A-Za-z0-9-]*) ---\s*(?:-->)?\s*$`)

type marker struct {
	indent string
	kind   string
	owner  string
}

func parseMarker(line string) (marker, bool) {
	m := markerRE.FindStringSubmatch(line)
	if m == nil {
		return marker{}, false
	}
	return marker{indent: m[1], kind: m[2], owner: m[3]}, true
}

// Block is a marker block, as 0-based indices of its start and end marker
// lines.
type Block struct {
	Start, End int
}

// ParseBlocks finds owner's blocks in lines. Markers of other owners are
// ordinary content. It reports unbalanced and nested markers as findings
// against p.
func ParseBlocks(p string, lines []string, owner string) ([]Block, []Finding) {
	var (
		blocks   []Block
		findings []Finding
		open     = -1
	)
	for i, line := range lines {
		m, ok := parseMarker(line)
		if !ok || m.owner != owner {
			continue
		}
		switch m.kind {
		case kindStart:
			if open >= 0 {
				findings = append(findings, Finding{
					Path: p, Line: i + 1, Kind: KindStructure,
					Message: fmt.Sprintf("nested %q start marker; the block opened at line %d is still open. Close it first; blocks must not nest", owner, open+1),
				})
				continue
			}
			open = i
		case kindEnd:
			if open < 0 {
				findings = append(findings, Finding{
					Path: p, Line: i + 1, Kind: KindStructure,
					Message: fmt.Sprintf("%q end marker without a start marker", owner),
				})
				continue
			}
			blocks = append(blocks, Block{Start: open, End: i})
			open = -1
		}
	}
	if open >= 0 {
		findings = append(findings, Finding{
			Path: p, Line: open + 1, Kind: KindStructure,
			Message: fmt.Sprintf("%q start marker is never closed", owner),
		})
	}
	return blocks, findings
}

// stripped is a file with owner's blocks removed.
type stripped struct {
	lines []string
	// headLine maps an index in lines to its index in the original file.
	headLine []int
	// blockAt holds, for each block, the index in lines where it stood.
	blockAt []int
}

func strip(lines []string, blocks []Block) stripped {
	var s stripped
	next := 0
	for i := 0; i < len(lines); i++ {
		if next < len(blocks) && i == blocks[next].Start {
			s.blockAt = append(s.blockAt, len(s.lines))
			i = blocks[next].End
			next++
			continue
		}
		s.lines = append(s.lines, lines[i])
		s.headLine = append(s.headLine, i)
	}
	return s
}

// splitLines splits content into lines without their newlines. A final
// newline does not produce an empty trailing line.
func splitLines(content []byte) []string {
	if len(content) == 0 {
		return nil
	}
	s := strings.TrimSuffix(string(content), "\n")
	return strings.Split(s, "\n")
}

func joinLines(lines []string) []byte {
	if len(lines) == 0 {
		return nil
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}
