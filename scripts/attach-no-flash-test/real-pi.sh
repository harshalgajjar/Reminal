#!/bin/bash
# A real pi (REAL_PI in the image) in tuiMode PI_MODE (regular|fullscreen),
# with long-model.mjs (on PI_PORT) as its model, asked once: its answer is a
# long history. PI_DEBUG_REDRAW logs every full redraw to
# $HOME/.pi/agent/pi-debug.log, which run.sh prints at the end.
export HOME=/root/pi-$PI_MODE
export PI_OFFLINE=1 PI_DEBUG_REDRAW=1 FAKE_MODEL_PORT=$PI_PORT
mkdir -p "$HOME/.pi/agent"
cd "$HOME" || exit 1
printf '{"tuiMode":"%s","defaultProvider":"fake","defaultModel":"fake-1"}\n' "$PI_MODE" > "$HOME/.pi/agent/settings.json"
node /long-model.mjs &
sleep 1
( sleep 15; touch /tmp/pi-ready ) &
exec pi --provider fake --model fake-1 -e /fake-provider.ts "write the long answer"
