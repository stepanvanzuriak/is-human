// Package ishuman implements the is-human command.
package ishuman

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/stepanvanzuriak/is-human/src/adapters"
)

const usage = `is-human estimates how much of your code was typed by a person.

  is-human init [--yes | --local]     track this repository and connect your tools
  is-human report [--by commit|author|file] [git log arguments]
  is-human report --setup             show reports on GitHub: PR comment, badge, page
  is-human share [on|off]             include your commits in those reports
  is-human mark agent [commit]        say that an agent wrote a commit's unknown and
                                      inserted lines
  is-human status                     show what is tracked and connected
  is-human connect [tool ...]         choose which editors and agents to connect
  is-human uninstall [--local] [--global]
                                      choose what to remove

  init --yes      connect every detected tool without asking
  init --local    change nothing outside this repository
`

// Run executes one command line, given without the program name.
func Run(args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	name, rest := args[0], args[1:]
	var err error
	switch name {
	case "help", "-h", "--help":
		fmt.Print(usage)
	case "init":
		err = cmdInit(rest)
	case "connect":
		err = cmdConnect(rest)
	case "uninstall":
		err = cmdUninstall(rest)
	case "status":
		err = cmdStatus()
	case "report":
		err = cmdReport(rest)
	case "mark":
		err = cmdMark(rest)
	case "share":
		err = cmdShare(rest)
	case "ci":
		err = cmdCI(rest)
	case "watch", "hook", "agent-hook", "editor-path": // called by our own integrations
		err = internal(name, rest)
	default:
		err = fmt.Errorf("unknown command %q (try: is-human help)", name)
	}
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func cmdReport(args []string) error {
	var by, github string
	var setup bool
	rest, err := parse("report", args, func(f *flag.FlagSet) {
		f.StringVar(&by, "by", "commit", "group by commit, author or file")
		f.BoolVar(&setup, "setup", false, "choose where to show reports, such as GitHub")
		f.StringVar(&github, "github", "", "set up GitHub without questions: any of pr,badge,page, or none")
	})
	if err != nil {
		return err
	}
	if setup || github != "" {
		return setupReport(github, github != "")
	}
	if by != "commit" && by != "author" && by != "file" {
		return fmt.Errorf("unknown grouping %q", by)
	}
	r, err := findRepo(".")
	if err != nil {
		return err
	}
	return r.report(os.Stdout, by, rest)
}

func internal(name string, args []string) error {
	if name != "watch" && len(args) == 0 {
		return fmt.Errorf("%s needs an argument", name)
	}
	switch name {
	case "agent-hook":
		return agentHook(args[0])
	case "editor-path":
		return editorPath(args[0])
	}
	r, err := findRepo(".")
	if err != nil {
		return err
	}
	if name == "watch" {
		return runWatcher(r)
	}
	return r.hook(args[0], args[1:])
}

func (r *Repo) hook(name string, args []string) error {
	if !r.installed() { // a new clone made from our template
		if err := r.install(); err != nil {
			return err
		}
		g, err := openGlobal()
		if err != nil {
			return err
		}
		return g.remember(r.Root)
	}
	switch name {
	case "pre-commit":
		// Label the latest edits while HEAD is still the old commit.
		r.ask(Request{Kind: "flush"})
	case "post-index-change":
		if len(args) > 0 && args[0] == "1" { // git updated the working tree
			r.ask(Request{Kind: "git"})
		}
	case "post-commit":
		r.ask(Request{Kind: "flush"})
		note, err := r.attribute("HEAD")
		if err != nil {
			return err
		}
		if c := note.total(); c.total() > 0 {
			if err := r.writeNote("HEAD", note); err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, "is-human:", c)
		}
	case "pre-push":
		if len(args) == 2 {
			if err := r.share(args[0], args[1], os.Stdin); err != nil {
				return err
			}
		}
	case "post-rewrite":
		if len(args) > 0 && args[0] == "rebase" {
			return r.rewritten(os.Stdin)
		}
		if err := r.amended(os.Stdin); err != nil {
			return err
		}
	}
	return r.ensure()
}

// locate finds the tracked repository a file belongs to. ok is false if there
// is none, which is normal: integrations run for every file.
func locate(file string) (r *Repo, rel string, ok bool) {
	dir, err := filepath.EvalSymlinks(filepath.Dir(file))
	if err != nil {
		return nil, "", false
	}
	r, err = findRepo(dir)
	if err != nil || !r.installed() {
		return nil, "", false
	}
	rel, err = filepath.Rel(r.Root, filepath.Join(dir, filepath.Base(file)))
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil, "", false
	}
	return r, filepath.ToSlash(rel), true
}

func agentHook(id string) error {
	g, err := openGlobal()
	if err != nil {
		return err
	}
	a, _ := g.adapter(id)
	agent, ok := a.(adapters.Agent)
	if !ok {
		return fmt.Errorf("unknown agent %q", id)
	}
	payload, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	files, err := agent.EditedFiles(payload)
	if err != nil {
		return err
	}
	for _, f := range files {
		if r, rel, ok := locate(f); ok {
			r.ask(Request{Kind: "agent", Path: rel})
		}
	}
	return nil
}

// editorPath tells an editor plugin where to leave its requests, and the
// file's name in them. It prints nothing for files that are not tracked.
func editorPath(file string) error {
	r, rel, ok := locate(file)
	if !ok {
		return nil
	}
	if err := r.ensure(); err != nil {
		return err
	}
	fmt.Println(r.state())
	fmt.Println(rel)
	return nil
}
