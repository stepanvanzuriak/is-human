package ishuman

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

const (
	guideStart = "<!-- is-human:start -->"
	guideEnd   = "<!-- is-human:end -->"
)

const guideText = guideStart + `
## How your code was written

This project asks every pull request to say how much of it was typed by a
person, pasted, or written by a coding agent. Any mix is welcome; only the data
is required. After cloning, run this once:

    ./` + scriptPath + `
    git is-human share on

It stays inside ` + "`.git`" + ` and shares line totals and file names when you push, never
code. If you already have commits, run ` + "`git is-human record`" + ` to add them as
"unknown", then push. More: https://github.com/stepanvanzuriak/is-human
` + guideEnd

func (r *Repo) guide() string {
	for _, p := range []string{"CONTRIBUTING.md", ".github/CONTRIBUTING.md", "docs/CONTRIBUTING.md"} {
		if _, err := os.Stat(filepath.Join(r.Root, p)); err == nil {
			return p
		}
	}
	return "CONTRIBUTING.md"
}

// setGuide adds, updates or removes our section of the contributing guide. It
// returns the file's name if that changed it.
func (r *Repo) setGuide(on bool) (string, error) {
	name := r.guide()
	path := filepath.Join(r.Root, name)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	text := placeGuide(string(data), on)
	if text == string(data) {
		return "", nil
	}
	if text == "" {
		return name, os.Remove(path)
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	return name, fileutil.WriteAtomic(path, []byte(text), mode)
}

func placeGuide(text string, on bool) string {
	before, rest, found := strings.Cut(text, guideStart)
	_, after, closed := strings.Cut(rest, guideEnd)
	if found && !closed {
		return text // edited by hand; do not guess where it ends
	}
	if !found && !on {
		return text
	}
	if !found {
		if text == "" {
			return "# Contributing\n\n" + guideText + "\n"
		}
		return strings.TrimRight(text, "\n") + "\n\n" + guideText + "\n"
	}
	if on {
		return before + guideText + after
	}
	if strings.TrimSpace(before) == "# Contributing" && strings.TrimSpace(after) == "" {
		return ""
	}
	if strings.TrimSpace(after) == "" {
		return strings.TrimRight(before, "\n") + "\n"
	}
	return before + strings.TrimLeft(after, "\n")
}

// joinCommand tells people how to start sending data for this project.
func (r *Repo) joinCommand() string {
	if (setupScript{r.Root}).Connected() {
		return "./" + scriptPath
	}
	return "is-human init"
}

// check fails if commits lack data. It never looks at what the data says.
func (r *Repo) check(base, head, headRepo string) error {
	commits, notes, fork, err := r.pullRequest(base, head, headRepo)
	if err != nil {
		return err
	}
	var missing []string
	for _, c := range commits {
		if _, missingOne := sum([]string{c}, notes, fork); missingOne == 0 {
			continue
		}
		out, err := r.git("log", "-1", "--format=%an%x00%ce%x00%h %s", c)
		if err != nil {
			return err
		}
		f := strings.SplitN(strings.TrimSpace(string(out)), "\x00", 3)
		// Bots do not type, and commits made on github.com cannot be measured.
		if len(f) != 3 || strings.HasSuffix(f[0], "[bot]") || f[1] == "noreply@github.com" {
			continue
		}
		missing = append(missing, f[2])
	}
	if len(missing) == 0 {
		fmt.Println("Every commit has is-human data.")
		return nil
	}
	fmt.Printf("These commits have no is-human data:\n")
	for _, m := range missing {
		fmt.Println("  " + strings.Map(func(c rune) rune {
			if c < ' ' {
				return ' '
			}
			return c
		}, m))
	}
	fmt.Printf("\nTo add it, run these in your clone, then re-run this check:\n"+
		"  %s\n  git is-human share on\n  git is-human record origin/%s..HEAD\n  git push\n", r.joinCommand(), strings.TrimPrefix(base, "origin/"))
	return errors.New("this project requires is-human data; see " + r.guide())
}

// cmdRecord adds data to commits made before is-human was set up. Nobody saw
// them being written, so their lines are unknown.
func cmdRecord(args []string) error {
	if len(args) > 1 || len(args) == 1 && strings.HasPrefix(args[0], "-") {
		return errors.New("usage: is-human record [commit range]")
	}
	r, err := findRepo(".")
	if err != nil {
		return err
	}
	if !r.installed() {
		return errors.New("this repository is not tracked yet; run: is-human init")
	}
	revs := "origin/" + r.defaultBranch() + "..HEAD"
	if len(args) == 1 {
		revs = args[0]
	}
	commits, err := r.commits(revs)
	if err != nil {
		return err
	}
	n := 0
	for _, c := range commits {
		if _, ok := r.readNote(c); ok {
			continue
		}
		note, err := r.attribute(c)
		if err != nil {
			return err
		}
		if err := r.writeNote(c, note); err != nil {
			return err
		}
		n++
	}
	if n == 0 {
		fmt.Println("Every commit already has data.")
		return nil
	}
	done("Added data to %d commits", n)
	return r.resend()
}
