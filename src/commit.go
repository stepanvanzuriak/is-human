package ishuman

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

const notesRef = "refs/notes/is-human"

type Counts struct {
	Typed    int `json:"typed"`
	Inserted int `json:"inserted"`
	Agent    int `json:"agent"`
	Moved    int `json:"moved"`
	Unknown  int `json:"unknown"`
}

func (c *Counts) add(o Counts) {
	c.Typed += o.Typed
	c.Inserted += o.Inserted
	c.Agent += o.Agent
	c.Moved += o.Moved
	c.Unknown += o.Unknown
}

func (c *Counts) count(l Label) {
	switch l {
	case Typed:
		c.Typed++
	case Inserted:
		c.Inserted++
	case Agent:
		c.Agent++
	case Moved:
		c.Moved++
	default:
		c.Unknown++
	}
}

func (c Counts) total() int { return c.Typed + c.Inserted + c.Agent + c.Moved + c.Unknown }

func (c Counts) String() string {
	t := c.total()
	if t == 0 {
		return "no new lines"
	}
	pct := func(n int) int { return (n*100 + t/2) / t }
	s := fmt.Sprintf("typed %3d%%  inserted %3d%%  agent %3d%%  unknown %3d%%",
		pct(c.Typed), pct(c.Inserted), pct(c.Agent), pct(c.Unknown))
	if c.Moved > 0 {
		s += fmt.Sprintf("  moved %3d%%", pct(c.Moved))
	}
	return s
}

type Note struct {
	Version int               `json:"v"`
	Files   map[string]Counts `json:"files"`
}

func (n Note) total() (c Counts) {
	for _, f := range n.Files {
		c.add(f)
	}
	return c
}

func generated(p string) bool {
	if p == workflowPath { // written by report --setup
		return true
	}
	switch b := path.Base(p); b {
	case "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "go.sum", "bun.lockb":
		return true
	default:
		return strings.HasSuffix(b, ".lock") || strings.HasSuffix(b, ".min.js") ||
			strings.HasSuffix(b, ".min.css") || strings.HasSuffix(b, ".map")
	}
}

// attribute counts the lines a commit adds, by who wrote them.
func (r *Repo) attribute(commit string) (Note, error) {
	note := Note{Version: 1, Files: map[string]Counts{}}
	// Merge commits produce no output here: their lines were counted already.
	out, err := r.git("diff-tree", "--no-commit-id", "-r", "--root", "-M", "-z", "--raw", commit)
	if err != nil {
		return note, err
	}
	type file struct{ path, old, new string }
	var files []file
	var names []string
	parts := splitZ(out)
	for i := 0; i+1 < len(parts); i++ {
		f := strings.Fields(strings.TrimPrefix(parts[i], ":"))
		if len(f) != 5 {
			return note, fmt.Errorf("unexpected diff-tree output %q", parts[i])
		}
		i++
		if f[4][0] == 'R' || f[4][0] == 'C' {
			i++
		}
		if f[4][0] == 'D' || !strings.HasPrefix(f[1], "100") || generated(parts[i]) {
			continue
		}
		files = append(files, file{parts[i], f[2], f[3]})
		names = append(names, f[2], f[3])
	}
	blobs, err := r.blobs(names)
	if err != nil {
		return note, err
	}
	for _, f := range files {
		data := blobs[f.new]
		if len(data) > maxFileSize || isBinary(data) {
			continue
		}
		keys := lineKeys(data)
		lines, _ := r.load(f.path)
		seen := match(keysOf(lines), keys)
		var c Counts
		for j, i := range match(lineKeys(blobs[f.old]), keys) {
			if i >= 0 || keys[j] == "" {
				continue
			}
			if seen[j] >= 0 {
				c.count(lines[seen[j]].Label)
			} else {
				c.count(Unknown)
			}
		}
		if c.total() > 0 {
			note.Files[f.path] = c
		}
	}
	return note, nil
}

func (r *Repo) writeNote(commit string, n Note) error {
	data, err := json.Marshal(n)
	if err != nil {
		return err
	}
	_, err = gitIn(r.Root, strings.NewReader(string(data)), "notes", "--ref="+notesRef, "add", "-f", "-F", "-", commit)
	return err
}

func (r *Repo) readNote(commit string) (n Note, ok bool) {
	out, err := r.git("notes", "--ref="+notesRef, "show", commit)
	return n, err == nil && json.Unmarshal(out, &n) == nil
}

