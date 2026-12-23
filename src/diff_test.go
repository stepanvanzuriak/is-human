package ishuman

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

func lcs(a, b []string) int {
	t := make([][]int, len(a)+1)
	for i := range t {
		t[i] = make([]int, len(b)+1)
	}
	for i := range a {
		for j := range b {
			if a[i] == b[j] {
				t[i+1][j+1] = t[i][j] + 1
			} else {
				t[i+1][j+1] = max(t[i][j+1], t[i+1][j])
			}
		}
	}
	return t[len(a)][len(b)]
}

func TestMatchIsAnOptimalAlignment(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	gen := func() []string {
		s := make([]string, rnd.Intn(25))
		for i := range s {
			s[i] = string(rune('a' + rnd.Intn(5)))
		}
		return s
	}
	for n := 0; n < 20000; n++ {
		a, b := gen(), gen()
		last, count := -1, 0
		for j, i := range match(a, b) {
			if i < 0 {
				continue
			}
			if i <= last || a[i] != b[j] {
				t.Fatalf("bad alignment for %v %v", a, b)
			}
			last = i
			count++
		}
		if want := lcs(a, b); count != want {
			t.Fatalf("matched %d of %d lines for %v %v", count, want, a, b)
		}
	}
}

func TestClassify(t *testing.T) {
	for _, c := range []struct {
		chars   int
		files   int
		elapsed time.Duration
		sure    bool
		want    Label
	}{
		{5, 1, 0, true, Typed},
		{100, 1, 20 * time.Second, true, Typed},
		{2000, 1, 4 * time.Second, true, Inserted},
		{2000, 1, 4 * time.Second, false, Unknown},
		{2000, 1, time.Hour, true, Unknown},
		{690, 6, 148 * time.Second, true, Inserted}, // a script editing many files
		{690, 2, 148 * time.Second, true, Unknown},
		{100, 6, 148 * time.Second, true, Typed}, // a small rename, then save all
	} {
		if got := classify(c.chars, c.files, c.elapsed, c.sure); got != c.want {
			t.Errorf("classify(%d, %d, %v, %v) = %s, want %s", c.chars, c.files, c.elapsed, c.sure, got, c.want)
		}
	}
}

func TestSmallTweakKeepsAuthor(t *testing.T) {
	old := []Line{{Key: "total:=computeTotal(items)", Label: Inserted}}
	got := apply([]Change{{Path: "a", Old: old, New: []string{"total:=computeTotal(item)"}}}, Memory{}, time.Now(), time.Minute, true)
	if got[0][0].Label != Inserted {
		t.Errorf("got %q", got[0][0].Label)
	}
}

func TestOnlyFilesWithNewTextCountAsMany(t *testing.T) {
	long := func(name string) []string {
		var keys []string
		for _, l := range strings.Split(block(name, 6), "\n") {
			keys = append(keys, strings.Join(strings.Fields(l), ""))
		}
		return keys
	}
	changes := []Change{{Path: "a", New: long("a")}, {Path: "b", New: long("b")}, {Path: "c", New: nil}}
	if got := apply(changes, Memory{}, time.Now(), time.Hour, true)[0][0].Label; got != Unknown {
		t.Errorf("two files: %q", got)
	}
	changes[2].New = long("c")
	if got := apply(changes, Memory{}, time.Now(), time.Hour, true)[0][0].Label; got != Inserted {
		t.Errorf("three files: %q", got)
	}
}
