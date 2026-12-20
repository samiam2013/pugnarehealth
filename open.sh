#!/bin/bash
# Build the site locally and open it in a browser (macOS only).
#
# Usage: ./open.sh [--check]
#   --check   also run the live FDA label check (slower; needs network)

set -euo pipefail

usage() { echo "Usage: $0 [--check]"; }

skip_flag="-skip-update-check"
for arg in "$@"; do
  case "$arg" in
    --check) skip_flag="" ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $arg" >&2; usage >&2; exit 2 ;;
  esac
done

if [[ "$(uname)" != "Darwin" ]]; then
  echo "This script is only for macOS" >&2
  exit 1
fi

if ! command -v go >/dev/null 2>&1; then
  echo "Go is not installed or not on PATH" >&2
  exit 1
fi

# Work from the repo root no matter where the script is called from
repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$repo_dir"

# Build to a fresh binary so a failed build never runs a stale one
bin="$(mktemp -t pugnarehealth)"
trap 'rm -f "$bin"' EXIT

echo "building..."
go build -o "$bin" . || { echo "Build failed" >&2; exit 1; }

# shellcheck disable=SC2086 # skip_flag is intentionally empty or one word
"$bin" $skip_flag || { echo "Render failed" >&2; exit 1; }

page="$repo_dir/public/index.html"
if [[ ! -s "$page" ]]; then
  echo "Expected $page to exist after rendering" >&2
  exit 1
fi

# `open` hands the file to a running browser (or starts one) in the background,
# instead of attaching the browser's own log output to this terminal.
if open -Ra Firefox 2>/dev/null; then
  echo "opening $page in Firefox"
  open -a Firefox "$page"
else
  echo "Firefox not found; opening $page in the default browser"
  open "$page"
fi
