package ishuman

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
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

func TestChecklistConnectsAndRemovesEverything(t *testing.T) {
	t.Parallel()
	needVim(t)
	s := newSandbox(t, withTools)
	claude, codex, vim := ".claude/settings.json", ".codex/hooks.json", ".vim/pack/is-human/start/is-human/plugin/is_human.vim"
	if s.exists(claude) || s.exists(".local") {
		t.Fatal("init --local touched the home folder")
	}

	c := s.terminal(testBin, "init")
	c.waitText("New clones")
	c.keys("\x1b") // back out
	c.wait()
	if s.exists(claude) || s.exists(vim) {
		t.Fatal("cancelling still connected something")
	}

	c = s.terminal(testBin, "init")
	c.waitText("New clones")
	c.keys("j \r") // skip Codex, accept the rest
	c.wait()
	if !s.exists(claude) || s.exists(codex) || !s.exists(vim) {
		t.Fatalf("wrong tools connected: %q", c.screen())
	}

	c = s.terminal(testBin, "init") // everything was decided: no questions
	c.wait()
	if strings.Contains(c.screen(), "Connect your tools") {
		t.Error("asked again")
	}

	c = s.terminal(testBin, "uninstall")
	c.waitText("This repository")
	c.keys("j j \r") // the repository is selected already; add both tools
	c.wait()
	for _, p := range []string{claude, codex, ".vim", ".local/share/is-human"} {
		if s.exists(p) {
			t.Errorf("%s left behind: %q", p, c.screen())
		}
	}
	if s.r.installed() || s.r.running() {
		t.Error("repository still tracked")
	}
}

func TestYesConnectsDetectedTools(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, withTools)
	s.run(testBin, "init", "--yes")
	if !s.exists(".claude/settings.json") || !s.exists(".codex/hooks.json") {
		t.Error("tools not connected")
	}
	if cfg, _ := os.ReadFile(filepath.Join(s.home, ".gitconfig")); strings.Contains(string(cfg), "templateDir") {
		t.Error("optional tool connected without asking")
	}
	s.run(testBin, "uninstall", "--global")
	if s.exists(".claude/settings.json") || s.exists(".codex/hooks.json") {
		t.Error("tools still connected")
	}
	if !s.r.installed() {
		t.Error("--global removed the repository too")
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
