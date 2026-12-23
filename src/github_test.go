package ishuman

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGithubSlug(t *testing.T) {
	for url, want := range map[string]string{
		"git@github.com:o/r.git":           "o/r",
		"https://github.com/o/r.js":        "o/r.js",
		"https://token@github.com/o/r.git": "o/r",
		"ssh://git@github.com/o/r":         "o/r",
		"https://gitlab.com/o/r":           "",
		"https://evil.com/github.com/o/r":  "",
	} {
		if got := githubSlug(url); got != want {
			t.Errorf("%s: %q, want %q", url, got, want)
		}
	}
}

func TestBadgePlacementIsReversible(t *testing.T) {
	badge := badgeLine("o/r", true)
	for _, before := range []string{
		"# Title\n\nText\n",
		"# Title\r\n\r\nText\r\n",
		"# Title\n\n[![CI](x)](y)\n\nText\n",
		"# Title\n",
	} {
		with := placeBadge(before, badge)
		if strings.Count(with, badge) != 1 || placeBadge(with, badge) != with {
			t.Errorf("bad placement: %q", with)
		}
		if after := placeBadge(with, ""); after != before {
			t.Errorf("not restored: %q became %q", before, after)
		}
	}
}

func TestBadgeIsKeptOutOfTheFirstParagraph(t *testing.T) {
	badge := badgeLine("o/r", false)
	with := placeBadge("# Title\nText\n", badge)
	if with != "# Title\n\n"+badge+"\n\nText\n" {
		t.Errorf("got %q", with)
	}
	if after := placeBadge(with, ""); after != "# Title\n\nText\n" { // one blank line may stay
		t.Errorf("got %q", after)
	}
}

func TestUntrustedNamesStayInTheirCell(t *testing.T) {
	if got := code("a|b`<img>\n@x"); got != "`a\\|b?<img>?@x`" {
		t.Errorf("got %s", got)
	}
	if err := xml.Unmarshal([]byte(badgeSVG(Counts{Typed: 2, Agent: 1})), new(any)); err != nil && err.Error() != "unknown type interface {}" {
		t.Error(err)
	}
}

// remote sets up a tracked repository whose GitHub address leads to a local one.
func remote(t *testing.T) (dev *sandbox, bare string) {
	bare = filepath.Join(t.TempDir(), "hub.git")
	dev = newSandbox(t, func(s *sandbox) {
		s.write("README.md", "# Demo\n\nHello\n")
		s.run("git", "add", ".")
		s.run("git", "commit", "-qm", "readme")
		s.run("git", "init", "-q", "--bare", "-b", "main", bare)
		s.run("git", "config", "--global", "url."+bare+".insteadOf", "git@github.com:o/r.git")
		s.run("git", "remote", "add", "origin", "git@github.com:o/r.git")
	})
	return dev, bare
}

func TestNothingIsSharedByDefault(t *testing.T) {
	t.Parallel()
	dev, bare := remote(t)
	dev.run("git", "push", "-q", "origin", "main")
	if refs := dev.run("git", "ls-remote", bare); strings.Contains(refs, "notes") {
		t.Errorf("notes were pushed:\n%s", refs)
	}
}

func TestReportSetupChecklist(t *testing.T) {
	t.Parallel()
	dev, _ := remote(t)
	c := dev.terminal(testBin, "report", "--setup")
	c.waitText("Where should reports appear?")
	c.keys("\r")
	c.waitText("Report page")
	c.keys("j \r") // everything but the badge
	c.wait()
	if got := strings.Join(readWorkflow(dev.r), " "); got != "pr page" {
		t.Errorf("parts %q\n%q", got, c.screen())
	}
	if dev.r.config("is-human.share") != "true" {
		t.Error("sharing is off")
	}

	dev.run(testBin, "report", "--github", "pr,badge,page")
	if data, _ := os.ReadFile(filepath.Join(dev.dir, "README.md")); !strings.Contains(string(data), "https://github.com/o/r/raw/is-human-report/badge.svg") {
		t.Errorf("no badge: %s", data)
	}
	dev.run(testBin, "report", "--github", "none")
	if st := dev.run("git", "status", "--porcelain"); st != "" {
		t.Errorf("left behind: %s", st)
	}
}

