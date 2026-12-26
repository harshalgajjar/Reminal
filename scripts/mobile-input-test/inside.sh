#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# In the Playwright container (run.sh): a throwaway HOME, the tree's reminal as
# relay and one bash session, the page's leg through proxy.mjs, then check.mjs.
set -u
cd /e2e && cp /rig/proxy.mjs /s/check.mjs /e2e/ && npm i --silent --no-save playwright@1.56.0 >/dev/null 2>&1
export HOME=/tmp/h REMINAL_LOCAL=1 SHELL=/bin/bash
mkdir -p $HOME
/out/reminal relay 8079 > /tmp/relay.log 2>&1 &
sleep 2
node proxy.mjs 8080 8079 0 0 0 0 0 & sleep 1
JOIN=$(/out/reminal new "mobile input rig" 2>&1 | sed -n 's/^ *Join: *//p' | head -1)
sleep 2
# The page's leg: 40 ms each way, as a phone's.
node proxy.mjs 8081 8079 40 0 0 0 0 & sleep 1
# check.mjs opens a session of its own per case (BIN new), each reached the
# way URL is.
URL=$(echo "$JOIN" | sed 's/:8080/:8081/') BIN=/out/reminal timeout 2400 node check.mjs
