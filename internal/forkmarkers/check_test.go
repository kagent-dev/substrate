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
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// src joins lines into file content with a trailing newline.
func src(lines ...string) []byte {
	return []byte(strings.Join(lines, "\n") + "\n")
}

const (
	start = "// --- Start Kagent ---"
	end   = "// --- End Kagent ---"
)

func kinds(findings []Finding) []Kind {
	var ks []Kind
	for _, f := range findings {
		ks = append(ks, f.Kind)
	}
	return ks
}

func TestCheckFile(t *testing.T) {
	upstream := src("package a", "", "func A() {", "\treturn", "}", "")
	tests := []struct {
		name  string
		path  string
		head  []byte
		want  []Kind
		lines []int
	}{
		{
			name: "identical",
			head: upstream,
		},
		{
			name: "marked addition",
			head: src("package a", "", start, "func K() {}", end, "func A() {", "\treturn", "}", ""),
		},
		{
			name: "marked replacement",
			head: src("package a", "", "func A() {", "\t"+start, "\tpanic(1)", "\t"+end, "}", ""),
		},
		{
			name: "empty block marks a removal",
			head: src("package a", "", "func A() {", start, end, "}", ""),
		},
		{
			name:  "unmarked addition",
			head:  src("package a", "", "func A() {", "\tprintln()", "\treturn", "}", ""),
			want:  []Kind{KindUnmarkedAddition},
			lines: []int{4},
		},
		{
			name:  "unmarked replacement",
			head:  src("package a", "", "func A() {", "\tpanic(1)", "}", ""),
			want:  []Kind{KindUnmarkedAddition},
			lines: []int{4},
		},
		{
			name:  "unmarked removal",
			head:  src("package a", "", "func A() {", "}", ""),
			want:  []Kind{KindUnmarkedRemoval},
			lines: []int{4},
		},
		{
			name:  "block elsewhere does not excuse a removal",
			head:  src(start, end, "package a", "", "func A() {", "}", ""),
			want:  []Kind{KindUnmarkedRemoval},
			lines: []int{6},
		},
		{
			name:  "unmarked change beside a block",
			head:  src("package a", "", start, "func K() {}", end, "func B() {}", "func A() {", "\treturn", "}", ""),
			want:  []Kind{KindUnmarkedAddition},
			lines: []int{6},
		},
		{
			name: "other owners' markers are content",
			head: src("package a", "", "// --- Start Downstream ---", "// --- End Downstream ---", "func A() {", "\treturn", "}", ""),
			want: []Kind{KindUnmarkedAddition},
		},
		{
			name:  "unclosed block",
			head:  src("package a", start, "", "func A() {", "\treturn", "}", ""),
			want:  []Kind{KindStructure},
			lines: []int{2},
		},
		{
			name:  "nested block",
			head:  src(start, start, end, end, "package a", "", "func A() {", "\treturn", "}", ""),
			want:  []Kind{KindStructure, KindStructure},
			lines: []int{2, 4},
		},
		{
			name:  "conflict lines",
			head:  src("package a", "", "func A() {", strings.Repeat("<", 7)+" HEAD", "\treturn", strings.Repeat(">", 7)+" upstream", "}", ""),
			want:  []Kind{KindStructure, KindStructure, KindUnmarkedAddition, KindUnmarkedAddition},
			lines: []int{4, 6, 4, 6},
		},
		{
			name: "unsupported file type",
			path: "a.json",
			head: src("{}"),
			want: []Kind{KindNoCommentSyntax},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.path
			if p == "" {
				p = "a.go"
			}
			got := CheckFile(p, upstream, tt.head, "Kagent", "base")
			if !slices.Equal(kinds(got), tt.want) {
				t.Fatalf("kinds = %v, want %v\n%v", kinds(got), tt.want, got)
			}
			for i, l := range tt.lines {
				if got[i].Line != l {
					t.Errorf("finding %d at line %d, want %d: %v", i, got[i].Line, l, got[i])
				}
			}
		})
	}
}

