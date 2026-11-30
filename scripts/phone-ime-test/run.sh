#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# A phone keyboard's compositions, end to end, in Docker only: this tree's
# reminal as relay and a bash session, and a headless Chromium as an Android
# phone (Pixel 7) and as a desktop, its leg to the relay through
# ../term-channel-test/proxy.mjs (DELAY ms each way). check.mjs types
# through the Chrome DevTools IME (Input.imeSetComposition, then insertText
# for the commit), as Gboard does, and reads back what the shell got:
#   - Android: the first composed letter is on the line while the word is
#     still being composed, not when it is committed;
#   - every case leaves the shell exactly the text typed: words committed
#     at each space, a whole sentence in one composition, an autocorrect
#     rewriting the word, a backspace inside it, one taken back whole;
#   - the desktop types as it did (its compositions are sent when they end).
# Nothing here touches the host's reminal.
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
OUT=$(mktemp -d)
trap '"$ROOT/scripts/rm-tmp.sh" "$OUT"' EXIT
PW=mcr.microsoft.com/playwright:v1.56.0-noble
docker run --rm --cpus 2 -v "$ROOT":/src:ro -v "$OUT":/out -v reminal-gocache:/root/.cache/go-build -v reminal-gomod:/go/pkg/mod -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false golang:1.26-bookworm \
  sh -c 'mkdir -p /w && cp -r /src/. /w/ && cd /w && go build -o /out/reminal ./cmd/reminal'
docker run --rm --cpus 2 --shm-size=1g -v "$OUT":/out:ro -v "$PWD":/s:ro -v "$ROOT/scripts/term-channel-test/proxy.mjs":/p/proxy.mjs:ro -e DELAY="${DELAY:-40}" -w /e2e "$PW" bash /s/inside.sh
