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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testManifest = `owner: Kagent
upstream: example/upstream
exempt:
- paths: [go.sum]
  reason: generated
`

// fixture is a git repository with an upstream commit and a fork branch.
type fixture struct {
	t    *testing.T
	root string
	pin  string
}

func newFixture(t *testing.T, upstream map[string]string) *fixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	f := &fixture{t: t, root: t.TempDir()}
	f.git("init", "-q", "-b", "main")
	f.write(upstream)
	f.commit("upstream")
	f.pin = f.git("rev-parse", "HEAD")
	f.write(map[string]string{
		ManifestPath: testManifest,
		PinPath:      "# pin\n" + f.pin + "\n",
	})
	f.commit("fork")
	return f
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = f.root
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) write(files map[string]string) {
	f.t.Helper()
	for p, content := range files {
		full := filepath.Join(f.root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fixture) commit(msg string) {
	f.t.Helper()
	f.git("add", "-A")
	f.git("commit", "-q", "--allow-empty", "-m", msg)
}

func (f *fixture) verify() []Finding {
	f.t.Helper()
	r, err := OpenRepo(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	findings, err := r.Verify()
	if err != nil {
		f.t.Fatal(err)
	}
	return findings
}

func expectFindings(t *testing.T, got []Finding, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d findings, want %d:\n%v", len(got), len(want), got)
	}
	for i, w := range want {
		if s := got[i].String(); !strings.Contains(s, w) {
			t.Errorf("finding %d = %q, want it to contain %q", i, s, w)
		}
	}
}

var upstreamFiles = map[string]string{
	"main.go":     "package main\n\nfunc main() {\n\trun()\n}\n",
	"deploy.yaml": "a: 1\nb: 2\n",
	"go.sum":      "x v1\n",
	"logo.png":    "\x89PNG\x00\x01",
	"old.sh":      "echo old\n",
}

func TestVerify(t *testing.T) {
	tests := []struct {
		name     string
		files    map[string]string
		remove   []string
		manifest string
		want     []string
	}{
		{
			name: "clean fork",
			files: map[string]string{
				"main.go":     "package main\n\nfunc main() {\n\t// --- Start Kagent ---\n\tsetup()\n\t// --- End Kagent ---\n\trun()\n}\n",
				"go.sum":      "x v2\n",
				"pkg/k/k.go":  "package k\n",
				"deploy.yaml": "a: 1\n# --- Start Kagent ---\nc: 3\n# --- End Kagent ---\nb: 2\n",
			},
		},
		{
			name:  "unmarked edit",
			files: map[string]string{"deploy.yaml": "a: 1\nb: 3\n"},
			want:  []string{"deploy.yaml:2: [unmarked-addition]"},
		},
		{
			name:   "deleted upstream file",
			remove: []string{"old.sh"},
			want:   []string{"old.sh: [missing-file]"},
		},
		{
			name:     "deleted file listed as removed",
			remove:   []string{"old.sh"},
			manifest: testManifest + "removed:\n- paths: [old.sh]\n  reason: unused\n",
		},
		{
			name:     "removed file still present",
			manifest: testManifest + "removed:\n- paths: [old.sh]\n  reason: unused\n",
			want:     []string{"old.sh: [manifest] listed under removed"},
		},
		{
			name:     "pattern matching nothing",
			manifest: testManifest + "- paths: [nothing/**]\n  reason: stale\n",
			want:     []string{`[manifest] pattern "nothing/**" matches no file`},
		},
		{
			name:  "binary change",
			files: map[string]string{"logo.png": "\x89PNG\x00\x02"},
			want:  []string{"logo.png: [no-comment-syntax] binary file"},
		},
		{
			name:  "broken markers in a fork-only file",
			files: map[string]string{"pkg/k/k.go": "package k\n// --- Start Kagent ---\n"},
			want:  []string{"pkg/k/k.go:2: [structure]"},
		},
		{
			name:  "marker inside a string",
			files: map[string]string{"pkg/k/k.go": "package k\n\nvar s = `\n// --- Start Kagent ---\n// --- End Kagent ---\n`\n"},
			want:  []string{"pkg/k/k.go:4: [structure] marker is not a Go line comment", "pkg/k/k.go:5: [structure]"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, upstreamFiles)
			f.write(tt.files)
			for _, p := range tt.remove {
				if err := os.Remove(filepath.Join(f.root, p)); err != nil {
					t.Fatal(err)
				}
			}
			if tt.manifest != "" {
				f.write(map[string]string{ManifestPath: tt.manifest})
			}
			f.commit("change")
			expectFindings(t, f.verify(), tt.want...)
		})
	}
}

func TestVerifyChecksWorktree(t *testing.T) {
	f := newFixture(t, upstreamFiles)
	f.write(map[string]string{"main.go": "package main\n"})
	expectFindings(t, f.verify(), "main.go:2: [unmarked-removal]")
}

func TestVerifyPinNotAncestor(t *testing.T) {
	f := newFixture(t, upstreamFiles)
	f.git("checkout", "-q", "--orphan", "other")
	f.commit("unrelated")
	other := f.git("rev-parse", "HEAD")
	f.git("checkout", "-q", "main")
	f.write(map[string]string{PinPath: other + "\n"})
	got := f.verify()
	if len(got) == 0 || !strings.Contains(got[0].String(), "not an ancestor of HEAD") {
		t.Fatalf("want a not-an-ancestor finding first, got %v", got)
	}
}

func TestVerifyBackports(t *testing.T) {
	f := newFixture(t, upstreamFiles)
	// Upstream gains a commit the fork cherry-picks before syncing it.
	f.git("checkout", "-q", "-b", "upstream", f.pin)
	f.write(map[string]string{"deploy.yaml": "a: 1\nb: 22\n"})
	f.commit("upstream fix")
	fix := f.git("rev-parse", "HEAD")
	f.git("checkout", "-q", "main")
	f.write(map[string]string{
		"deploy.yaml": "a: 1\nb: 22\n",
		ManifestPath:  testManifest + "backports:\n- upstreamCommit: " + fix + "\n  paths: [deploy.yaml]\n  reason: early fix\n",
	})
	f.commit("backport")
	expectFindings(t, f.verify())

	// Syncing the commit makes the entry stale.
	f.git("merge", "-q", "--no-edit", "upstream")
	f.write(map[string]string{PinPath: fix + "\n"})
	f.commit("sync")
	expectFindings(t, f.verify(), "backport of "+fix+" is now in upstream")
}

func TestOpenRepoMissingPin(t *testing.T) {
	f := newFixture(t, upstreamFiles)
	f.write(map[string]string{PinPath: strings.Repeat("ab", 20) + "\n"})
	if _, err := OpenRepo(f.root); err == nil || !strings.Contains(err.Error(), "fetch-depth: 0") {
		t.Fatalf("OpenRepo error = %v, want a fetch-depth hint", err)
	}
}

// TestRepository checks this repository: every fork change to a file shared
// with upstream must be inside marker blocks.
func TestRepository(t *testing.T) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skip("not in a git checkout")
	}
	root := strings.TrimSpace(string(out))
	if _, err := os.Stat(filepath.Join(root, ManifestPath)); err != nil {
		t.Skipf("no %s", ManifestPath)
	}
	r, err := OpenRepo(root)
	if err != nil {
		t.Fatal(err)
	}
	findings, err := r.Verify()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range findings {
		t.Error(f)
	}
	if len(findings) > 0 {
		t.Logf(`%d finding(s) against upstream %s.
Fork changes to upstream files belong inside %q marker blocks; see %s.
When syncing upstream, set %s to the merged upstream commit.
Run the same check with: go run ./internal/forkmarkers/cmd/forkmarkers check`,
			len(findings), r.Pin[:12], r.Manifest.Owner, ManifestPath, PinPath)
	}
}
