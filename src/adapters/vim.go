package adapters

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"

	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

//go:embed vim/is_human.vim
var vimPlugin string

// vim installs a plugin as a Vim package, so vimrc is never touched.
type vim struct{ home string }

func (v vim) dir() string {
	dir := filepath.Join(v.home, ".vim")
	// Vim 9.1 and later also accept the XDG location, if ~/.vim is not used.
	xdg := filepath.Join(envDir("XDG_CONFIG_HOME", filepath.Join(v.home, ".config")), "vim")
	if !isDir(dir) && isDir(xdg) {
		dir = xdg
	}
	return filepath.Join(dir, "pack", "is-human")
}

func (v vim) file() string {
	return filepath.Join(v.dir(), "start", "is-human", "plugin", "is_human.vim")
}

func (v vim) Info() Info {
	return Info{ID: "vim", Name: "Vim", Gain: "sees typing and pastes", File: v.dir(),
		Note: "Restart any Vim that is already open"}
}

func (v vim) Detect() bool { return onPath("vim") || onPath("gvim") }

func (v vim) Connected() bool {
	_, err := os.Stat(v.file())
	return err == nil
}

func (v vim) Connect(bin string) error {
	if err := os.MkdirAll(filepath.Dir(v.file()), 0o755); err != nil {
		return err
	}
	text := strings.Replace(vimPlugin, "@BIN@", strings.ReplaceAll(bin, "'", "''"), 1)
	return fileutil.WriteAtomic(v.file(), []byte(text), 0o644)
}

func (v vim) Disconnect() error {
	pack := v.dir()
	if err := os.RemoveAll(pack); err != nil {
		return err
	}
	// Remove pack/ and the Vim directory only if that left them empty.
	if os.Remove(filepath.Dir(pack)) == nil {
		os.Remove(filepath.Dir(filepath.Dir(pack)))
	}
	return nil
}
