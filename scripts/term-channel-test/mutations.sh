#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# Each rule that keeps the terminal on the direct channel safe has a test,
# and each test catches its rule being undone: in a copy of the tree, one
# rule at a time is put back as it was, and its test has to FAIL. A rule a
# test no longer catches would go unseen the day it is undone for real.
#
#   sh scripts/term-channel-test/mutations.sh
#
# Plain go test, no network, no Docker. Exit 0: every undone rule was caught.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
T=$(mktemp -d)
trap '"$ROOT/scripts/rm-tmp.sh" "$T"' EXIT
fails=0

# undo <name> <file> <line as it is> <line as it was> <test>
undo() {
	name=$1 file=$2 now=$3 was=$4 test=$5
	dir="$T/$name"
	mkdir -p "$dir"
	(cd "$ROOT" && git ls-files -z | xargs -0 tar -cf - --) | (cd "$dir" && tar -xf -)
	if ! grep -qF -- "$now" "$dir/$file"; then
		echo "BROKEN $name: $file no longer has the line this check undoes; update the check"
		fails=$((fails + 1))
		return
	fi
	# Literal replacement of the one line (awk index, no regex).
	awk -v now="$now" -v was="$was" '{ i = index($0, now); if (i) { $0 = substr($0, 1, i - 1) was substr($0, i + length(now)) } print }' \
		"$dir/$file" > "$dir/$file.new" && mv "$dir/$file.new" "$dir/$file"
	if (cd "$dir" && go test -count=1 -run "^$test\$" ./internal/client >/dev/null 2>&1); then
		echo "MISSED $name: $test still passes with the rule undone"
		fails=$((fails + 1))
	else
		echo "ok     $name: $test catches it"
	fi
}

undo one-viewers-return-ends-every-grace internal/client/webrtc.go \
	'if p.viewer != viewer {' 'if false {' TestPeerGraceEndsOnlyForItsOwnViewer
undo frames-to-a-peer-in-its-grace internal/client/webrtc.go \
	'case p.inGrace():' 'case false:' TestPeerInItsGraceIsSentNoFrames
undo output-withheld-in-the-grace internal/client/termchannel.go \
	'return true // in its grace too' 'return !p.inGrace()' TestPeerInItsGraceIsSentTerminalOutput
undo stream-taken-from-an-unsealed-message internal/client/sealedframes.go \
	'msg.Stream = 0' '_ = msg.Stream' TestAgentTakesAStreamOnlyFromASealedFrame
undo links-not-bound-to-the-tab internal/client/termchannel.go \
	'return v != "" && v == a.streamViewer(stream)' 'return true' TestAgentLinksOnlyASealedStreamToOneItIssued
undo typed-marker-not-kept internal/client/termchannel.go \
	' || a.streamTyped(stream) {' ' {' TestAgentLinksOnlyTheSameTabsStreamThatTypedNothing
undo counts-forgotten-all-at-once internal/client/termchannel.go \
	'o.forgetOldest()' 'o.last, o.root = map[uint32]uint64{}, nil' TestTerminalInputCountsAreForgottenOneAtATime
undo the-rest-not-asked-for-their-size internal/client/webrtc.go \
	'return true, count > 0' 'return true, false' TestViewerCountDropAsksTheRestForTheirSize

if [ "$fails" -gt 0 ]; then
	echo "$fails rule(s) not caught by their test"
	exit 1
fi
echo "every undone rule was caught by its test"
