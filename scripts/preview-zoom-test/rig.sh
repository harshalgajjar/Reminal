# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# Inside the Playwright container only (run.sh starts it): a relay, a daemon
# and one session from the reminal in /p, with HOME in the container, then
# check.mjs. Never run on a host: it would start sessions there.
set -eu
[ -f /.dockerenv ] || { echo "rig.sh runs inside run.sh's container" >&2; exit 2; }
export PATH=/p:$PATH HOME=/root SHELL=/bin/bash REMINAL_RELAY=ws://127.0.0.1:8080/ws REMINAL_WEB=http://127.0.0.1:8080
reminal relay 8080 >/p/relay.log 2>&1 &
for i in $(seq 100); do (exec 3<>/dev/tcp/127.0.0.1/8080) 2>/dev/null && break; sleep 0.1; done
reminal daemon >/p/daemon.log 2>&1 &
for i in $(seq 100); do reminal list >/dev/null 2>&1 && break; sleep 0.1; done
out=$(reminal new zoom 2>&1)
id=$(printf '%s\n' "$out" | sed -n 's/.*Session:[[:space:]]*\([A-Z0-9]\{4,\}\).*/\1/p' | head -1)
pin=$(printf '%s\n' "$out" | sed -n 's/.*PIN:[[:space:]]*\([0-9]\{4,\}\).*/\1/p' | head -1)
[ -n "$id" ] && [ -n "$pin" ] || { echo "no session: $out" >&2; exit 2; }
echo "$id $pin" > /p/join.txt
mkdir -p /e2e && cd /e2e && cp /p/check.mjs t.mjs && npm i --silent --no-save playwright@1.56.0 >/dev/null 2>&1 && node t.mjs
