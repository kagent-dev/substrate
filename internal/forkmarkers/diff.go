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

// hunk is a maximal run of differences: a[A1:A2] is replaced by b[B1:B2].
type hunk struct {
	A1, A2, B1, B2 int
}

// diffHunks returns the hunks of a minimal line diff from a to b. Because
// the diff is minimal, when b is a subsequence of a every hunk is a pure
// deletion.
func diffHunks(a, b []string) []hunk {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	inner := myers(a[pre:len(a)-suf], b[pre:len(b)-suf])

	var (
		hunks []hunk
		cur   *hunk
		x, y  = pre, pre
	)
	for _, op := range inner {
		if op == opEq {
			if cur != nil {
				hunks = append(hunks, *cur)
				cur = nil
			}
			x++
			y++
			continue
		}
		if cur == nil {
			cur = &hunk{A1: x, A2: x, B1: y, B2: y}
		}
		if op == opDel {
			x++
			cur.A2 = x
		} else {
			y++
			cur.B2 = y
		}
	}
	if cur != nil {
		hunks = append(hunks, *cur)
	}
	return hunks
}

type op uint8

const (
	opEq op = iota
	opDel
	opIns
)

// myers returns a shortest edit script from a to b (Myers, 1986).
func myers(a, b []string) []op {
	n, m := len(a), len(b)
	if n+m == 0 {
		return nil
	}
	maxD := n + m
	off := maxD + 1
	v := make([]int, 2*maxD+3)
	var trace [][]int
	for d := 0; d <= maxD; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				return backtrack(trace, n, m, d)
			}
		}
		snap := make([]int, 2*d+1)
		copy(snap, v[off-d:off+d+1])
		trace = append(trace, snap)
	}
	panic("unreachable")
}

func backtrack(trace [][]int, n, m, d int) []op {
	ops := make([]op, 0, n+m)
	x, y := n, m
	for ; d > 0; d-- {
		prev := trace[d-1]
		at := func(k int) int { return prev[k+d-1] }
		k := x - y
		var prevK int
		if k == -d || (k != d && at(k-1) < at(k+1)) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := at(prevK)
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			ops = append(ops, opEq)
			x--
			y--
		}
		if x == prevX {
			ops = append(ops, opIns)
		} else {
			ops = append(ops, opDel)
		}
		x, y = prevX, prevY
	}
	for x > 0 && y > 0 {
		ops = append(ops, opEq)
		x--
		y--
	}
	for i, j := 0, len(ops)-1; i < j; i, j = i+1, j-1 {
		ops[i], ops[j] = ops[j], ops[i]
	}
	return ops
}
