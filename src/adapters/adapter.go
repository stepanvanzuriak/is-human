// Package adapters connects is-human to editors and coding agents.
//
// To add a tool, implement Adapter (and Agent, if the tool reports its own
// edits through a hook) and list it in All. Editors report what they saw by
// writing a request file; see vim/is_human.vim for the format.
package adapters

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Info struct {
	ID       string // used on the command line and in hook commands
	Name     string
	Gain     string // what connecting it adds, in a few words
	File     string // the file or directory it changes
	Note     string // something the user must still do after connecting
	Optional bool   // not selected by default
}

type Adapter interface {
	Info() Info
	// Detect reports whether the tool seems to be installed.
	Detect() bool
	Connected() bool
	// Connect sets the tool up to call the is-human program at bin. It must
	// keep everything else in the user's configuration, and change nothing if
	// the tool is already connected to bin.
	Connect(bin string) error
	// Disconnect removes only what Connect added.
	Disconnect() error
}

// Agent is an adapter whose tool runs "is-human agent-hook <ID>" after edits.
type Agent interface {
	Adapter
	// EditedFiles returns absolute paths from the hook's JSON input.
	EditedFiles(payload []byte) ([]string, error)
}

func All(home string) []Adapter {
	return []Adapter{claudeCode(home), codex(home), vim{home}}
}

func onPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// envDir returns the directory in an environment variable, or a default.
func envDir(name, fallback string) string {
	if d := os.Getenv(name); filepath.IsAbs(d) {
		return d
	}
	return fallback
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
