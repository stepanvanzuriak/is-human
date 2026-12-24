//go:build windows

package ishuman

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestFoldersCanBeRenamedAndDeletedWhileWatched(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.write("src/deep/er/a.txt", block("a", 10))
	time.Sleep(600 * time.Millisecond)
	if err := os.Rename(filepath.Join(s.dir, "src"), filepath.Join(s.dir, "lib")); err != nil {
		t.Errorf("a folder is held: %v", err)
	}
	time.Sleep(600 * time.Millisecond)
	if !s.r.running() {
		t.Fatal("the watcher stopped")
	}
	moved := s.dir + "-moved"
	if err := os.Rename(s.dir, moved); err != nil {
		t.Errorf("the repository is held: %v", err)
		moved = s.dir
	}
	if err := os.RemoveAll(moved); err != nil {
		t.Errorf("the repository cannot be deleted: %v", err)
	}
	if !waitFor(12*time.Second, func() bool { return !s.r.running() }) {
		t.Error("the watcher is still running")
	}
}

func TestIgnoredFoldersAreLeftAlone(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.write(".gitignore", "out/\n")
	time.Sleep(400 * time.Millisecond)
	s.write("real.txt", block("r", 20))
	// Constant output there must not keep the watcher from looking elsewhere.
	for range 10 {
		s.write("out/deep/log.txt", time.Now().String())
		time.Sleep(100 * time.Millisecond)
	}
	if _, ok := s.r.load("real.txt"); !ok {
		t.Error("changes elsewhere were held up")
	}
	if _, ok := s.r.load("out/deep/log.txt"); ok {
		t.Error("an ignored file was recorded")
	}
}

func TestCodexCommandInBothShells(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, withTools)
	command := codexOnWindows(s)
	time.Sleep(3 * time.Second)
	// Codex adds the last lines. The echo shows whether input gets through.
	const end = "\nif ($?) { exit 0 }\nif ($LASTEXITCODE) { exit $LASTEXITCODE }\nexit 1"
	echo := exec.Command("powershell", "-NoProfile", "-Command", `git -c "alias.echo-input=!cat" echo-input`+end)
	echo.Dir, echo.Env, echo.Stdin = s.dir, s.env(), strings.NewReader("hello")
	start := time.Now()
	out, err := echo.CombinedOutput()
	t.Logf("PowerShell passed on %q (%v) in %v", out, err, time.Since(start))
	s.write("one.txt", "short agent line here\n")
	start = time.Now()
	s.hookCommand(patchReport(s, "one.txt"), "powershell", "-NoProfile", "-Command", command+end)
	t.Logf("the hook took %v", time.Since(start))
	time.Sleep(3 * time.Second)
	s.write("two.txt", "another agent line here\n")
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /d /s /c "` + command + `"`}
	s.pipe(cmd, patchReport(s, "two.txt"))
	s.run("git", "add", "one.txt", "two.txt")
	s.run("git", "commit", "-qm", "agent")
	s.expect("HEAD", Counts{Agent: 2})
}

func TestNoRequestIsLost(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	for range 500 {
		if !s.r.ask(Request{Kind: "flush"}) {
			t.Error("no answer")
		}
	}
	log, err := os.ReadFile(filepath.Join(s.home, "local", "is-human", "logs", s.r.id()+".log"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), "lost request"); n > 0 {
		t.Errorf("%d of 500 were lost:\n%.600s", n, log)
	}
}

func TestProgramRemovesItself(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.run("git", "is-human", "status")
	s.run("git", "is-human", "uninstall", "--local")
	if s.r.installed() || s.r.running() || s.hasFile(".git/is-human") {
		t.Error("left behind in the repository")
	}
}
