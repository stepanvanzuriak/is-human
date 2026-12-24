package adapters

import (
	_ "embed"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

//go:embed vim/is_human.vim
var vimPlugin string

// vim installs a plugin as a Vim package, so vimrc is never touched.
type vim struct{ home string }

// dirs lists where the plugin goes. On Windows that is two places, as the Vim
// that comes with Git reads another folder than Vim itself.
func (v vim) dirs() []string {
	dir := filepath.Join(v.home, ".vim")
	if runtime.GOOS == "windows" {
		return []string{filepath.Join(v.home, "vimfiles", "pack", "is-human"), filepath.Join(dir, "pack", "is-human")}
	}
	// Vim 9.1 and later also accept the XDG location, if ~/.vim is not used.
	xdg := filepath.Join(envDir("XDG_CONFIG_HOME", filepath.Join(v.home, ".config")), "vim")
	if !isDir(dir) && isDir(xdg) {
		dir = xdg
	}
	return []string{filepath.Join(dir, "pack", "is-human")}
}

func pluginIn(pack string) string {
	return filepath.Join(pack, "start", "is-human", "plugin", "is_human.vim")
}

func (v vim) Info() Info {
	return Info{ID: "vim", Name: "Vim", Gain: "sees typing and pastes", File: v.dirs()[0],
		Note: "Restart any Vim that is already open"}
}

func (v vim) Detect() bool {
	// Vim's installer for Windows does not add it to the PATH.
	return onPath("vim") || onPath("gvim") || runtime.GOOS == "windows" &&
		(isDir(filepath.Join(v.home, "vimfiles")) || isFile(filepath.Join(v.home, "_vimrc")))
}

func (v vim) Connected() bool {
	return slices.ContainsFunc(v.dirs(), func(pack string) bool { return isFile(pluginIn(pack)) })
}

func (v vim) Connect(bin string) error {
	text := strings.Replace(vimPlugin, "@BIN@", strings.ReplaceAll(bin, "'", "''"), 1)
	for _, pack := range v.dirs() {
		if err := os.MkdirAll(filepath.Dir(pluginIn(pack)), 0o755); err != nil {
			return err
		}
		if err := fileutil.WriteAtomic(pluginIn(pack), []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (v vim) Disconnect() error {
	for _, pack := range v.dirs() {
		if err := os.RemoveAll(pack); err != nil {
			return err
		}
		// Remove pack/ and the Vim directory only if that left them empty.
		if os.Remove(filepath.Dir(pack)) == nil {
			os.Remove(filepath.Dir(filepath.Dir(pack)))
		}
	}
	return nil
}
