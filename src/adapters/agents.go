package adapters

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/stepanvanzuriak/is-human/src/fileutil"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// jsonHookAgent is an agent configured by a JSON file with Claude Code's hook
// layout, which Codex shares.
type jsonHookAgent struct {
	info    Info
	program string
	home    string // the tool's own directory, to detect it
	hooks   []hook
	files   func(hookInput) []string
	windows string // command for Windows, for tools that do not run hooks with sh there
}

type hook struct{ event, matcher string }

type hookInput struct {
	Event      string `json:"hook_event_name"`
	Cwd        string `json:"cwd"`
	Tool       string `json:"tool_name"`
	ID         string `json:"tool_use_id"`
	DurationMS *int64 `json:"duration_ms"`
	ToolInput  struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Command      string `json:"command"`
	} `json:"tool_input"`
}

func claudeCode(home, root string) jsonHookAgent {
	dir := envDir("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	a := jsonHookAgent{
		info:    Info{ID: "claude-code", Name: "Claude Code", Gain: "marks its edits as agent"},
		program: "claude", home: dir,
		hooks: []hook{
			{"PostToolUse", "Edit|Write|NotebookEdit|Bash|PowerShell"},
			{"PostToolUseFailure", "Bash|PowerShell"}, // a failed command may have changed files
		},
		files: func(in hookInput) []string {
			return []string{in.ToolInput.FilePath, in.ToolInput.NotebookPath}
		},
	}
	return a.in(root, ".claude", dir, "settings.json")
}

func codex(home, root string) jsonHookAgent {
	dir := envDir("CODEX_HOME", filepath.Join(home, ".codex"))
	a := jsonHookAgent{
		info: Info{ID: "codex", Name: "Codex", Gain: "marks its edits as agent",
			Note: "Codex ignores new hooks until you approve them: open Codex here and run /hooks"},
		program: "codex", home: dir,
		hooks: []hook{
			{"PreToolUse", "^Bash$"}, // Codex does not say how long a command took
			{"PostToolUse", "^(apply_patch|Bash)$"},
		},
		files: func(in hookInput) []string {
			if in.Tool == "Bash" {
				return nil
			}
			return patchedFiles(in.ToolInput.Command)
		},
		// Works in cmd and PowerShell alike, as git runs its aliases with sh.
		windows: `git -c "alias.is-human-hook=!git is-human agent-hook codex 2>/dev/null || :" is-human-hook`,
	}
	return a.in(root, ".codex", dir, "hooks.json")
}

func (a jsonHookAgent) in(root, projectDir, homeDir, file string) jsonHookAgent {
	a.info.File = filepath.Join(homeDir, file)
	if root != "" {
		a.info.File = filepath.Join(root, projectDir, file)
		a.info.Project = true
	}
	return a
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
func (a jsonHookAgent) Detect() bool { return onPath(a.program) || isDir(a.home) }

func (a jsonHookAgent) Report(payload []byte) (Report, error) {
	var in hookInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return Report{}, err
	}
	rep := Report{Dir: in.Cwd, ID: in.ID}
	if in.Tool == "Bash" || in.Tool == "PowerShell" {
		rep.Command = CommandEnded
		if in.Event == "PreToolUse" {
			rep.Command = CommandStarts
		}
		if in.DurationMS != nil {
			rep.Took = time.Duration(*in.DurationMS) * time.Millisecond
		}
	}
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
		rep.Files = append(rep.Files, f)
	}
	return rep, nil
}

