package ishuman

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/tidwall/gjson"
)

// terminal runs a program in a pseudo-terminal, as a person would.
type terminal struct {
	t    *testing.T
	f    *os.File
	cmd  *exec.Cmd
	mu   sync.Mutex
	text strings.Builder
}

func (s *sandbox) terminal(name string, args ...string) *terminal {
	s.t.Helper()
	if runtime.GOOS == "windows" {
		s.t.Skip("needs a pseudo-terminal")
	}
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = s.dir, s.env()
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 140})
	if err != nil {
		s.t.Fatal(err)
	}
	c := &terminal{t: s.t, f: f, cmd: cmd}
	go io.Copy(c, f)
	return c
}

func (c *terminal) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.Write(p)
}

func (c *terminal) screen() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.String()
}

func (c *terminal) waitText(want string) {
	c.t.Helper()
	if !waitFor(10*time.Second, func() bool { return strings.Contains(c.screen(), want) }) {
		c.cmd.Process.Kill()
		c.t.Fatalf("never saw %q in %q", want, c.screen())
	}
}

// keys types at a human pace.
func (c *terminal) keys(text string) {
	for _, r := range text {
		c.f.WriteString(string(r))
		time.Sleep(25 * time.Millisecond)
	}
}

func (c *terminal) paste(text string) { c.f.WriteString("\x1b[200~" + text + "\x1b[201~") }

func (c *terminal) wait() {
	c.t.Helper()
	ended := make(chan error, 1)
	go func() { ended <- c.cmd.Wait() }()
	select {
	case err := <-ended:
		if err != nil {
			c.t.Fatalf("%v: %q", err, c.screen())
		}
	case <-time.After(10 * time.Second):
		c.cmd.Process.Kill()
		c.t.Fatalf("did not exit: %q", c.screen())
	}
	c.f.Close()
}

func (s *sandbox) exists(path string) bool {
	_, err := os.Lstat(filepath.Join(s.home, path))
	return err == nil
}

func (s *sandbox) hasFile(path string) bool {
	_, err := os.Lstat(filepath.Join(s.dir, path))
	return err == nil
}

func withTools(s *sandbox) {
	for _, d := range []string{".claude", ".codex"} {
		if err := os.Mkdir(filepath.Join(s.home, d), 0o755); err != nil {
			s.t.Fatal(err)
		}
	}
}

func needVim(t *testing.T) {
	out, err := exec.Command("vim", "--version").Output()
	if err != nil || !strings.Contains(string(out), "VIM - Vi IMproved 9") {
		t.Skip("needs Vim 9")
	}
}

const (
	claudeFile = ".claude/settings.json"
	codexFile  = ".codex/hooks.json"
)

func TestChecklistConnectsAndRemovesEverything(t *testing.T) {
	t.Parallel()
	needVim(t)
	s := newSandbox(t, withTools)
	vim := ".vim/pack/is-human/start/is-human/plugin/is_human.vim"
	if s.hasFile(claudeFile) || s.exists(".local") {
		t.Fatal("init --local connected something")
	}

	c := s.terminal(testBin, "init")
	c.waitText("New clones")
	c.keys("\x1b") // back out
	c.wait()
	if s.hasFile(claudeFile) || s.exists(vim) {
		t.Fatal("cancelling still connected something")
	}

	c = s.terminal(testBin, "init")
	c.waitText("New clones")
	c.keys("j \r") // skip Codex, accept the rest
	c.wait()
	if !s.hasFile(claudeFile) || s.hasFile(codexFile) || !s.exists(vim) {
		t.Fatalf("wrong tools connected: %q", c.screen())
	}
	if s.exists(claudeFile) {
		t.Error("the agent was set up in the home folder")
	}

	c = s.terminal(testBin, "init") // everything was decided: no questions
	c.wait()
	if strings.Contains(c.screen(), "Connect your tools") {
		t.Error("asked again")
	}

	c = s.terminal(testBin, "uninstall")
	c.waitText("This repository")
	c.keys("jj \r") // the repository and its agent are selected already; add Vim
	c.wait()
	for _, p := range []string{".vim", ".local/share/is-human"} {
		if s.exists(p) {
			t.Errorf("%s left behind: %q", p, c.screen())
		}
	}
	if s.hasFile(".claude") || s.r.installed() || s.r.running() {
		t.Error("repository still set up")
	}
}

