package ishuman

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var testBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "is-human-test")
	if err != nil {
		panic(err)
	}
	testBin = filepath.Join(dir, "is-human"+exeSuffix)
	// Without version control details, so that tests run on a release tag do not
	// take this for the released version and look for its downloads.
	if out, err := exec.Command("go", "build", "-buildvcs=false", "-o", testBin, "..").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type sandbox struct {
	t    *testing.T
	dir  string
	home string
	r    *Repo
	// extra environment variables
	extra []string
}

// env isolates a command from the real home folder and git configuration.
func (s *sandbox) env() []string {
	var env []string
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "CLAUDE_CONFIG_DIR", "CODEX_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "VIMINIT", "TERM", "CI",
			"HOME", "USERPROFILE", "LOCALAPPDATA":
		default:
			env = append(env, kv)
		}
	}
	env = append(env, s.extra...)
	return append(env, "HOME="+s.home, "USERPROFILE="+s.home, "LOCALAPPDATA="+filepath.Join(s.home, "local"), "TERM=xterm-256color",
		"GIT_CONFIG_GLOBAL="+filepath.Join(s.home, ".gitconfig"), "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_EDITOR=true")
}

func (s *sandbox) run(name string, args ...string) string {
	s.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = s.dir
	cmd.Env = s.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

func (s *sandbox) write(path, text string) {
	s.t.Helper()
	p := filepath.Join(s.dir, path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sandbox) expect(rev string, want Counts) {
	s.t.Helper()
	n, ok := s.r.readNote(rev)
	if !ok {
		s.t.Fatalf("no note on %s", rev)
	}
	if got := n.total(); got != want {
		s.t.Errorf("%s: got %+v, want %+v (%v)", rev, got, want, n.Files)
	}
}

// block is n distinct lines, far too much to type in a second.
func block(name string, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "\tresult_%s_%d := compute(input_%d, options)\n", name, i, i)
	}
	return b.String()
}