// command runs the copy of is-human in this clone's .git directory. It does
// nothing for people who have not run init.
func (a jsonHookAgent) command() string {
	return `cd "${CLAUDE_PROJECT_DIR:-.}"; ` +
		`b="$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null)/is-human/bin/is-human"; ` +
		`[ ! -x "$b" ] || "$b" agent-hook ` + a.info.ID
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
	if a.info.Project {
		mode = 0o644
	}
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

type found struct {
	path    string // in the JSON document
	hook    hook
	command string
	windows string
}

// ours lists our hook commands in the order they appear.
func (a jsonHookAgent) ours(data []byte) (list []found) {
	gjson.GetBytes(data, "hooks").ForEach(func(event, groups gjson.Result) bool {
		if !groups.IsArray() {
			return true
		}
		for g, group := range groups.Array() {
			hooks := group.Get("hooks").Array()
			for h, entry := range hooks {
				c := entry.Get("command").String()
				if !a.isOurs(c) {
					continue
				}
				p := fmt.Sprintf("hooks.%s.%d", event.String(), g)
				if len(hooks) > 1 {
					p += fmt.Sprintf(".hooks.%d", h)
				}
				list = append(list, found{p, hook{event.String(), group.Get("matcher").String()}, c, entry.Get("commandWindows").String()})
			}
		}
		return true
	})
	return list
}

func (a jsonHookAgent) Connected() bool {
	data, _ := a.read()
	return len(a.ours(data)) > 0
}

func (a jsonHookAgent) upToDate(data []byte) bool {
	list := a.ours(data)
	if len(list) != len(a.hooks) {
		return false
	}
	for _, f := range list {
		if f.command != a.command() || f.windows != a.windows || !slices.Contains(a.hooks, f.hook) {
			return false
		}
	}
	return true
}

func (a jsonHookAgent) Connect(string) error {
	data, err := a.read()
	if err != nil {
		return err
	}
	if a.upToDate(data) {
		return nil // rewriting would make Codex ask for approval again
	}
	if data, err = a.without(data); err != nil {
		return err
	}
	if data == nil {
		data = []byte("{}")
	}
	command := `"command": ` + jsonText(a.command())
	if a.windows != "" {
		command += `, "commandWindows": ` + jsonText(a.windows)
	}
	var events []string
	for _, h := range a.hooks {
		group := fmt.Sprintf(`{
        "matcher": %q,
        "hooks": [
          { "type": "command", %s, "timeout": 10 }
        ]
      }`, h.matcher, command)
		list := "[\n      " + group + "\n    ]"
		p := "hooks." + h.event
		switch {
		case !gjson.GetBytes(data, "hooks").Exists():
			events = append(events, fmt.Sprintf("    %q: %s", h.event, list))
			continue
		case !gjson.GetBytes(data, p).Exists():
			data, err = sjson.SetRawBytes(data, p, []byte(list))
		default:
			data, err = sjson.SetRawBytes(data, p+".-1", []byte(group))
		}
		if err != nil {
			return err
		}
	}
	if len(events) > 0 {
		data = appendKey(data, `"hooks": {`+"\n"+strings.Join(events, ",\n")+"\n  }")
	}
	if !gjson.ValidBytes(data) || !a.upToDate(data) {
		return fmt.Errorf("could not add hooks to %s; it was left alone", a.info.File)
	}
	return a.write(data)
}

// jsonText quotes a string and keeps it readable: > need not be escaped.
func jsonText(s string) string {
	data, _ := json.Marshal(s) // cannot fail for a string
	return strings.ReplaceAll(string(data), `\u003e`, ">")
}

// appendKey adds a member at the end of a JSON object, on its own line.
func appendKey(object []byte, member string) []byte {
	body := bytes.TrimSpace(bytes.TrimSuffix(bytes.TrimSpace(object), []byte("}")))
	if len(gjson.ParseBytes(object).Map()) > 0 {
		body = append(body, ',')
	}
	return append(body, "\n  "+member+"\n}\n"...)
}

// without removes our hooks, and any containers that leaves empty.
func (a jsonHookAgent) without(data []byte) ([]byte, error) {
	list := a.ours(data)
	var err error
	for _, f := range slices.Backward(list) { // last first keeps positions valid
		if data, err = sjson.DeleteBytes(data, f.path); err != nil {
			return nil, err
		}
	}
	for _, f := range list {
		p := "hooks." + f.hook.event
		if v := gjson.GetBytes(data, p); v.IsArray() && len(v.Array()) == 0 {
			if data, err = sjson.DeleteBytes(data, p); err != nil {
				return nil, err
			}
		}
	}
	if v := gjson.GetBytes(data, "hooks"); len(list) > 0 && v.IsObject() && len(v.Map()) == 0 {
		return sjson.DeleteBytes(data, "hooks")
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
		if err := os.Remove(a.info.File); err != nil {
			return err
		}
		if a.info.Project {
			os.Remove(filepath.Dir(a.info.File)) // only if that left it empty
		}
		return nil
	}
	return a.write(data)
}
