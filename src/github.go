package ishuman

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

// publisher is a place reports can be shown. Add new ones to publishers.
type publisher interface {
	name() string
	detail() string
	detect(r *Repo) string // what was found, for display; "" if nothing
	parts() []part
	current(r *Repo) []string // parts that are set up now
	// apply sets up exactly these parts and removes the others.
	apply(r *Repo, parts []string, ask bool) error
}

type part struct {
	id, name, detail, path string
	optional               bool // not selected at first
}

var publishers = []publisher{github{}}

func setupReport(preset string, given bool) error {
	r, err := findRepo(".")
	if err != nil {
		return err
	}
	if !r.installed() {
		return errors.New("this repository is not tracked yet; run: is-human init")
	}
	if given {
		return applyPreset(r, github{}, preset)
	}
	if !interactive() {
		return errors.New("--setup asks questions; without a terminal use for example: is-human report --github pr,badge,page")
	}
	where := picker{title: "Where should reports appear?", verb: "choose", single: true,
		hint: "Nothing is committed or pushed; you review the changes first."}
	for _, p := range publishers {
		where.items = append(where.items, choice{name: p.name(), detail: p.detail(), path: p.detect(r)})
	}
	items, ok, err := pick(where)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Println("Nothing was changed.")
		return nil
	}
	p := publishers[slices.IndexFunc(items, func(c choice) bool { return c.on })]

	now := p.current(r)
	what := picker{title: "What should " + p.name() + " show?", verb: "save",
		hint: "Turns on sharing: git push will also send line totals and file names, never code."}
	for _, o := range p.parts() {
		what.items = append(what.items, choice{o.name, o.detail, o.path, len(now) == 0 && !o.optional || slices.Contains(now, o.id)})
	}
	if items, ok, err = pick(what); err != nil {
		return err
	}
	if !ok {
		fmt.Println("Nothing was changed.")
		return nil
	}
	var chosen []string
	for i, o := range p.parts() {
		if items[i].on {
			chosen = append(chosen, o.id)
		}
	}
	return p.apply(r, chosen, true)
}

func applyPreset(r *Repo, p publisher, preset string) error {
	var chosen []string
	if preset != "none" {
		for _, id := range strings.Split(preset, ",") {
			if !slices.ContainsFunc(p.parts(), func(o part) bool { return o.id == id }) {
				return fmt.Errorf("unknown part %q (use pr, badge, page, policy or none)", id)
			}
			chosen = append(chosen, id)
		}
	}
	return p.apply(r, chosen, false)
}

type github struct{}

const (
	workflowPath  = ".github/workflows/is-human.yml"
	workflowMark  = "# is-human reports:"
	reportBranch  = "is-human-report"
	commentMarker = "<!-- is-human -->"
)

//go:embed workflow.yml
var workflowText string

func (github) name() string   { return "GitHub" }
func (github) detail() string { return "pull requests, README badge, report page" }

func (github) detect(r *Repo) string { return githubSlug(r.config("remote.origin.url")) }

func (github) parts() []part {
	return []part{
		{"pr", "Pull request comment", "who wrote what in each PR, updated on every push", workflowPath, false},
		{"badge", "README badge", "a small graph of typed, inserted and agent lines", "README.md", false},
		{"page", "Report page", "totals by month and file, rendered by GitHub", reportBranch + " branch", false},
		{"policy", "Require data", "a check that fails for PR commits without data", "CONTRIBUTING.md, " + scriptPath, true},
	}
}

func readWorkflow(r *Repo) []string {
	data, _ := os.ReadFile(filepath.Join(r.Root, workflowPath))
	first, _, _ := strings.Cut(string(data), "\n")
	list, ok := strings.CutPrefix(first, workflowMark)
	if !ok {
		return nil
	}
	return strings.Fields(list)
}

func (github) current(r *Repo) []string { return readWorkflow(r) }

var slugPattern = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)

func (g github) apply(r *Repo, parts []string, ask bool) error {
	path := filepath.Join(r.Root, workflowPath)
	if _, err := os.Stat(path); err == nil && len(readWorkflow(r)) == 0 {
		return fmt.Errorf("%s exists but was not made by is-human, so it was left alone", workflowPath)
	}
	slug := g.detect(r)
	if slug == "" && slices.Contains(parts, "badge") {
		if !ask {
			return errors.New("the badge needs a GitHub address; add an origin remote first")
		}
		var ok bool
		var err error
		slug, ok, err = prompt("Which GitHub repository will this be?", "owner/name", slugPattern.MatchString)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Println("Nothing was changed.")
			return nil
		}
	}

	var changed []string
	badge := ""
	if slices.Contains(parts, "badge") {
		badge = badgeLine(slug, slices.Contains(parts, "page"))
	}
	readme, err := r.setBadge(badge)
	if err != nil {
		return err
	}
	if readme != "" {
		changed = append(changed, readme)
	}

	policy := slices.Contains(parts, "policy")
	guide, err := r.setGuide(policy)
	if err != nil {
		return err
	}
	if guide != "" {
		changed = append(changed, guide)
	}
	if script := (setupScript{r.Root}); policy && !script.Connected() {
		if err := script.Connect(""); err != nil {
			return err
		}
		changed = append(changed, scriptPath)
	}

	if len(parts) == 0 {
		if err := os.Remove(path); err == nil {
			changed = append(changed, workflowPath)
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := r.setSharing(false); err != nil {
			return err
		}
		done("GitHub reports are off, and sharing is off for this clone")
	} else {
		text := workflow(parts, r.defaultBranch(), r.isOurOwn())
		if old, _ := os.ReadFile(path); string(old) != text {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := fileutil.WriteAtomic(path, []byte(text), 0o644); err != nil {
				return err
			}
			changed = append(changed, workflowPath)
		}
		// Repositories set up by an older version have no pre-push hook.
		if !isOurs(filepath.Join(r.Common, "hooks", "pre-push")) {
			if err := r.install(); err != nil {
				return err
			}
		}
		if err := r.setSharing(true); err != nil {
			return err
		}
		done("GitHub reports set up: %s", strings.Join(parts, ", "))
		done("Sharing is on for this clone (turn it off with: is-human share off)")
	}
	if len(changed) > 0 {
		fmt.Println("\nNext: review, commit and push these changes:")
		for _, c := range changed {
			fmt.Println("  " + c)
		}
	}
	if policy {
		fmt.Println("\nTo block merging until the check passes, make \"pull-request\" a required status check in GitHub's branch rules.")
	}
	if badge != "" && readme == "" && !r.hasBadge(badge) {
		fmt.Printf("\nThere is no README.md. Put this where you want the badge:\n  %s\n", badge)
	}
	return nil
}

