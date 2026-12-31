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
	"os/exec"
	"strings"
	"testing"
)

const (
	forkMain = "package main\n\nfunc main() {\n" +
		"\t// --- Start Kagent ---\n\tsetup()\n\tdefer teardown()\n\t// --- End Kagent ---\n" +
		"\trun()\n}\n"
	// nextMain is upstream's next main.go: it adds a line to main.
	nextMain = "package main\n\nfunc main() {\n\tconfigure()\n\trun()\n}\n"
	// syncedMain is the correct resolution of forkMain with nextMain.
	syncedMain = "package main\n\nfunc main() {\n\tconfigure()\n" +
		"\t// --- Start Kagent ---\n\tsetup()\n\tdefer teardown()\n\t// --- End Kagent ---\n" +
		"\trun()\n}\n"
)

func pinFile(sha string) string { return "# pin\n" + sha + "\n" }

// newSyncFixture returns a fixture whose fork changes main.go to fork, and
// the commit of upstream's next version, which changes main.go to next.
func newSyncFixture(t *testing.T, fork, next string) (*fixture, string) {
	t.Helper()
	f := newFixture(t, upstreamFiles)
	f.write(map[string]string{"main.go": fork})
	f.commit("fork block")
	f.git("checkout", "-q", "--detach", f.pin)
	f.write(map[string]string{"main.go": next})
	f.commit("upstream change")
	up := f.git("rev-parse", "HEAD")
	f.git("checkout", "-q", "main")
	return f, up
}

// merge starts merging upstream commit up, keeping the fork's tree, and
// writes the resolution.
func (f *fixture) merge(up string, resolution map[string]string) {
	f.t.Helper()
	f.git("merge", "-q", "--no-commit", "-s", "ours", up)
	f.write(resolution)
	f.git("add", "-A")
}