// markAgent records that an agent wrote a commit's unknown and inserted lines.
// Typed and moved lines stay: an agent did not write those.
func (r *Repo) markAgent(commit string) (Counts, error) {
	n, ok := r.readNote(commit)
	if !ok {
		var err error
		if n, err = r.attribute(commit); err != nil {
			return Counts{}, err
		}
	}
	for p, c := range n.Files {
		c.Agent += c.Unknown + c.Inserted
		c.Unknown, c.Inserted = 0, 0
		n.Files[p] = c
	}
	return n.total(), r.writeNote(commit, n)
}

func cmdMark(args []string) error {
	if len(args) < 1 || len(args) > 2 || args[0] != "agent" {
		return errors.New("usage: is-human mark agent [commit]")
	}
	rev := "HEAD"
	if len(args) == 2 {
		rev = args[1]
	}
	r, err := findRepo(".")
	if err != nil {
		return err
	}
	out, err := r.git("rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return err
	}
	commit := strings.TrimSpace(string(out))
	c, err := r.markAgent(commit)
	if err != nil {
		return err
	}
	done("%s  %s", commit[:7], c)
	return nil
}

// amended keeps the results of files that an amend left alone, because the
// old note may know more than the watcher does (see markAgent).
func (r *Repo) amended(in io.Reader) error {
	var from, to string
	if n, _ := fmt.Fscan(in, &from, &to); n != 2 {
		return nil
	}
	old, ok := r.readNote(from)
	if !ok {
		return nil
	}
	out, err := r.git("diff-tree", "-r", "-z", "--name-only", "--no-renames", from, to)
	if err != nil {
		return err
	}
	changed := map[string]bool{}
	for _, p := range splitZ(out) {
		changed[p] = true
	}
	n, ok := r.readNote(to)
	if !ok {
		n = Note{Version: 1, Files: map[string]Counts{}}
	}
	for p, c := range old.Files {
		if !changed[p] {
			n.Files[p] = c
		}
	}
	return r.writeNote(to, n)
}

// rewritten carries notes over to rebased commits; squashed ones are summed.
func (r *Repo) rewritten(in io.Reader) error {
	merged := map[string]Note{}
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		old, ok := r.readNote(f[0])
		if !ok {
			continue
		}
		m, ok := merged[f[1]]
		if !ok {
			m = Note{Version: 1, Files: map[string]Counts{}}
			merged[f[1]] = m
		}
		for p, c := range old.Files {
			sum := m.Files[p]
			sum.add(c)
			m.Files[p] = sum
		}
	}
	for commit, n := range merged {
		if err := r.writeNote(commit, n); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (r *Repo) report(w io.Writer, by string, revs []string) error {
	args := append([]string{"log", "-z", "--no-merges", "--notes=" + notesRef,
		"--format=%h%x1f%an%x1f%s%x1f%N"}, revs...)
	out, err := r.git(args...)
	if err != nil {
		return err
	}
	var all Counts
	groups := map[string]Counts{}
	var order []string
	tally := func(key string, c Counts) {
		g, ok := groups[key]
		if !ok {
			order = append(order, key)
		}
		g.add(c)
		groups[key] = g
	}
	missing := 0
	for _, rec := range splitZ(out) {
		f := strings.SplitN(rec, "\x1f", 4)
		var n Note
		if len(f) != 4 || json.Unmarshal([]byte(f[3]), &n) != nil {
			missing++
			continue
		}
		c := n.total()
		all.add(c)
		switch by {
		case "author":
			tally(f[1], c)
		case "file":
			for p, fc := range n.Files {
				tally(p, fc)
			}
		default:
			tally(f[0]+" "+f[2], c)
		}
	}
	if by != "commit" {
		sort.Slice(order, func(i, j int) bool {
			a, b := groups[order[i]].total(), groups[order[j]].total()
			return a > b || a == b && order[i] < order[j]
		})
	}
	for _, k := range order {
		fmt.Fprintf(w, "%5d lines  %s  %s\n", groups[k].total(), groups[k], k)
	}
	fmt.Fprintf(w, "\nTotal: %d lines  %s\n", all.total(), all)
	if missing > 0 {
		fmt.Fprintf(w, "%d commits were made without is-human and are not counted.\n", missing)
	}
	return nil
}
