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
	"bytes"
	"errors"
	"fmt"
	"go/scanner"
	"go/token"
	"io"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// CheckSyntax reports owner's marker lines that the file's language does not
// read as comments, such as a marker inside a Go raw string or a YAML block
// scalar. Such a marker changes the program instead of annotating it.
//
// For an embedded file, whose literals or here-documents hold another
// language that reads the markers as comments, it only reports Go markers in
// literals that are spelled as Go comments, since no language embedded in Go
// reads those.
func CheckSyntax(p string, content []byte, owner string, embedded bool) []Finding {
	switch ext := path.Ext(p); ext {
	case ".go":
		return goSyntax(p, content, owner, embedded)
	case ".yaml", ".yml":
		if embedded {
			return nil
		}
		return yamlSyntax(p, content, owner)
	case ".sh", ".bash":
		if embedded {
			return nil
		}
		return shellSyntax(p, content, owner)
	}
	return nil
}

var heredocRE = regexp.MustCompile(`<<(-?)\s*(['"]?)([A-Za-z_][A-Za-z0-9_]*)['"]?`)

// shellSyntax reports owner's markers inside shell here-documents, whose
// lines are data, such as a generated file, not shell comments.
func shellSyntax(p string, content []byte, owner string) []Finding {
	type heredoc struct {
		term      string
		stripTabs bool
	}
	var pending []heredoc
	var findings []Finding
	for i, l := range splitLines(content) {
		if len(pending) > 0 {
			h := pending[0]
			body := l
			if h.stripTabs {
				body = strings.TrimLeft(l, "\t")
			}
			if body == h.term {
				pending = pending[1:]
				continue
			}
			if m, ok := parseMarker(l); ok && m.owner == owner {
				findings = append(findings, Finding{
					Path: p, Line: i + 1, Kind: KindStructure,
					Message: fmt.Sprintf("marker is inside the here-document ending at %s, so it becomes part of the text the script writes. Move the block outside the here-document, or if that text's language reads the marker as a comment, write the marker in that syntax and list the file under embedded in %s", h.term, ManifestPath),
				})
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		for _, m := range heredocRE.FindAllStringSubmatchIndex(l, -1) {
			if m[0] > 0 && l[m[0]-1] == '<' {
				continue // a here-string (<<<)
			}
			pending = append(pending, heredoc{term: l[m[6]:m[7]], stripTabs: m[3] > m[2]})
		}
	}
	return findings
}

func goSyntax(p string, content []byte, owner string, embedded bool) []Finding {
	var markerLines []int
	for i, l := range splitLines(content) {
		if m, ok := parseMarker(l); ok && m.owner == owner {
			if embedded && !strings.HasPrefix(strings.TrimSpace(l), "//") {
				continue
			}
			markerLines = append(markerLines, i+1)
		}
	}
	if len(markerLines) == 0 {
		return nil
	}
	fset := token.NewFileSet()
	file := fset.AddFile(p, -1, len(content))
	var s scanner.Scanner
	broken := false
	s.Init(file, content, func(token.Position, string) { broken = true }, scanner.ScanComments)
	comments := map[int]bool{}
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.COMMENT && strings.HasPrefix(lit, "//") {
			comments[fset.Position(pos).Line] = true
		}
	}
	if broken {
		// The compiler reports syntax errors better than we can.
		return nil
	}
	var findings []Finding
	for _, l := range markerLines {
		if !comments[l] {
			findings = append(findings, Finding{
				Path: p, Line: l, Kind: KindStructure,
				Message: fmt.Sprintf("marker is not a Go line comment (it is inside a string literal or after code), so it changes the program. Move the block outside the literal, or if the literal's language reads the marker as a comment, list the file under embedded in %s", ManifestPath),
			})
		}
	}
	return findings
}

// yamlSyntax reports owner's markers that YAML does not read as comments.
// A marker is a comment exactly when deleting its line leaves every decoded
// document unchanged. Multi-line strings that hold YAML collections, such as
// a config file in a ConfigMap, compare as parsed YAML, so a marker that is a
// comment of the embedded document passes too.
func yamlSyntax(p string, content []byte, owner string) []Finding {
	lines := splitLines(content)
	var markerLines []int
	for i, l := range lines {
		if m, ok := parseMarker(l); ok && m.owner == owner {
			markerLines = append(markerLines, i)
		}
	}
	if len(markerLines) == 0 {
		return nil
	}
	want, err := decodeYAML(content)
	if err != nil {
		// Templated YAML (Helm, Go templates) often does not parse.
		return nil
	}
	var findings []Finding
	for _, i := range markerLines {
		without := joinLines(slices.Concat(lines[:i:i], lines[i+1:]))
		got, err := decodeYAML(without)
		if err == nil && reflect.DeepEqual(got, want) {
			continue
		}
		findings = append(findings, Finding{
			Path: p, Line: i + 1, Kind: KindStructure,
			Message: fmt.Sprintf("marker is part of a YAML value, not a comment, so it changes the document (inside a block scalar or a multi-line string). Move the block outside the value, or if the value's language reads the marker as a comment, list the file under embedded in %s", ManifestPath),
		})
	}
	return findings
}

// embeddedYAML is a string that holds a YAML collection, in parsed form.
type embeddedYAML struct{ docs []any }

func decodeYAML(content []byte) ([]any, error) {
	var docs []any
	dec := yaml.NewDecoder(bytes.NewReader(content))
	for {
		var doc any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return docs, nil
		}
		if err != nil {
			return nil, err
		}
		docs = append(docs, normalizeYAML(doc))
	}
}

func normalizeYAML(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			v[k] = normalizeYAML(x)
		}
	case map[any]any:
		for k, x := range v {
			v[k] = normalizeYAML(x)
		}
	case []any:
		for i, x := range v {
			v[i] = normalizeYAML(x)
		}
	case string:
		if !strings.Contains(v, "\n") {
			return v
		}
		docs, err := decodeYAML([]byte(v))
		if err != nil || len(docs) == 0 {
			return v
		}
		for _, d := range docs {
			switch d.(type) {
			case map[string]any, map[any]any, []any:
			default:
				return v
			}
		}
		return embeddedYAML{docs: docs}
	}
	return v
}
