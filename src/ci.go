package ishuman

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
)

// These commands run inside the GitHub workflow.
func cmdCI(args []string) error {
	r, err := findRepo(".")
	if err != nil {
		return err
	}
	switch {
	case len(args) == 4 && args[0] == "pr":
		text, err := r.pullRequestReport(args[1], args[2], args[3])
		fmt.Print(text)
		return err
	case len(args) == 4 && args[0] == "check":
		return r.check(args[1], args[2], args[3])
	case len(args) > 1 && args[0] == "publish":
		return r.publish(args[1:])
	}
	return errors.New("usage: is-human ci pr|check <base> <head> <head repository> | ci publish <badge|page> ...")
}

const forkPrefix = "refs/notes/is-human-fork/"

func (r *Repo) fetchShared() error {
	_, err := r.git("fetch", "--quiet", "origin", "+"+sharedPrefix+"*:"+sharedPrefix+"*")
	return err
}

// fetchFork reads notes a contributor pushed to their fork. Private and
// deleted forks cannot be read, which only means their commits have no data.
func (r *Repo) fetchFork(repo string) (map[string]Note, error) {
	if !slugPattern.MatchString(repo) || repo == os.Getenv("GITHUB_REPOSITORY") {
		return nil, nil
	}
	into := forkPrefix + repo + "/"
	if _, err := r.git("fetch", "--quiet", "https://github.com/"+repo, "+"+sharedPrefix+"*:"+into+"*"); err != nil {
		return nil, nil
	}
	return r.readShared(into)
}

func (r *Repo) commits(args ...string) ([]string, error) {
	out, err := r.git(append([]string{"rev-list", "--no-merges"}, args...)...)
	return strings.Fields(string(out)), err
}

// sum adds up the notes of commits; missing counts those without one.
func sum(commits []string, sources ...map[string]Note) (total Note, missing int) {
	total = Note{Version: 1, Files: map[string]Counts{}}
	for _, c := range commits {
		found := false
		for _, notes := range sources {
			if n, ok := notes[c]; ok {
				for p, f := range n.Files {
					t := total.Files[p]
					t.add(f)
					total.Files[p] = t
				}
				found = true
				break
			}
		}
		if !found {
			missing++
		}
	}
	return total, missing
}

// pullRequest returns a pull request's commits and the notes about them, from
// the project and from the contributor's fork.
func (r *Repo) pullRequest(base, head, headRepo string) (commits []string, notes, fork map[string]Note, err error) {
	if err = r.fetchShared(); err != nil {
		return
	}
	if notes, err = r.readShared(sharedPrefix); err != nil {
		return
	}
	if fork, err = r.fetchFork(headRepo); err != nil {
		return
	}
	commits, err = r.commits(base + ".." + head)
	return
}

func (r *Repo) pullRequestReport(base, head, headRepo string) (string, error) {
	commits, notes, fork, err := r.pullRequest(base, head, headRepo)
	if err != nil {
		return "", err
	}
	total, missing := sum(commits, notes, fork)
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n### How this pull request was written\n\n", commentMarker)
	if total.total().total() == 0 {
		fmt.Fprintf(&b, "There is no is-human data for these commits. To include yours, run `%s` and `git is-human share on` before committing, then push.\n", r.joinCommand())
		return b.String(), nil
	}
	writeTable(&b, "File", []row{{"**All files**", total.total()}}, fileRows(total, 15))
	fmt.Fprintf(&b, "\nLines added by each commit, as seen on the author's computer. This is an estimate.")
	if missing > 0 {
		fmt.Fprintf(&b, " %d of %d commits have no data.", missing, len(commits))
	}
	b.WriteString("\n")
	return b.String(), nil
}

type row struct {
	name string
	c    Counts
}