func newSandbox(t *testing.T, before func(*sandbox)) *sandbox {
	s := &sandbox{t: t, dir: t.TempDir(), home: t.TempDir()}
	s.run("git", "init", "-q", "-b", "main")
	s.write("base.txt", "existing line one\nexisting line two\n")
	s.run("git", "add", ".")
	s.run("git", "commit", "-qm", "base")
	if before != nil {
		before(s)
	}
	s.run(testBin, "init", "--local")
	r, err := findRepo(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	s.r = r
	t.Cleanup(func() {
		if s.r.installed() {
			s.run(testBin, "uninstall", "--local")
		}
		s.r.ask(Request{Kind: "stop"})
		waitFor(5*time.Second, func() bool { return !s.r.running() })
	})
	// A tiny edit ends the warm-up, during which speed is not trusted.
	s.write("warm.txt", "x\n")
	time.Sleep(600 * time.Millisecond)
	s.run("git", "add", ".")
	s.run("git", "commit", "-qm", "warm")
	return s
}

func (s *sandbox) typeLines(path, name string, n int) {
	text := ""
	if old, err := os.ReadFile(filepath.Join(s.dir, path)); err == nil {
		text = string(old)
	}
	for i := 0; i < n; i++ {
		time.Sleep(2 * time.Second)
		text += fmt.Sprintf("%s = %d + 1\n", name, i)
		s.write(path, text)
	}
}

func TestTypingBulkAndPartialCommit(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.typeLines("src/typed.go", "typed", 4)
	time.Sleep(500 * time.Millisecond)
	s.write("src/bulk.go", block("b", 40))
	s.run("git", "add", "src/typed.go")
	s.run("git", "commit", "-qm", "typed only")
	s.expect("HEAD", Counts{Typed: 4})
	s.run("git", "add", ".")
	s.run("git", "commit", "-qm", "bulk")
	s.expect("HEAD", Counts{Inserted: 40})

	out := s.run(testBin, "report", "--by", "author", "HEAD~2..HEAD")
	if !strings.Contains(out, "Total: 44 lines") {
		t.Errorf("report:\n%s", out)
	}
	for _, args := range [][]string{{"-1"}, {"--by=file", "-n", "1"}, {"HEAD~1..", "--by", "author"}, {"-1", "--", "src"}} {
		out := s.run(testBin, append([]string{"report"}, args...)...)
		if !strings.Contains(out, "Total: 40 lines") {
			t.Errorf("report %v:\n%s", args, out)
		}
	}
	if st := s.run("git", "status", "--porcelain"); st != "" {
		t.Errorf("working tree is not clean: %s", st)
	}
}

func TestImmediateCommitAll(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.write("base.txt", "existing line one\nexisting line two\n"+block("c", 30))
	s.run("git", "commit", "-qam", "no pause")
	s.expect("HEAD", Counts{Inserted: 30})
}

func TestStashAndCheckoutKeepLabels(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.write("base.txt", "existing line one\nexisting line two\n"+block("s", 20))
	time.Sleep(600 * time.Millisecond)
	s.run("git", "stash")
	time.Sleep(400 * time.Millisecond)
	s.run("git", "checkout", "-q", "-b", "other")
	s.write("warm.txt", "x\ny\n")
	s.run("git", "commit", "-qam", "other")
	s.run("git", "checkout", "-q", "main")
	time.Sleep(400 * time.Millisecond)
	s.run("git", "stash", "pop")
	time.Sleep(400 * time.Millisecond)
	s.run("git", "commit", "-qam", "popped")
	s.expect("HEAD", Counts{Inserted: 20})
}

func TestMoveBetweenFiles(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.write("base.txt", "existing line one\n")
	s.write("new.txt", "existing line two\n")
	time.Sleep(600 * time.Millisecond)
	s.run("git", "add", ".")
	s.run("git", "commit", "-qm", "move")
	s.expect("HEAD", Counts{Moved: 1})
}

func TestAmendAndRebaseKeepNotes(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.run("git", "checkout", "-q", "-b", "topic")
	s.write("a.txt", block("a", 10))
	s.run("git", "add", ".")
	s.run("git", "commit", "-qm", "a")
	s.run("git", "commit", "-q", "--amend", "-m", "a amended")
	s.expect("HEAD", Counts{Inserted: 10})
	s.run("git", "checkout", "-q", "main")
	s.write("warm.txt", "x\nz\n")
	s.run("git", "commit", "-qam", "main moves on")
	s.run("git", "rebase", "-q", "main", "topic")
	s.expect("HEAD", Counts{Inserted: 10})
}

func TestAgentHookMarksSlowEdits(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	time.Sleep(3 * time.Second)
	s.write("agent.txt", "short agent line here\n") // slow enough to pass for typing
	time.Sleep(600 * time.Millisecond)
	cmd := exec.Command(testBin, "agent-hook", "claude-code")
	cmd.Env = s.env()
	cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"tool_input":{"file_path":%q}}`, filepath.Join(s.dir, "agent.txt")))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	s.run("git", "add", ".")
	s.run("git", "commit", "-qm", "agent")
	s.expect("HEAD", Counts{Agent: 1})
}

func TestWatcherRestartsAndGapsAreUnknown(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.write("a.txt", block("a", 10))
	time.Sleep(600 * time.Millisecond)
	pid, err := os.ReadFile(s.r.state("ready"))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(string(pid))
	if p, err := os.FindProcess(n); err != nil || p.Kill() != nil {
		t.Fatalf("could not end the watcher %q", pid)
	}
	waitFor(2*time.Second, func() bool { return !s.r.running() })
	s.write("a.txt", block("a", 10)+block("gap", 5))
	s.run("git", "add", ".") // restarts the watcher
	if !waitFor(5*time.Second, s.r.running) {
		t.Fatal("watcher did not restart")
	}
	time.Sleep(500 * time.Millisecond)
	s.run("git", "commit", "-qm", "after crash")
	s.expect("HEAD", Counts{Inserted: 10, Unknown: 5})
}

func TestExistingHooksStillRunAndAreRestored(t *testing.T) {
	t.Parallel()
	hook := "#!/bin/sh\necho ran >> .git/hook-ran\ntest ! -e block\n"
	s := newSandbox(t, func(s *sandbox) {
		p := filepath.Join(s.dir, ".git/hooks/pre-commit")
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(hook), 0o755); err != nil {
			s.t.Fatal(err)
		}
	})
	if _, err := os.Stat(filepath.Join(s.dir, ".git/hook-ran")); err != nil {
		t.Error("existing hook did not run")
	}
	s.write("block", "")
	s.run("git", "add", ".")
	cmd := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "blocked")
	cmd.Dir = s.dir
	if cmd.Run() == nil {
		t.Error("existing hook's failure was ignored")
	}
	s.run(testBin, "init", "--local") // upgrading must not wrap our own hook
	s.run(testBin, "uninstall", "--local")
	got, _ := os.ReadFile(filepath.Join(s.dir, ".git/hooks/pre-commit"))
	if string(got) != hook {
		t.Errorf("hook not restored: %q", got)
	}
	if s.r.running() {
		t.Error("watcher still running")
	}
}

func TestMarkAgentKeepsTypedAndSurvivesAmend(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, func(s *sandbox) { s.write("before.txt", block("early", 6)) })
	s.expect("HEAD", Counts{Typed: 1, Unknown: 6})
	s.run(testBin, "mark", "agent")
	s.expect("HEAD", Counts{Typed: 1, Agent: 6})
	s.write("later.txt", block("later", 4))
	s.run("git", "add", ".")
	s.run("git", "commit", "-q", "--amend", "-m", "amended")
	s.expect("HEAD", Counts{Typed: 1, Agent: 6, Inserted: 4})
	s.run(testBin, "mark", "agent", "HEAD")
	s.expect("HEAD", Counts{Typed: 1, Agent: 10})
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
	w.write("warm.txt", "x\nworktree\n") // ends the warm-up
	time.Sleep(600 * time.Millisecond)
	w.run("git", "commit", "-qam", "warm")
	w.write("bulk.txt", block("w", 30))
	w.run("git", "add", ".")
	w.run("git", "commit", "-qm", "in worktree")
	w.expect("HEAD", Counts{Inserted: 30})
	r.ask(Request{Kind: "stop"})
}
