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
	"time"
)

type Info struct {
	ID       string // used on the command line and in hook commands
	Name     string
	Gain     string // what connecting it adds, in a few words
	File     string // the file or directory it changes
	Note     string // something the user must still do after connecting
	Optional bool   // not selected by default
	Pinned   bool   // changed only when the user asks, not on upgrades
	Project  bool   // configured in the project, not in the home folder
}

type Adapter interface {
	Info() Info
	// Detect reports whether the tool seems to be installed.
	Detect() bool
	Connected() bool
	// Connect sets the tool up to call is-human. It must keep everything else
	// in the configuration, and change nothing if it is already up to date.
	// bin is the program to call; project adapters must instead find the copy
	// in .git, because their files are shared with other people.
	Connect(bin string) error
	// Disconnect removes only what Connect added.
	Disconnect() error
}

// Agent is an adapter whose tool runs "is-human agent-hook <ID>" after edits.
type Agent interface {
	Adapter
	// Report explains the hook's JSON input.
	Report(payload []byte) (Report, error)
}

// Report is what an agent did, according to one hook call.
type Report struct {
	Files []string // absolute paths it edited directly
	// For a shell command, which may have changed any file:
	Command CommandPhase
	ID      string        // the same when it starts and ends
	Dir     string        // where the agent is working
	Took    time.Duration // running time, if the agent knows it
}

type CommandPhase int

const (
	NoCommand CommandPhase = iota
	CommandStarts
	CommandEnded
)

// Project returns the tools set up inside the project at root.
func Project(home, root string) []Adapter {
	return []Adapter{claudeCode(home, root), codex(home, root)}
}

// User returns the tools that can only be set up in the home folder.
func User(home string) []Adapter { return []Adapter{vim{home}} }

// Legacy returns agent setups in the home folder, where earlier versions put
// them. They are only ever disconnected.
func Legacy(home string) []Adapter {
	return []Adapter{claudeCode(home, ""), codex(home, "")}
}

// FindAgent returns the agent with an ID, to read its reports.
func FindAgent(id string) (Agent, bool) {
	for _, a := range Legacy("") {
		if agent, ok := a.(Agent); ok && a.Info().ID == id {
			return agent, true
		}
	}
	return nil, false
}

func onPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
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
