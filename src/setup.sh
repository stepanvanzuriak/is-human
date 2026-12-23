#!/bin/sh
# Sets up is-human in this clone: https://github.com/stepanvanzuriak/is-human
# It estimates how much of the code was typed by a person. Everything it
# installs goes into .git. To undo it, run: git is-human uninstall
#
# Usage: ./.is-human/setup [--local | --yes]
# Made by "is-human connect setup-script"; run that again to update it.
set -eu

version=@VERSION@
# SHA-256 of each download
checksums='@CHECKSUMS@'

[ -z "${CI:-}" ] || exit 0 # nobody types code there
cd "$(dirname "$0")/.."
git_dir=$(git rev-parse --git-common-dir 2>/dev/null) || exit 0 # not a clone

if [ "$("$git_dir/is-human/bin/is-human" version 2>/dev/null)" = "$version" ]; then
  exit 0
fi

fail() {
  echo "is-human setup: $1" >&2
  exit 1
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ -z "$checksums" ]; then
  command -v go >/dev/null || fail "Go is needed: https://go.dev/dl"
  GOBIN=$tmp go install "github.com/stepanvanzuriak/is-human@$version"
else
  case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) fail "there is no build for $(uname -m)" ;;
  esac
  name=is-human_$(uname -s | tr '[:upper:]' '[:lower:]')_$arch
  want=$(printf '%s\n' "$checksums" | awk -v name="$name" '$2 == name { print $1 }')
  [ -n "$want" ] || fail "there is no build for $name"
  curl -fsSL -o "$tmp/is-human" "https://github.com/stepanvanzuriak/is-human/releases/download/$version/$name" ||
    fail "the download failed"
  if command -v sha256sum >/dev/null; then
    got=$(sha256sum "$tmp/is-human")
  else
    got=$(shasum -a 256 "$tmp/is-human")
  fi
  [ "${got%% *}" = "$want" ] || fail "the download does not match its checksum"
  chmod +x "$tmp/is-human"
fi

"$tmp/is-human" init "$@"
