//go:build windows

package ishuman

import (
	"os"
	"os/exec"
	"path/filepath"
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

func TestExtraWorktree(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	dir := filepath.Join(t.TempDir(), "tree")
	s.run("git", "worktree", "add", "-q", "-b", "side", dir)
	r, err := findRepo(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(5*time.Second, r.ready) {
		t.Fatal("not watched")
	}
	w := &sandbox{t: t, dir: dir, home: s.home, r: r}
	w.write("bulk.txt", block("w", 30))
	w.run("git", "add", ".")
	w.run("git", "commit", "-qm", "in worktree")
	w.expect("HEAD", Counts{Inserted: 30})
	r.ask(Request{Kind: "stop"})
}

func TestCodexCommandInBothShells(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, withTools)
	command := codexOnWindows(s)
	time.Sleep(3 * time.Second)
	s.write("one.txt", "short agent line here\n")
	s.hookCommand(patchReport(s, "one.txt"), "powershell", "-NoProfile", "-Command", command)
	time.Sleep(3 * time.Second)
	s.write("two.txt", "another agent line here\n")
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /d /s /c "` + command + `"`}
	s.pipe(cmd, patchReport(s, "two.txt"))
	s.run("git", "add", "one.txt", "two.txt")
	s.run("git", "commit", "-qm", "agent")
	s.expect("HEAD", Counts{Agent: 2})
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
