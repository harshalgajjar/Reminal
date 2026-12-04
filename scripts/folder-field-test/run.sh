#!/usr/bin/env bash
# The folder field (folderField in app.js): check.mjs drives it on the page as
# served, the machine's folder listing (dir_folders) stood in for. Needs
# docker; the browser runs in a Playwright container. Nothing here touches the
# host's reminal. OUT=<dir> keeps its pictures.
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
PAGE=""
# The page as served, built from internal/client/web (scripts/viewer-page.sh).
if [ -z "$PAGE" ]; then
  PAGE=$("$ROOT/scripts/viewer-page.sh")
  trap '"$ROOT/scripts/rm-tmp.sh" "$PAGE"' EXIT
fi
OUT=${OUT:-}
PW=mcr.microsoft.com/playwright:v1.56.0-noble
docker run --rm -v "$PAGE":/t:ro -v "$PWD":/s:ro ${OUT:+-v "$OUT":/out} -e SHOTS="${OUT:+1}" -w /e2e "$PW" \
  sh -c 'cp /s/check.mjs /e2e/t.mjs; [ -d node_modules/playwright ] || npm i --silent --no-save playwright@1.56.0 >/dev/null 2>&1; node t.mjs'