func TestYesMovesOldAgentSetupIntoTheProject(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, withTools)
	old := `{"theme":"dark","hooks":{"PostToolUse":[{"matcher":"Edit","hooks":[{"type":"command","command":"'/x/is-human' agent-hook claude-code"}]}]}}`
	if err := os.WriteFile(filepath.Join(s.home, claudeFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s.run(testBin, "init", "--yes")
	if !s.hasFile(claudeFile) || !s.hasFile(codexFile) {
		t.Error("tools not connected")
	}
	if data, _ := os.ReadFile(filepath.Join(s.home, claudeFile)); string(data) != "{\"theme\":\"dark\"}\n" {
		t.Errorf("home settings: %s", data)
	}
	if cfg, _ := os.ReadFile(filepath.Join(s.home, ".gitconfig")); strings.Contains(string(cfg), "templateDir") {
		t.Error("optional tool connected without asking")
	}
	s.run(testBin, "uninstall", "--local")
	if s.hasFile(claudeFile) || s.hasFile(codexFile) {
		t.Error("project setup left behind")
	}
}

// callHook runs the command from the project's settings, as the agent would.
func (s *sandbox) callHook(file, event, payload string) {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.dir, file))
	if err != nil {
		s.t.Fatal(err)
	}
	hook := gjson.GetBytes(data, "hooks."+event+".0.hooks.0")
	s.hookCommand(payload, "sh", "-c", hook.Get("command").String())
}

func (s *sandbox) hookCommand(payload, name string, args ...string) {
	s.t.Helper()
	s.pipe(exec.Command(name, args...), payload)
}

// pipe gives a command its input and expects it to say nothing.
func (s *sandbox) pipe(cmd *exec.Cmd, payload string) {
	s.t.Helper()
	cmd.Dir, cmd.Env = s.dir, s.env()
	cmd.Stdin = strings.NewReader(payload)
	if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
		s.t.Fatalf("hook: %v %s", err, out)
	}
}

func TestShellCommandsOfAgentsAreCredited(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, withTools)
	s.run(testBin, "connect", "claude-code", "codex")
	s.run("git", "add", ".")
	s.run("git", "commit", "-qm", "setup")

	// The person saves something, then the agent edits and commits in one go.
	time.Sleep(3 * time.Second)
	s.write("mine.txt", "a line typed by me\n")
	time.Sleep(1200 * time.Millisecond)
	start := time.Now()
	time.Sleep(100 * time.Millisecond)
	s.write("small.txt", "few words here\n")
	s.run("git", "add", ".")
	s.run("git", "commit", "-qm", "both")
	s.expect("HEAD", Counts{Typed: 2}) // speed alone is fooled
	s.callHook(claudeFile, "PostToolUse", fmt.Sprintf(
		`{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_use_id":"1","cwd":%q,"duration_ms":%d}`, s.dir, time.Since(start).Milliseconds()))
	s.expect("HEAD", Counts{Typed: 1, Agent: 1})

	// Codex reports the start and the end instead of a duration.
	time.Sleep(2 * time.Second)
	in := `{"hook_event_name":%q,"tool_name":"Bash","tool_use_id":"2","cwd":%q}`
	s.callHook(codexFile, "PreToolUse", fmt.Sprintf(in, "PreToolUse", s.dir))
	time.Sleep(100 * time.Millisecond)
	s.write("small.txt", "few words here\nand some more\n")
	s.callHook(codexFile, "PostToolUse", fmt.Sprintf(in, "PostToolUse", s.dir))
	s.run("git", "commit", "-qam", "codex")
	s.expect("HEAD", Counts{Agent: 1})

	s.run(testBin, "mark", "agent", "--all", "HEAD~1")
	s.expect("HEAD~1", Counts{Agent: 2})
}

func TestProjectHookIsSilentWithoutIsHuman(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, withTools)
	s.run(testBin, "connect", "claude-code")
	s.run(testBin, "uninstall", "--local")
	s.run(testBin, "init", "--local")
	s.run(testBin, "connect", "claude-code")
	if err := os.RemoveAll(filepath.Join(s.dir, ".git", "is-human", "bin")); err != nil {
		t.Fatal(err)
	}
	s.callHook(claudeFile, "PostToolUse", `{"tool_name":"Bash"}`)
}

// codexOnWindows is a command for cmd and PowerShell that sh understands too.
func codexOnWindows(s *sandbox) string {
	s.t.Helper()
	s.run(testBin, "connect", "codex")
	data, err := os.ReadFile(filepath.Join(s.dir, codexFile))
	if err != nil {
		s.t.Fatal(err)
	}
	return gjson.GetBytes(data, "hooks.PostToolUse.0.hooks.0.commandWindows").String()
}

