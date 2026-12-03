#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# Inside the rig's container (run.sh): a public forward of the app in
# backend.py, fetched as a visitor would through the Worker. First this
# tree's agent and Worker; then the agent from before with this Worker, and
# this agent with the Worker from before.
set -u
fails=0
ok() { echo "  ok    $1"; }
bad() { echo "  FAIL  $1"; fails=$((fails + 1)); }
W=http://127.0.0.1:8787

mkdir -p /srv
head -c 104857600 /dev/urandom > /srv/big.bin
head -c 31457280 /srv/big.bin > /srv/mid.bin
echo "a small file" > /srv/small.txt
SUM=$(sha256sum /srv/big.bin | cut -d' ' -f1)
MIDSUM=$(sha256sum /srv/mid.bin | cut -d' ' -f1)

cd /w/cloudflare
# As in tunnel-cookie-test: no routes, so the Host a request carries is the
# one the Worker sees.
python3 - <<'PY2'
import re
p = "wrangler.toml"; s = open(p).read()
s = re.sub(r"^routes = \[.*?^\]\n", "", s, flags=re.S | re.M)
open(p, "w").write(s)
PY2
worker() { # worker SRC: (re)start wrangler dev on that source
  # Its own process group: npx leaves workerd behind if only it is stopped.
  if [ -n "${WPID:-}" ]; then
    pkill -TERM -g "$WPID"
    for i in $(seq 1 30); do curl -s -m 1 -o /dev/null "$W/" || break; sleep 1; done
    curl -s -m 1 -o /dev/null "$W/" && { echo "the old Worker is still up"; exit 1; }
  fi
  rm -rf src && cp -r "$1" src
  WRANGLER_SEND_METRICS=false setsid npx wrangler dev --local --persist-to /w/state --ip 127.0.0.1 --port 8787 >>/tmp/wrangler.log 2>&1 &
  WPID=$!
  for i in $(seq 1 90); do curl -s -m 2 -o /dev/null "$W/" && return; sleep 1; done
  echo "wrangler did not start"; tail -30 /tmp/wrangler.log; exit 1
}
export HOME=/tmp/h REMINAL_RELAY=ws://127.0.0.1:8787/ws REMINAL_WEB=$W
mkdir -p $HOME
expose() { # expose BINARY: a public forward of port 9000; sets HOST
  "$1" stop 9000 >/dev/null 2>&1
  "$1" expose 9000 --public > /tmp/expose.txt 2>&1 || { cat /tmp/expose.txt; exit 1; }
  URL=$(sed -n 's/.*Public URL: *//p' /tmp/expose.txt | tr -d ' ')
  ID=$(echo "$URL" | sed -n 's#.*/p/\([A-Za-z0-9]*\)/.*#\1#p')
  [ -n "$ID" ] || { echo "no tunnel:"; cat /tmp/expose.txt; exit 1; }
  HOST="port-$(echo "$ID" | tr 'A-Z' 'a-z').reminal.app"
  for i in $(seq 1 30); do [ "$(curl -s -m 5 -o /dev/null -w '%{http_code}' -H "Host: $HOST" "$W/small.txt")" = 200 ] && break; sleep 1; done
  echo "tunnel $ID at $HOST ($1)"
}

# get PATH [curl options]: fetch through the tunnel into /tmp/got; sets RC,
# SIZE (bytes received), LEN (the Content-Length the visitor was given)
get() {
  p=$1; shift
  rm -f /tmp/got /tmp/hd
  curl -s --http1.1 -m 300 -H "Host: $HOST" -D /tmp/hd -o /tmp/got "$@" "$W$p"
  RC=$?
  SIZE=$(stat -c %s /tmp/got 2>/dev/null || echo 0)
  LEN=$(grep -i '^content-length:' /tmp/hd | tr -d '\r' | sed 's/.*: *//')
}
whole() { [ "$RC" = 0 ] && [ "$SIZE" = 104857600 ] && [ "$(sha256sum /tmp/got | cut -d' ' -f1)" = "$SUM" ]; }
midwhole() { [ "$RC" = 0 ] && [ "$SIZE" = 31457280 ] && [ "$(sha256sum /tmp/got | cut -d' ' -f1)" = "$MIDSUM" ]; }
small() {
  get /small.txt
  [ "$RC" = 0 ] && [ "$(cat /tmp/got)" = "a small file" ] && ok "a small file arrives as it is" || bad "the small file: rc $RC, $SIZE bytes"
}

worker /w/new-src
python3 /t/backend.py &
expose reminal

echo "this agent, this Worker"
small
t0=$(date +%s); get /big.bin; t1=$(date +%s)
whole && ok "100 MB as fast as the visitor takes it: whole, $SIZE bytes, its sha256 the same, curl rc $RC ($((t1 - t0))s)" || bad "100 MB fast: curl rc $RC, $SIZE of 104857600 bytes"
[ "$LEN" = 104857600 ] && ok "the visitor was told its length: $LEN" || bad "Content-Length: '${LEN:-none}'"
t0=$(date +%s); get /big.bin --limit-rate 4M; t1=$(date +%s)
whole && ok "100 MB to a slow visitor (4 MB/s): whole, curl rc $RC ($((t1 - t0))s)" || bad "100 MB slow: curl rc $RC, $SIZE of 104857600 bytes"
get /nolen
whole && ok "100 MB with no length: whole, curl rc $RC" || bad "100 MB with no length: curl rc $RC, $SIZE of 104857600 bytes"
get /cut
[ "$RC" != 0 ] && ok "an app that hangs up 40 MB in: the visitor's download fails, curl rc $RC after $SIZE bytes" || bad "a cut body ended as if complete: curl rc $RC, $SIZE bytes"

curl -s --http1.1 -m 20 -H "Host: $HOST" "$W/big.bin" | head -c 5000000 >/dev/null
get /small.txt
[ "$RC" = 0 ] && [ "$(cat /tmp/got)" = "a small file" ] && ok "after a visitor left partway, the forward still answers" || bad "after a visitor left: rc $RC"

echo "the agent from before, this Worker"
expose reminal-old
small
get /mid.bin
midwhole && ok "30 MB: whole, curl rc $RC" || bad "30 MB through the old agent: curl rc $RC, $SIZE of 31457280 bytes"

echo "this agent, the Worker from before"
worker /w/old-src
expose reminal
small
get /mid.bin
midwhole && ok "30 MB: whole, curl rc $RC" || bad "30 MB through the old Worker: curl rc $RC, $SIZE of 31457280 bytes"

reminal stop 9000 >/dev/null 2>&1
echo
[ "$fails" = 0 ] && echo "PASS" || { echo "FAIL ($fails)"; tail -20 /tmp/wrangler.log; exit 1; }