func TestReportsFromPushToPublishedPage(t *testing.T) {
	t.Parallel()
	dev, bare := remote(t)
	dev.run(testBin, "report", "--github", "pr,badge,page")
	dev.run("git", "add", ".")
	dev.run("git", "commit", "-qm", "reports")
	dev.run("git", "push", "-q", "-u", "origin", "main")

	// Unpushed work must stay private.
	dev.run("git", "checkout", "-q", "-b", "secret")
	dev.write("secret_plan.txt", block("secret", 5))
	dev.run("git", "add", ".")
	dev.run("git", "commit", "-qm", "secret")
	dev.run("git", "checkout", "-q", "-b", "feature", "main")
	dev.write("one.txt", block("one", 20))
	dev.run("git", "add", ".")
	dev.run("git", "commit", "-qm", "one")
	dev.write("two.txt", block("two", 10))
	dev.run("git", "add", ".")
	dev.run("git", "commit", "-qm", "two")
	dev.run("git", "push", "-q", "origin", "feature")
	head := strings.TrimSpace(dev.run("git", "rev-parse", "HEAD"))
	// A correction made after the push goes out with the next one.
	dev.run(testBin, "mark", "agent", "HEAD")
	dev.run("git", "push", "-q", "origin", "feature:refs/heads/again")
	dev.run("git", "--git-dir", bare, "update-ref", "refs/pull/7/head", head)

	// The workflow's side: a fresh checkout without hooks.
	ci := &sandbox{t: t, dir: filepath.Join(t.TempDir(), "ci"), home: dev.home}
	dev.run("git", "clone", "-q", "git@github.com:o/r.git", ci.dir)
	ci.extra = []string{"GITHUB_ACTIONS=true", "GITHUB_REPOSITORY=o/r"}
	report := ci.run(testBin, "ci", "pr", "origin/main", head, "o/r")
	if !strings.HasPrefix(report, commentMarker) || !strings.Contains(report, "| **All files** | 30 | – | 67% | 33% |") || strings.Contains(report, "no data") {
		t.Errorf("report:\n%s", report)
	}
	for _, name := range strings.Fields(ci.run("git", "for-each-ref", "--format=%(refname)", sharedPrefix)) {
		if text := ci.run("git", "log", "-p", "--format=%an %ae", name); strings.Contains(text, "secret_plan") || strings.Contains(text, "t@example.com") {
			t.Errorf("private details were shared:\n%s", text)
		}
	}

	// GitHub squashes the pull request into a new commit.
	ci.run("git", "merge", "-q", "--squash", "origin/feature")
	ci.run("git", "commit", "-qm", "feature (#7)")
	ci.run("git", "push", "-q", "origin", "main")
	squash := strings.TrimSpace(ci.run("git", "rev-parse", "HEAD"))
	bin := t.TempDir()
	fake := fmt.Sprintf("#!/bin/sh\ncase \"$2\" in\n*%s/pulls) echo '[{\"number\":7,\"merged_at\":\"x\",\"merge_commit_sha\":\"%s\",\"head\":{\"sha\":\"%s\",\"repo\":{\"full_name\":\"o/r\"}}}]' ;;\n*) echo '[]' ;;\nesac\n", squash, squash, head)
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	ci.extra = append(ci.extra, "PATH="+bin+":"+os.Getenv("PATH"))
	for range 2 { // the second run must replace the first one's branch
		ci.run(testBin, "ci", "publish", "badge", "page")
	}
	page := ci.run("git", "--git-dir", bare, "show", reportBranch+":README.md")
	if !strings.Contains(page, "`one.txt` | 20 |") || !strings.Contains(page, "`two.txt` | 10 |") {
		t.Errorf("page:\n%s", page)
	}
	if svg := ci.run("git", "--git-dir", bare, "show", reportBranch+":badge.svg"); !strings.Contains(svg, "typed by a person: ") || strings.Contains(svg, "no data") {
		t.Errorf("badge:\n%s", svg)
	}
	t.Logf("%s\n%s", report, page)
}

func TestReportBranchOfSomeoneElseIsKept(t *testing.T) {
	t.Parallel()
	dev, _ := remote(t)
	dev.run("git", "push", "-q", "origin", "main", "main:refs/heads/"+reportBranch)
	if err := dev.r.pushReport(map[string]string{"x": "y"}); err == nil {
		t.Error("overwrote a branch that is not ours")
	}
}
