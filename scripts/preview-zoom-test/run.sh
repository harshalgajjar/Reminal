#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# The image preview zooms and pans on every device (check.mjs): a reminal
# built from this tree runs a relay, a daemon and one session in a Playwright
# container with its own HOME; each browser joins the session as a person
# does, `reminal send` puts a real image (then a PDF) in its preview, and the
# zoom row, drag, pinch, wheel, double tap and keys are used as a person
# would. The page's own pinch rules (gesturezoom.js) are checked on the same
# page. WebKit with an iPhone profile and Chromium with a 412 touch screen
# and a 1440 mouse. Needs docker; nothing here touches the host's reminal.
#
#   scripts/preview-zoom-test/run.sh
#   NAME=<container name prefix>, GOMOD/GOCACHE=<docker volumes for go>
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
NAME=${NAME:-reminal-preview-zoom-test}
LIM="--cpus 2 --memory 3g"
B=$(mktemp -d)
trap 'docker rm -f "$NAME-build" "$NAME" >/dev/null 2>&1 || true; "$ROOT/scripts/rm-tmp.sh" "$B"' EXIT
trap 'exit 143' INT TERM
docker run --rm $LIM --name "$NAME-build" -v "$ROOT":/src:ro -v "$B":/out \
  -v "${GOMOD:-reminal-gomod}":/go/pkg/mod -v "${GOCACHE:-reminal-gocache}":/root/.cache/go-build \
  -e GOFLAGS=-buildvcs=false -e CGO_ENABLED=0 -w /src mirror.gcr.io/library/golang:1.27-bookworm go build -o /out/reminal ./cmd/reminal
cp check.mjs rig.sh "$B/"
docker run --rm $LIM --name "$NAME" -v "$B":/p -w /p mcr.microsoft.com/playwright:v1.56.0-noble bash /p/rig.sh
