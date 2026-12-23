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
		if rel, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
			return "~/" + rel
		}
	}
	return path
}

func done(format string, args ...any) { fmt.Printf("✓ "+format+"\n", args...) }

func cmdInit(args []string) error {
	var local, yes bool
	if _, err := parse("init", args, func(f *flag.FlagSet) {
		f.BoolVar(&local, "local", false, "only this repository; change nothing in your home folder")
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
	if local {
		return nil
	}
	g, err := openGlobal()
	if err != nil {
		return err
	}
	if err := g.remember(r.Root); err != nil {
		return err
	}
	if err := g.refresh(); err != nil {
		return err
	}

	var found []adapters.Adapter
	news := false
	for _, a := range g.adapts {
		if a.Detect() && !a.Connected() {
			found = append(found, a)
			news = news || !slices.Contains(g.Asked, a.Info().ID)
		}
	}
	switch {
	case yes:
		for _, a := range found {
			if !a.Info().Optional {
				err = errors.Join(err, g.set(a, true))
			}
		}
		return errors.Join(err, g.save())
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
			if !ok {
				return fmt.Errorf("unknown tool %q (available: %s)", id, strings.Join(g.ids(), ", "))
			}
			err = errors.Join(err, g.set(a, true))
		}
		return errors.Join(err, g.save())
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
		hint: "This works for all your repositories. The file on the right is what changes."}
	for _, a := range list {
		in := a.Info()
		on := a.Connected() || !in.Optional && !slices.Contains(g.Asked, in.ID)
		p.items = append(p.items, choice{in.Name, in.Gain, tilde(in.File), on})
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
		if items[i].on != a.Connected() {
			err = errors.Join(err, g.set(a, items[i].on))
		} else if id := a.Info().ID; !slices.Contains(g.Asked, id) {
			g.Asked = append(g.Asked, id)
		}
	}
	return errors.Join(err, g.save())
}

func (g *Global) set(a adapters.Adapter, on bool) error {
	in := a.Info()
	if !slices.Contains(g.Asked, in.ID) {
		g.Asked = append(g.Asked, in.ID)
	}
	if !on {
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
	if in.Note != "" {
		fmt.Println("  " + in.Note)
	}
	return nil
}

func cmdUninstall(args []string) error {
	var local, global bool
	if _, err := parse("uninstall", args, func(f *flag.FlagSet) {
		f.BoolVar(&local, "local", false, "remove from this repository without asking")
		f.BoolVar(&global, "global", false, "disconnect every tool without asking")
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
	for _, a := range g.adapts {
		if a.Connected() {
			in := a.Info()
			targets = append(targets, target{choice{in.Name, "disconnect everywhere", tilde(in.File), global},
				func() error { return g.set(a, false) }})
		}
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
		} else if !a.Detect() {
			state = "not found"
		}
		fmt.Printf("%-12s  %s\n", a.Info().Name, state)
	}
	return nil
}
