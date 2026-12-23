package ishuman

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

// Shared notes live apart from local ones, with one ref per clone, so that
// people never overwrite each other's and unpushed work is never sent.
const sharedPrefix = "refs/notes/is-human-shared/"

var githubURL = regexp.MustCompile(`^(?:https://(?:[^/@]+@)?github\.com/|git@github\.com:|ssh://git@github\.com/)([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)

// githubSlug returns "owner/name" for a GitHub URL, or "".
func githubSlug(url string) string {
	if m := githubURL.FindStringSubmatch(url); m != nil {
		return m[1]
	}
	return ""
}

func (r *Repo) config(key string) string {
	out, _ := r.git("config", "--get", key)
	return strings.TrimSpace(string(out))
}

func (r *Repo) setSharing(on bool) error {
	_, err := r.git("config", "--local", "is-human.share", fmt.Sprint(on))
	return err
}

// resend makes the next push include results of commits pushed before.
func (r *Repo) resend() error {
	_, err := r.git("config", "--local", "is-human.resend", "true")
	return err
}

func cmdShare(args []string) error {
	r, err := findRepo(".")
	if err != nil {
		return err
	}
	switch {
	case len(args) == 0:
		if r.config("is-human.share") == "true" {
			fmt.Println("Sharing is on: git push to GitHub also sends line totals and file names for the pushed commits.")
		} else {
			fmt.Println("Sharing is off: results stay on this computer.")
		}
		return nil
	case len(args) == 1 && (args[0] == "on" || args[0] == "off"):
		if args[0] == "on" && !r.installed() {
			return errors.New("this repository is not tracked yet; run: is-human init")
		}
		if err := r.setSharing(args[0] == "on"); err != nil {
			return err
		}
		if args[0] == "on" {
			if err := r.resend(); err != nil {
				return err
			}
		}
		done("Sharing is %s", args[0])
		return nil
	}
	return errors.New("usage: is-human share [on|off]")
}

// share sends the notes of the commits being pushed, from the pre-push hook.
func (r *Repo) share(remote, url string, in io.Reader) error {
	if r.config("is-human.share") != "true" {
		return nil
	}
	if u := r.config("remote." + remote + ".url"); u != "" {
		url = u
	}
	if githubSlug(url) == "" {
		return nil
	}
	id := r.config("is-human.shareId")
	if id == "" {
		b := make([]byte, 6)
		rand.Read(b)
		id = hex.EncodeToString(b)
		if _, err := r.git("config", "--local", "is-human.shareId", id); err != nil {
			return err
		}
	}
	ref := sharedPrefix + id
	local, err := r.noteBlobs(notesRef)
	if err != nil {
		return err
	}
	sent, err := r.noteBlobs(ref)
	if err != nil {
		return err
	}
	send := map[string]string{}
	for c := range sent { // results corrected since, for example by "mark agent"
		if blob, ok := local[c]; ok && blob != sent[c] {
			send[c] = blob
		}
	}
	// Also look at commits pushed earlier, if they may have gained data since.
	resend := r.config("is-human.resend") == "true"
	if resend {
		out, err := r.git("rev-list", "--remotes="+remote)
		if err != nil {
			return err
		}
		for _, c := range strings.Fields(string(out)) {
			if blob, ok := local[c]; ok && sent[c] != blob {
				send[c] = blob
			}
		}
	}
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		f := strings.Fields(sc.Text()) // local ref, local sha, remote ref, remote sha
		if len(f) != 4 || strings.Trim(f[1], "0") == "" {
			continue
		}
		args := []string{"rev-list", f[1]}
		if len(sent) > 0 { // the first time, include history that is already there
			args = append(args, "--not", "--remotes="+remote)
		}
		out, err := r.git(args...)
		if err != nil {
			return err
		}
		for _, c := range strings.Fields(string(out)) {
			if blob, ok := local[c]; ok && sent[c] != blob {
				send[c] = blob
			}
		}
	}
	if len(send) > 0 {
		if err := r.writeNotes(ref, send); err != nil {
			return err
		}
	}
	if len(send) == 0 && r.config("is-human.unsent") != "true" {
		return nil
	}
	// Remember a failed push so that the next one tries again.
	if _, err := r.git("push", "--quiet", "--no-verify", remote, "+"+ref+":"+ref); err != nil {
		r.git("config", "--local", "is-human.unsent", "true")
		return fmt.Errorf("your push continues, but sharing results failed: %w", err)
	}
	r.git("config", "--local", "--unset", "is-human.unsent")
	if resend {
		r.git("config", "--local", "--unset", "is-human.resend")
	}
	return nil
}

// noteBlobs maps each annotated commit to its note's blob.
func (r *Repo) noteBlobs(ref string) (map[string]string, error) {
	res := map[string]string{}
	if _, err := r.git("rev-parse", "--verify", "--quiet", ref); err != nil {
		return res, nil // no notes yet
	}
	out, err := r.git("notes", "--ref="+ref, "list")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			res[f[1]] = f[0]
		}
	}
	return res, nil
}

// writeNotes adds notes (commit to blob) in one step, without anyone's name.
func (r *Repo) writeNotes(ref string, notes map[string]string) error {
	var b bytes.Buffer
	fmt.Fprintf(&b, "commit %s\ncommitter is-human <is-human@localhost> %d +0000\ndata 0\n", ref, time.Now().Unix())
	if _, err := r.git("rev-parse", "--verify", "--quiet", ref); err == nil {
		fmt.Fprintf(&b, "from %s^0\n", ref)
	}
	for commit, blob := range notes {
		fmt.Fprintf(&b, "N %s %s\n", blob, commit)
	}
	b.WriteString("\ndone\n")
	_, err := gitIn(r.Root, &b, "fast-import", "--quiet", "--done")
	return err
}

// readShared reads every note under a ref prefix. The content comes from other
// people's machines, so anything malformed is dropped.
func (r *Repo) readShared(prefix string) (map[string]Note, error) {
	out, err := r.git("for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return nil, err
	}
	res := map[string]Note{}
	for _, ref := range strings.Fields(string(out)) {
		commits, err := r.noteBlobs(ref)
		if err != nil {
			return nil, err
		}
		var names []string
		for _, blob := range commits {
			names = append(names, blob)
		}
		blobs, err := r.blobs(names)
		if err != nil {
			return nil, err
		}
		for commit, blob := range commits {
			var n Note
			if json.Unmarshal(blobs[blob], &n) != nil || !n.valid() {
				continue
			}
			if old, ok := res[commit]; !ok || n.total().Unknown < old.total().Unknown {
				res[commit] = n
			}
		}
	}
	return res, nil
}

func (n Note) valid() bool {
	const most = 10_000_000
	for _, c := range n.Files {
		for _, v := range []int{c.Typed, c.Inserted, c.Agent, c.Moved, c.Unknown} {
			if v < 0 || v > most {
				return false
			}
		}
	}
	return n.Version == 1
}

// askToShare invites someone who joins a project that publishes reports.
func (r *Repo) askToShare(ask bool) error {
	if r.config("is-human.share") != "" || len(readWorkflow(r)) == 0 {
		return nil
	}
	if !ask || !interactive() {
		fmt.Println("This project publishes is-human reports. To include your commits, run: git is-human share on")
		return nil
	}
	items, ok, err := pick(picker{title: "This project publishes is-human reports. Include your commits?",
		hint:   "git push would also send line totals and file names, never code.",
		verb:   "choose",
		single: true,
		items:  []choice{{name: "Yes", detail: "share results for the commits I push"}, {name: "No", detail: "keep them on this computer"}}})
	if err != nil || !ok {
		return err
	}
	if err := r.setSharing(items[0].on); err != nil {
		return err
	}
	if err := r.resend(); err != nil {
		return err
	}
	if items[0].on {
		done("Sharing is on")
	}
	return nil
}

func inCI() bool { return os.Getenv("GITHUB_ACTIONS") == "true" }
