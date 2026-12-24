package ishuman

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

const (
	hookMark   = "# installed by is-human"
	prevSuffix = ".before-is-human"
	gitAlias   = `!"$(git rev-parse --git-common-dir)/is-human/bin/is-human"`
)

var hookNames = []string{"pre-commit", "post-commit", "post-rewrite", "post-index-change", "post-checkout", "post-merge", "pre-push"}

// An existing hook runs first and its exit status is kept. Ours never blocks git.
const hookScript = `#!/bin/sh
` + hookMark + `
hook=%s
bin="$(dirname "$0")/../is-human/bin/is-human"
fallback=%s
[ -x "$bin" ] || bin=$fallback
prev="$0` + prevSuffix + `"
input=
case "$hook" in post-rewrite|pre-push) input=$(cat) ;; esac
[ -n "$input" ] && input="$input
"
status=0
if [ -x "$prev" ]; then
  case "$hook" in
    post-rewrite|pre-push) printf %%s "$input" | "$prev" "$@" ;;
    *) "$prev" "$@" ;;
  esac
  status=$?
fi
# A push that another hook refused must not share anything.
[ "$hook" = pre-push ] && [ $status != 0 ] && exit $status
if [ -x "$bin" ]; then
  printf %%s "$input" | "$bin" hook "$hook" "$@" || :
fi
exit $status
`

// hookText renders a hook. fallback is a program to use while the repository
// has no copy of its own, which is the case in a fresh clone.
func hookText(name, fallback string) []byte {
	return fmt.Appendf(nil, hookScript, name, "'"+strings.ReplaceAll(fallback, "'", `'\''`)+"'")
}

func isOurs(path string) bool {
	data, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(data), hookMark)
}

func (r *Repo) install() error {
	if out, err := r.git("config", "--get", "core.hooksPath"); err == nil {
		return fmt.Errorf("core.hooksPath is set to %q, so git ignores .git/hooks here.\n"+
			"If nothing in this repository needs that, run: git config core.hooksPath \"%s\"\nand try again",
			strings.TrimSpace(string(out)), filepath.Join(r.Common, "hooks"))
	}
	if r.running() {
		r.ask(Request{Kind: "stop"})
		if !waitFor(3*time.Second, func() bool { return !r.running() }) {
			return errors.New("the running watcher did not stop")
		}
	}
	if err := r.installProgram(); err != nil {
		return err
	}
	hooks := filepath.Join(r.Common, "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		return err
	}
	for _, name := range hookNames {
		p := filepath.Join(hooks, name)
		if _, err := os.Lstat(p); err == nil && !isOurs(p) {
			if _, err := os.Lstat(p + prevSuffix); err == nil {
				return fmt.Errorf("both %s and %s exist; remove one first", p, p+prevSuffix)
			}
			if err := os.Rename(p, p+prevSuffix); err != nil {
				return err
			}
		}
		if err := fileutil.WriteAtomic(p, hookText(name, ""), 0o755); err != nil {
			return err
		}
	}
	// Makes "git is-human" work here even if the program is not on the PATH.
	if _, err := r.git("config", "--local", "alias.is-human", gitAlias); err != nil {
		return err
	}
	if err := r.ensure(); err != nil {
		return err
	}
	if !waitFor(10*time.Second, r.ready) {
		return fmt.Errorf("the watcher did not start; see %s", r.logPath())
	}
	return nil
}

func (r *Repo) ready() bool {
	_, err := os.Stat(r.state("ready"))
	return err == nil
}

func (r *Repo) uninstall() error {
	r.ask(Request{Kind: "stop"})
	for _, name := range hookNames {
		p := filepath.Join(r.Common, "hooks", name)
		if !isOurs(p) {
			continue
		}
		if err := os.Remove(p); err != nil {
			return err
		}
		if err := os.Rename(p+prevSuffix, p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	r.git("config", "--local", "--remove-section", "is-human") // fails if there is none
	if r.config("alias.is-human") == gitAlias {
		r.git("config", "--local", "--unset", "alias.is-human")
	}
	if sharedProgram { // elsewhere it is in the folder below
		fileutil.Retry(func() error { return os.Remove(r.logPath()) })
	}
	if err := os.RemoveAll(r.state()); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(r.Common, "is-human"))
}
