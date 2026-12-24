package ishuman

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stepanvanzuriak/is-human/src/adapters"
)

func parse(name string, args []string, define func(*flag.FlagSet)) ([]string, error) {
	fl := flag.NewFlagSet(name, flag.ContinueOnError)
	define(fl)
	err := fl.Parse(args)
	return fl.Args(), err
}

// tilde shortens a path in the home directory for display.
func tilde(path string) string {
	if home, err := os.UserHomeDir(); err == nil {
		if rel, ok := strings.CutPrefix(filepath.FromSlash(path), home+string(filepath.Separator)); ok {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return path
}

func done(format string, args ...any) { fmt.Printf("✓ "+format+"\n", args...) }

func cmdInit(args []string) error {
	var local, yes bool
	if _, err := parse("init", args, func(f *flag.FlagSet) {
		f.BoolVar(&local, "local", false, "only track this repository; connect nothing")
		f.BoolVar(&yes, "yes", false, "connect every detected tool without asking")
	}); err != nil {
		return err
	}
	if local && yes {
		return errors.New("--local and --yes cannot be used together")
	}
	r, err := findRepo(".")
	if err != nil {
		return err
	}
	if err := r.install(); err != nil {
		return err
	}
	done("Tracking %s", tilde(r.Root))
	if err := r.askToShare(!local && !yes); err != nil {
		return err
	}
	if local && !sharedProgram {
		return nil
	}
	g, err := openGlobal()
	if err != nil {
		return err
	}
	if err := g.remember(r.Root); err != nil {
		return err
	}
	if local {
		return nil
	}
	if err := g.refresh(); err != nil {
		return err
	}

	var found []adapters.Adapter
	news := false
	for _, a := range g.adapts {
		if a.Detect() && !a.Connected() {
			found = append(found, a)
			news = news || !g.asked(a)
		}
	}
	switch {
	case yes:
		for _, a := range found {
			if !a.Info().Optional {
				err = errors.Join(err, g.set(a, true))
			}
		}
		return err
	case !news:
		return nil
	case !interactive():
		fmt.Println("To connect your editor and coding agents, run: is-human connect")
		return nil
	}
	return g.choose(found)
}

func cmdConnect(ids []string) error {
	g, err := openGlobal()
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		for _, id := range ids {
			a, ok := g.adapter(id)
			if _, agent := adapters.FindAgent(id); !ok && agent {
				return fmt.Errorf("%s is set up per project; run this in a repository you track with is-human init", id)
			}
			if !ok {
				return fmt.Errorf("unknown tool %q (available: %s)", id, strings.Join(g.ids(), ", "))
			}
			err = errors.Join(err, g.set(a, true))
		}
		return err
	}
	if !interactive() {
		return fmt.Errorf("name the tools to connect: %s", strings.Join(g.ids(), ", "))
	}
	var found []adapters.Adapter
	for _, a := range g.adapts {
		if a.Detect() || a.Connected() {
			found = append(found, a)
		}
	}
	return g.choose(found)
}

func (g *Global) ids() (ids []string) {
	for _, a := range g.adapts {
		ids = append(ids, a.Info().ID)
	}
	return ids
}

// choose lets the user pick which tools to connect and applies the result.
func (g *Global) choose(list []adapters.Adapter) error {
	p := picker{title: "Connect your tools", verb: "save",
		hint: "The file on the right is what changes. Paths without ~ are in this project."}
	for _, a := range list {
		in := a.Info()
		on := a.Connected() || g.old(a) != nil || !in.Optional && !g.asked(a)
		p.items = append(p.items, choice{in.Name, in.Gain, g.where(in), on})
	}
	items, ok, err := pick(p)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Println("No tools were changed. To connect them later, run: is-human connect")
		return nil
	}
	for i, a := range list {
		if on := items[i].on; on != a.Connected() || !on && g.old(a) != nil {
			err = errors.Join(err, g.set(a, on))
		} else {
			err = errors.Join(err, g.setAsked(a))
		}
	}
	return err
}

// where names the file an adapter changes: relative inside the project.
func (g *Global) where(in adapters.Info) string {
	if in.Project {
		if rel, err := filepath.Rel(g.repo.Root, in.File); err == nil {
			return filepath.ToSlash(rel)
		}
	}
	return tilde(in.File)
}

