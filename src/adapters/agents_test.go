package adapters

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func setup(t *testing.T) (jsonHookAgent, string) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	a := claudeCode(t.TempDir(), t.TempDir())
	os.MkdirAll(filepath.Dir(a.info.File), 0o755)
	return a, a.info.File
}

func TestSettingsSurviveConnectAndDisconnect(t *testing.T) {
	for name, before := range map[string]string{
		"plain":    "{\n  \"theme\": \"dark\",\n  \"model\": \"x\"\n}\n",
		"hooks":    "{\n  \"hooks\": {\n    \"Stop\": [{ \"hooks\": [{ \"type\": \"command\", \"command\": \"say hi\" }] }]\n  },\n  \"z\": 1\n}\n",
		"same key": "{\n  \"hooks\": {\n    \"PostToolUse\": [{ \"matcher\": \"Edit\", \"hooks\": [{ \"type\": \"command\", \"command\": \"fmt\" }] }]\n  }\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			a, file := setup(t)
			os.WriteFile(file, []byte(before), 0o640)
			old := a // an earlier version with other hooks must be replaced
			old.hooks = []hook{{"PostToolUse", "Edit"}}
			for _, v := range []jsonHookAgent{old, a, a} {
				if err := v.Connect(""); err != nil {
					t.Fatal(err)
				}
			}
			data, _ := os.ReadFile(file)
			t.Logf("%s", data)
			if !a.upToDate(data) || strings.Contains(string(data), "/home/") {
				t.Errorf("wrong hooks in %s", data)
			}
			if st, _ := os.Stat(file); runtime.GOOS != "windows" && st.Mode().Perm() != 0o640 {
				t.Error("file mode changed")
			}
			if err := a.Disconnect(); err != nil {
				t.Fatal(err)
			}
			after, _ := os.ReadFile(file)
			if string(after) != before {
				t.Errorf("not restored:\n%q\n%q", before, after)
			}
		})
	}
}

func TestNewFileIsRemovedAgain(t *testing.T) {
	for _, a := range []jsonHookAgent{claudeCode(t.TempDir(), t.TempDir()), codex(t.TempDir(), t.TempDir())} {
		if err := a.Connect(""); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(a.info.File)
		t.Logf("%s", data)
		if !a.Connected() {
			t.Error("not connected")
		}
		if err := a.Disconnect(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Dir(a.info.File)); !os.IsNotExist(err) {
			t.Error("file or folder left behind")
		}
	}
}

func TestSetupByAnEarlierVersionIsRecognised(t *testing.T) {
	a, file := setup(t)
	os.WriteFile(file, []byte(`{"hooks":{"PostToolUse":[{"matcher":"Edit|Write|NotebookEdit","hooks":[{"type":"command","command":"'/h/.local/share/is-human/bin/is-human' agent-hook claude-code"}]}]}}`), 0o600)
	if !a.Connected() {
		t.Error("not recognised")
	}
}

func TestInvalidSettingsAreLeftAlone(t *testing.T) {
	a, file := setup(t)
	os.WriteFile(file, []byte("{ // comment\n}"), 0o600)
	if a.Connect("") == nil {
		t.Error("expected an error")
	}
	if data, _ := os.ReadFile(file); string(data) != "{ // comment\n}" {
		t.Error("file changed")
	}
}

func TestSymlinkedSettingsStaySymlinked(t *testing.T) {
	a, file := setup(t)
	real := filepath.Join(t.TempDir(), "dotfiles.json")
	os.WriteFile(real, []byte("{}"), 0o600)
	if err := os.Symlink(real, file); err != nil {
		t.Skip(err) // Windows may not allow it
	}
	if err := a.Connect(""); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(file); st.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was replaced")
	}
	if data, _ := os.ReadFile(real); !strings.Contains(string(data), "agent-hook") {
		t.Error("target not updated")
	}
}

func TestReports(t *testing.T) {
	for _, c := range []struct {
		agent   string
		payload string
		want    Report
	}{
		{"claude-code", `{"hook_event_name":"PostToolUse","cwd":"/r","tool_name":"Edit","tool_input":{"file_path":"/r/a.go"},"duration_ms":3}`,
			Report{Dir: "/r", Files: []string{"/r/a.go"}}},
		{"claude-code", `{"hook_event_name":"PostToolUseFailure","cwd":"/r","tool_name":"Bash","tool_use_id":"x","tool_input":{"command":"make"},"duration_ms":4187}`,
			Report{Dir: "/r", ID: "x", Command: CommandEnded, Took: 4187 * time.Millisecond}},
		{"codex", `{"hook_event_name":"PreToolUse","cwd":"/r","tool_name":"Bash","tool_use_id":"y","tool_input":{"command":"make"}}`,
			Report{Dir: "/r", ID: "y", Command: CommandStarts}},
		{"codex", `{"hook_event_name":"PostToolUse","cwd":"/r","tool_name":"apply_patch","tool_input":{"command":"*** Begin Patch\n*** Add File: new.go\n+x\n*** Update File: old.go\n*** Move to: dir/moved.go\n@@\n-a\n+b\n*** Delete File: gone.go\n*** End Patch"}}`,
			Report{Dir: "/r", Files: []string{"/r/new.go", "/r/old.go", "/r/dir/moved.go"}}},
		{"claude-code", `{"hook_event_name":"PostToolUse","cwd":"/r","tool_name":"PowerShell","tool_use_id":"z","tool_input":{"command":"ls"},"duration_ms":5}`,
			Report{Dir: "/r", ID: "z", Command: CommandEnded, Took: 5 * time.Millisecond}},
	} {
		if runtime.GOOS == "windows" { // absolute paths have a drive there
			c.payload = strings.ReplaceAll(c.payload, `"/r`, `"C:/r`)
			c.want.Dir = "C:/r"
			for i, f := range c.want.Files {
				c.want.Files[i] = "C:" + f
				if c.agent == "codex" {
					c.want.Files[i] = filepath.FromSlash("C:" + f)
				}
			}
		}
		a, ok := FindAgent(c.agent)
		if !ok {
			t.Fatal(c.agent)
		}
		got, err := a.Report([]byte(c.payload))
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("got %+v %v, want %+v", got, err, c.want)
		}
	}
}
