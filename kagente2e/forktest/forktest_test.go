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
	"os"
	"path/filepath"
	"testing"
)

// TestRepoRoot covers how a fork test module finds the repository root:
//
//	Given a checkout whose root go.mod declares go.ate.dev/substrate
//	And a test module beneath it with its own go.mod
//	When a suite calls RepoRoot from a package directory in that module
//	Then it returns the checkout root, not the module directory
func TestRepoRoot(t *testing.T) {
	writeGoMod := func(dir, module string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+module+"\n\ngo 1.27.0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a nested module resolves to the checkout root", func(t *testing.T) {
		root := t.TempDir()
		writeGoMod(root, "go.ate.dev/substrate")
		writeGoMod(filepath.Join(root, "nestede2e"), "go.ate.dev/substrate/nestede2e")
		pkg := filepath.Join(root, "nestede2e", "widgets")
		if err := os.MkdirAll(pkg, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(pkg)

		got, err := RepoRoot()
		if err != nil {
			t.Fatal(err)
		}
		want, _ := filepath.EvalSymlinks(root)
		if got, _ = filepath.EvalSymlinks(got); got != want {
			t.Fatalf("RepoRoot() = %q, want %q", got, want)
		}
	})

	t.Run("no main module above the working directory is an error", func(t *testing.T) {
		dir := t.TempDir()
		writeGoMod(dir, "example.com/other")
		t.Chdir(dir)

		if got, err := RepoRoot(); err == nil {
			t.Fatalf("RepoRoot() = %q, want an error", got)
		}
	})
}