func (g *Global) set(a adapters.Adapter, on bool) error {
	in := a.Info()
	if g.repo != nil || !in.Project {
		if err := g.setAsked(a); err != nil {
			return err
		}
	}
	old := g.old(a)
	if !on {
		if old != nil {
			if err := old.Disconnect(); err != nil {
				return fmt.Errorf("%s: %w", in.Name, err)
			}
		}
		if err := a.Disconnect(); err != nil {
			return fmt.Errorf("%s: %w", in.Name, err)
		}
		done("%s disconnected", in.Name)
		return nil
	}
	if err := g.connect(a); err != nil {
		return fmt.Errorf("%s: %w", in.Name, err)
	}
	done("%s connected", in.Name)
	if in.Project {
		fmt.Println("  Commit " + g.where(in) + " to set this up for everyone who uses is-human here")
	}
	if in.ID == (setupScript{}).Info().ID {
		if hint := g.repo.npmHint(); hint != "" {
			fmt.Println("  " + hint)
		}
	}
	if old != nil {
		if err := old.Disconnect(); err != nil {
			return fmt.Errorf("%s: %w", in.Name, err)
		}
		fmt.Printf("  This replaces the setup in %s; run init in your other repositories too\n", tilde(old.Info().File))
	}
	if in.Note != "" {
		fmt.Println("  " + in.Note)
	}
	return nil
}

func cmdUninstall(args []string) error {
	var local, global bool
	if _, err := parse("uninstall", args, func(f *flag.FlagSet) {
		f.BoolVar(&local, "local", false, "remove from this repository without asking")
		f.BoolVar(&global, "global", false, "disconnect tools set up in your home folder without asking")
	}); err != nil {
		return err
	}
	g, err := openGlobal()
	if err != nil {
		return err
	}

	// Each target is something that can be removed.
	type target struct {
		choice
		remove func() error
	}
	var targets []target
	repo := func(r *Repo, name string, on bool) {
		targets = append(targets, target{choice{name, "hooks, watcher and data", tilde(r.Root), on}, func() error {
			if err := r.uninstall(); err != nil {
				return err
			}
			done("Removed from %s", tilde(r.Root))
			return g.forget(r.Root)
		}})
	}
	root := ""
	ask := !local && !global
	r, repoErr := findRepo(".")
	if repoErr == nil && r.installed() {
		root = r.Root
		repo(r, "This repository", ask || local)
	} else if local {
		return errors.New("is-human is not installed in this repository")
	}
	for _, a := range append(slices.Clone(g.adapts), g.legacy...) {
		if !a.Connected() {
			continue
		}
		in := a.Info()
		detail, on := "disconnect everywhere", global
		if in.Project {
			detail, on = "disconnect in this project", ask || local
		}
		targets = append(targets, target{choice{in.Name, detail, g.where(in), on}, func() error {
			if err := a.Disconnect(); err != nil {
				return fmt.Errorf("%s: %w", in.Name, err)
			}
			done("%s disconnected (%s)", in.Name, g.where(in))
			return nil
		}})
	}
	for _, other := range g.otherRepos(root) {
		repo(other, "Other repository", false)
	}
	if len(targets) == 0 {
		fmt.Println("There is nothing to remove.")
		return nil
	}

	if ask {
		if !interactive() {
			return errors.New("choose what to remove: --local, --global, or both")
		}
		p := picker{title: "Remove is-human", verb: "remove",
			hint: "Results saved in git notes are kept."}
		for _, t := range targets {
			p.items = append(p.items, t.choice)
		}
		items, ok, err := pick(p)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Println("Nothing was removed.")
			return nil
		}
		for i := range targets {
			targets[i].on = items[i].on
		}
	}
	removed := false
	for _, t := range targets {
		if t.on {
			removed = true
			err = errors.Join(err, t.remove())
		}
	}
	if !removed {
		fmt.Println("Nothing was removed.")
		return nil
	}
	return errors.Join(err, g.cleanUp())
}

func cmdStatus() error {
	if r, err := findRepo("."); err != nil {
		fmt.Println("Repository    not inside one")
	} else if !r.installed() {
		fmt.Println("Repository    not tracked (run: is-human init)")
	} else if r.running() {
		fmt.Println("Repository    tracking", tilde(r.Root))
	} else {
		fmt.Println("Repository    installed, but the watcher is stopped; the next commit or git add starts it")
	}
	g, err := openGlobal()
	if err != nil {
		return err
	}
	for _, a := range g.adapts {
		state := "not connected"
		if a.Connected() {
			state = "connected"
		} else if g.old(a) != nil {
			state = "connected in your home folder; run init to move it into the project"
		} else if !a.Detect() {
			state = "not found"
		}
		fmt.Printf("%-12s  %s\n", a.Info().Name, state)
	}
	return nil
}