// code formats untrusted text as inline code inside a table cell.
func code(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == '`' {
			return '?'
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 100 {
		s = "…" + string(r[len(r)-99:])
	}
	return "`" + strings.ReplaceAll(s, "|", `\|`) + "`"
}

func fileRows(n Note, limit int) []row {
	var rows []row
	for p, c := range n.Files {
		rows = append(rows, row{p, c})
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i].c.total(), rows[j].c.total()
		return a > b || a == b && rows[i].name < rows[j].name
	})
	var rest Counts
	left := 0
	for i := range rows {
		if i >= limit {
			rest.add(rows[i].c)
			left++
		}
		rows[i].name = code(rows[i].name)
	}
	if left > 0 {
		rows = append(rows[:limit], row{fmt.Sprintf("%d more files", left), rest})
	}
	return rows
}

func percent(n, of int) int {
	if of == 0 {
		return 0
	}
	return (n*100 + of/2) / of
}

func writeTable(b *strings.Builder, first string, groups ...[]row) {
	fmt.Fprintf(b, "| %s | Lines | Typed | Inserted | Agent | Moved | Unknown |\n|---|--:|--:|--:|--:|--:|--:|\n", first)
	for _, rows := range groups {
		for _, r := range rows {
			t := r.c.total()
			fmt.Fprintf(b, "| %s | %d |", r.name, t)
			for _, v := range []int{r.c.Typed, r.c.Inserted, r.c.Agent, r.c.Moved, r.c.Unknown} {
				if v == 0 {
					b.WriteString(" – |")
				} else {
					fmt.Fprintf(b, " %d%% |", percent(v, t))
				}
			}
			b.WriteString("\n")
		}
	}
}