func (f *fixture) verifySync(base string) *SyncResult {
	f.t.Helper()
	r, err := OpenRepo(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	res, err := r.VerifySync(base)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func TestVerifySync(t *testing.T) {
	tests := []struct {
		name string
		// next is upstream's next main.go; empty means nextMain.
		next string
		// forkFiles are committed to the fork before the sync.
		forkFiles  map[string]string
		resolution map[string]string
		// remove lists files the resolution deletes.
		remove   []string
		message  string
		failures []string
		// review holds what the one expected review finding contains.
		review []string
	}{
		{
			name:       "clean",
			resolution: map[string]string{"main.go": syncedMain},
		},
		{
			name: "block reindented",
			resolution: map[string]string{"main.go": "package main\n\nfunc main() {\n\tconfigure()\n\tif ok {\n" +
				"\t\t// --- Start Kagent ---\n\t\tsetup()\n\t\tdefer teardown()\n\t\t// --- End Kagent ---\n" +
				"\t}\n\trun()\n}\n"},
		},
		{
			name:       "dropped by taking upstream's side",
			resolution: map[string]string{"main.go": nextMain},
			failures:   []string{"main.go: [dropped-block] block 1 (line 4 before the sync) is gone"},
		},
		{
			name:       "dropped on purpose",
			resolution: map[string]string{"main.go": nextMain},
			message:    "Merge upstream\n\nDrop-Fork-Block: main.go#1\n",
			review:     []string{"[acknowledged-drop]"},
		},
		{
			name: "duplicated by taking both sides",
			resolution: map[string]string{"main.go": "package main\n\nfunc main() {\n" +
				"\t// --- Start Kagent ---\n\tsetup()\n\tdefer teardown()\n\t// --- End Kagent ---\n\tconfigure()\n" +
				"\t// --- Start Kagent ---\n\tsetup()\n\tdefer teardown()\n\t// --- End Kagent ---\n" +
				"\trun()\n}\n"},
			failures: []string{"main.go:9: [duplicated-block] repeats the block at line 4"},
		},
		{
			name: "moved with the code it changes",
			resolution: map[string]string{
				"main.go":  nextMain,
				"setup.go": "package main\n\nfunc init() {\n\t// --- Start Kagent ---\n\tsetup()\n\tdefer teardown()\n\t// --- End Kagent ---\n}\n",
			},
			review: []string{"setup.go:4: [moved-block] moved here from main.go (line 4 before the sync)"},
		},
		{
			name: "modified to fit upstream",
			resolution: map[string]string{"main.go": "package main\n\nfunc main() {\n\tconfigure()\n" +
				"\t// --- Start Kagent ---\n\tsetup(cfg)\n\tdefer teardown()\n\t// --- End Kagent ---\n" +
				"\trun()\n}\n"},
			review: []string{"main.go:5: [modified-block] changed during the sync (line 4 before)", "| - \tsetup()", "| + \tsetup(cfg)"},
		},
		{
			name: "trimmed by a careless resolution",
			resolution: map[string]string{"main.go": "package main\n\nfunc main() {\n\tconfigure()\n" +
				"\t// --- Start Kagent ---\n\tsetup()\n\t// --- End Kagent ---\n" +
				"\trun()\n}\n"},
			failures: []string{"main.go:5: [trimmed-block] lost lines during the sync with nothing in their place (block 1, line 4 before)"},
		},
		{
			name: "trimmed on purpose",
			resolution: map[string]string{"main.go": "package main\n\nfunc main() {\n\tconfigure()\n" +
				"\t// --- Start Kagent ---\n\tsetup()\n\t// --- End Kagent ---\n" +
				"\trun()\n}\n"},
			message: "Merge upstream\n\nDrop-Fork-Block: main.go#1\n",
			review:  []string{"main.go:5: [modified-block]", "| - \tdefer teardown()"},
		},
		{
			name: "trimmed of a line upstream now has",
			next: "package main\n\nfunc main() {\n\tconfigure()\n\tdefer teardown()\n\trun()\n}\n",
			resolution: map[string]string{"main.go": "package main\n\nfunc main() {\n\tconfigure()\n\tdefer teardown()\n" +
				"\t// --- Start Kagent ---\n\tsetup()\n\t// --- End Kagent ---\n" +
				"\trun()\n}\n"},
			review: []string{"main.go:6: [modified-block]"},
		},
		{
			name:       "fork-only file deleted",
			forkFiles:  map[string]string{"kagent/extra.go": "package kagent\n"},
			resolution: map[string]string{"main.go": syncedMain},
			remove:     []string{"kagent/extra.go"},
			failures:   []string{"kagent/extra.go: [dropped-file] only the fork has this file, and the sync deletes it"},
		},
		{
			name:       "fork-only file deleted on purpose",
			forkFiles:  map[string]string{"kagent/extra.go": "package kagent\n"},
			resolution: map[string]string{"main.go": syncedMain},
			remove:     []string{"kagent/extra.go"},
			message:    "Merge upstream\n\nDrop-Fork-Block: kagent/extra.go\n",
			review:     []string{"kagent/extra.go: [acknowledged-drop]"},
		},
		{
			name:       "fork-only file moved",
			forkFiles:  map[string]string{"kagent/extra.go": "package kagent\n\nfunc Extra() {}\n"},
			resolution: map[string]string{"main.go": syncedMain, "kagent/more.go": "package kagent\n\nfunc Extra() {}\n"},
			remove:     []string{"kagent/extra.go"},
			review:     []string{"kagent/more.go: [moved-file] only the fork has this file, and the sync moved it here from kagent/extra.go"},
		},
		{
			name: "fork-only exempt files deleted",
			forkFiles: map[string]string{
				ManifestPath:    testManifest + "- paths: [\"vendor/**\"]\n  reason: Generated by go mod vendor.\n",
				"vendor/a/a.go": "package a\n",
			},
			resolution: map[string]string{"main.go": syncedMain},
			remove:     []string{"vendor/a/a.go"},
			review:     []string{"vendor/**: [dropped-exempt-files] the sync deletes 1 file(s) only the fork has, exempt because: Generated by go mod vendor.", "| vendor/a/a.go"},
		},
		{
			// Verify reports a deleted upstream file; it is not fork-only.
			name:       "upstream file deleted",
			resolution: map[string]string{"main.go": syncedMain},
			remove:     []string{"old.sh"},
		},
		{
			name:       "absorbed by upstream",
			next:       "package main\n\nfunc main() {\n\tsetup()\n\tdefer teardown()\n\trun()\n}\n",
			resolution: map[string]string{"main.go": "package main\n\nfunc main() {\n\tsetup()\n\tdefer teardown()\n\trun()\n}\n"},
			review:     []string{"main.go: [absorbed-block] block 1"},
		},
		{
			name:       "added during the sync",
			resolution: map[string]string{"main.go": syncedMain + "\n// --- Start Kagent ---\nfunc adapt() {}\n// --- End Kagent ---\n"},
			review:     []string{"main.go:12: [added-block] added during the sync"},
		},
		{
			name:       "checker changed",
			resolution: map[string]string{"main.go": syncedMain, "internal/forkmarkers/check.go": "package forkmarkers\n"},
			failures:   []string{"internal/forkmarkers/check.go: [protected-path] changed since"},
		},
		{
			name: "manifest entry removed",
			resolution: map[string]string{"main.go": syncedMain,
				ManifestPath: "owner: Kagent\nupstream: example/upstream\n"},
		},
		{
			name: "manifest entry added",
			resolution: map[string]string{"main.go": syncedMain,
				ManifestPath: testManifest + "- paths: [main.go]\n  reason: hide the sync\n"},
			failures: []string{`hack/fork/ownership.yaml: [protected-path] the sync adds exempt path "main.go"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next := tt.next
			if next == "" {
				next = nextMain
			}
			f, up := newSyncFixture(t, forkMain, next)
			if tt.forkFiles != nil {
				f.write(tt.forkFiles)
				f.commit("fork files")
			}
			f.merge(up, tt.resolution)
			if len(tt.remove) > 0 {
				f.git(append([]string{"rm", "-q"}, tt.remove...)...)
			}
			f.write(map[string]string{PinPath: pinFile(up)})
			msg := tt.message
			if msg == "" {
				msg = "Merge upstream"
			}
			f.git("commit", "-q", "-m", msg)

			res := f.verifySync("HEAD^1")
			expectFindings(t, res.Failures, tt.failures...)
			var review []string
			if len(tt.review) > 0 {
				review = tt.review[:1]
			}
			expectFindings(t, res.Review, review...)
			for _, w := range tt.review[min(1, len(tt.review)):] {
				if s := res.Review[0].String(); !strings.Contains(s, w) {
					t.Errorf("review %q, want it to contain %q", s, w)
				}
			}
			if res.Blocks != 1 {
				t.Errorf("Blocks = %d, want 1", res.Blocks)
			}
		})
	}
}

// TestCarelessMerge resolves a real conflict between a fork block and an
// upstream change with a blanket strategy, as a hurried sync might.
func TestCarelessMerge(t *testing.T) {
	carelessly := func(t *testing.T, strategy string) *fixture {
		f, up := newSyncFixture(t, forkMain, nextMain)
		if out, err := exec.Command("git", "-C", f.root, "merge-tree", "--write-tree", "HEAD", up).CombinedOutput(); err == nil {
			t.Fatalf("fork and upstream merge cleanly; the test needs a conflict:\n%s", out)
		}
		f.git("merge", "-q", "--no-commit", "-X", strategy, up)
		f.write(map[string]string{PinPath: pinFile(up)})
		f.commit("Merge upstream")
		return f
	}

	t.Run("taking upstream's side drops the fork block", func(t *testing.T) {
		f := carelessly(t, "theirs")
		// With the block gone, main.go is upstream's, so parity passes.
		expectFindings(t, f.verify())
		expectFindings(t, f.verifySync("HEAD^1").Failures, "main.go: [dropped-block] block 1")
	})
	t.Run("taking the fork's side drops the upstream change", func(t *testing.T) {
		f := carelessly(t, "ours")
		// The block stands where configure() was, so parity takes the
		// missing line for one the fork removes on purpose.
		expectFindings(t, f.verify())
		failures := f.verifySync("HEAD^1").Failures
		expectFindings(t, failures, "main.go:4: [lost-upstream-change]")
		if !strings.Contains(failures[0].Message, "| \tconfigure()") {
			t.Errorf("finding does not quote the lost line: %s", failures[0])
		}
	})
}

// A block the sync edits to explain that it replaces upstream's new line is
// a decision for a reviewer, not a careless merge.
func TestVerifySyncReplacesOnPurpose(t *testing.T) {
	f, up := newSyncFixture(t, forkMain, nextMain)
	f.merge(up, map[string]string{
		"main.go": "package main\n\nfunc main() {\n" +
			"\t// --- Start Kagent ---\n\t// setup configures the fork; it replaces configure().\n\tsetup()\n\tdefer teardown()\n\t// --- End Kagent ---\n" +
			"\trun()\n}\n",
		PinPath: pinFile(up),
	})
	f.git("commit", "-q", "-m", "Merge upstream")
	res := f.verifySync("HEAD^1")
	expectFindings(t, res.Failures)
	expectFindings(t, res.Review, "main.go:4: [modified-block]", "main.go:4: [replaced-upstream]")
}

// A dropped block whose lines upstream already had elsewhere is still
// dropped: only content upstream adds in the sync absorbs a block.
func TestVerifySyncDroppedCommonLines(t *testing.T) {
	fork := "package main\n\nfunc main() {\n\trun()\n\t// --- Start Kagent ---\n\trun()\n\t// --- End Kagent ---\n}\n"
	f, up := newSyncFixture(t, fork, nextMain)
	f.merge(up, map[string]string{"main.go": nextMain, PinPath: pinFile(up)})
	f.git("commit", "-q", "-m", "Merge upstream")
	expectFindings(t, f.verifySync("HEAD^1").Failures, "main.go: [dropped-block]")
}

func TestVerifySyncPin(t *testing.T) {
	t.Run("not bumped", func(t *testing.T) {
		f, up := newSyncFixture(t, forkMain, nextMain)
		f.merge(up, map[string]string{"main.go": syncedMain})
		f.git("commit", "-q", "-m", "Merge upstream")
		expectFindings(t, f.verifySync("HEAD^1").Failures, "[manifest] still names "+f.pin[:12])
	})
	t.Run("moved backwards", func(t *testing.T) {
		f, up := newSyncFixture(t, forkMain, nextMain)
		f.write(map[string]string{PinPath: pinFile(up)})
		f.commit("fork already at up")
		f.merge(up, map[string]string{"main.go": syncedMain, PinPath: pinFile(f.pin)})
		f.git("commit", "-q", "-m", "Merge upstream")
		expectFindings(t, f.verifySync("HEAD^1").Failures, "does not descend from "+up[:12])
	})
}

// A merge in progress is checked before it is committed: the pin must name
// the commit being merged, and its message may acknowledge drops.
func TestVerifySyncMergeInProgress(t *testing.T) {
	f, up := newSyncFixture(t, forkMain, nextMain)
	f.git("checkout", "-q", "--detach", up)
	f.write(map[string]string{"main.go": nextMain + "// later\n"})
	f.commit("later upstream change")
	later := f.git("rev-parse", "HEAD")
	f.git("checkout", "-q", "main")

	f.merge(up, map[string]string{"main.go": nextMain, PinPath: pinFile(up)})
	// Parity cannot see the dropped block, and accepts a pin being merged.
	expectFindings(t, f.verify())
	res := f.verifySync("HEAD")
	expectFindings(t, res.Failures, "[dropped-block]")
	if !strings.Contains(res.Failures[0].Message, DropTrailer+": main.go#1") {
		t.Errorf("dropped-block finding does not name its trailer: %s", res.Failures[0])
	}

	f.write(map[string]string{f.git("rev-parse", "--git-path", "MERGE_MSG"): "Merge upstream\n\n" + DropTrailer + ": main.go#1\n"})
	res = f.verifySync("HEAD")
	expectFindings(t, res.Failures)
	expectFindings(t, res.Review, "[acknowledged-drop]")

	f.write(map[string]string{PinPath: pinFile(later)})
	expectFindings(t, f.verifySync("HEAD").Failures, "names "+later[:12]+", but the merge in progress is of "+up[:12])
}

func TestMatchBlocks(t *testing.T) {
	block := func(p string, body ...string) syncBlock {
		norm := normalizeBody(p, body)
		return syncBlock{path: p, body: body, norm: norm, key: strings.Join(norm, "\n")}
	}
	before := []syncBlock{
		block("a.go", "x()", "y()"),
		block("a.go", "x()", "y()"),
		block("b.go", "p()", "q()", "r()"),
	}
	after := []syncBlock{
		block("a.go", "x()", "y()"),
		block("c.go", "p()", "q()", "s()"),
		block("b.go", "p()", "q()", "t()"),
	}
	m := matchBlocks(before, after)
	if len(m.unmatchedBefore) != 1 || m.unmatchedBefore[0] != 1 {
		t.Errorf("unmatchedBefore = %v, want [1]: one of two identical blocks is gone", m.unmatchedBefore)
	}
	if len(m.modified) != 1 || m.modified[0] != [2]int{2, 2} {
		t.Errorf("modified = %v, want [[2 2]]: the same-file candidate wins a tie", m.modified)
	}
	if len(m.unmatchedAfter) != 1 || m.unmatchedAfter[0] != 1 {
		t.Errorf("unmatchedAfter = %v, want [1]", m.unmatchedAfter)
	}
}
