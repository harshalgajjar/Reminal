#!/usr/bin/env bash
# Full control from the page, end to end: check.mjs drives the page as this
# tree's relay serves it, in Chromium, against harness.go (the full-control
# service's own code, its Windows machine stood in for). Needs docker: the
# harness is built in a Go container, then runs beside the browser in a
# Playwright one. Nothing here touches the host's reminal.
#   SHOTS=dir  also saves screenshots there
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
OUT=$(mktemp -d)
trap '"$ROOT/scripts/rm-tmp.sh" "$OUT"' EXIT
docker run --rm --cpus 2 --memory 3g -v "$ROOT":/r:ro -v "$OUT":/out -w /r -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
  mirror.gcr.io/library/golang:1.27-bookworm go build -o /out/fce2e ./scripts/fullcontrol-e2e/harness.go
PW=mcr.microsoft.com/playwright:v1.56.1-jammy
SHOT_ARGS=()
[ -n "${SHOTS:-}" ] && SHOT_ARGS=(-v "$SHOTS":/shots -e SHOTS=/shots)
docker run --rm --cpus 2 --memory 3g -v "$OUT":/b:ro -v "$PWD":/s:ro -w /e2e ${SHOT_ARGS[@]+"${SHOT_ARGS[@]}"} "$PW" \
  sh -c 'cp /s/check.mjs /e2e/t.mjs; npm i --silent --no-save playwright@1.56.1 >/dev/null 2>&1; (/b/fce2e >/tmp/h.log 2>&1 &); sleep 2; node t.mjs || { cat /tmp/h.log; exit 1; }'
