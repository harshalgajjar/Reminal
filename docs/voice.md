# Voice

Talk to the agent in a session, and hear it answer. Speech recognition and
the voice run in the browser, on the person's device. Only text leaves it.

## How it fits together

```
person ── mic ──> voice frame (web/voice, in the viewer) ── text ──> viewer ── speech_in ──> session
                        ^                                                                    │
                        └──────── speak {text} <── viewer <── speech <── speak MCP tool <── agent
```

- The viewer shows the frame `web/voice/voice.html` in a same-origin iframe
  and passes messages to and from it (`web/voice/bridge.js` lists them).
- What the person says reaches the session as a `speech_in` message and is
  typed in as `[voice] ...` then Return. Long talk is sent in parts as
  `[voice, continues] ...` so the agent can follow along.
- The agent answers with reminal's MCP `speak` tool
  (`cmd/reminal/mcp_speak.go`), which reaches the session over its control
  socket and goes to the viewers as a `speech` message.

### What the session will type

`internal/client/speech_gate.go` decides, from what is in front at that
moment: words are typed only into a known agent that is not showing a
prompt, in a terminal that is not hiding input. Never at a permission
prompt (a stray "1" and Return would approve it), into a shell (the line
would run), or at a password prompt. It checks before the words and again
before the Return. When it refuses, the viewer gets a notice and the frame
says why.

Nor after a draft. For Claude Code, Qwen Code and Gemini CLI, whose input
box reminal knows (`speech_box.go`), the box on screen holding anything the
person has typed (a half-written message, a slash command) is refused
(`speech_draft.go`): the said line would land after it and the Return would
send both. An empty box still draws a cursor and, for Qwen and Gemini, a
placeholder; those are told from typed text by their styles and words. The
check before the Return skips this, as the box then holds the said words.
Other agents, and these with no box on screen, are typed into as before.

### A turn's final text

The agent's spoken answers come only through `speak`. Its written answer
for a turn can also reach the page, for an add-on to use:

1. As the agent's turn ends, its Stop hook runs `reminal hook done`
   (`cmd/reminal/hook.go`). It reads the agent's last message from the
   hook's payload (`last_assistant_message` from Claude Code and Qwen Code,
   `prompt_response` from Gemini CLI), trims it, and caps it at 8 KB on a
   whole character (`client.TurnTextMax`).
2. It hands that to the session over its control socket as the verb
   `turntext <base64 of the text>`. Nothing is written to disk.
3. The session (`internal/client/speech.go`) sends it on only when the
   turn followed a `[voice]` line said out loud (not a `[voice, continues]`
   part), only once for that line, and only while a viewer is listening by
   voice. It goes to the viewers as a `turn_text` message, `{text, spoke}`,
   sealed with the session key like `speech`. `spoke` says whether the
   agent also used `speak` in that turn.
4. The viewer (`app.js`) opens it and hands it to `voiceui.js`, whose
   `reminalVoice.turnText` passes it to an add-on's `turnText(text, spoke)`
   function, if the page has one (`window.reminalVoiceAddOn`). Voice on the
   device says nothing of it.

## The frame's files (`internal/client/web/voice/`)

| File | What it does |
| --- | --- |
| `voice.html` | The panel's markup and styles. |
| `voice.js` | Entry point: loads the models, starts and stops, wires the panel and the viewer's messages to the conversation. |
| `conversation.js` | Turn-taking: when the person has finished, replies, talking over each other, held lines, cut-ins. |
| `speaker.js` | The agent's voice behind one interface: Kokoro, or the device's own speech synthesis. |
| `barge.js` | Talking over a reply: what you said over it decides whether it is an echo, a backchannel that only dips its voice, or a stop. One rule for every voice the frame runs. |
| `speakable.js` | Turns written text into something a voice can say (numbers and their units, abbreviations, symbols). |
| `stt-worker.js` | Speech to text (Moonshine via transformers.js), in a worker. |
| `tts-worker.js`, `kokoro.js`, `g2p.js`, `cmudict.txt` | The natural voice: Kokoro-82M in a worker, with our own phonemizer from CMUdict. |
| `turn-model.js` | Whether the person has finished, from how they sounded (smart-turn v3.2). |
| `level.js` | Loudness for the viewer's mic button. |
| `engine.js` | Which engine Auto speaks with: the device's own voice on a phone and wherever the natural voice cannot keep up, and what happens when the device's voice fails a line. |
| `panel.js` | Everything shown. Decides nothing. |
| `tuning.js` | Every timing and threshold, in one place, with what each is for. |
| `bridge.js` | postMessage to and from the viewer, and the message list. |
| `assets.js`, `integrity.js`, `hashes.js` | Where libraries and models come from, and the check every file passes before use. |
| `stored.js` | Which starts have all their files stored on this device, and asking the browser to keep them. |
| `size.js` | Tells the viewer the panel's height before the libraries load. |
| `NOTICE` | Licences of what the frame loads. |