func (r *Repo) defaultBranch() string {
	if out, err := r.git("symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		return strings.TrimPrefix(strings.TrimSpace(string(out)), "origin/")
	}
	for _, b := range []string{"main", "master"} {
		if _, err := r.git("rev-parse", "--verify", "--quiet", "refs/heads/"+b); err == nil {
			return b
		}
	}
	if out, err := r.git("symbolic-ref", "--short", "HEAD"); err == nil {
		return strings.TrimSpace(string(out))
	}
	return "main"
}

const modulePath = "github.com/stepanvanzuriak/is-human"

// isOurOwn reports whether this is the is-human project itself. Its workflow
// builds the code at hand, so that changes show up without being published.
func (r *Repo) isOurOwn() bool {
	data, err := os.ReadFile(filepath.Join(r.Root, "go.mod"))
	return err == nil && strings.HasPrefix(string(data), "module "+modulePath+"\n")
}

func workflow(parts []string, branch string, ownCode bool) string {
	version := released()
	if version == "" {
		version = "latest"
	}
	source := modulePath + "@" + version
	if ownCode {
		source = "."
	}
	comment, policy := slices.Contains(parts, "pr"), slices.Contains(parts, "policy")
	var publish []string
	for _, p := range parts {
		if p == "badge" || p == "page" {
			publish = append(publish, p)
		}
	}
	want := map[string]bool{"pr": comment || policy, "comment": comment, "policy": policy, "publish": len(publish) > 0}
	// Sections between "#if x" and "#end" are kept only when x is wanted.
	var b strings.Builder
	var skip []bool
	for _, line := range strings.SplitAfter(workflowText, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "#if "); ok {
			skip = append(skip, !want[name])
		} else if strings.TrimSpace(line) == "#end" {
			skip = skip[:len(skip)-1]
		} else if !slices.Contains(skip, true) {
			b.WriteString(line)
		}
	}
	return strings.NewReplacer("@PARTS@", strings.Join(parts, " "), "@PUBLISH@", strings.Join(publish, " "),
		"@BRANCH@", "'"+strings.ReplaceAll(branch, "'", "''")+"'", "@SOURCE@", source).Replace(b.String())
}

// --- README badge ---

func badgeLine(slug string, page bool) string {
	link := "https://github.com/" + slug + "/actions/workflows/is-human.yml"
	if page {
		link = "https://github.com/" + slug + "/blob/" + reportBranch + "/README.md"
	}
	return fmt.Sprintf("[![How this code was written](https://github.com/%s/raw/%s/badge.svg)](%s)", slug, reportBranch, link)
}

func (r *Repo) readme() string {
	for _, n := range []string{"README.md", "Readme.md", "readme.md"} {
		if _, err := os.Stat(filepath.Join(r.Root, n)); err == nil {
			return n
		}
	}
	return ""
}

func (r *Repo) hasBadge(badge string) bool {
	data, _ := os.ReadFile(filepath.Join(r.Root, r.readme()))
	return strings.Contains(string(data), badge)
}

// setBadge puts the badge under the title, or removes it if badge is empty.
// It returns the README's name if that changed the file.
func (r *Repo) setBadge(badge string) (string, error) {
	name := r.readme()
	if name == "" {
		return "", nil
	}
	path := filepath.Join(r.Root, name)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	text := placeBadge(string(data), badge)
	if text == string(data) {
		return "", nil
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	return name, os.WriteFile(path, []byte(text), st.Mode().Perm())
}

func placeBadge(text, badge string) string {
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(text, eol)
	ours := func(l string) bool {
		return strings.HasPrefix(l, "[![") && strings.Contains(l, "/raw/"+reportBranch+"/badge.svg")
	}
	if i := slices.IndexFunc(lines, ours); i >= 0 {
		if badge != "" {
			lines[i] = badge
			return strings.Join(lines, eol)
		}
		// Take the blank line we added too, if the badge stood alone.
		end := i + 1
		if i > 0 && lines[i-1] == "" && end < len(lines) && lines[end] == "" {
			end++
		}
		return strings.Join(slices.Delete(lines, i, end), eol)
	}
	if badge == "" {
		return text
	}
	title := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "# ") })
	if title < 0 {
		return badge + eol + eol + text
	}
	last := title // or the last of the badges under it
	for i := title + 1; i < len(lines) && (lines[i] == "" || strings.HasPrefix(lines[i], "[![")); i++ {
		if lines[i] != "" {
			last = i
		}
	}
	add := []string{"", badge}
	if last+1 < len(lines) && lines[last+1] != "" {
		add = append(add, "") // keep the graph out of the next paragraph
	}
	return strings.Join(slices.Insert(lines, last+1, add...), eol)
}
