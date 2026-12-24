package ishuman

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestGuideIsReversible(t *testing.T) {
	for _, before := range []string{"", "# Contributing\n\nBe nice.\n", "Hello\n\n## Tests\n\nRun them.\n"} {
		with := placeGuide(before, true)
		if strings.Count(with, guideStart) != 1 || placeGuide(with, true) != with {
			t.Errorf("bad guide: %q", with)
		}
		if after := placeGuide(with, false); after != before {
			t.Errorf("not restored: %q became %q", before, after)
		}
	}
}

func TestChecksumFormatIsStrict(t *testing.T) {
	good := strings.Repeat("a", 64) + "  is-human_linux_amd64"
	if !checksumLine.MatchString(good) || !checksumLine.MatchString(good+".exe") || checksumLine.MatchString(good+"'; rm -rf ~; '") {
		t.Error("checksum format")
	}
}

// release makes a download that the setup script accepts, and a curl that
// serves it instead of GitHub.
func release(t *testing.T, s *sandbox) (sums, log, curlDir string) {
	dir := t.TempDir()
	build := filepath.Join(dir, "build"+exeSuffix)
	cmd := exec.Command("go", "build", "-ldflags", "-X github.com/stepanvanzuriak/is-human/src.version=v9.9.9", "-o", build, "..")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	data, err := os.ReadFile(build)
	if err != nil {
		t.Fatal(err)
	}
	name := "is-human_" + runtime.GOOS + "_" + runtime.GOARCH + exeSuffix
	log = filepath.Join(dir, "log")
	curl := fmt.Sprintf("#!/bin/sh\n[ \"$1 $2\" = '-fsSL -o' ] || exit 2\necho \"$4\" >> '%s'\ncp '%s' \"$3\"\n", filepath.ToSlash(log), filepath.ToSlash(build))
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte(curl), 0o755); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x  %s", sha256.Sum256(data), name), log, dir
}

func (s *sandbox) writeScript(version, sums string) {
	s.write(scriptPath, renderScript(version, sums))
	if err := os.Chmod(filepath.Join(s.dir, scriptPath), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func TestSetupScriptInstallsOnce(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, nil)
	s.run(testBin, "uninstall", "--local")
	sums, log, curlDir := release(t, s)
	// The PATH is changed by sh, as Git's sh for Windows puts its own curl first.
	s.extra = append(s.extra, "CURL_DIR="+filepath.ToSlash(curlDir))
	script := []string{"-c", `PATH="$(cd "$CURL_DIR" && pwd):$PATH"; export PATH; exec sh "$@"`, "sh", scriptPath}

	s.writeScript("v9.9.9", strings.Replace(sums, sums[:4], "0000", 1))
	cmd := exec.Command("sh", script...)
	cmd.Dir, cmd.Env = s.dir, s.env()
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "does not match its checksum") || s.r.installed() {
		t.Fatalf("a changed download was accepted: %s", out)
	}

	s.writeScript("v9.9.9", sums)
	s.extra = append(s.extra, "CI=true")
	s.run("sh", append(script, "--local")...)
	if s.r.installed() {
		t.Error("installed in CI")
	}
	s.extra = s.extra[:len(s.extra)-1]

	s.run("sh", append(script, "--local")...)
	s.run("sh", append(script, "--local")...)
	urls, _ := os.ReadFile(log)
	if want := releases + "v9.9.9/is-human_" + runtime.GOOS + "_" + runtime.GOARCH + exeSuffix; strings.Count(string(urls), want+"\n") != 2 {
		t.Errorf("downloads:\n%s", urls) // the refused one, and one more
	}
	if out := s.run("git", "is-human", "version"); out != "v9.9.9\n" {
		t.Errorf("git is-human: %q", out)
	}
	s.run("git", "is-human", "uninstall", "--local")
	if s.r.config("alias.is-human") != "" {
		t.Error("alias left behind")
	}
}

func TestPolicyFromFailingCheckToPassing(t *testing.T) {
	t.Parallel()
	linuxRunner(t)
	dev, _ := remote(t)
	dev.run(testBin, "report", "--github", "pr,policy")
	for _, f := range []string{"CONTRIBUTING.md", scriptPath, workflowPath} {
		if !dev.hasFile(f) {
			t.Errorf("no %s", f)
		}
	}
	sums, _, curlDir := release(t, dev)
	dev.extra = append(dev.extra, "PATH="+curlDir+":"+os.Getenv("PATH"))
	dev.writeScript("v9.9.9", sums)
	dev.run("git", "add", ".")
	dev.run("git", "commit", "-qm", "policy")
	dev.run("git", "push", "-q", "-u", "origin", "main")

	// Somebody contributes without knowing about is-human.
	c := &sandbox{t: t, dir: filepath.Join(t.TempDir(), "c"), home: dev.home, extra: dev.extra}
	dev.run("git", "clone", "-q", "git@github.com:o/r.git", c.dir)
	c.run("git", "checkout", "-q", "-b", "topic")
	c.write("new.txt", block("new", 5))
	c.run("git", "add", ".")
	c.run("git", "commit", "-qm", "contribution")
	c.run("git", "push", "-q", "origin", "topic")

	check := func() (string, error) {
		dev.run("git", "fetch", "-q", "origin")
		cmd := exec.Command(testBin, "ci", "check", "origin/main", "origin/topic", "o/r")
		cmd.Dir, cmd.Env = dev.dir, dev.env()
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := check()
	if err == nil || !strings.Contains(out, "contribution") || !strings.Contains(out, "./"+scriptPath) {
		t.Fatalf("the check should explain what to do: %v %s", err, out)
	}

	// They do exactly what it says.
	c.run("./"+scriptPath, "--local")
	c.run("git", "is-human", "share", "on")
	c.run("git", "is-human", "record", "origin/main..HEAD")
	c.run("git", "push", "-q", "origin", "topic")
	if out, err := check(); err != nil {
		t.Errorf("still failing: %s", out)
	}
	c.run("git", "is-human", "uninstall", "--local")

	// Bots and edits on github.com are let through.
	dev.run("git", "checkout", "-q", "-b", "bot", "main")
	dev.run("git", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "--author", "dependabot[bot] <b@x>", "-m", "bump")
	dev.run(testBin, "ci", "check", "origin/main", "HEAD", "o/r")

	dev.run("git", "checkout", "-q", "main")
	dev.run(testBin, "report", "--github", "none")
	if dev.hasFile("CONTRIBUTING.md") || dev.hasFile(workflowPath) {
		t.Error("policy left behind")
	}
}
