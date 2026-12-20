#!/bin/bash
# A terminal CLI in miniature, drawing the way STYLE does on a change of size
# (a viewer joining, a switch): LINES_N lines of history (pi NNNN, about 300
# bytes each, a colour a word), then on every SIGWINCH:
#   pi        pi in tuiMode "regular" (@mariozechner/pi-tui 0.73, tui.js
#             fullRender): inline, ALL of the history again in ONE write,
#             ?2026h ESC[2J ESC[H ESC[3J every line ?2026l.
#   nosync    the same full redraw with no ?2026 around it (an Ink app's
#             clear-and-reprint on resize, as gemini-cli/qwen-code do it).
#   live      Claude Code / codex: the history printed once, inline; only the
#             live area under it (a 6-row prompt box) redrawn, in ?2026.
#   alt       pi fullscreen / opencode: the alternate screen, every row of it
#             redrawn in ?2026 (the history is the app's, not the terminal's).
#   shell     a plain shell's long output: printed once, nothing on SIGWINCH.
# Under it all a status line, pi-status redraws=N: how many SIGWINCHes it has
# drawn for (check.mjs reads it).
N=${LINES_N:-1500}
STYLE=${STYLE:-pi}
R=0
hist() { # hist <from> <to> <cols>: history lines from..to, CRLF-joined
  gawk -v a="$1" -v n="$2" -v c="$3" 'BEGIN {
    split("215;119;87 86;156;214 78;201;176 220;220;170 197;134;192 156;220;254", k, " ")
    for (i = a; i <= n; i++) {
      srand(i); t = sprintf("pi %04d ", i); vis = length(t); line = t
      while (vis < c - 12 && vis < 70) { w = "word" int(rand() * 90); line = line "\033[38;2;" k[int(rand() * 6) + 1] "m" w "\033[0m "; vis += length(w) + 1 }
      printf "%s%s", (i > a ? "\r\n" : ""), line
    }
  }'
}
status() { printf 'pi-status redraws=%d' "$R"; }
box() { printf '\033[2m+----------------------------------+\033[0m\r\n| > \r\n\033[2m+----------------------------------+\033[0m\r\n  ? for shortcuts\r\n'; status; }
draw() { # draw <first>: the whole frame for STYLE
  local cols rows; cols=$(tput cols); rows=$(tput lines)
  case $STYLE in
  pi)     printf '\033[?2026h'; [ "$1" ] || printf '\033[2J\033[H\033[3J'; hist 1 "$N" "$cols"; printf '\r\n'; status; printf '\033[?2026l' ;;
  nosync) [ "$1" ] || printf '\033[2J\033[H\033[3J'; hist 1 "$N" "$cols"; printf '\r\n'; status ;;
  live)   if [ "$1" ]; then hist 1 "$N" "$cols"; printf '\r\n'; box; else printf '\033[?2026h\r\033[4A\033[J'; box; printf '\033[?2026l'; fi ;;
  alt)    local from=$((N - rows + 2)); [ "$from" -lt 1 ] && from=1
          printf '\033[?2026h'; [ "$1" ] && printf '\033[?1049h'; printf '\033[H\033[2J'; hist "$from" "$N" "$cols"; printf '\r\n'; status; printf '\033[?2026l' ;;
  shell)  if [ "$1" ]; then hist 1 "$N" "$cols"; printf '\r\n'; status; fi ;;
  esac
}
# One write per frame, as the programs make it.
frame() { local f; f=$(draw "$1"; printf x); printf '%s' "${f%x}"; }
trap 'R=$((R + 1)); frame ""' WINCH
frame first
touch /tmp/pi-ready
while :; do sleep 1 & wait $!; done
