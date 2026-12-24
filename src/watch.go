package ishuman

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

const (
	settle      = 250 * time.Millisecond // quiet time before a batch is processed
	maxLockWait = 30 * time.Second       // ignore an index.lock older than this
	warmUp      = time.Minute
	maxFileSize = 1 << 20
)

type watcher struct {
	repo    *Repo
	fs      source
	pending map[string]bool
	first   time.Time // first and last event of the pending batch
	last    time.Time
	mem     Memory

	started time.Time
	edits   []time.Time // when recent batches of edits happened

	// Folders to leave alone, for a source that reports every folder.
	ignored map[string]bool
	nested  map[string]bool // other repositories
}

func runWatcher(r *Repo) error {
	lock, err := r.lockWatcher()
	if err != nil || lock == nil {
		return err
	}
	defer lock.Close()
	if err := leaveRepo(); err != nil {
		return err
	}
	fw, err := newSource(r)
	if err != nil {
		return err
	}
	defer fw.Close()
	w := &watcher{repo: r, fs: fw, pending: map[string]bool{}, mem: Memory{},
		started: time.Now(), nested: map[string]bool{}}

	// Requests left by processes that gave up waiting.
	for _, dir := range []string{"req", "tmp"} {
		if old, err := os.ReadDir(r.state(dir)); err == nil {
			for _, e := range old {
				os.Remove(r.state(dir, e.Name()))
			}
		}
	}
	// Commands whose end was never reported.
	if old, err := os.ReadDir(r.state("cmd")); err == nil {
		for _, e := range old {
			if st, err := e.Info(); err == nil && time.Since(st.ModTime()) > 24*time.Hour {
				os.Remove(r.state("cmd", e.Name()))
			}
		}
	}
	if err := fw.Add(r.state("req")); err != nil {
		return err
	}
	if err := w.addTree(r.Root, false); err != nil {
		return err
	}
	if err := w.resync(); err != nil {
		return err
	}
	if err := os.WriteFile(r.state("ready"), fmt.Append(nil, os.Getpid()), 0o600); err != nil {
		return err
	}
	defer os.Remove(r.state("ready"))
	return w.loop()
}

func (w *watcher) loop() error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	alive := time.NewTicker(5 * time.Second)
	defer alive.Stop()
	reqDir := w.repo.state("req")
	for {
		select {
		case ev, ok := <-w.fs.Events:
			if !ok {
				return nil
			}
			if filepath.Dir(ev.Name) == reqDir {
				if ev.Has(fsnotify.Create) && w.handle(ev.Name) {
					return nil
				}
				continue
			}
			w.event(ev)
		case err := <-w.fs.Errors:
			log.Print("watch: ", err)
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				clear(w.pending)
				if err := w.resync(); err != nil {
					log.Print("resync: ", err)
				}
			}
		case <-tick.C:
			if len(w.pending) > 0 && time.Since(w.last) > settle && !w.gitBusy() {
				w.flush(false)
			}
		case <-alive.C:
			if !w.repo.installed() { // repository deleted or uninstalled
				return nil
			}
		}
	}
}

// gitBusy reports whether git is mid-operation. The post-index-change hook
// tells us afterwards whether it touched the working tree.
func (w *watcher) gitBusy() bool {
	st, err := os.Stat(filepath.Join(w.repo.GitDir, "index.lock"))
	return err == nil && time.Since(st.ModTime()) < maxLockWait
}

func (w *watcher) handle(req string) (stop bool) {
	defer fileutil.Retry(func() error { return os.Remove(req) }) // tells the sender we are done
	var q Request
	data, err := os.ReadFile(req)
	if err == nil {
		err = json.Unmarshal(data, &q)
	}
	if err != nil {
		log.Print("lost request: ", err)
		return false
	}
	switch q.Kind {
	case "stop":
		w.flush(false)
		return true
	case "git":
		w.flush(true)
	case "flush":
		w.flush(false)
	case "editor":
		seen := map[string]Label{}
		for text, l := range q.Lines {
			if l == Typed || l == Inserted {
				seen[strings.Join(strings.Fields(text), "")] = l
			}
		}
		w.flush(false)
		w.evidence(q.Path, time.Now().Add(-evidenceWindow), fromEditor(seen))
	case "agent":
		w.flush(false)
		since := time.Now().Add(-evidenceWindow)
		w.evidence(q.Path, since, fromAgent)
		w.forgetEdits(since)
	case "command":
		w.flush(false)
		since := time.UnixMilli(q.Since)
		w.changedSince(since, func(path string) { w.evidence(path, since, fromCommand) })
		w.forgetEdits(since)
	}
	return false
}