func TestCheckFileGoAlignment(t *testing.T) {
	upstream := src(
		"var (",
		"\ta   = 1",
		"\tbcd = 2 // two",
		")",
		"",
		"// a  comment",
		`var s = "x  y"`,
		"var r = `p",
		"  q`",
	)
	tests := []struct {
		name string
		path string
		head []byte
		want []Kind
	}{
		{
			name: "realigned next to a block",
			head: src("var (", "\ta = 1", start, "\tlonger = 3", end, "\tbcd = 2    // two", ")", "", "// a  comment", `var s = "x  y"`, "var r = `p", "  q`"),
		},
		{
			name: "string literal spacing",
			head: src("var (", "\ta   = 1", "\tbcd = 2 // two", ")", "", "// a  comment", `var s = "x y"`, "var r = `p", "  q`"),
			want: []Kind{KindUnmarkedAddition},
		},
		{
			name: "raw string spacing",
			head: src("var (", "\ta   = 1", "\tbcd = 2 // two", ")", "", "// a  comment", `var s = "x  y"`, "var r = `p", " q`"),
			want: []Kind{KindUnmarkedAddition},
		},
		{
			name: "comment spacing",
			head: src("var (", "\ta   = 1", "\tbcd = 2 // two", ")", "", "// a comment", `var s = "x  y"`, "var r = `p", "  q`"),
			want: []Kind{KindUnmarkedAddition},
		},
		{
			name: "only Go ignores alignment",
			path: "a.yaml",
			head: src("var (", "\ta = 1", "\tbcd = 2 // two", ")", "", "// a  comment", `var s = "x  y"`, "var r = `p", "  q`"),
			want: []Kind{KindUnmarkedAddition},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.path
			if p == "" {
				p = "a.go"
			}
			got := CheckFile(p, upstream, tt.head, "Kagent", "base")
			if !slices.Equal(kinds(got), tt.want) {
				t.Fatalf("kinds = %v, want %v\n%v", kinds(got), tt.want, got)
			}
		})
	}
}

func TestWrapLeavesRealignedLinesOut(t *testing.T) {
	upstream := src("x := T{", "\tA:  1,", "\tBB: 2,", "}")
	head := src("x := T{", "\tA:   1,", "\tCCC: 3,", "\tBB:  2,", "}")
	got, err := Wrap("a.go", upstream, head, "Kagent", 0)
	if err != nil {
		t.Fatal(err)
	}
	want := src("x := T{", "\tA:   1,", "\t"+start, "\tCCC: 3,", "\t"+end, "\tBB:  2,", "}")
	if string(got) != string(want) {
		t.Fatalf("Wrap =\n%s\nwant\n%s", got, want)
	}
}

func TestEmptyBlocks(t *testing.T) {
	content := src("package a", start, end, start, "// Kagent drops A.", end, "\t"+start, "\t"+end)
	var lines []int
	for _, f := range EmptyBlocks("a.go", content, "Kagent") {
		lines = append(lines, f.Line)
	}
	if want := []int{2, 7}; !slices.Equal(lines, want) {
		t.Fatalf("empty blocks at %v, want %v", lines, want)
	}
}

func TestCheckFileRepeatedLines(t *testing.T) {
	// A block replacing one of several identical lines is accepted wherever
	// the diff happens to place the deletion.
	upstream := src("a", "x", "x", "x", "b")
	for _, head := range [][]byte{
		src("a", start, end, "x", "x", "b"),
		src("a", "x", start, end, "x", "b"),
		src("a", "x", "x", start, end, "b"),
	} {
		if got := CheckFile("f.sh", upstream, head, "Kagent", "base"); len(got) != 0 {
			t.Errorf("CheckFile(%q) = %v, want none", head, got)
		}
	}
	if got := CheckFile("f.sh", upstream, src(start, end, "a", "x", "x", "b"), "Kagent", "base"); len(got) != 1 {
		t.Errorf("block away from the removed line: got %v, want one finding", got)
	}
}

func TestStyleFor(t *testing.T) {
	tests := map[string]string{
		"a/b.go":            "// --- Start Kagent ---",
		"x.yaml":            "# --- Start Kagent ---",
		"x.yaml.tmpl":       "# --- Start Kagent ---",
		"Dockerfile":        "# --- Start Kagent ---",
		"Dockerfile.ateapi": "# --- Start Kagent ---",
		"m.sql":             "-- --- Start Kagent ---",
		"README.md":         "<!-- --- Start Kagent --- -->",
	}
	for p, want := range tests {
		s, ok := StyleFor(p)
		if !ok {
			t.Errorf("StyleFor(%q) not found", p)
			continue
		}
		got := s.Marker("", kindStart, "Kagent")
		if got != want {
			t.Errorf("StyleFor(%q) marker = %q, want %q", p, got, want)
		}
		if m, ok := parseMarker("  " + got); !ok || m.owner != "Kagent" || m.kind != kindStart {
			t.Errorf("parseMarker(%q) = %v, %v", got, m, ok)
		}
	}
	if _, ok := StyleFor("data.json"); ok {
		t.Error("StyleFor(data.json) found a style")
	}
}

