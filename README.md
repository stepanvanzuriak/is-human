# is-human

[![CI](https://github.com/stepanvanzuriak/is-human/actions/workflows/ci.yml/badge.svg)](https://github.com/stepanvanzuriak/is-human/actions/workflows/ci.yml)

[![How this code was written](https://github.com/stepanvanzuriak/is-human/raw/is-human-report/badge.svg)](https://github.com/stepanvanzuriak/is-human/actions/workflows/is-human.yml)

Estimates how much of each commit was typed by a person. It works with any
language, and adds files to your project only for the options you choose.

    go install github.com/stepanvanzuriak/is-human@latest
    cd your-repo
    is-human init

This needs Go 1.26 or later, and `$(go env GOPATH)/bin` on your `PATH`.

The first `init` also offers to connect the editors and coding agents it finds.
From then on, each commit prints a line like this:

    is-human: typed  64%  inserted  10%  agent  22%  unknown   4%

## Commands

    is-human init                 # track this repository, connect your tools
    is-human init --yes           # the same, without questions
    is-human init --local         # only track; connect nothing
    is-human report               # per commit; or --by author, --by file
    is-human report main..feature # any git log arguments
    is-human report --setup       # show reports on GitHub
    is-human share on|off         # include your commits in those reports
    is-human mark agent [commit]  # an agent wrote its unknown and inserted lines
    is-human mark agent --all ... # and its typed lines too
    is-human record               # add commits made before init, as unknown
    is-human status               # what is tracked and connected
    is-human connect              # change which tools are connected
    is-human uninstall            # choose what to remove

## How it works

Evidence comes from three places, best first:

1. **Coding agents** report the files they edit, and when they ran a shell
   command. Anything that changed meanwhile is theirs, unless an editor saw you
   type it.
2. **Editors** report which lines were typed and which appeared in one go.
3. **Speed** covers everything else: a background watcher notices how fast
   files change.

| Label | Meaning |
|---|---|
| typed | an editor saw it typed, or it appeared at typing speed |
| inserted | an editor saw it pasted or completed, it was too fast to type, or a large change hit three or more files at once |
| agent | a coding agent reported writing it |
| moved | existing code cut from one place and put in another |
| unknown | not seen, came from Git, or the evidence is inconclusive |

The labels of the lines a commit adds are stored in Git notes
(`refs/notes/is-human`), which stay local unless you turn on sharing. Whitespace
is ignored, and blank lines, lock files and minified files are not counted. The
speed limits are at the top of `src/track.go`.

### What it changes

| Where | What |
|---|---|
| `.git/hooks` | hooks; any you already have still run first |
| `.git/is-human` | the program and the watcher's data, including text of edited files |
| `~/.local/share/is-human` | a copy of the program for your tools to call, and a list of tracked repositories |
| Tools you connect | see below |

On Windows, the program and the watcher's log are in `%LocalAppData%\is-human`
instead, so that you can rename or delete a repository while it is watched.

## Using it across a project

Git never runs anything from a fresh clone, so each person has to set up
is-human once. Two things make that easy:

    is-human connect setup-script

This adds `.is-human/setup`. Commit it, and others join by running
`./.is-human/setup` after cloning. It downloads a fixed version, checks it, and
runs `init`. In a Node project, `"prepare": "./.is-human/setup --local"` in
`package.json` runs it on `npm install`. On Windows, run it in Git Bash. After that, `git is-human` works in the
clone even if the program is not on the `PATH`.

    is-human report --setup       # choose "Require data"

This adds a check that fails when a pull request has commits without data, and a
section in `CONTRIBUTING.md` that explains how to join. It looks only at whether
there is data, never at how much an agent wrote. Bots and commits made on
github.com are let through. Contributors still choose to share their results.

## Reports on GitHub

    is-human report --setup

This asks what to show, then writes the files for you to review and commit:

- **Pull request comment**: a table of typed, inserted and agent lines per file,
  updated on every push. It is also in the workflow's summary.
- **README badge**: a small graph of how the project was written.
- **Report page**: totals by month and file, kept in a branch named
  `is-human-report`.

Run it again to change or remove them. In scripts, use
`is-human report --github pr,badge,page,policy` (or `none`).

Reports need your results, so setup turns on sharing for your clone. `git push`
to GitHub then also sends the line totals and file names of the commits you
push. It never sends code, or anything about unpushed commits. Everyone else
decides for their own clone, with `is-human share on`; `init` asks them.

- Squash and rebase merges keep their results if the badge or page is set up.
- GitHub does not let workflows comment on pull requests from forks. Those
  reports appear only in the workflow's summary.
- The numbers come from each person's computer and can be faked, so do not use
  them to decide what gets merged.

## Tools

| Tool | Changes | Notes |
|---|---|---|
| Claude Code | hooks in the project's `.claude/settings.json` | |
| Codex | hooks in the project's `.codex/hooks.json` | everyone runs `/hooks` in Codex once to approve them |
| Vim 9 | a plugin in `~/.vim/pack/is-human`, and `~/vimfiles` on Windows | restart open Vims |
| New clones | Git's `init.templateDir` | optional; tracks your future clones without `init` |
| Setup script | `.is-human/setup` in the project | optional; see above |

Commit the project files to set them up for everyone. They do nothing for people
who have not run `init`.

### VS Code

There is no VS Code integration yet, but speed tracking works well with
auto-save. Add this to your VS Code settings:

```json
"files.autoSave": "afterDelay"
```

The watcher then sees many small changes instead of one big one. A short paste
or an accepted suggestion after a pause still looks `typed`.

### Adding a tool

Implement `Adapter` in `src/adapters` and add it to `All`. A coding agent also
implements `Agent`, which turns its hook input into file names. An editor plugin
asks `is-human editor-path <file>` where to write, then leaves a small JSON file
there on each save; `src/adapters/vim/is_human.vim` is a complete example.

## Limits

- This is an estimate and easy to fool. Do not use it to judge people.
- `inserted` does not say where the text came from: it can be your own snippet.
- "Save all" after a lot of typing in several files looks `inserted` unless your
  editor is connected.
- If you save a file while an agent's shell command runs, or in Codex while it
  waits for your approval, it counts as `agent` unless your editor is connected.
- What a command changes after moving to the background is judged by speed.
- Without a connected editor, save often or use auto-save: one big save after a long pause is
  `unknown`.
- Repositories that set `core.hooksPath` (such as Husky's) are not supported.
- Linux and Windows are tested on every change, macOS once a week. On Windows,
  the setup screens and the Vim plugin are not covered by tests. Git for Windows
  is required.

## Development

    go test ./...

Pushing a tag such as `v0.1.0` builds and publishes a release.

The tests create temporary repositories and home folders, and take about 25
seconds. The editor tests need Vim 9 and are skipped without it.

## License

[MIT](LICENSE)