func (w *watcher) evidence(path string, since time.Time, f func(*Line) bool) {
	if lines, ok := w.repo.load(path); ok && relabel(lines, since, f) {
		w.check(w.repo.save(path, lines))
	}
}

// changedSince visits the files whose lines were labelled since a time.
func (w *watcher) changedSince(since time.Time, visit func(path string)) {
	entries, err := os.ReadDir(w.repo.state("files"))
	w.check(err)
	for _, e := range entries {
		var s fileState
		info, err := e.Info()
		if err != nil || info.ModTime().Before(since) {
			continue
		}
		data, err := os.ReadFile(w.repo.state("files", e.Name()))
		if err == nil && json.Unmarshal(data, &s) == nil {
			visit(s.Path)
		}
	}
}

// forgetEdits drops an agent's edits from the clock, so that they do not eat
// into the time a person has been typing.
func (w *watcher) forgetEdits(since time.Time) {
	for len(w.edits) > 0 && !w.edits[len(w.edits)-1].Before(since) {
		w.edits = w.edits[:len(w.edits)-1]
	}
}

// activity is when somebody last edited something, or when watching began.
func (w *watcher) activity() time.Time {
	if len(w.edits) == 0 {
		return w.started
	}
	return w.edits[len(w.edits)-1]
}

func (w *watcher) check(err error) {
	if err != nil {
		log.Print(err)
	}
}

func (w *watcher) event(ev fsnotify.Event) {
	if ev.Op == fsnotify.Chmod {
		return
	}
	if recursive {
		rel, err := filepath.Rel(w.repo.Root, ev.Name)
		if err != nil || w.skipped(filepath.ToSlash(rel)) {
			return
		}
		if filepath.Base(rel) == ".gitignore" {
			w.check(w.findIgnored())
		}
	}
	if recursive || ev.Has(fsnotify.Create) {
		if st, err := os.Lstat(ev.Name); err == nil && st.IsDir() {
			if ev.Has(fsnotify.Create) {
				w.check(w.addTree(ev.Name, true))
			}
			return
		}
	}
	w.queue(ev.Name)
}

func (w *watcher) queue(abs string) {
	rel, err := filepath.Rel(w.repo.Root, abs)
	if err != nil || rel == ".git" || strings.HasPrefix(rel, "..") {
		return
	}
	w.last = time.Now()
	if len(w.pending) == 0 {
		w.first = w.last
	}
	w.pending[filepath.ToSlash(rel)] = true
}

// skipped reports whether a path is in a folder that should be left alone.
func (w *watcher) skipped(rel string) bool {
	for p := rel; p != "." && p != "/"; p = path.Dir(p) {
		if w.ignored[p] || w.nested[p] {
			return true
		}
	}
	return false
}

func (w *watcher) findIgnored() error {
	out, err := w.repo.git("ls-files", "-z", "-o", "-i", "--exclude-standard", "--directory")
	if err != nil {
		return err
	}
	w.ignored = map[string]bool{}
	for _, p := range splitZ(out) {
		if dir, ok := strings.CutSuffix(p, "/"); ok {
			w.ignored[dir] = true
		}
	}
	return nil
}

// addTree watches dir and its non-ignored subdirectories. For directories that
// appear while running, files already inside are queued as changes.
func (w *watcher) addTree(dir string, queue bool) error {
	if err := w.findIgnored(); err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		rel, _ := filepath.Rel(w.repo.Root, p)
		if !d.IsDir() {
			if queue {
				w.queue(p)
			}
			return nil
		}
		if d.Name() == ".git" || w.ignored[filepath.ToSlash(rel)] {
			return filepath.SkipDir
		}
		if p != w.repo.Root {
			if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
				w.nested[filepath.ToSlash(rel)] = true
				return filepath.SkipDir // submodule or nested repository
			}
		}
		return w.fs.Add(p)
	})
}

