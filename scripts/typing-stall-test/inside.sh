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
# The relay on 8079; the machine reaches it on 8080 through a proxy with no
# delay, cut at will while /tmp/cut-m exists (the machine's relay socket lost
# and made again by the same process, as a laptop waking: stage2.mjs case m).
/out/reminal relay 8079 > /tmp/relay.log 2>&1 &
sleep 2
node proxy.mjs 8080 8079 0 0 0 0 0 /tmp/cut-m & sleep 1
JOIN=$(/out/reminal new "stall rig" 2>&1 | sed -n 's/^ *Join: *//p' | head -1)
sleep 2
# What the relay sends the page held while /tmp/hold-v exists, then let go in
# one burst (stage2.mjs case p).
node proxy.mjs 8081 8079 "${DELAY:-40}" "${EVERY:-0}" "${FOR:-0}" "${PM:-0}" "${DROP:-0}" "" /tmp/hold-v & sleep 1
# A second tab's leg (twoviewers), cut at will while /tmp/cut-a exists.
node proxy.mjs 8082 8079 "${DELAY:-40}" 0 0 0 0 /tmp/cut-a & sleep 1
URL_A=$(echo "$JOIN" | sed 's/:8080/:8082/') URL=$(echo "$JOIN" | sed 's/:8080/:8081/') BIN=/out/reminal LABEL="${LABEL:-tree}" KEYS="${KEYS:-90}" CASES="${CASES:-}" node "${SCRIPT:-mbb.mjs}"
