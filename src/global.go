package ishuman

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stepanvanzuriak/is-human/src/adapters"
	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

// Global is what is-human keeps outside repositories: a copy of the program
// for editors and agents to call, and a little memory for the setup screens.
type Global struct {
	dir    string
	Asked  []string `json:"asked"` // adapters the user has already decided on
	Repos  []string `json:"repos"` // working trees where init was run
	adapts []adapters.Adapter
}

func openGlobal() (*Global, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}
	g := &Global{dir: filepath.Join(data, "is-human")}
	g.adapts = append(adapters.All(home), newClones{g})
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

func (g *Global) binary() string { return g.path("bin", "is-human") }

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

func (g *Global) connect(a adapters.Adapter) error {
	if err := fileutil.CopySelf(g.binary()); err != nil {
		return err
	}
	return a.Connect(g.binary())
}

// refresh updates connected adapters after an upgrade.
func (g *Global) refresh() error {
	var errs []error
	for _, a := range g.adapts {
		if a.Connected() {
			errs = append(errs, g.connect(a))
		}
	}
	return errors.Join(errs...)
}

// cleanUp deletes the global files once nothing uses them.
func (g *Global) cleanUp() error {
	for _, a := range g.adapts {
		if a.Connected() {
			return nil
		}
	}
	if len(g.otherRepos("")) > 0 {
		return os.RemoveAll(g.path("bin"))
	}
	return os.RemoveAll(g.dir)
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
		if err := fileutil.WriteAtomic(filepath.Join(c.template(), "hooks", name), hookText(name, bin), 0o755); err != nil {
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
