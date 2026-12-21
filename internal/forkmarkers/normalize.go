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
	"path"
	"strings"
)

// comparable returns the form of lines that parity compares. In Go, gofmt
// aligns runs of keyed fields, assignments and trailing comments, and a
// comment line such as a marker ends a run, so adding a block realigns its
// upstream neighbors. Those lines stay upstream's: Go lines compare with
// whitespace between tokens collapsed, outside string literals and comments.
func comparable(p string, lines []string) []string {
	if path.Ext(p) != ".go" {
		return lines
	}
	return goCollapseSpace(lines)
}

func goCollapseSpace(lines []string) []string {
	const (
		code = iota
		raw
		block
	)
	state := code
	out := make([]string, len(lines))
	for li, l := range lines {
		if state == raw && !strings.Contains(l, "`") {
			out[li] = l
			continue
		}
		var b strings.Builder
		i := 0
		if state == code {
			indent := leadingSpace(l)
			b.WriteString(indent)
			i = len(indent)
		}
		space := false
		for i < len(l) {
			c := l[i]
			switch state {
			case raw:
				b.WriteByte(c)
				i++
				if c == '`' {
					state = code
				}
				continue
			case block:
				if strings.HasPrefix(l[i:], "*/") {
					b.WriteString("*/")
					i += 2
					state = code
					continue
				}
				b.WriteByte(c)
				i++
				continue
			}
			if c == ' ' || c == '\t' {
				space = true
				i++
				continue
			}
			if space {
				b.WriteByte(' ')
				space = false
			}
			switch {
			case strings.HasPrefix(l[i:], "//"):
				b.WriteString(l[i:])
				i = len(l)
			case strings.HasPrefix(l[i:], "/*"):
				b.WriteString("/*")
				i += 2
				state = block
			case c == '`':
				b.WriteByte(c)
				i++
				state = raw
			case c == '"' || c == '\'':
				j := i + 1
				for j < len(l) && l[j] != c {
					if l[j] == '\\' {
						j++
					}
					j++
				}
				j = min(j+1, len(l))
				b.WriteString(l[i:j])
				i = j
			default:
				b.WriteByte(c)
				i++
			}
		}
		out[li] = b.String()
	}
	return out
}