## Libraries and models

Everything the frame loads comes from `/voice-assets/` on its own origin, at
exact versions: an npm version, or a Hugging Face commit. There are no
other hosts in its Content-Security-Policy.

- The hosted viewer serves `/voice-assets/` from an R2 bucket
  (`cloudflare/src/voiceassets.ts`).
- A local relay passes those requests on to the hosted site
  (`internal/client/voice_assets.go`, or `REMINAL_VOICE_ASSETS`). This means
  a local relay makes outbound requests when voice is opened.
- `voice/assets/manifest.json` lists every file with its size and SHA-256.
  `voice/assets/mirror.mjs fetch OUT` downloads them and refuses any that
  do not match.

### Downloaded once

Each file is downloaded once per browser and kept in the browser's Cache
storage under its SHA-256, so a later start, a reload or a new reminal
version loads it from there; a file is downloaded again only when its hash
in `hashes.js` changes. Storage belongs to the address the viewer is opened
at, so the same browser on another address has its own copy. The browser is
asked to keep this storage for good (`navigator.storage.persist()`, once a
start has stored its files and only while it is not kept already; once only
in Firefox, which asks the person), and
the panel says "Voice is stored on this device" instead of a download size
when a start with the chosen settings has worked there before and every
file it used was really stored (a device out of space is not told so).
Copies of files whose hash has since changed are removed after such a
start, so the storage does not grow with each release.

A download that ends early is picked up where it stopped. A long answer
through a proxy can end before the file does and look finished; the rest is
then asked for from the byte reached (at most 40 times for a file, each after a longer wait, and four tries in a row when that brings
nothing), and all of it is checked as the one file. The rest is asked for
as the rest of the file the first answer named (`If-Range`), so a file
that changed at the server meanwhile is not pieced together from both.
live.reminal.app's paths carry a version or a commit, so a file there never
changes in place; this matters for a mirror named in
`REMINAL_VOICE_ASSETS` whose files can.

Copies under a hash no longer expected are removed by the first start that
stores the new ones. Two tabs on different reminal versions, open at the
same address across a release that changed a file, each remove the
other's copy and download again until the older tab is reloaded.

### Integrity

The frame shares the viewer's origin, so its downloaded models stay in
storage, but code running in it could reach the viewer. So nothing from
`/voice-assets/` runs or is used until its bytes match the SHA-256 in
`hashes.js`, which ships inside reminal (`integrity.js`):

- `guardFetch()` hands on only checked bytes for every fetch of an asset;
- modules, WebAssembly and the audio worklet are loaded from blob: URLs of
  checked bytes;
- an asset not in the list is answered as not found.

A file's last byte is held back until the whole file has ended at its pinned
size and matched, and any refusal stops voice and names the file.

What this protects against, exactly: whoever serves or can write
`/voice-assets/` (the bucket, and for a local relay the hosted site it asks)
can stop voice from working, but cannot run code in the frame or change
what it hears or says. It does not protect against a compromise of the
origin that serves the viewer and `hashes.js` themselves: that is the
viewer's own trust, unchanged by voice.

After changing the manifest, run `node voice/assets/hashes.mjs`; a Go test
keeps `hashes.js` and the manifest the same.

Moving the frame to an origin of its own is the next step for isolation.

## Licences

All permissive: Kokoro-82M, transformers.js and the Kokoro loading code
(Apache-2.0), Moonshine and ONNX Runtime (MIT), smart-turn v3 (BSD-2-Clause),
vad-web (ISC) and Silero VAD v5 (MIT), CMUdict (BSD). No GPL code or data.
See `web/voice/NOTICE`.

## Testing

- Go: `go test ./internal/client -run 'Speech|Speak|Voice'` and
  `go test ./internal/pty -run HidesInput`.
- Worker: `cloudflare/voiceassets_test.go`.
- In a browser: run a local relay and a session in a container (never on
  your own machine), open the viewer, and turn voice on. Chrome's fake
  microphone (`--use-file-for-fake-audio-capture`) plays a recording in
  place of the mic.
