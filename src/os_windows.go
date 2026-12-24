package ishuman

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/fsnotify/fsnotify"
	"github.com/stepanvanzuriak/is-human/src/fileutil"
	"golang.org/x/sys/windows"
)

// Windows does not let anyone delete or rename a folder while something inside
// it is running or open. So that people can still do that to a repository, the
// watcher keeps nothing in it open: the program, the log and the lock are
// elsewhere, and .git/is-human/bin/is-human is a script that runs the program.
const sharedProgram = true

func dataDir(home string) string {
	data, err := os.UserCacheDir() // %LocalAppData%
	if err != nil {
		data = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(data, "is-human")
}

func ownDataDir() string {
	home, _ := os.UserHomeDir()
	return dataDir(home)
}

const shim = `#!/bin/sh
p=%s
if [ ! -x "$p" ]; then
  case "${1:-}" in hook | agent-hook) exit 0 ;; esac
  echo "is-human was removed from this computer; run is-human init again" >&2
  exit 1
fi
exec "$p" "$@"
`

func (r *Repo) installProgram() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	// Each version has its own folder, as a running program cannot be replaced.
	sum := sha256.Sum256(data)
	program := filepath.Join(ownDataDir(), "versions", hex.EncodeToString(sum[:6]), "is-human.exe")
	if _, err := os.Stat(program); err != nil {
		if err := fileutil.CopySelf(program); err != nil {
			return err
		}
	}
	bin := filepath.Dir(r.binary())
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	if err := fileutil.WriteAtomic(filepath.Join(bin, "program"), []byte(program), 0o644); err != nil {
		return err
	}
	quoted := "'" + strings.ReplaceAll(filepath.ToSlash(program), "'", `'\''`) + "'"
	return fileutil.WriteAtomic(r.binary(), fmt.Appendf(nil, shim, quoted), 0o755)
}

func (r *Repo) program() string {
	path, _ := os.ReadFile(filepath.Join(filepath.Dir(r.binary()), "program"))
	return string(path)
}

// id names this working tree in places shared by all of them.
func (r *Repo) id() string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(r.GitDir))))
	return hex.EncodeToString(sum[:12])
}

func (r *Repo) logPath() string { return filepath.Join(ownDataDir(), "logs", r.id()+".log") }

func (r *Repo) lockName() *uint16 {
	name, _ := windows.UTF16PtrFromString(`Global\is-human-` + r.id())
	return name
}

type handle windows.Handle

func (h handle) Close() error { return windows.CloseHandle(windows.Handle(h)) }

// lockWatcher returns nil, nil if another watcher already holds the lock. The
// lock is the existence of a mutex, which ends with the process.
func (r *Repo) lockWatcher() (io.Closer, error) {
	h, err := windows.CreateMutex(nil, false, r.lockName())
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		if h != 0 {
			windows.CloseHandle(h)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return handle(h), nil
}

func (r *Repo) running() bool {
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, r.lockName())
	if err == nil {
		windows.CloseHandle(h)
	}
	return err == nil || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

// startDetached starts a program that outlives the terminal. It gets a hidden
// console, so that the git commands it runs do not open windows.
func startDetached(command func() *exec.Cmd) error {
	const flags = windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP
	// Some terminals and agents end everything they started; leave their job
	// if it allows that.
	var err error
	for _, f := range []uint32{flags | windows.CREATE_BREAKAWAY_FROM_JOB, flags} {
		cmd := command()
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: f}
		if err = cmd.Start(); err == nil {
			return cmd.Process.Release()
		}
	}
	return err
}

// leaveRepo stops the watcher from holding on to the folder it started in.
func leaveRepo() error { return os.Chdir(ownDataDir()) }

// readShared reads a file without getting in the way of programs that replace
// or delete it meanwhile, and waits for those that do not share it.
func readShared(path string) ([]byte, error) {
	var h windows.Handle
	err := fileutil.Retry(func() (err error) {
		h, err = openShared(path, windows.GENERIC_READ, windows.FILE_ATTRIBUTE_NORMAL)
		return err
	})
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	return io.ReadAll(f)
}

func openShared(path string, access, attrs uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, attrs, 0)
	if err != nil {
		return 0, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return h, nil
}

// source reports changes anywhere in the working tree through one handle on
// its top folder. A handle per folder would stop people from renaming them.
type source struct {
	Events chan fsnotify.Event
	Errors chan error
}

const recursive = true

func newSource(r *Repo) (source, error) {
	s := source{make(chan fsnotify.Event, 1024), make(chan error, 16)}
	root, req := filepath.Clean(r.Root), r.state("req")
	git := filepath.Join(root, ".git") + `\`
	inside := strings.HasPrefix(strings.ToLower(req), strings.ToLower(git))
	err := s.watch(root, true, func(ev fsnotify.Event) {
		if len(ev.Name) >= len(git) && strings.EqualFold(ev.Name[:len(git)], git) {
			// Requests come through the same handle, so they stay in order with
			// the file changes before them.
			if !inside || !strings.EqualFold(filepath.Dir(ev.Name), req) {
				return
			}
			ev.Name = filepath.Join(req, filepath.Base(ev.Name))
		}
		s.Events <- ev
	})
	if err == nil && !inside { // an extra worktree
		err = s.watch(req, false, func(ev fsnotify.Event) {
			time.Sleep(50 * time.Millisecond) // let earlier file changes arrive
			s.Events <- ev
		})
	}
	return s, err
}

func (source) Add(string) error { return nil }
func (source) Close() error     { return nil } // the handles end with the process

func (s source) watch(dir string, tree bool, emit func(fsnotify.Event)) error {
	h, err := openShared(dir, windows.FILE_LIST_DIRECTORY, windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return err
	}
	const mask = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE
	// Changes are only collected from the first read on, so do not return
	// before that has begun.
	begun := make(chan struct{})
	go func() {
		defer windows.CloseHandle(h)
		buf := make([]uint32, 64<<10) // the entries are aligned to 4 bytes
		close(begun)
		for {
			var n uint32
			err := windows.ReadDirectoryChanges(h, (*byte)(unsafe.Pointer(&buf[0])), uint32(len(buf)*4), tree, mask, &n, nil, 0)
			if errors.Is(err, windows.ERROR_NOTIFY_ENUM_DIR) || err == nil && n == 0 {
				s.Errors <- fsnotify.ErrEventOverflow
				continue
			}
			if err != nil {
				s.Errors <- err // the folder is gone; the watcher notices that itself
				return
			}
			for _, ev := range changesIn(dir, buf, n) {
				emit(ev)
			}
		}
	}()
	<-begun
	time.Sleep(20 * time.Millisecond)
	return nil
}

func changesIn(dir string, buf []uint32, n uint32) (events []fsnotify.Event) {
	base := unsafe.Pointer(&buf[0])
	for at := uint32(0); at < n; {
		info := (*windows.FileNotifyInformation)(unsafe.Add(base, at))
		name := windows.UTF16ToString(unsafe.Slice(&info.FileName, info.FileNameLength/2))
		op := fsnotify.Write
		switch info.Action {
		case windows.FILE_ACTION_ADDED, windows.FILE_ACTION_RENAMED_NEW_NAME:
			op = fsnotify.Create
		case windows.FILE_ACTION_REMOVED, windows.FILE_ACTION_RENAMED_OLD_NAME:
			op = fsnotify.Remove
		}
		events = append(events, fsnotify.Event{Name: filepath.Join(dir, name), Op: op})
		if info.NextEntryOffset == 0 {
			break
		}
		at += info.NextEntryOffset
	}
	return events
}
