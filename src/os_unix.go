//go:build !windows

package ishuman

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/fsnotify/fsnotify"
	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

// sharedProgram says whether repositories run a program kept outside them.
const sharedProgram = false

func dataDir(home string) string {
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "is-human")
}

func (r *Repo) installProgram() error { return fileutil.CopySelf(r.binary()) }
func (r *Repo) program() string       { return r.binary() }
func (r *Repo) logPath() string       { return r.state("watcher.log") }

// lockWatcher returns nil, nil if another watcher already holds the lock.
func (r *Repo) lockWatcher() (io.Closer, error) {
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

// startDetached starts a program that outlives the terminal.
func startDetached(command func() *exec.Cmd) error {
	cmd := command()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func leaveRepo() error { return nil }

func readShared(path string) ([]byte, error) { return os.ReadFile(path) }

// source reports file changes, one directory at a time.
type source struct{ *fsnotify.Watcher }

const recursive = false

func newSource(*Repo) (source, error) {
	w, err := fsnotify.NewWatcher()
	return source{w}, err
}
