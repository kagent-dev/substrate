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
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

const (
	// ManifestPath is the ownership manifest, relative to the repository root.
	ManifestPath = "hack/fork/ownership.yaml"
	// PinPath records the upstream commit the fork last merged.
	PinPath = "hack/fork/upstream-base"
)

// Manifest declares how the fork owns content beyond marker blocks.
type Manifest struct {
	// Owner is the marker keyword, as in "--- Start <Owner> ---".
	Owner string `json:"owner"`
	// Upstream names the upstream repository, for messages.
	Upstream string `json:"upstream"`
	// Exempt lists shared paths the check skips, such as files that cannot
	// hold comments or are generated.
	Exempt []PathRule `json:"exempt"`
	// Removed lists upstream paths the fork deletes.
	Removed []PathRule `json:"removed"`
	// Embedded lists files whose markers sit inside string literals, block
	// scalars or shell here-documents whose language reads them as comments,
	// such as a postgresql.conf held in a YAML value. The language check
	// skips them.
	Embedded []PathRule `json:"embedded"`
	// Backports exempt paths that carry an upstream commit ahead of a sync.
	// An entry expires once the pinned upstream commit contains it.
	Backports []Backport `json:"backports"`
}

// PathRule matches paths with gitignore-like globs: "*" stays within one
// path segment, "**" crosses segments, and a pattern without "/" matches a
// file name in any directory.
type PathRule struct {
	Paths  []string `json:"paths"`
	Reason string   `json:"reason"`
}

// Backport is an upstream commit applied to the fork before a sync.
type Backport struct {
	UpstreamCommit string   `json:"upstreamCommit"`
	Paths          []string `json:"paths"`
	Reason         string   `json:"reason"`
}

var ownerRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)

// ParseManifest parses and validates an ownership manifest.
func ParseManifest(data []byte) (*Manifest, error) {
	var m Manifest
	if err := yaml.UnmarshalStrict(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ManifestPath, err)
	}
	var errs []error
	if !ownerRE.MatchString(m.Owner) {
		errs = append(errs, fmt.Errorf("owner %q must be a single word", m.Owner))
	}
	for _, r := range slices.Concat(m.Exempt, m.Removed, m.Embedded) {
		if len(r.Paths) == 0 || strings.TrimSpace(r.Reason) == "" {
			errs = append(errs, fmt.Errorf("every exempt, removed and embedded entry needs paths and a reason: %v", r.Paths))
		}
	}
	for _, b := range m.Backports {
		if b.UpstreamCommit == "" || len(b.Paths) == 0 || strings.TrimSpace(b.Reason) == "" {
			errs = append(errs, fmt.Errorf("every backport needs upstreamCommit, paths and a reason: %v", b.Paths))
		}
	}
	for _, pat := range m.patterns() {
		if _, err := globRE(pat); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("%s: %w", ManifestPath, err)
	}
	return &m, nil
}

func (m *Manifest) patterns() []string {
	var pats []string
	for _, r := range m.Exempt {
		pats = append(pats, r.Paths...)
	}
	for _, r := range m.Removed {
		pats = append(pats, r.Paths...)
	}
	for _, r := range m.Embedded {
		pats = append(pats, r.Paths...)
	}
	for _, b := range m.Backports {
		pats = append(pats, b.Paths...)
	}
	return pats
}

func matchAny(patterns []string, p string) bool {
	for _, pat := range patterns {
		if matchGlob(pat, p) {
			return true
		}
	}
	return false
}

func rulePaths(rules []PathRule) []string {
	var pats []string
	for _, r := range rules {
		pats = append(pats, r.Paths...)
	}
	return pats
}

func matchGlob(pattern, p string) bool {
	re, err := globRE(pattern)
	return err == nil && re.MatchString(p)
}

func globRE(pattern string) (*regexp.Regexp, error) {
	if pattern == "" || strings.HasPrefix(pattern, "/") {
		return nil, fmt.Errorf("invalid path pattern %q", pattern)
	}
	var b strings.Builder
	b.WriteString("^")
	if !strings.Contains(pattern, "/") {
		b.WriteString("(?:.*/)?")
	}
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; {
		case strings.HasPrefix(pattern[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}
