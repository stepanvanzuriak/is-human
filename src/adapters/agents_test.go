package adapters

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

func setup(t *testing.T) (jsonHookAgent, string) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	a := claudeCode(home)
	os.MkdirAll(a.dir, 0o755)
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
			for _, bin := range []string{"/old/is-human", "/it's new/is-human", "/it's new/is-human"} {
				if err := a.Connect(bin); err != nil {
					t.Fatal(err)
				}
			}
			data, _ := os.ReadFile(file)
			t.Logf("%s", data)
			n := 0
			a.commands(data, func(_, _, _ int, c string) {
				n++
				if c != `'/it'\''s new/is-human' agent-hook claude-code` {
					t.Errorf("command %s", c)
				}
			})
			if n != 1 || !gjson.ValidBytes(data) {
				t.Errorf("%d hooks in %s", n, data)
			}
			if st, _ := os.Stat(file); st.Mode().Perm() != 0o640 {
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
	a, file := setup(t)
	if err := a.Connect("/b/is-human"); err != nil {
		t.Fatal(err)
	}
	if !a.Connected() {
		t.Error("not connected")
	}
	if err := a.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("file left behind")
	}
}

func TestInvalidSettingsAreLeftAlone(t *testing.T) {
	a, file := setup(t)
	os.WriteFile(file, []byte("{ // comment\n}"), 0o600)
	if a.Connect("/b/is-human") == nil {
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
	os.Symlink(real, file)
	if err := a.Connect("/b/is-human"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(file); st.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was replaced")
	}
	if data, _ := os.ReadFile(real); !strings.Contains(string(data), "agent-hook") {
		t.Error("target not updated")
	}
}

func TestEditedFiles(t *testing.T) {
	for _, c := range []struct {
		agent   Agent
		payload string
		want    []string
	}{
		{claudeCode("/h"), `{"cwd":"/r","tool_input":{"file_path":"/r/a.go"}}`, []string{"/r/a.go"}},
		{codex("/h"), `{"cwd":"/r","tool_name":"apply_patch","tool_input":{"command":"*** Begin Patch\n*** Add File: new.go\n+x\n*** Update File: old.go\n*** Move to: dir/moved.go\n@@\n-a\n+b\n*** Delete File: gone.go\n*** End Patch"}}`,
			[]string{"/r/new.go", "/r/old.go", "/r/dir/moved.go"}},
	} {
		got, err := c.agent.EditedFiles([]byte(c.payload))
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("got %v %v, want %v", got, err, c.want)
		}
	}
}