func patchReport(s *sandbox, file string) string {
	return fmt.Sprintf(`{"hook_event_name":"PostToolUse","tool_name":"apply_patch","cwd":%q,"tool_input":{"command":"*** Add File: %s\n"}}`, s.dir, file)
}

func TestCodexCommandForWindows(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, withTools)
	command := codexOnWindows(s)
	time.Sleep(3 * time.Second)
	s.write("agent.txt", "short agent line here\n")
	s.hookCommand(patchReport(s, "agent.txt"), "sh", "-c", command)
	s.run("git", "add", "agent.txt")
	s.run("git", "commit", "-qm", "agent")
	s.expect("HEAD", Counts{Agent: 1})

	s.run(testBin, "uninstall", "--local")
	s.hookCommand(patchReport(s, "agent.txt"), "sh", "-c", command) // silent
}

func TestEditorEvidenceBeatsACommandWindow(t *testing.T) {
	now := time.Now()
	lines := []Line{{Key: "typedinvim", Label: Unknown, At: now.UnixMilli()}, {Key: "bythecommand", Label: Typed, At: now.UnixMilli()},
		{Key: "earlier", Label: Typed, At: now.Add(-time.Minute).UnixMilli()}}
	since := now.Add(-time.Second)
	relabel(lines, since, fromEditor(map[string]Label{"typedinvim": Typed}))
	relabel(lines, since, fromCommand)
	if lines[0].Label != Typed || lines[1].Label != Agent || lines[2].Label != Typed {
		t.Errorf("%+v", lines)
	}
}

func TestNewClonesAreTracked(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.run(testBin, "connect", "new-clones")
	clone := filepath.Join(t.TempDir(), "clone")
	s.run("git", "clone", "-q", s.dir, clone)
	r, err := findRepo(clone)
	if err != nil {
		t.Fatal(err)
	}
	if !r.installed() || !waitFor(5*time.Second, r.running) {
		t.Fatal("clone is not tracked")
	}
	c := &sandbox{t: t, dir: clone, home: s.home, r: r}
	c.write("bulk.txt", block("clone", 30))
	c.run("git", "add", ".")
	c.run("git", "commit", "-qm", "in clone")
	if n, ok := r.readNote("HEAD"); !ok || n.total().total() != 30 {
		t.Errorf("clone commit was not counted: %+v", n)
	}
	c.run(testBin, "uninstall", "--local", "--global")
	if s.exists(".local/share/is-human/template") {
		t.Error("template left behind")
	}
}

func TestVimSeesTypingAndPastes(t *testing.T) {
	t.Parallel()
	needVim(t)
	s := newSandbox(t, nil)
	s.run(testBin, "connect", "vim")

	// One save after a lot of typing: speed alone calls this unknown.
	c := s.terminal("vim", "typed.txt")
	time.Sleep(500 * time.Millisecond)
	c.keys("i")
	for i := 0; i < 12; i++ {
		c.keys("the quick brown fox jumps over a lazy dog " + string(rune('a'+i)) + "\r")
	}
	c.keys("\x1b:wq\r")
	c.wait()
	s.run("git", "add", ".")
	s.run("git", "commit", "-qm", "typed")
	s.expect("HEAD", Counts{Typed: 12})

	// A slow, short paste: speed alone calls this typed.
	c = s.terminal("vim", "typed.txt")
	time.Sleep(4 * time.Second)
	c.keys("Go")
	c.paste("pasted_line_one(argument, another)\rpasted_line_two(argument)")
	time.Sleep(300 * time.Millisecond)
	c.keys("\ran actual typed line\x1b:wq\r")
	c.wait()
	s.run("git", "commit", "-qam", "mixed")
	s.expect("HEAD", Counts{Typed: 1, Inserted: 2})

	// Undo, moving lines and substitutions are not pastes.
	c = s.terminal("vim", "typed.txt")
	time.Sleep(500 * time.Millisecond)
	c.keys("Go")
	c.keys("a freshly typed line to move\x1bddu")
	c.keys("ddggP:%s/typed line/typed row/\r:wq\r")
	c.wait()
	s.run("git", "commit", "-qam", "commands")
	n, _ := s.r.readNote("HEAD")
	if got := n.total(); got.Inserted != 0 || got.Typed == 0 {
		t.Errorf("commands: %+v", got)
	}
	if msg := c.screen(); strings.Contains(msg, "Error") || strings.Contains(msg, "E1") {
		t.Errorf("vim reported an error: %q", msg)
	}
}
