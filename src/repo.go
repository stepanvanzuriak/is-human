package ishuman

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

type Repo struct {
	Root   string // top of the working tree
	GitDir string // this worktree's git directory
	Common string // git directory shared by all worktrees
}

// cleanEnv drops the variables git sets for hooks, which would otherwise leak
// one command's index and paths into ours and into the long-lived watcher.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX", "GIT_COMMON_DIR":
		default:
			env = append(env, kv)
		}
	}
	return env
}

func gitIn(dir string, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"--no-optional-locks"}, args...)...)
	cmd.Dir = dir
	cmd.Env = cleanEnv()
	cmd.Stdin = stdin
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(errOut.String()))
	}
	return out, nil
}

func (r *Repo) git(args ...string) ([]byte, error) { return gitIn(r.Root, nil, args...) }

func findRepo(dir string) (*Repo, error) {
	out, err := gitIn(dir, nil, "rev-parse", "--path-format=absolute",
		"--show-toplevel", "--git-dir", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	p := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(p) != 3 {
		return nil, errors.New("not inside a git working tree")
	}
	return &Repo{p[0], p[1], p[2]}, nil
}

func (r *Repo) state(parts ...string) string {
	return filepath.Join(append([]string{r.GitDir, "is-human"}, parts...)...)
}

func (r *Repo) binary() string { return filepath.Join(r.Common, "is-human", "bin", "is-human") }

func (r *Repo) installed() bool {
	_, err := os.Stat(r.binary())
	return err == nil
}

func splitZ(b []byte) []string {
	s := strings.TrimSuffix(string(b), "\x00")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\x00")
}

// blobs reads many objects through one git process. Missing ones are absent.
func (r *Repo) blobs(names []string) (map[string][]byte, error) {
	res := map[string][]byte{}
	var ask []string
	for _, n := range names {
		if !strings.ContainsAny(n, "\n") {
			ask = append(ask, n)
		}
	}
	if len(ask) == 0 {
		return res, nil
	}
	out, err := gitIn(r.Root, strings.NewReader(strings.Join(ask, "\n")+"\n"), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	rd := bufio.NewReader(bytes.NewReader(out))
	for _, n := range ask {
		head, err := rd.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(head, " missing\n") {
			continue
		}
		var sha, kind string
		var size int
		if _, err := fmt.Sscanf(head, "%s %s %d", &sha, &kind, &size); err != nil {
			return nil, fmt.Errorf("cat-file: %q: %w", head, err)
		}
		data := make([]byte, size+1)
		if _, err := io.ReadFull(rd, data); err != nil {
			return nil, err
		}
		if kind == "blob" {
			res[n] = data[:size]
		}
	}
	return res, nil
}

// --- per-file line state ---

type fileState struct {
	Path  string `json:"path"`
	Lines []Line `json:"lines"`
}

func (r *Repo) statePath(path string) string {
	sum := sha256.Sum256([]byte(path))
	return r.state("files", hex.EncodeToString(sum[:16])+".json")
}

func (r *Repo) load(path string) ([]Line, bool) {
	var s fileState
	data, err := os.ReadFile(r.statePath(path))
	if err != nil || json.Unmarshal(data, &s) != nil {
		return nil, false
	}
	return s.Lines, true
}

func (r *Repo) save(path string, lines []Line) error {
	data, err := json.Marshal(fileState{path, lines})
	if err != nil {
		return err
	}
	return fileutil.WriteAtomic(r.statePath(path), data, 0o600)
}

// --- watcher process control ---

// lockWatcher returns nil, nil if another watcher already holds the lock.
func (r *Repo) lockWatcher() (*os.File, error) {
	f, err := os.OpenFile(r.state("lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, err
	}
	return f, nil
}

func (r *Repo) running() bool {
	f, err := r.lockWatcher()
	if f != nil {
		f.Close()
	}
	return err == nil && f == nil
}

// ensure starts the watcher in the background unless it is already running.
func (r *Repo) ensure() error {
	for _, d := range []string{"files", "req", "tmp", "cmd"} {
		if err := os.MkdirAll(r.state(d), 0o700); err != nil {
			return err
		}
	}
	if r.running() {
		return nil
	}
	os.Remove(r.state("ready"))
	log, err := os.OpenFile(r.state("watcher.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(r.binary(), "watch")
	cmd.Dir = r.Root
	cmd.Env = cleanEnv()
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func waitFor(limit time.Duration, done func() bool) bool {
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if done() {
			return true
		}
	}
	return done()
}

type Request struct {
	Kind string `json:"kind"` // flush, git, agent, command, editor, stop
	Path string `json:"path,omitempty"`
	// Since is when an agent's command started (unix ms), for kind command.
	Since int64 `json:"since,omitempty"`
	// Lines maps line text to "typed" or "inserted", for kind editor.
	Lines map[string]Label `json:"lines,omitempty"`
}

// ask sends the watcher a request and waits for it to be handled. The request
// is a file in a watched directory, so it queues behind earlier file changes.
func (r *Repo) ask(q Request) bool {
	if !r.running() {
		return false
	}
	data, _ := json.Marshal(q)
	id := fmt.Sprintf("%d-%d", time.Now().UnixNano(), os.Getpid())
	tmp, req := r.state("tmp", id), r.state("req", id)
	if os.WriteFile(tmp, data, 0o600) != nil || os.Rename(tmp, req) != nil {
		return false
	}
	ok := waitFor(2*time.Second, func() bool {
		_, err := os.Stat(req)
		return os.IsNotExist(err)
	})
	if !ok {
		os.Remove(req)
	}
	return ok
}
