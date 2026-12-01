#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# In the Playwright container (run.sh): a throwaway HOME, the tree's reminal as
# relay and one bash session, the freezing proxy in front of the relay, then
# the check (SCRIPT, default mbb.mjs).
set -u
cd /e2e && cp /s/*.mjs /s/td.js /e2e/ && npm i --silent --no-save playwright@1.56.0 >/dev/null 2>&1
export HOME=/tmp/h REMINAL_LOCAL=1 SHELL=/bin/bash
mkdir -p $HOME
/out/reminal relay 8080 > /tmp/relay.log 2>&1 &
sleep 2
JOIN=$(/out/reminal new "stall rig" 2>&1 | sed -n 's/^ *Join: *//p' | head -1)
sleep 2
node proxy.mjs 8081 8080 "${DELAY:-40}" "${EVERY:-0}" "${FOR:-0}" "${PM:-0}" "${DROP:-0}" & sleep 1
# A second tab's leg (twoviewers), cut at will while /tmp/cut-a exists.
node proxy.mjs 8082 8080 "${DELAY:-40}" 0 0 0 0 /tmp/cut-a & sleep 1
URL_A=$(echo "$JOIN" | sed 's/:8080/:8082/') URL=$(echo "$JOIN" | sed 's/:8080/:8081/') BIN=/out/reminal LABEL="${LABEL:-tree}" KEYS="${KEYS:-90}" CASES="${CASES:-}" node "${SCRIPT:-mbb.mjs}"