type pull struct {
	Number   int    `json:"number"`
	MergedAt string `json:"merged_at"`
	Merge    string `json:"merge_commit_sha"`
	Head     struct {
		SHA  string `json:"sha"`
		Repo struct {
			Name string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
}

// carryOver gives commits that GitHub made by squashing or rebasing a pull
// request the results of the original commits.
func (r *Repo) carryOver(notes map[string]Note) error {
	recent, err := r.commits("-n", "30", "HEAD")
	if err != nil {
		return err
	}
	add := map[string]string{}
	for _, c := range recent {
		if _, ok := notes[c]; ok {
			continue
		}
		out, err := exec.Command("gh", "api", "repos/"+os.Getenv("GITHUB_REPOSITORY")+"/commits/"+c+"/pulls").Output()
		if err != nil {
			return fmt.Errorf("asking GitHub about %s: %w", c, err)
		}
		var pulls []pull
		if err := json.Unmarshal(out, &pulls); err != nil {
			return err
		}
		i := slices.IndexFunc(pulls, func(p pull) bool { return p.MergedAt != "" })
		if i < 0 {
			continue // pushed directly
		}
		p := pulls[i]
		if _, err := r.git("fetch", "--quiet", "origin", fmt.Sprintf("refs/pull/%d/head", p.Number)); err != nil {
			return err
		}
		if _, err := r.git("merge-base", "--is-ancestor", p.Head.SHA, "HEAD"); err == nil {
			continue // a real merge: the original commits are in the history
		}
		n := Note{Version: 1, Files: map[string]Counts{}}
		if p.Merge == c {
			originals, err := r.commits(p.Head.SHA, "--not", c+"^")
			if err != nil {
				return err
			}
			fork, err := r.fetchFork(p.Head.Repo.Name)
			if err != nil {
				return err
			}
			var missing int
			if n, missing = sum(originals, notes, fork); missing == len(originals) {
				continue
			}
		} // else an earlier commit of a rebased PR, counted with the last one
		data, err := json.Marshal(n)
		if err != nil {
			return err
		}
		blob, err := gitIn(r.Root, strings.NewReader(string(data)), "hash-object", "-w", "--stdin")
		if err != nil {
			return err
		}
		add[c] = strings.TrimSpace(string(blob))
		notes[c] = n
	}
	if len(add) == 0 {
		return nil
	}
	ref := sharedPrefix + "merges"
	if err := r.writeNotes(ref, add); err != nil {
		return err
	}
	_, err = r.git("push", "--quiet", "origin", ref+":"+ref)
	return err
}

func (r *Repo) publish(parts []string) error {
	if !inCI() {
		return errors.New("this runs in GitHub Actions; to set it up, run: is-human report --setup")
	}
	if err := r.fetchShared(); err != nil {
		return err
	}
	notes, err := r.readShared(sharedPrefix)
	if err != nil {
		return err
	}
	if err := r.carryOver(notes); err != nil {
		return err
	}
	files := map[string]string{}
	commits, err := r.commits("HEAD")
	if err != nil {
		return err
	}
	total, missing := sum(commits, notes)
	if slices.Contains(parts, "badge") {
		files["badge.svg"] = badgeSVG(total.total())
	}
	if slices.Contains(parts, "page") {
		if files["README.md"], err = r.page(total, missing, len(commits), notes); err != nil {
			return err
		}
	}
	return r.pushReport(files)
}

func (r *Repo) page(total Note, missing, commits int, notes map[string]Note) (string, error) {
	out, err := r.git("log", "--no-merges", "--date=format:%Y-%m", "--format=%H %cd")
	if err != nil {
		return "", err
	}
	months := map[string]*Counts{}
	var order []string // newest first
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		if n, ok := notes[f[0]]; ok && n.total().total() > 0 {
			if months[f[1]] == nil {
				months[f[1]] = &Counts{}
				order = append(order, f[1])
			}
			months[f[1]].add(n.total())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(order)))
	var b strings.Builder
	b.WriteString("# How this project was written\n\n")
	if total.total().total() == 0 {
		b.WriteString("There is no data yet. It appears after someone with sharing turned on pushes a commit.\n")
		return b.String(), nil
	}
	rows := []row{{"**Everything**", total.total()}}
	for i, m := range order {
		if i == 12 {
			break
		}
		rows = append(rows, row{m, *months[m]})
	}
	writeTable(&b, "Month", rows)
	b.WriteString("\n## Files with the most new lines\n\n")
	writeTable(&b, "File", fileRows(total, 25))
	fmt.Fprintf(&b, "\nLines added by each commit, as seen on the author's computer. This is an estimate. "+
		"%d of %d commits have data.\n\nMade by [is-human](https://github.com/stepanvanzuriak/is-human).\n",
		commits-missing, commits)
	return b.String(), nil
}

// shares rounds percentages so that they add up to 100, and shows parts that
// would round to nothing as "<1%".
func shares(values []int) []string {
	total := 0
	for _, v := range values {
		total += v
	}
	whole, order, left := make([]int, len(values)), make([]int, len(values)), 100
	for i, v := range values {
		order[i] = i
		if total > 0 {
			whole[i] = v * 100 / total
		}
		left -= whole[i]
	}
	sort.SliceStable(order, func(a, b int) bool {
		return values[order[a]]*100%max(total, 1) > values[order[b]]*100%max(total, 1)
	})
	out := make([]string, len(values))
	for n, i := range order {
		if total > 0 && n < left {
			whole[i]++
		}
		out[i] = fmt.Sprintf("%d%%", whole[i])
		if whole[i] == 0 && values[i] > 0 {
			out[i] = "<1%"
		}
	}
	return out
}

// textWidth estimates the width of a legend entry in Arial at 11px.
func textWidth(s string) (w float64) {
	for _, r := range s {
		switch r {
		case 'i', 'l':
			w += 2.4
		case 't', ' ', 'r':
			w += 3.3
		case 'm', '%':
			w += 9.5
		case 'w':
			w += 7.9
		case 's', 'v', 'y', 'k':
			w += 5.5
		default:
			w += 6.1
		}
	}
	return w
}

// badgeSVG draws a small stacked bar with a legend. It brings its own dark
// background, because an image cannot tell which theme GitHub is using.
func badgeSVG(c Counts) string {
	parts := []struct {
		name, color string
		n           int
	}{
		{"typed", "#338ced", c.Typed},
		{"inserted", "#e76624", c.Inserted},
		{"agent", "#00a888", c.Agent},
		{"moved", "#9c9c9c", c.Moved}, // grays: these do not say who wrote it
		{"unknown", "#5a5a5a", c.Unknown},
	}
	const title, pad, gap = "How this code was written", 12, 2
	var values []int
	drawn := 0
	for _, p := range parts {
		values = append(values, p.n)
		if p.n > 0 {
			drawn++
		}
	}
	percents := shares(values)

	var legend, summary strings.Builder
	x := float64(pad)
	for i, p := range parts {
		text := p.name + " " + percents[i]
		w := textWidth(text)
		fmt.Fprintf(&legend, `<circle cx="%.1f" cy="51" r="4" fill="%s"/><text x="%.1f" y="55" textLength="%.1f">%s</text>`+"\n",
			x+4, p.color, x+13, w, strings.ReplaceAll(text, "<", "&lt;"))
		x += 13 + w + 14
		if i > 0 {
			summary.WriteString(", ")
		}
		summary.WriteString(strings.ReplaceAll(text, "<", "&lt;"))
	}
	width := x - 14 + pad

	var bar strings.Builder
	total, lines := c.total(), "no data yet"
	if total > 0 {
		lines = fmt.Sprintf("%d lines", total)
		const least = 3.0 // keeps small parts visible
		room := width - 2*pad - gap*float64(drawn-1) - least*float64(drawn)
		at := float64(pad)
		for _, p := range parts {
			if p.n == 0 {
				continue
			}
			w := least + room*float64(p.n)/float64(total)
			fmt.Fprintf(&bar, `<rect x="%.1f" y="29" width="%.1f" height="8" fill="%s"/>`+"\n", at, w, p.color)
			at += w + gap
		}
	} else {
		summary.Reset()
		summary.WriteString(lines)
		fmt.Fprintf(&bar, `<rect x="%d" y="29" width="%.1f" height="8" fill="#333"/>`+"\n", pad, width-2*pad)
	}
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%.0[1]f" height="66" viewBox="0 0 %.0[1]f 66" role="img" aria-label="%[2]s: %[3]s">
<title>%[2]s: %[3]s</title>
<clipPath id="bar"><rect x="%[4]d" y="29" width="%.1[5]f" height="8" rx="4"/></clipPath>
<rect width="100%%" height="66" rx="6" fill="#191919"/>
<g font-family="Helvetica,Arial,Liberation Sans,sans-serif" font-size="11" fill="#efefef">
<text x="%[4]d" y="19">%[2]s</text>
<text x="%.1[6]f" y="19" text-anchor="end" fill="#9c9c9c">%[7]s</text>
<g clip-path="url(#bar)">
%[8]s</g>
%[9]s</g>
</svg>
`, width, title, summary.String(), pad, width-2*pad, width-pad, lines, bar.String(), legend.String())
}

const reportMessage = "Update is-human report"

// pushReport replaces the report branch with one commit holding these files.
func (r *Repo) pushReport(files map[string]string) error {
	if _, err := r.git("fetch", "--quiet", "origin", "refs/heads/"+reportBranch); err == nil {
		out, err := r.git("log", "-1", "--format=%s", "FETCH_HEAD")
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(out)) != reportMessage {
			return fmt.Errorf("the branch %s was not made by is-human, so it was left alone", reportBranch)
		}
	}
	var tree strings.Builder
	for name, text := range files {
		blob, err := gitIn(r.Root, strings.NewReader(text), "hash-object", "-w", "--stdin")
		if err != nil {
			return err
		}
		fmt.Fprintf(&tree, "100644 blob %s\t%s\n", strings.TrimSpace(string(blob)), name)
	}
	id, err := gitIn(r.Root, strings.NewReader(tree.String()), "mktree")
	if err != nil {
		return err
	}
	commit, err := r.git("-c", "user.name=github-actions[bot]", "-c", "user.email=41898282+github-actions[bot]@users.noreply.github.com",
		"commit-tree", "-m", reportMessage, strings.TrimSpace(string(id)))
	if err != nil {
		return err
	}
	_, err = r.git("push", "--quiet", "origin", "+"+strings.TrimSpace(string(commit))+":refs/heads/"+reportBranch)
	return err
}