func TestWrap(t *testing.T) {
	upstream := src("package a", "", "func A() {", "\tone()", "\ttwo()", "\tthree()", "}")
	tests := []struct {
		name string
		head []byte
		gap  int
		want []byte
	}{
		{
			name: "addition",
			head: src("package a", "", "func A() {", "\tone()", "\tkagent()", "\ttwo()", "\tthree()", "}"),
			want: src("package a", "", "func A() {", "\tone()", "\t"+start, "\tkagent()", "\t"+end, "\ttwo()", "\tthree()", "}"),
		},
		{
			name: "removal",
			head: src("package a", "", "func A() {", "\tone()", "\tthree()", "}"),
			want: src("package a", "", "func A() {", "\tone()", "\t"+start, "\t"+end, "\tthree()", "}"),
		},
		{
			name: "removal at end of file",
			head: src("package a", "", "func A() {", "\tone()", "\ttwo()", "\tthree()"),
			want: src("package a", "", "func A() {", "\tone()", "\ttwo()", "\tthree()", "\t"+start, "\t"+end),
		},
		{
			name: "replacement extends an adjacent block",
			head: src("package a", "", "func A() {", "\t"+start, "\tk()", "\t"+end, "\tTWO()", "\tthree()", "}"),
			want: src("package a", "", "func A() {", "\t"+start, "\tk()", "\tTWO()", "\t"+end, "\tthree()", "}"),
		},
		{
			name: "close blocks merge within the gap",
			head: src("package a", "", "func A() {", "\tONE()", "\ttwo()", "\tTHREE()", "}"),
			gap:  1,
			want: src("package a", "", "func A() {", "\t"+start, "\tONE()", "\ttwo()", "\tTHREE()", "\t"+end, "}"),
		},
		{
			name: "blocks beyond the gap stay apart",
			head: src("package a", "", "func A() {", "\tONE()", "\ttwo()", "\tTHREE()", "}"),
			want: src("package a", "", "func A() {", "\t"+start, "\tONE()", "\t"+end, "\ttwo()", "\t"+start, "\tTHREE()", "\t"+end, "}"),
		},
		{
			name: "missing final newline is kept",
			head: []byte("package a\n\nfunc A() {\n\tone()\n\ttwo()\n\tthree()\n}\n// k"),
			want: []byte("package a\n\nfunc A() {\n\tone()\n\ttwo()\n\tthree()\n}\n" + start + "\n// k\n" + end),
		},
		{
			name: "inserted declaration starts after the blank line",
			head: src("package a", "", "func K() {}", "", "func A() {", "\tone()", "\ttwo()", "\tthree()", "}"),
			want: src("package a", "", start, "func K() {}", "", end, "func A() {", "\tone()", "\ttwo()", "\tthree()", "}"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Wrap("a.go", upstream, tt.head, "Kagent", tt.gap)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(tt.want) {
				t.Fatalf("Wrap =\n%s\nwant\n%s", got, tt.want)
			}
			if f := CheckFile("a.go", upstream, got, "Kagent", "base"); len(f) != 0 {
				t.Errorf("wrapped file has findings: %v", f)
			}
			again, err := Wrap("a.go", upstream, got, "Kagent", tt.gap)
			if err != nil || string(again) != string(got) {
				t.Errorf("Wrap is not idempotent: %v\n%s", err, again)
			}
		})
	}
}

// TestWrapRandom checks that wrapping any edit of a file satisfies the
// check, and that the diff finds a shortest edit script.
func TestWrapRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	alphabet := []string{"a", "b", "c", "", "}"}
	randLines := func(n int) []string {
		ls := make([]string, n)
		for i := range ls {
			ls[i] = alphabet[rng.Intn(len(alphabet))]
		}
		return ls
	}
	for i := 0; i < 2000; i++ {
		base := randLines(rng.Intn(12))
		head := slices.Clone(base)
		for e := rng.Intn(4); e > 0; e-- {
			pos := 0
			if len(head) > 0 {
				pos = rng.Intn(len(head) + 1)
			}
			switch rng.Intn(3) {
			case 0:
				head = slices.Insert(head, pos, randLines(1+rng.Intn(3))...)
			case 1:
				if pos < len(head) {
					head = slices.Delete(head, pos, pos+1)
				}
			case 2:
				if pos < len(head) {
					head[pos] = "x"
				}
			}
		}
		upstream, h := joinLines(base), joinLines(head)
		got, err := Wrap("f.sh", upstream, h, "Kagent", rng.Intn(3))
		if err != nil {
			t.Fatal(err)
		}
		if f := CheckFile("f.sh", upstream, got, "Kagent", "base"); len(f) != 0 {
			t.Fatalf("case %d: base %q head %q wrapped\n%s\nfindings %v", i, base, head, got, f)
		}
		if d, want := editDistance(base, head), lcsDistance(base, head); d != want {
			t.Fatalf("case %d: diff of %q -> %q has %d edits, want %d", i, base, head, d, want)
		}
	}
}

func editDistance(a, b []string) int {
	d := 0
	for _, h := range diffHunks(a, b) {
		d += h.A2 - h.A1 + h.B2 - h.B1
	}
	return d
}

