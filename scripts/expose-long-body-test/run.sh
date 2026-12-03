#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# Long response bodies through a forwarded port, on the real Worker (wrangler
# dev, local, in Docker) with a real `reminal expose`: a 100 MB file arrives
# whole, fast or slow, with or without its length; one its app cuts short
# fails for the visitor instead of ending as if it were complete; and an agent
# or a Worker from before still works with the other's newer half.
#   run.sh [OLD_REF] [-- docker run options]
#     OLD_REF: the tree from before (default public/main when there is such a
#     remote, else origin/main). OLD_TREE=<dir>: use (and keep) that directory
#     for it instead of a temporary one.
#   e.g. run.sh -- --cpus 2 --memory 1g
set -e
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
NAME=${NAME:-reminal-expose-long-body-test}
REF=""
[ $# -gt 0 ] && [ "$1" != "--" ] && { REF=$1; shift; }
[ "${1:-}" = "--" ] && shift
if [ -z "$REF" ]; then
  REF=origin/main
  ! git -C "$ROOT" rev-parse -q --verify public/main >/dev/null || REF=public/main
fi
if [ -n "${OLD_TREE:-}" ]; then
  OLD=$OLD_TREE
else
  OLD=$(mktemp -d)
  trap 'rm -rf "$OLD"' EXIT
fi
echo "the tree from before: $REF"
git -C "$ROOT" archive "$REF" | tar x -C "$OLD"
docker build -q -t "$NAME" --build-context old="$OLD" -f "$ROOT/scripts/expose-long-body-test/Dockerfile" "$ROOT" >/dev/null
docker run --rm --name "$NAME" "$@" "$NAME"
