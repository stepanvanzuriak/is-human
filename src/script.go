package ishuman

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"github.com/stepanvanzuriak/is-human/src/adapters"
	"github.com/stepanvanzuriak/is-human/src/fileutil"
)

const (
	scriptPath       = ".is-human/setup"
	scriptMark       = "# Sets up is-human in this clone"
	scriptAttributes = "setup text eol=lf\n"
	releases         = "https://github.com/stepanvanzuriak/is-human/releases/download/"
)

//go:embed setup.sh
var scriptText string

// version is set by the release build.
var version = ""

var releaseVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// released returns the version of an official build, or "".
func released() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && releaseVersion.MatchString(info.Main.Version) {
		return info.Main.Version
	}
	return ""
}

// setupScript is an adapter for people: a committed script that lets others
// join the project with one command.
type setupScript struct{ root string }

func (s setupScript) path() string { return filepath.Join(s.root, scriptPath) }

func (s setupScript) attributes() string {
	return filepath.Join(filepath.Dir(s.path()), ".gitattributes")
}

func (s setupScript) Info() adapters.Info {
	return adapters.Info{ID: "setup-script", Name: "Setup script", Gain: "lets others join with one command",
		File: s.path(), Optional: true, Project: true, Pinned: true,
		Note: "After cloning, others run: ./" + scriptPath}
}

func (s setupScript) Detect() bool { return true }

func (s setupScript) Connected() bool {
	data, err := os.ReadFile(s.path())
	return err == nil && strings.Contains(string(data), scriptMark)
}

func (s setupScript) Connect(string) error {
	if _, err := os.Stat(s.path()); err == nil && !s.Connected() {
		return fmt.Errorf("%s was not made by is-human, so it was left alone", scriptPath)
	}
	v, sums := released(), ""
	if v == "" {
		v = "latest" // a development build: install with Go, which checks what it downloads
	} else {
		var err error
		if sums, err = fetchChecksums(v); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(s.path()), 0o755); err != nil {
		return err
	}
	// Git may otherwise give it Windows line endings, which sh cannot read.
	if err := fileutil.WriteAtomic(s.attributes(), []byte(scriptAttributes), 0o644); err != nil {
		return err
	}
	return fileutil.WriteAtomic(s.path(), []byte(renderScript(v, sums)), 0o755)
}

func renderScript(version, checksums string) string {
	return strings.NewReplacer("@VERSION@", version, "@CHECKSUMS@", checksums).Replace(scriptText)
}

var checksumLine = regexp.MustCompile(`^[0-9a-f]{64}  is-human_[a-z0-9]+_[a-z0-9]+(\.exe)?$`)

func fetchChecksums(v string) (string, error) {
	client := http.Client{Timeout: 20 * time.Second}
	resp, err := client.Get(releases + v + "/checksums.txt")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("no checksums for %s: %s", v, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(data))
	for _, line := range strings.Split(text, "\n") {
		if !checksumLine.MatchString(line) { // this goes into a shell script
			return "", errors.New("the release's checksums have an unexpected format")
		}
	}
	return text, nil
}

func (s setupScript) Disconnect() error {
	if !s.Connected() {
		return nil
	}
	if err := os.Remove(s.path()); err != nil {
		return err
	}
	if data, err := os.ReadFile(s.attributes()); err == nil && string(data) == scriptAttributes {
		os.Remove(s.attributes())
	}
	os.Remove(filepath.Dir(s.path())) // only if that left it empty
	return nil
}

// npmHint suggests running the script on npm install, as Husky does.
func (r *Repo) npmHint() string {
	data, err := os.ReadFile(filepath.Join(r.Root, "package.json"))
	if err != nil || strings.Contains(string(data), scriptPath) {
		return ""
	}
	return `To run it on npm install, add this to "scripts" in package.json: "prepare": "./` + scriptPath + ` --local"`
}
