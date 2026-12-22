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

package forktest

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestE2EModules covers hack/fork/e2e-modules.sh, which tells CI which fork
// test modules to run. CI must never pass by running none.
//
//	Scenario: every well-formed module is listed
//	  Given root-level kagente2e/ and extrae2e/ modules with matching module paths
//	  And a root-level notamodulee2e/ directory without a go.mod
//	  When e2e-modules.sh runs
//	  Then it prints kagente2e and extrae2e and exits 0
//
//	Scenario: kagente2e is missing
//	  Given only extrae2e/ declares a module
//	  When e2e-modules.sh runs
//	  Then it exits non-zero and prints no module
//
//	Scenario: a module declares the wrong path
//	  Given kagente2e/go.mod declares go.ate.dev/substrate/other
//	  When e2e-modules.sh runs
//	  Then it exits non-zero and prints no module
//
//	Scenario: a go.mod can't be read
//	  Given kagente2e/ is well formed and extrae2e/go.mod is malformed
//	  When e2e-modules.sh runs
//	  Then it exits non-zero and prints no module
func TestE2EModules(t *testing.T) {
	root, err := RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join(root, "hack", "fork", "e2e-modules.sh"))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		gomods  map[string]string
		dirs    []string
		want    string
		wantErr string
	}{
		{
			name: "every well-formed module is listed",
			gomods: map[string]string{
				"kagente2e": "module go.ate.dev/substrate/kagente2e\n",
				"extrae2e":  "module go.ate.dev/substrate/extrae2e\n",
			},
			dirs: []string{"notamodulee2e"},
			want: "extrae2e\nkagente2e\n",
		},
		{
			name:    "kagente2e is missing",
			gomods:  map[string]string{"extrae2e": "module go.ate.dev/substrate/extrae2e\n"},
			wantErr: "kagente2e/go.mod is missing",
		},
		{
			name:    "a module declares the wrong path",
			gomods:  map[string]string{"kagente2e": "module go.ate.dev/substrate/other\n"},
			wantErr: "declares go.ate.dev/substrate/other",
		},
		{
			name: "a go.mod can't be read",
			gomods: map[string]string{
				"kagente2e": "module go.ate.dev/substrate/kagente2e\n",
				"extrae2e":  "this is not a go.mod\n",
			},
			wantErr: "can't read extrae2e/go.mod",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			writeFile(t, filepath.Join(repo, "hack", "fork", "e2e-modules.sh"), string(script), 0o755)
			for dir, gomod := range tc.gomods {
				writeFile(t, filepath.Join(repo, dir, "go.mod"), gomod+"\ngo 1.24\n", 0o644)
			}
			for _, dir := range tc.dirs {
				if err := os.MkdirAll(filepath.Join(repo, dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %v\n%s", err, out)
			}

			cmd := exec.Command(filepath.Join(repo, "hack", "fork", "e2e-modules.sh"))
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()

			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("e2e-modules.sh: %v\n%s", err, stderr.String())
				}
				if got := stdout.String(); got != tc.want {
					t.Errorf("e2e-modules.sh printed %q, want %q", got, tc.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("e2e-modules.sh succeeded and printed %q, want an error containing %q", stdout.String(), tc.wantErr)
			}
			if stdout.Len() != 0 {
				t.Errorf("e2e-modules.sh printed %q on failure, want nothing", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("e2e-modules.sh error %q does not contain %q", stderr.String(), tc.wantErr)
			}
		})
	}
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}
