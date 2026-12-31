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

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRepoRelative(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, root, cwd, path, want string
		wantErr                     bool
	}{
		{name: "relative", root: root, cwd: root, path: "sub/a.go", want: "sub/a.go"},
		{name: "from subdirectory", root: root, cwd: filepath.Join(root, "sub"), path: "a.go", want: "sub/a.go"},
		{name: "cwd through symlink", root: resolved, cwd: filepath.Join(link, "sub"), path: "a.go", want: "sub/a.go"},
		{name: "absolute", root: root, cwd: tmp, path: filepath.Join(root, "a.go"), want: "a.go"},
		{name: "dot-dot file name", root: root, cwd: root, path: "..a.go", want: "..a.go"},
		{name: "outside", root: root, cwd: root, path: "../a.go", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := repoRelative(tc.root, tc.cwd, tc.path)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("repoRelative = %q, want error", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("repoRelative = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}