func lcsDistance(a, b []string) int {
	dp := make([][]int, len(a)+1)
	for i := range dp {
		dp[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	return len(a) + len(b) - 2*dp[0][0]
}

func TestCheckSyntax(t *testing.T) {
	tests := []struct {
		path     string
		content  []byte
		embedded bool
		want     int
	}{
		{"a.go", src("package a", start, "var x = 1", end), false, 0},
		{"a.go", src("package a", "var s = `", start, "`"), false, 1},
		{"a.go", src("package a", "var x = 1 "+start), false, 0},
		{"a.yaml", src("a: 1", "# --- Start Kagent ---", "b: 2", "# --- End Kagent ---"), false, 0},
		{"a.yaml", src("a: |", "  x", "  # --- Start Kagent ---", "  y", "b: 2"), false, 1},
		{"a.yaml", src("a: {{ .Values.x }}", "  # --- Start Kagent ---"), false, 0},
		{"a.yaml", src("a: >-", "  x", "  # --- Start Kagent ---", "  y", "  # --- End Kagent ---", "  z", "b: 2"), false, 2},
		{"a.yaml", src("a: >-", "  x", "  # --- Start Kagent ---", "b: 2"), false, 1},
		{"a.yaml", src("conf: |", "  k: 1", "  # --- Start Kagent ---", "  v: 2", "  # --- End Kagent ---", "b: 2"), false, 0},
		{"a.yaml", src("sh: |", "  echo 1", "  # --- Start Kagent ---", "b: 2"), false, 1},
		{"a.go", src("package a", "var s = `", "# --- Start Kagent ---", "`"), true, 0},
		{"a.go", src("package a", "var s = `", start, "`"), true, 1},
		{"a.yaml", src("a: >-", "  x", "  # --- Start Kagent ---", "b: 2"), true, 0},
		{"a.sh", src("# --- Start Kagent ---", "echo 1", "# --- End Kagent ---"), false, 0},
		{"a.sh", src("cat >f <<EOF", "# --- Start Kagent ---", "x", "EOF", "# --- End Kagent ---"), false, 1},
		{"a.sh", src("cat >f <<'EOF'", "// --- Start Kagent ---", "EOF"), false, 1},
		{"a.sh", src("cat >f <<EOF", "// --- Start Kagent ---", "EOF"), true, 0},
		{"a.sh", src("\tcat <<-EOF", "\tx", "\tEOF", "# --- Start Kagent ---"), false, 0},
		{"a.sh", src("cat <<<x", "# --- Start Kagent ---"), false, 0},
		{"a.sh", src("# write <<EOF here", "# --- Start Kagent ---"), false, 0},
		{"a.sh", src("cat <<A <<B", "a", "A", "# --- Start Kagent ---", "B", "# --- End Kagent ---"), false, 1},
	}
	for i, tt := range tests {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			if got := CheckSyntax(tt.path, tt.content, "Kagent", tt.embedded); len(got) != tt.want {
				t.Errorf("CheckSyntax(%s) = %v, want %d findings", tt.content, got, tt.want)
			}
		})
	}
}

func TestMatchGlob(t *testing.T) {
	tests := []struct {
		pattern, path string
		want          bool
	}{
		{"vendor/**", "vendor/a/b.go", true},
		{"vendor/**", "x/vendor/a.go", false},
		{"go.mod", "go.mod", true},
		{"go.mod", "tools/x/go.mod", true},
		{"*.md", "docs/a/b.md", true},
		{"*.md", "a.md.tmpl", false},
		{"docs/*.md", "docs/a/b.md", false},
		{"docs/**/*.md", "docs/b.md", true},
		{"docs/**/*.md", "docs/a/b.md", true},
		{"a?c", "abc", true},
		{"a.c", "abc", false},
	}
	for _, tt := range tests {
		if got := matchGlob(tt.pattern, tt.path); got != tt.want {
			t.Errorf("matchGlob(%q, %q) = %v, want %v", tt.pattern, tt.path, got, tt.want)
		}
	}
}

func TestParseManifest(t *testing.T) {
	if _, err := ParseManifest([]byte("owner: Kagent\nexempt:\n- paths: [a]\n  reason: r\n")); err != nil {
		t.Errorf("valid manifest: %v", err)
	}
	for _, bad := range []string{
		"owner: two words\n",
		"owner: Kagent\nexempt:\n- paths: [a]\n",
		"owner: Kagent\nbackports:\n- paths: [a]\n  reason: r\n",
		"owner: Kagent\nunknown: 1\n",
		"owner: Kagent\nremoved:\n- paths: [/abs]\n  reason: r\n",
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Errorf("ParseManifest(%q) succeeded, want error", bad)
		}
	}
}
