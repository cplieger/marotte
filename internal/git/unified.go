// Adapted from Go's src/internal/diff/diff.go (go1.27), Copyright 2022 The Go Authors, BSD-3-Clause; the license
// text is in THIRD_PARTY_NOTICES.md.

package git

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// A pair is a pair of values tracked for both the x and y side of a diff, typically line indexes.
type pair struct{ x, y int }

// unifiedHunks returns the "@@" hunks of an anchored diff of oldText and newText with three lines of context, nil
// when they are equal. It matches unique lines first, so it runs in O(n log n) on any input.
func unifiedHunks(oldText, newText []byte) []byte {
	if bytes.Equal(oldText, newText) {
		return nil
	}
	x := lines(oldText)
	y := lines(newText)
	h := &hunks{}
	var done pair // printed up to x[:done.x] and y[:done.y]
	for _, m := range tgs(x, y) {
		if m.x < done.x {
			continue
		}
		start, end := expandMatch(x, y, done, m)
		h.add("-", x[done.x:start.x], pair{1, 0})
		h.add("+", y[done.y:start.y], pair{0, 1})
		if h.joinsNext(start, end, len(x), len(y)) {
			h.add(" ", x[start.x:end.x], pair{1, 1})
			done = end
			continue
		}
		if len(h.ctext) > 0 {
			n := min(end.x-start.x, contextLines)
			h.add(" ", x[start.x:start.x+n], pair{1, 1})
			done = pair{start.x + n, start.y + n}
			h.flush()
		}
		if end.x >= len(x) && end.y >= len(y) {
			break
		}
		h.chunk = pair{end.x - contextLines, end.y - contextLines}
		h.add(" ", x[h.chunk.x:end.x], pair{1, 1})
		done = end
	}
	return h.out.Bytes()
}

const contextLines = 3

// hunks collects the current chunk's lines and writes each finished chunk to out.
type hunks struct {
	ctext        []string
	out          bytes.Buffer
	chunk, count pair
}

func (h *hunks) add(prefix string, ls []string, step pair) {
	for _, s := range ls {
		h.ctext = append(h.ctext, prefix+s)
		h.count.x += step.x
		h.count.y += step.y
	}
}

// joinsNext reports whether the match from start to end is too short to end the chunk before the next change.
func (h *hunks) joinsNext(start, end pair, nx, ny int) bool {
	common := end.x - start.x
	return (end.x < nx || end.y < ny) && (common < contextLines || (len(h.ctext) > 0 && common < 2*contextLines))
}

func (h *hunks) flush() {
	// An empty side is numbered 0, not 1.
	if h.count.x > 0 {
		h.chunk.x++
	}
	if h.count.y > 0 {
		h.chunk.y++
	}
	fmt.Fprintf(&h.out, "@@ -%s +%s @@\n", hunkRange(h.chunk.x, h.count.x), hunkRange(h.chunk.y, h.count.y))
	for _, s := range h.ctext {
		h.out.WriteString(s)
	}
	h.count = pair{}
	h.ctext = h.ctext[:0]
}

// expandMatch widens the match at m over the equal lines on both sides, back to done at most.
func expandMatch(x, y []string, done, m pair) (start, end pair) {
	start = m
	for start.x > done.x && start.y > done.y && x[start.x-1] == y[start.y-1] {
		start.x--
		start.y--
	}
	end = m
	for end.x < len(x) && end.y < len(y) && x[end.x] == y[end.y] {
		end.x++
		end.y++
	}
	return start, end
}

// hunkRange omits a count of one, as git does.
func hunkRange(start, count int) string {
	if count == 1 {
		return strconv.Itoa(start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}

// lines splits x after each newline; a last line without one carries git's "No newline at end of file" marker.
func lines(x []byte) []string {
	l := strings.SplitAfter(string(x), "\n")
	if l[len(l)-1] == "" {
		l = l[:len(l)-1]
	} else {
		l[len(l)-1] += "\n\\ No newline at end of file\n"
	}
	return l
}

// tgs returns the index pairs of the longest common subsequence of the lines unique in both x and y, between the
// sentinels {0,0} and {len(x),len(y)}: Szymanski's Algorithm A, https://research.swtch.com/tgs170.pdf.
func tgs(x, y []string) []pair {
	xi, yi, J := uniqueLines(x, y)
	n := len(xi)
	T := make([]int, n)
	L := make([]int, n)
	for i := range T {
		T[i] = n + 1
	}
	for i := range n {
		k := sort.Search(n, func(k int) bool {
			return T[k] >= J[i]
		})
		T[k] = J[i]
		L[i] = k + 1
	}
	k := 0
	for _, v := range L {
		k = max(k, v)
	}
	seq := make([]pair, 2+k)
	seq[1+k] = pair{len(x), len(y)}
	lastj := n
	for i := n - 1; i >= 0; i-- {
		if L[i] == k && J[i] < lastj {
			seq[k] = pair{xi[i], yi[J[i]]}
			k--
		}
	}
	seq[0] = pair{0, 0}
	return seq
}

// uniqueLines returns the indexes in x and in y of the lines that appear once in each, and for each such x line the
// position in yi of its match.
func uniqueLines(x, y []string) (xi, yi, inv []int) {
	// Counts 0, 1 or many per side, as 0, -1, -2 for x and 0, -4, -8 for y; negative so line numbers stay distinct.
	m := make(map[string]int)
	for _, s := range x {
		if c := m[s]; c > -2 {
			m[s] = c - 1
		}
	}
	for _, s := range y {
		if c := m[s]; c > -8 {
			m[s] = c - 4
		}
	}
	for i, s := range y {
		if m[s] == -1+-4 {
			m[s] = len(yi)
			yi = append(yi, i)
		}
	}
	for i, s := range x {
		if j, ok := m[s]; ok && j >= 0 {
			xi = append(xi, i)
			inv = append(inv, j)
		}
	}
	return xi, yi, inv
}
