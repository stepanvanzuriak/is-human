package ishuman

import "strings"

// maxEdits bounds the diff search. Past it the differing middle is treated as
// fully replaced; the moved-line memory still recovers most labels.
const maxEdits = 1000

// lineKeys splits text into lines with all whitespace removed, so that
// re-indenting or changing line endings never counts as writing code.
func lineKeys(text []byte) []string {
	if len(text) == 0 {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), "")
	}
	return lines
}

// match returns, for each line of b, the index of the same line in a, or -1
// if the line was inserted (Myers' O(ND) diff).
func match(a, b []string) []int {
	res := make([]int, len(b))
	for i := range res {
		res[i] = -1
	}
	lo := 0
	for lo < len(a) && lo < len(b) && a[lo] == b[lo] {
		res[lo] = lo
		lo++
	}
	ea, eb := len(a), len(b)
	for ea > lo && eb > lo && a[ea-1] == b[eb-1] {
		ea--
		eb--
		res[eb] = ea
	}
	x, y := a[lo:ea], b[lo:eb]
	n, m := len(x), len(y)
	if n == 0 || m == 0 {
		return res
	}

	limit := min(n+m, maxEdits)
	v := make([]int, 2*limit+3)
	off := limit + 1
	var trace [][]int // trace[d] holds v[-d-1..d+1] before step d
	for d := 0; d <= limit; d++ {
		trace = append(trace, append([]int(nil), v[off-d-1:off+d+2]...))
		for k := -d; k <= d; k += 2 {
			var i int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				i = v[off+k+1]
			} else {
				i = v[off+k-1] + 1
			}
			j := i - k
			for i < n && j < m && x[i] == y[j] {
				i++
				j++
			}
			v[off+k] = i
			if i >= n && j >= m {
				backtrack(trace, n, m, func(i, j int) { res[lo+j] = lo + i })
				return res
			}
		}
	}
	return res
}

func backtrack(trace [][]int, i, j int, same func(i, j int)) {
	for d := len(trace) - 1; d >= 0; d-- {
		v := trace[d]
		at := func(k int) int { return v[k+d+1] }
		k := i - j
		pk := k - 1
		if k == -d || (k != d && at(k-1) < at(k+1)) {
			pk = k + 1
		}
		pi := at(pk)
		pj := pi - pk
		for i > max(pi, 0) && j > max(pj, 0) {
			i--
			j--
			same(i, j)
		}
		i, j = pi, pj
	}
}

// typedChars estimates how many characters were entered to turn a into b.
func typedChars(a, b string) int {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	a, b = a[i:], b[i:]
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	return len(b)
}
