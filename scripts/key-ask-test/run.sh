#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# An agent's key ask (secret_ask) in the viewer page as served: what is
# typed into its sheet never reaches terminal input, the tour does not open
# over it, voice is hushed and the key bar hidden while it is open, Send
# gives an answer the machine can open, a PIN guest gets only a note
# (check.mjs). Needs docker; the browser runs in a Playwright container.
# Nothing here touches the host's reminal. PAGE=dir runs against a page
# built elsewhere (a control).
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
PAGE="${PAGE:-}"
if [ -z "$PAGE" ]; then
  PAGE=$("$ROOT/scripts/viewer-page.sh")
  trap '"$ROOT/scripts/rm-tmp.sh" "$PAGE"' EXIT
fi
PW=mcr.microsoft.com/playwright:v1.56.0-noble
docker run --rm --cpus 2 --memory 2g -v "$PAGE":/t:ro -v "$PWD":/s:ro -w /e2e "$PW" \
  sh -c 'cp /s/check.mjs /e2e/t.mjs; npm i --silent --no-save playwright@1.56.0 >/dev/null 2>&1; node t.mjs'
