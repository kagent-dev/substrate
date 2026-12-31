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
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

// TestStartupFlags covers reading ateapi's startup flags from its log.
//
//	Scenario: the startup record has the flag
//	  Given a log whose "Final flag values" record, text or JSON, sets actor-workflow-deadline
//	  When the flag is read
//	  Then its value is returned
//
//	Scenario: the startup record lacks the flag
//	  Given a log whose startup record has no actor-workflow-deadline attribute
//	  And a later line that does mention it
//	  When the flag is read
//	  Then the record is found and the flag is missing, so the caller fails
//
//	Scenario: the startup record was rotated away
//	  Given a log without the startup record
//	  When the flag is read
//	  Then no record is reported, so the caller doesn't judge that pod
func TestStartupFlags(t *testing.T) {
	const key = "actor-workflow-deadline"
	for _, tc := range []struct {
		name       string
		log        string
		want       string
		wantRecord bool
	}{
		{
			name:       "text record has the flag",
			log:        `time=t level=INFO msg="Final flag values" drain-delay=5s actor-workflow-deadline=5m0s snapshot-location=gs://b/` + "\n",
			want:       "5m0s",
			wantRecord: true,
		},
		{
			name:       "JSON record has the flag",
			log:        `{"time":"t","level":"INFO","msg":"Final flag values","drain-delay":5000000000,"actor-workflow-deadline":300000000000}` + "\n",
			want:       "300000000000",
			wantRecord: true,
		},
		{
			name:       "record lacks the flag",
			log:        `msg="Final flag values" drain-delay=5s` + "\n" + `msg="resumed" actor-workflow-deadline=5m0s` + "\n",
			wantRecord: true,
		},
		{
			name: "record was rotated away",
			log:  `msg="resumed" actor-workflow-deadline=5m0s` + "\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := startupFlags(tc.log, key)
			if ok != tc.wantRecord {
				t.Fatalf("startupFlags found the record = %v, want %v", ok, tc.wantRecord)
			}
			if got[key] != tc.want {
				t.Errorf("startupFlags %s = %q, want %q", key, got[key], tc.want)
			}
		})
	}
}

// TestStartupRecordLogged guards AteapiStartupFlags against a renamed or
// uncalled startup record, which would make every pod look rotated and skip
// its callers.
//
//	Scenario: ateapi still logs the startup record
//	  Given the non-test Go files of cmd/ateapi
//	  When their syntax trees are read
//	  Then a function holds the message AteapiStartupFlags looks for
//	  And main reaches that function through package-level functions
//
// Only the message is pinned. The logger may move between files or behind
// helpers without failing this test.
func TestStartupRecordLogged(t *testing.T) {
	root, err := RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(root, "cmd", "ateapi", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	funcs := map[string]*ast.FuncDecl{}
	loggers := map[string]bool{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil {
				continue
			}
			funcs[fn.Name.Name] = fn
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Value == strconv.Quote(startupRecord) {
					loggers[fn.Name.Name] = true
				}
				return true
			})
		}
	}
	if len(loggers) == 0 {
		t.Fatalf("cmd/ateapi no longer logs %q; update startupRecord in forktest.go to its startup flag record", startupRecord)
	}
	if _, ok := funcs["main"]; !ok {
		t.Fatal("cmd/ateapi has no main function")
	}
	// Any reference to a package-level function counts, so one passed as a
	// value is followed too.
	seen := map[string]bool{"main": true}
	queue := []string{"main"}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if loggers[name] {
			return
		}
		ast.Inspect(funcs[name].Body, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && funcs[id.Name] != nil && !seen[id.Name] {
				seen[id.Name] = true
				queue = append(queue, id.Name)
			}
			return true
		})
	}
	t.Errorf("cmd/ateapi: main no longer reaches the function that logs %q", startupRecord)
}
