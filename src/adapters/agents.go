package adapters

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/stepanvanzuriak/is-human/src/fileutil"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// jsonHookAgent is an agent configured by a JSON file with Claude Code's hook
// layout, which Codex shares.
type jsonHookAgent struct {
	info    Info
	program string
	dir     string // the tool's configuration directory
	matcher string
	files   func(hookInput) []string
}

type hookInput struct {
	Cwd       string `json:"cwd"`
	ToolInput struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Command      string `json:"command"`
	} `json:"tool_input"`
}

func claudeCode(home string) jsonHookAgent {
	dir := envDir("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	return jsonHookAgent{
		info: Info{ID: "claude-code", Name: "Claude Code", Gain: "marks its edits as agent",
			File: filepath.Join(dir, "settings.json")},
		program: "claude", dir: dir, matcher: "Edit|Write|NotebookEdit",
		files: func(in hookInput) []string {
			return []string{in.ToolInput.FilePath, in.ToolInput.NotebookPath}
		},
	}
}

func codex(home string) jsonHookAgent {
	dir := envDir("CODEX_HOME", filepath.Join(home, ".codex"))
	return jsonHookAgent{
		info: Info{ID: "codex", Name: "Codex", Gain: "marks its edits as agent",
			File: filepath.Join(dir, "hooks.json"),
			Note: "Codex ignores new hooks until you approve them: open Codex and run /hooks"},
		program: "codex", dir: dir, matcher: "^apply_patch$",
		files: func(in hookInput) []string { return patchedFiles(in.ToolInput.Command) },
	}
}

// patchedFiles lists the files an apply_patch command leaves behind.
func patchedFiles(patch string) []string {
	var files []string
	for _, line := range strings.Split(patch, "\n") {
		for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Move to: "} {
			if f, ok := strings.CutPrefix(line, prefix); ok {
				files = append(files, strings.TrimSpace(f))
			}
		}
	}
	return files
}

func (a jsonHookAgent) Info() Info   { return a.info }
func (a jsonHookAgent) Detect() bool { return onPath(a.program) || isDir(a.dir) }

func (a jsonHookAgent) EditedFiles(payload []byte) ([]string, error) {
	var in hookInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, err
	}
	var files []string
	for _, f := range a.files(in) {
		if f == "" {
			continue
		}
		if !filepath.IsAbs(f) {
			if in.Cwd == "" {
				continue
			}
			f = filepath.Join(in.Cwd, f)
		}
		files = append(files, f)
	}
	return files, nil
}

func (a jsonHookAgent) command(bin string) string {
	return shellQuote(bin) + " agent-hook " + a.info.ID
}

func (a jsonHookAgent) isOurs(command string) bool {
	return strings.Contains(command, "is-human") && strings.HasSuffix(command, " agent-hook "+a.info.ID)
}

// read returns the settings file, or nil if there is none.
func (a jsonHookAgent) read() ([]byte, error) {
	data, err := os.ReadFile(a.info.File)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil
	}
	if !gjson.ValidBytes(data) || !gjson.ParseBytes(data).IsObject() {
		return nil, fmt.Errorf("%s is not a valid JSON object, so it was left alone", a.info.File)
	}
	return data, nil
}

func (a jsonHookAgent) write(data []byte) error {
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	path := a.info.File
	mode := os.FileMode(0o600)
	// Follow symlinks: settings are often kept in a dotfiles repository.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fileutil.WriteAtomic(path, data, mode)
}

const postToolUse = "hooks.PostToolUse"

// commands calls f for each of our hook commands with its position.
func (a jsonHookAgent) commands(data []byte, f func(group, hook, size int, command string)) {
	for g, group := range gjson.GetBytes(data, postToolUse).Array() {
		hooks := group.Get("hooks").Array()
		for h, hook := range hooks {
			if c := hook.Get("command").String(); a.isOurs(c) {
				f(g, h, len(hooks), c)
			}
		}
	}
}

func (a jsonHookAgent) Connected() bool {
	data, _ := a.read()
	found := false
	a.commands(data, func(_, _, _ int, _ string) { found = true })
	return found
}

func (a jsonHookAgent) Connect(bin string) error {
	data, err := a.read()
	if err != nil {
		return err
	}
	current, others := false, false
	a.commands(data, func(_, _, _ int, c string) {
		if c == a.command(bin) {
			current = true
		} else {
			others = true
		}
	})
	if current && !others {
		return nil // rewriting would make Codex ask for approval again
	}
	if data, err = a.without(data); err != nil {
		return err
	}
	if data == nil {
		data = []byte("{\n}\n")
	}
	command, err := json.Marshal(a.command(bin))
	if err != nil {
		return err
	}
	group := fmt.Sprintf(`{
        "matcher": %q,
        "hooks": [
          { "type": "command", "command": %s, "timeout": 10 }
        ]
      }`, a.matcher, command)
	switch {
	case !gjson.GetBytes(data, "hooks").Exists():
		data, err = sjson.SetRawBytes(data, "hooks", []byte("{\n    \"PostToolUse\": [\n      "+group+"\n    ]\n  }"))
	case !gjson.GetBytes(data, postToolUse).Exists():
		data, err = sjson.SetRawBytes(data, postToolUse, []byte("[\n      "+group+"\n    ]"))
	default:
		data, err = sjson.SetRawBytes(data, postToolUse+".-1", []byte(group))
	}
	if err != nil {
		return err
	}
	data = tidy(data)
	if !gjson.ValidBytes(data) {
		return fmt.Errorf("could not add a hook to %s; it was left alone", a.info.File)
	}
	return a.write(data)
}

var appendedHooks = regexp.MustCompile(`\s*,"hooks":\{\n    "PostToolUse"`)

// tidy puts a newly appended "hooks" key on its own line.
func tidy(data []byte) []byte {
	if !appendedHooks.Match(data) {
		return data
	}
	data = appendedHooks.ReplaceAll(data, []byte(",\n  \"hooks\": {\n    \"PostToolUse\""))
	return append(bytes.TrimSuffix(bytes.TrimSpace(data), []byte("}")), "\n}\n"...)
}

// without removes our hooks, and any containers that leaves empty.
func (a jsonHookAgent) without(data []byte) ([]byte, error) {
	var paths []string
	a.commands(data, func(group, hook, size int, _ string) {
		p := fmt.Sprintf("%s.%d", postToolUse, group)
		if size > 1 {
			p += fmt.Sprintf(".hooks.%d", hook)
		}
		paths = append(paths, p)
	})
	if len(paths) == 0 {
		return data, nil
	}
	var err error
	for i := len(paths) - 1; i >= 0; i-- { // last first keeps positions valid
		if data, err = sjson.DeleteBytes(data, paths[i]); err != nil {
			return nil, err
		}
	}
	for _, p := range []string{postToolUse, "hooks"} {
		v := gjson.GetBytes(data, p)
		if v.Exists() && len(v.Array()) == 0 || v.IsObject() && len(v.Map()) == 0 {
			if data, err = sjson.DeleteBytes(data, p); err != nil {
				return nil, err
			}
		}
	}
	return data, nil
}

func (a jsonHookAgent) Disconnect() error {
	if !a.Connected() {
		return nil
	}
	data, err := a.read()
	if err != nil {
		return err
	}
	if data, err = a.without(data); err != nil {
		return err
	}
	if len(gjson.ParseBytes(data).Map()) == 0 {
		return os.Remove(a.info.File)
	}
	return a.write(data)
}
