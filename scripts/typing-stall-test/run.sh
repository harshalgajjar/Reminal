#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# Typing while the viewer's socket to the relay freezes, end to end, in
# Docker only: this tree's reminal as relay and a bash session, a headless
# Chromium as a phone, its leg to the relay through proxy.mjs.
#   EVERY/FOR  every EVERY ms that leg freezes for FOR ms (the socket stays
#              open, nothing moves)
#   PM         per mille chance per chunk of a 1-3 s stall
#   DELAY      ms each way (default 40)
#   SCRIPT     mbb.mjs (default) or restart.mjs
#   CASES      mbb.mjs: stall,flap,p2p0 (default), replace (with DROP=1), chip,
#              late, rehold, order, scope, twoviewers
#   DROP       1: during a freeze what is sent is thrown away, and the
#              connection is cut at the freeze's end
#   KEYS       how many keys mbb.mjs types (default 90)
# mbb.mjs: every key on screen once and in order in every case; with the
# direct channel healthy, no key over 1 s and no socket opened anew.
# restart.mjs: a line typed just before the session is restarted runs once;
#   with CASES=during, a line typed while it restarts runs whole and once.
#   OLDPAGE_REF  the viewer script (app.js) from that ref, served by this
#              tree's reminal: with CASES=during, what a page from before loses
#              in the restart it says undelivered.
# Nothing here touches the host's reminal.
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
OUT=$(mktemp -d)
trap '"$ROOT/scripts/rm-tmp.sh" "$OUT"' EXIT
# A page from before (OLDPAGE_REF: its viewer script from that ref) served by
# this tree's reminal: what that page does with this machine.
if [ -n "${OLDPAGE_REF:-}" ]; then git -C "$ROOT" show "$OLDPAGE_REF:internal/client/web/app.js" > "$OUT/oldapp.js"; fi
docker run --rm --cpus 2 -v "$ROOT":/src:ro -v "$OUT":/out -v reminal-gocache:/root/.cache/go-build -v reminal-gomod:/go/pkg/mod -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false golang:1.26-bookworm \
  sh -c 'mkdir -p /w && cp -r /src/. /w/ && cd /w && { [ ! -f /out/oldapp.js ] || cp /out/oldapp.js internal/client/web/app.js; } && go build -o /out/reminal ./cmd/reminal'
docker run --rm --cpus 2 --shm-size=1g -v "$OUT":/out:ro -v "$PWD":/s:ro -e LABEL="${LABEL:-this tree}" -e DELAY="${DELAY:-}" -e EVERY="${EVERY:-}" -e FOR="${FOR:-}" -e PM="${PM:-}" -e DROP="${DROP:-}" -e SCRIPT="${SCRIPT:-}" -e CASES="${CASES:-}" -e KEYS="${KEYS:-}" -e OLDPAGE="${OLDPAGE_REF:+1}" -w /e2e mcr.microsoft.com/playwright:v1.56.0-noble bash /s/inside.sh