// read returns a file's lines, or ok=false if it is not trackable text.
func (w *watcher) read(path string) (keys []string, exists, ok bool) {
	abs := filepath.Join(w.repo.Root, path)
	st, err := os.Lstat(abs)
	if err != nil {
		return nil, false, true
	}
	if !st.Mode().IsRegular() || st.Size() > maxFileSize {
		return nil, true, false
	}
	data, err := readShared(abs)
	if err != nil {
		return nil, !os.IsNotExist(err), os.IsNotExist(err)
	}
	if isBinary(data) {
		return nil, true, false
	}
	return lineKeys(data), true, true
}

func isBinary(data []byte) bool { return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 }

// resync accounts for whatever happened while nobody was watching: those lines
// get no label.
func (w *watcher) resync() error {
	out, err := w.repo.git("status", "--porcelain", "-z", "-uall", "--no-renames")
	if err != nil {
		return err
	}
	paths := map[string]bool{}
	for _, e := range splitZ(out) {
		if len(e) > 3 {
			paths[e[3:]] = true
		}
	}
	entries, err := os.ReadDir(w.repo.state("files"))
	if err != nil {
		return err
	}
	for _, e := range entries {
		var s fileState
		data, err := os.ReadFile(w.repo.state("files", e.Name()))
		if err == nil && json.Unmarshal(data, &s) == nil {
			paths[s.Path] = true
		}
	}
	for p := range paths {
		keys, exists, ok := w.read(p)
		if !exists || !ok {
			os.Remove(w.repo.statePath(p))
			continue
		}
		old, _ := w.repo.load(p)
		next := apply([]Change{{Path: p, Old: old, New: keys, FromGit: true}}, Memory{}, time.Now(), 0, false)
		if err := w.repo.save(p, next[0]); err != nil {
			return err
		}
	}
	return nil
}

// flush labels all pending changes as one batch.
func (w *watcher) flush(fromGit bool) {
	if len(w.pending) == 0 {
		return
	}
	var paths []string
	for p := range w.pending {
		paths = append(paths, p)
	}
	clear(w.pending)
	// check-ignore exits 1 when nothing is ignored, so its error is no signal.
	out, _ := gitIn(w.repo.Root, strings.NewReader(strings.Join(paths, "\x00")+"\x00"), "check-ignore", "-z", "--stdin")
	ignored := map[string]bool{}
	for _, p := range splitZ(out) {
		ignored[p] = true
	}
	var heads []string
	for _, p := range paths {
		heads = append(heads, "HEAD:"+p)
	}
	head, err := w.repo.blobs(heads)
	if err != nil {
		log.Print(err)
		head = map[string][]byte{}
	}

	var changes []Change
	var gone []bool
	edited := false
	for _, p := range paths {
		if ignored[p] {
			continue
		}
		keys, exists, ok := w.read(p)
		if !ok {
			continue
		}
		committed, inHead := head["HEAD:"+p]
		headKeys := lineKeys(committed)
		old, known := w.repo.load(p)
		if !known {
			if !exists && !inHead {
				continue // temporary file
			}
			if !fromGit {
				old = baseline(headKeys)
			}
		}
		if known && exists && equal(keysOf(old), keys) {
			continue
		}
		// Content identical to HEAD was restored by git, not written.
		restored := inHead && exists && equal(headKeys, keys)
		changes = append(changes, Change{p, old, keys, fromGit || restored})
		gone = append(gone, !exists)
		edited = edited || !(fromGit || restored)
	}
	if len(changes) == 0 {
		return
	}

	elapsed := w.first.Sub(w.activity())
	sure := len(w.edits) > 0 || elapsed > warmUp
	results := apply(changes, w.mem, time.Now(), elapsed, sure)
	for i, ch := range changes {
		if gone[i] {
			os.Remove(w.repo.statePath(ch.Path))
		} else {
			w.check(w.repo.save(ch.Path, results[i]))
		}
	}
	if edited {
		if len(w.edits) > 1000 {
			w.edits = w.edits[500:]
		}
		w.edits = append(w.edits, w.last)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
