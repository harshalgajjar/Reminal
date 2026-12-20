#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# A switch to (and an attach of) a session whose program redraws its whole
# inline history when its size changes, as pi does in tuiMode "regular", and
# programs drawing as other CLIs do (fake-cli.sh): the viewer must show the
# final screen at once, not the history scrolling past, and a switch back at
# the same size must not make the program redraw at all. check.mjs counts,
# frame by frame, how often the visible rows change.
#
#   scripts/attach-no-flash-test/run.sh [width ...]     # default 1440 412
#   STYLES="pi nosync live alt shell" (fake-cli.sh; default all), MAX=2,
#   LINES_N=1500, RELAY_BIN=<a linux build> (default: this tree),
#   REAL_PI=<version>: a real pi as well (real-pi.sh), styles pireg (tuiMode
#   "regular") and pifull ("fullscreen"), 400 paragraphs of answer each
#
# Needs docker; the browser runs in a Playwright container. Nothing here
# touches the host's reminal.
# A heavy run: waits for one of the machine's slots first (scripts/README-gates.md).
[ -n "${REMINAL_GATE_HELD:-}" ] || ! command -v python3 >/dev/null || [ ! -f "$(dirname -- "$0")/../gatelock.py" ] || exec python3 "$(dirname -- "$0")/../gatelock.py" -- bash "$0" "$@"
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
NAME=${NAME:-reminal-attach-no-flash-test}
PW=mcr.microsoft.com/playwright:v1.56.0-noble
LIM="--cpus 2 --memory 3g"
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/;s/arm64/arm64/')
build() { GOOS=linux GOARCH=$ARCH go build -C "$ROOT" -o "$1" ./cmd/reminal; }
if [ -n "${RELAY_BIN:-}" ]; then cp "$RELAY_BIN" relay; else build "$PWD/relay"; fi
cp relay agent; cp ../pi-test/fake-provider.ts .
trap 'docker rm -f "$NAME-pw" "$NAME" >/dev/null 2>&1 || true; docker image rm "$NAME" >/dev/null 2>&1 || true; rm -f "$PWD/relay" "$PWD/agent" "$PWD/fake-provider.ts"' EXIT
trap 'exit 143' INT TERM # a stopped run clears its boxes too (the EXIT trap)
docker build -q --build-arg REAL_PI="${REAL_PI:-}" -t "$NAME" . >/dev/null
docker rm -f "$NAME" >/dev/null 2>&1 || true
docker run -d $LIM --name "$NAME" "$NAME" >/dev/null
docker exec -d "$NAME" sh -c 'reminal-relay relay 18080 >/tmp/relay.log 2>&1'
sleep 2
docker exec "$NAME" sh -c 'cd /root && SHELL=/shell.sh reminal new home >/dev/null 2>&1'
STYLES=${STYLES:-pi nosync live alt shell${REAL_PI:+ pireg pifull}}
lines() { case $1 in pireg|pifull) echo 400 ;; *) echo "${LINES_N:-1500}" ;; esac; }
for s in $STYLES; do
  case $s in
  pireg)  run="PI_MODE=regular PI_PORT=8101 SHELL=/real-pi.sh" ;;
  pifull) run="PI_MODE=fullscreen PI_PORT=8102 SHELL=/real-pi.sh" ;;
  *)      run="STYLE=$s SHELL=/fake-cli.sh" ;;
  esac
  # Named <style>x: no name a prefix or a part of another (reminal info matches those).
  docker exec "$NAME" sh -c "rm -f /tmp/pi-ready; cd /root && LINES_N=$(lines "$s") $run reminal new ${s}x >/dev/null 2>&1" || echo "session $s did not start" >&2
  for _ in $(seq 80); do docker exec "$NAME" test -f /tmp/pi-ready && break; sleep 0.5; done
done
sleep 2
ids() { docker exec "$NAME" sh -c "reminal info $1 | grep -E 'Session:|PIN:' | awk '{print \$2}'" | tr '\n' ' ' || echo "no session $1" >&2; }
read -r AID APIN <<<"$(ids home)"
# One browser container for every run: style, id, PIN, width, lines.
RUNS=()
for s in $STYLES; do
  read -r BID BPIN <<<"$(ids "${s}x")"
  for w in ${*:-1440 412}; do RUNS+=("$s" "$BID" "$BPIN" "$w" "$(lines "$s")"); done
done
rc=0
docker run --rm --name "$NAME-pw" $LIM --network "container:$NAME" -e TRACE -v "$PWD:/t:ro" -w /tmp "$PW" sh -c '
  npm i -s playwright@1.56.0 >/dev/null 2>&1 && cp /t/check.mjs . || exit 2
  A=$1; P=$2; M=$3; shift 3; rc=0
  while [ $# -ge 5 ]; do
    echo "== $1 width $4"
    STYLE=$1 LINES_N=$5 node check.mjs "$A" "$P" "$2" "$3" "$4" "$M" || rc=1
    shift 5
  done
  exit $rc' _ "$AID" "$APIN" "${MAX:-2}" "${RUNS[@]}" || rc=1
# A real pi's own count of its full redraws, and why (PI_DEBUG_REDRAW).
for m in regular fullscreen; do
  docker exec "$NAME" sh -c "f=/root/pi-$m/.pi/agent/pi-debug.log; [ -f \$f ] || exit 0; echo \"== pi $m full redraws: \$(grep -c fullRender \$f)\"; sed 's/^[^]]*] //; s/ (.*//' \$f | sort | uniq -c" || true
done
exit $rc
