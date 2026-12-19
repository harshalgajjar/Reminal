#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# No workflow runs the whole of internal/client in one go test: it runs in
# shards (scripts/ci/shard.sh), each with go's 10 m a package to itself.
# The whole package under -race took 511-575 s on GitHub's runners in
# December 2026, so a run on a slower runner was cut off at 10 m
# ("panic: test timed out"), naming whichever test happened to be running
# and the drain goroutines earlier tests leave behind, never a hang.
#
# A go test line in a step of the root module (no working-directory) that
# names ./... or ./internal/client and no -run of its own is a whole-package
# run, and fails here. A -run (the shard's pattern, or a handful of tests)
# keeps it a part, and so does a package list with internal/client taken
# out (go list ./... | grep -vx 'reminal/internal/client').
#
#   sh scripts/ci/client-sharded.test.sh [WORKFLOW...]   (default: ci.yml, release.yml)
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT=$(CDPATH= cd -- "$DIR/../.." && pwd)
[ $# -gt 0 ] || set -- "$ROOT/.github/workflows/ci.yml" "$ROOT/.github/workflows/release.yml"
fail=0
for wf in "$@"; do
  bad=$(awk '
    /^[[:space:]]*-[[:space:]]+(name|uses|run):/ { wd = "" }
    /^[[:space:]]*working-directory:/ { wd = $2 }
    /^[[:space:]]*#/ { next }
    /go test/ && wd == "" && !/-run[[:space:]=]/ && !/grep -vx .reminal\/internal\/client/ && (/\.\/\.\.\./ || /\.\/internal\/client([[:space:]\/]|$)/) { print FILENAME ":" NR ": " $0 }
  ' "$wf")
  if [ -n "$bad" ]; then
    printf 'FAIL %s runs the whole of internal/client in one go test (shard it: scripts/ci/shard.sh):\n%s\n' "$(basename "$wf")" "$bad"
    fail=1
  else
    echo "ok   $(basename "$wf"): internal/client only in parts"
  fi
done
exit $fail
