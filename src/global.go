package ishuman

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/stepanvanzuriak/is-human/src/adapters"
	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

var exeSuffix = map[bool]string{true: ".exe"}[runtime.GOOS == "windows"]

// Global is what is-human keeps outside repositories: a copy of the program
// for editors and agents to call, and a little memory for the setup screens.
type Global struct {
	dir    string
	Asked  []string `json:"asked"` // home folder adapters the user has decided on
	Repos  []string `json:"repos"` // working trees where init was run
	adapts []adapters.Adapter
	legacy []adapters.Adapter // agents an earlier version set up in the home folder
	repo   *Repo              // the tracked repository we are in, if any
}

func openGlobal() (*Global, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	g := &Global{dir: dataDir(home)}
	if r, err := findRepo("."); err == nil && r.installed() {
		g.repo = r
		g.adapts = append(adapters.Project(home, r.Root), setupScript{r.Root})
	}
	g.adapts = append(append(g.adapts, adapters.User(home)...), newClones{g})
	g.legacy = adapters.Legacy(home)
	raw, err := os.ReadFile(g.path("config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return g, nil
	}
	if err != nil {
		return nil, err
	}
	return g, json.Unmarshal(raw, g)
}

func (g *Global) path(parts ...string) string {
	return filepath.Join(append([]string{g.dir}, parts...)...)
}

func (g *Global) binary() string { return g.path("bin", "is-human"+exeSuffix) }

func (g *Global) save() error {
	data, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(g.dir, 0o755); err != nil {
		return err
	}
	return fileutil.WriteAtomic(g.path("config.json"), append(data, '\n'), 0o600)
}

func (g *Global) remember(root string) error {
	if slices.Contains(g.Repos, root) {
		return nil
	}
	g.Repos = append(g.Repos, root)
	return g.save()
}

func (g *Global) forget(root string) error {
	i := slices.Index(g.Repos, root)
	if i < 0 {
		return nil
	}
	g.Repos = slices.Delete(g.Repos, i, i+1)
	return g.save()
}

// otherRepos lists tracked repositories that still exist, except root.
func (g *Global) otherRepos(root string) []*Repo {
	var repos []*Repo
	for _, p := range g.Repos {
		if p == root {
			continue
		}
		if r, err := findRepo(p); err == nil && r.Root == p && r.installed() {
			repos = append(repos, r)
		}
	}
	return repos
}

func (g *Global) adapter(id string) (adapters.Adapter, bool) {
	for _, a := range g.adapts {
		if a.Info().ID == id {
			return a, true
		}
	}
	return nil, false
}

// asked and setAsked remember decisions, per repository for project adapters.
func (g *Global) asked(a adapters.Adapter) bool {
	if a.Info().Project {
		return slices.Contains(strings.Fields(g.repo.config("is-human.asked")), a.Info().ID)
	}
	return slices.Contains(g.Asked, a.Info().ID)
}

func (g *Global) setAsked(a adapters.Adapter) error {
	if g.asked(a) {
		return nil
	}
	id := a.Info().ID
	if a.Info().Project {
		_, err := g.repo.git("config", "--local", "is-human.asked", strings.TrimSpace(g.repo.config("is-human.asked")+" "+id))
		return err
	}
	g.Asked = append(g.Asked, id)
	return g.save()
}

// old returns the connected home folder setup that a replaces, or nil.
func (g *Global) old(a adapters.Adapter) adapters.Adapter {
	for _, l := range g.legacy {
		if a.Info().Project && l.Info().ID == a.Info().ID && l.Connected() {
			return l
		}
	}
	return nil
}

func (g *Global) usesHome() bool {
	return slices.ContainsFunc(append(slices.Clone(g.adapts), g.legacy...), func(a adapters.Adapter) bool {
		return !a.Info().Project && a.Connected()
	})
}

func (g *Global) connect(a adapters.Adapter) error {
	if a.Info().Project {
		return a.Connect("")
	}
	if err := fileutil.CopySelf(g.binary()); err != nil {
		return err
	}
	return a.Connect(g.binary())
}

// refresh updates connected adapters after an upgrade.
func (g *Global) refresh() error {
	var errs []error
	for _, a := range g.adapts {
		if a.Connected() && !a.Info().Pinned {
			errs = append(errs, g.connect(a))
		}
	}
	if g.usesHome() {
		errs = append(errs, fileutil.CopySelf(g.binary()))
	}
	return errors.Join(errs...)
}

// cleanUp deletes the global files once nothing uses them.
func (g *Global) cleanUp() error {
	if g.usesHome() {
		return nil
	}
	if len(g.otherRepos("")) > 0 {
		return os.RemoveAll(g.path("bin"))
	}
	err := fileutil.Retry(func() error { return os.RemoveAll(g.dir) })
	if self, e := os.Executable(); err != nil && sharedProgram && e == nil && inDir(self, g.dir) {
		// Windows does not let a program delete itself.
		fmt.Printf("  You can now delete the folder with this program: %s\n", g.dir)
		return nil
	}
	return err
}

func inDir(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && !strings.HasPrefix(rel, "..")
}

// newClones is an adapter for git itself: a template directory gives every
// new clone the hooks, and the first hook that runs installs the rest.
type newClones struct{ g *Global }

func (c newClones) template() string { return c.g.path("template") }

func gitGlobal(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"config", "--global"}, args...)...)
	cmd.Env = cleanEnv()
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (c newClones) Info() adapters.Info {
	return adapters.Info{ID: "new-clones", Name: "New clones", Gain: "tracks future clones without init",
		File: "git config --global init.templateDir", Optional: true}
}

func (c newClones) Detect() bool { return true }

func (c newClones) Connected() bool {
	dir, err := gitGlobal("--get", "init.templateDir")
	return err == nil && dir == c.template()
}

func (c newClones) Connect(bin string) error {
	if dir, err := gitGlobal("--get", "init.templateDir"); err == nil && dir != c.template() {
		return errors.New("you already use a Git template folder (" + dir + "), so it was left alone")
	}
	for _, d := range []string{"hooks", "info"} {
		if err := os.MkdirAll(filepath.Join(c.template(), d), 0o755); err != nil {
			return err
		}
	}
	// Our template replaces Git's own, which provides this file.
	exclude := []byte("# Patterns here are ignored in this clone only.\n")
	if err := os.WriteFile(filepath.Join(c.template(), "info", "exclude"), exclude, 0o644); err != nil {
		return err
	}
	for _, name := range hookNames {
		if err := fileutil.WriteAtomic(filepath.Join(c.template(), "hooks", name), hookText(name, filepath.ToSlash(bin)), 0o755); err != nil {
			return err
		}
	}
	_, err := gitGlobal("init.templateDir", c.template())
	return err
}

func (c newClones) Disconnect() error {
	if c.Connected() {
		if _, err := gitGlobal("--unset", "init.templateDir"); err != nil {
			return err
		}
	}
	return os.RemoveAll(c.template())
}
