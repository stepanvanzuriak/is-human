# is-human

[![CI](https://github.com/stepanvanzuriak/is-human/actions/workflows/ci.yml/badge.svg)](https://github.com/stepanvanzuriak/is-human/actions/workflows/ci.yml)
[![typed by a person](https://github.com/stepanvanzuriak/is-human/raw/is-human-report/badge.svg)](https://github.com/stepanvanzuriak/is-human/actions/workflows/is-human.yml)

Estimates how much of each commit was typed by a person. It works with any
language and adds no files to your project.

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
    is-human init --local         # change nothing outside this repository
    is-human report               # per commit; or --by author, --by file
    is-human report main..feature # any git log arguments
    is-human report --setup       # show reports on GitHub
    is-human share on|off         # include your commits in those reports
    is-human mark agent [commit]  # an agent wrote its unknown and inserted lines
    is-human status               # what is tracked and connected
    is-human connect              # change which tools are connected
    is-human uninstall            # choose what to remove

## How it works

Evidence comes from three places, best first:

1. **Coding agents** report the files they edit.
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

## Reports on GitHub

    is-human report --setup

This asks what to show, then writes the files for you to review and commit:

- **Pull request comment**: a table of typed, inserted and agent lines per file,
  updated on every push. It is also in the workflow's summary.
- **README badge**: the share of typed lines in the project.
- **Report page**: totals by month and file, kept in a branch named
  `is-human-report`.

Run it again to change or remove them. In scripts, use
`is-human report --github pr,badge,page` (or `none`).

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
| Claude Code | a hook in `~/.claude/settings.json` | |
| Codex | a hook in `~/.codex/hooks.json` | run `/hooks` in Codex once to approve it |
| Vim 9 | a plugin in `~/.vim/pack/is-human` | restart open Vims |
| New clones | Git's `init.templateDir` | optional; tracks future clones without `init` |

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
- Files an agent changes through shell commands are judged by speed, not marked
  `agent`.
- Without a connected editor, save often or use auto-save: one big save after a long pause is
  `unknown`.
- Repositories that set `core.hooksPath` (such as Husky's) are not supported.
- Linux is tested. macOS should work but is untested. Windows is not supported.

## Development

    go test ./...

The tests create temporary repositories and home folders, and take about 25
seconds. The editor tests need Vim 9 and are skipped without it.

## License

[MIT](LICENSE)
