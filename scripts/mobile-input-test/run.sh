#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# What a phone's soft keyboard types reaches the host exactly once, end to
# end, in Docker only: this tree's reminal as relay and a bash session, a
# headless Chromium as an Android phone (Pixel 7, keyboard keys as keyCode
# 229 then the edit) and as an iPhone (its user agent, the same events, a
# shifted letter as a real keydown whose edit follows anyway), its leg to the
# relay through ../typing-stall-test/proxy.mjs. The host reads with
# `stty raw -echo; cat > file`: every case wants the file to be exactly the
# bytes typed. check.mjs lists the cases.
#   PLATFORMS  android,ios (default both)
#   CASES      default all (see check.mjs)
#   STALL/BURST/EVERY  a STALL ms busy page and BURST keys at once, every
#              EVERY keys (default 250, 3, 9)
#   MAXDROPS   socket closes a case at most (default 4)
#   SRC        the tree whose reminal (and page) is built (default this one):
#              SRC=<a checkout of an older ref> shows what that page does
# Nothing here touches the host's reminal.
#
#   scripts/mobile-input-test/run.sh
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
SRC=${SRC:-$ROOT}
NAME=${RIG_NAME:-reminal-mobile-input}
if [ -n "${OUT:-}" ]; then
  mkdir -p "$OUT"
else
  OUT=$(mktemp -d)
  trap '"$ROOT/scripts/rm-tmp.sh" "$OUT"' EXIT
fi
docker run --rm --name "$NAME-build" --cpus 2 -v "$SRC":/src:ro -v "$OUT":/out \
  -v "${GOCACHE_VOL:-reminal-gocache}":/root/.cache/go-build -v "${GOMOD_VOL:-reminal-gomod}":/go/pkg/mod \
  -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false golang:1.26-bookworm \
  sh -c 'mkdir -p /w && cp -r /src/. /w/ && cd /w && go build -o /out/reminal ./cmd/reminal'
docker run --rm --name "$NAME" --cpus 2 --memory 3g --shm-size=1g -v "$OUT":/out:ro -v "$PWD":/s:ro -v "$ROOT/scripts/typing-stall-test":/rig:ro \
  -e PLATFORMS="${PLATFORMS:-}" -e CASES="${CASES:-}" -e STALL="${STALL:-}" -e BURST="${BURST:-}" -e EVERY="${EVERY:-}" -e MAXDROPS="${MAXDROPS:-}" \
  -w /e2e mcr.microsoft.com/playwright:v1.56.0-noble bash /s/inside.sh
