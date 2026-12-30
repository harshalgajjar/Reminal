// Voice for a reminal session: talk to the agent, and hear it answer.
// Everything runs in this page, on the person's device; only text leaves it,
// to the viewer that framed it (bridge.js) and on to the session.
//
//   voice.js         this file: loads the models, starts and stops, wires the
//                    panel and the viewer's messages to the conversation
//   conversation.js  turn-taking: when you have finished, replies, talking over
//   speaker.js       the agent's voice (Kokoro or the device's own)
//   stt-worker.js    your words (Moonshine), in a worker
//   tts-worker.js    Kokoro's audio, in a worker (g2p.js: its phonemes)
//   turn-model.js    whether you have finished, from how you sounded
//   level.js         loudness, for the viewer's mic button
//   engine.js        which engine Auto speaks with, and when it changes
//   stored.js        which starts have their files stored on this device
//   panel.js         what is shown; tuning.js: every timing and threshold
//
// The voice-activity model (Silero, through vad-web) and the ONNX runtime it
// uses run in the page; every file comes from /voice-assets/, checked first.
import { ORT_PAGE_SCRIPT, VAD, VAD_SCRIPT, pageRuntime } from './assets.js';
import { guardFetch, guardWorklets, loadScript, describe, refusal, whenRefused, fetchedBytes, allStored, dropSuperseded } from './integrity.js';
import { keptKey, isKept, noteKept, keepForGood, storedAnswer, allSaidStored, startsStored } from './stored.js';
import { T } from './tuning.js';
import { Speakable } from './speakable.js';
import { Speaker } from './speaker.js';
import { loadTurnModel } from './turn-model.js';
import { startLevels, stopLevels, recentLevels, micLevel, levelOf } from './level.js';
import { send, onMessage } from './bridge.js';
import { afterMiss, naturalKept, keepsUp } from './engine.js';
import * as panel from './panel.js';
import * as talk from './conversation.js';

const { $ } = panel;
const log = (...a) => console.log('[voice]', ...a);

let ctx, mic, stt, tts, speaker, wakeLock, starting = false;
// The text model this run hears with, and how it was loaded ({w, m, stored,
// model, gpu}); after a Stop it is kept (keptStt) until the words it owes
// are in (talk.afterOwed), and a Start meanwhile with the same settings
// takes it again.
let sttRun = null, keptStt = null;
// kept: this start's files are all stored here already (integrity.js), so
// nothing should be downloaded and no download is shown, unless bytes do
// come from the server after all (netAtStart: how many had, in this page,
// when this start began).
let kept = false, netAtStart = 0;
// The device's voice failed this run: switching (Auto: the natural voice is
// being got ready) or voiceless (nothing can say the agent's lines). run
// counts starts and stops, so a switch that ends after a Stop is dropped.
let switching = false, voiceless = false, run = 0;
// spoke: a line has been said out loud in this run. misses: lines in a row
// the device's voice failed (engine.js).
let spoke = false, misses = 0;

// Before anything is loaded: every file from /voice-assets/ is checked
// against reminal's own list of hashes (integrity.js).
guardFetch();
guardWorklets();
whenRefused(() => { if (talk.running) refusedWhileOn(); });

// What voice needs from the browser. Without it, it says so and Start stays
// off, rather than half-working.
function missing() {
  if (typeof WebAssembly !== 'object') return 'WebAssembly';
  if (!window.AudioWorklet || !window.AudioContext) return 'AudioWorklet';
  if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) return 'microphone access';
  let module = false;
  try { new Worker(URL.createObjectURL(new Blob([''], { type: 'text/javascript' })), { get type() { module = true; return 'module'; } }).terminate(); } catch (_) {}
  return module ? '' : 'module workers';
}

// The page's own scripts from /voice-assets/: the ONNX runtime the
// voice-activity model and the turn model run on, then the voice-activity
// model's library (which expects the runtime as the global `ort`).
async function loadPageScripts() {
  if (!window.ort) await loadScript(ORT_PAGE_SCRIPT);
  if (!window.vad) await loadScript(VAD_SCRIPT);
}

// What went wrong, in words for the person.
function plainError(e) {
  const why = describe(e);
  const bad = /^refused (.+)$/.exec(why);
  const cut = /^cut short (.+)$/.exec(why);
  if (cut) return `A voice file kept ending early as it downloaded, so voice could not start (${cut[1]}). Check the connection, then Start again.`;
  if (bad) return `A voice file did not match the version this reminal expects, so it was not used (${bad[1]}).`;
  if (/Failed to fetch|NetworkError|Load failed|404|502/.test(why)) return 'Voice could not download its models. Its relay gets them from live.reminal.app (or the address in REMINAL_VOICE_ASSETS) and could not reach it.';
  if (/Permission|NotAllowed/i.test(why)) return 'The microphone was not allowed. Allow it for this site, then Start again.';
  return why;
}

// ---------- loading ----------
const downloads = {};
function progress(who, p) {
  if (!starting && !switching) return; // late news from a start that has failed
  downloads[who + p.file] = [p.loaded, p.total];
  let got = 0, all = 0;
  for (const k in downloads) { got += downloads[k][0]; all += downloads[k][1]; }
  // p.net: bytes that worker has had from the server.
  if (kept && (p.net > 0 || fetchedBytes() > netAtStart)) kept = false; // a real download: shown as one
  if (kept) { panel.loadingNote('Getting hearing and voice ready (a few seconds).'); return; }
  panel.loadingNote(got >= all ? 'Downloaded. Getting hearing and voice ready (a few seconds).' : `Downloading models, once: ${(got / 1e6).toFixed(0)} of ${(all / 1e6).toFixed(0)} MB`);
}

// A worker that answers 'ready' once loaded; its other messages go to onMsg.
// stored: whether every file it fetched has its copy stored, which it says
// a little later (stored.js: storedAnswer).
function loadWorker(file, load, onMsg) {
  return new Promise((resolve, reject) => {
    const w = new Worker(file, { type: 'module' });
    let ready = false;
    const kept = storedAnswer(T.storedAnswerMs);
    // Once loaded, an error it did not catch (or a crash) is the worker
    // lost: onMsg is told, as its requests will get no answer.
    w.onerror = (e) => {
      if (!ready) { reject(new Error(file + ' failed: ' + (e.message || 'error'))); return; }
      if (e.preventDefault) e.preventDefault();
      onMsg({ type: 'lost', message: file + ' failed: ' + (e.message || 'error') });
    };
    w.onmessageerror = () => { if (ready) onMsg({ type: 'lost', message: file + ': a message could not be read' }); };
    w.onmessage = ({ data: m }) => {
      if (m.type === 'progress') progress(file, m);
      else if (m.type === 'ready') { ready = true; kept.expect(); resolve({ w, m, stored: kept.answer }); }
      else if (m.type === 'stored') kept.tell(m.ok);
      else if (m.type === 'error' && !ready) reject(new Error(m.message));
      else onMsg(m);
    };
    w.postMessage({ type: 'load', ...load });
  });
}

// Your words, the natural voice if it is used, and the turn model, at once.
// The natural voice slower than 1.5x real time cannot keep ahead of itself
// (every answer starts late): Auto uses the device's voice then.
async function loadModels(s) {
  let natural = panel.naturalVoiceChosen();
  // From each worker, whether every file it fetched has its copy stored: ran,
  // the workers this start runs with; all, those and a natural voice dropped as too slow.
  const stored = { ran: [], all: [] };
  const hearing = (keptHearing(s) || loadWorker('stt-worker.js', { model: s.stt, gpu: s.gpu }, (m) => talk.onWords(m))).then(({ w, m, stored: kept }) => {
    stt = w; sttRun = { w, m, stored: kept, model: s.stt, gpu: s.gpu }; stored.ran.push(kept); stored.all.push(kept);
  });
  const voice = !natural ? Promise.resolve() : loadWorker('tts-worker.js', { v: s.who }, (m) => speaker.onWorker(m)).then(({ w, m, stored: kept }) => {
    // Dropped as too slow, but it fetched its files: it is ended once it has said whether they were stored.
    if (!naturalKept(s.voice, m.speed)) { natural = false; stored.all.push(kept); kept.then(() => w.terminate()); }
    else { tts = w; stored.ran.push(kept); stored.all.push(kept); }
    return m.speed;
  });
  const [, speed, turnModel] = await Promise.all([hearing, voice, loadTurnModel()]);
  turnModel.slow = turnModel.ms > T.slowTurnModelMs;
  panel.loadingNote('');
  return { natural, speed: natural ? speed : 0, turnModel, stored: { ran: allSaidStored(stored.ran), all: allSaidStored(stored.all) } };
}

// ---------- the mic ----------
// One stream for the page, whatever hears it: on-device voice (through the
// voice-activity model) or a mode an add-on adds.
let micShared = null;
async function micStream() {
  if (micShared && micShared.getAudioTracks().some((t) => t.readyState === 'live')) return micShared;
  const stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true } });
  // A phone call or another app can take the mic away: say so, never
  // sit there looking like it is listening.
  stream.getAudioTracks().forEach((t) => { t.onended = () => { if (current) panel.status('The microphone stopped, maybe for a call. Tap Stop, then Start.'); }; });
  micShared = stream;
  return stream;
}
function releaseMic() {
  if (micShared) micShared.getTracks().forEach((t) => { try { t.stop(); } catch (_) {} });
  micShared = null;
}

// ---------- a voice run: the one shape every mode's run has ----------
// Every mode (on-device voice, one an add-on adds, any
// added later) starts runs of one shape, and this file drives the one run
// there is (current) through it alone: the mic button's state and bars,
// Start and Stop (the panel's, the mic dock's, the viewer's), Mute and Hold,
// the agent's lines to say, and the session told someone listens. A new
// mode needs nothing of the mic button, the popup or the panel's Start.
//
// A run (VoiceRun):
//   name        its mode's name
//   running     live and not stopped: it hears you and speaks
//   muted       it hears nothing for now (its Mute)
//   speaks      false while it cannot say the agent's lines (left out: it can)
//   why         (only while speaks is false; left out: none) why, one short
//               word, which the session is told with it
//   level()     {you, it}: your level and the agent's now, raw: each an
//               RMS (0 to 1). No mode curves its own: the bars' one curve
//               (level.js levelOf) is put on here, the same for every mode
//   stop()      the person's Stop. A run with resume() is kept, stopped,
//               for it; one with none ends (hooks.ended)
//   resume()    (only where it has one) Start again, the same run
//   close()     ended for good: the page goes, or its mode is taken away
//   mute()      Mute, or Unmute: it hears nothing, as on-device voice's
//               (nothing heard goes anywhere, the agent's voice is not
//               dipped under yours, a turn under way is dropped)
//   hold(on)    Hold, held (true) or let go (false), as on-device voice's:
//               "I am not finished". Held while it talks it stops; held,
//               nothing ends your turn; let go, it answers at once
//   say(text, how)    (only where it has one) a line of the agent's, from
//               the viewer, to say (how: {voice, pace}, or null)
// A mode: { name, chosen() (whether Start starts it now), start(hooks),
// picked() (optional: told when the person changes Mode) }.
// Modes are asked newest first (addMode); on-device voice, the first added,
// is chosen always, so it is the last asked. start is given hooks:
//   began(run)         it runs, or is getting ready: the current run
//   changed()          its running, muted or speaks changed by itself
//   ended(run)         it is over
//   status(text, cls)  the panel's line, and the mic button's border
//   send(t, data)      a message to the viewer (what was said: said, part, cut)
//   fallback(msg)      it could not start, or cannot go on: on-device voice
//                      starts, msg shown above it
// Words heard are held back while the viewer has a key sheet open, in one
// place for every mode: where the viewer takes this frame's messages
// (voiceui.js heardWords), before anyone could type or hold them.
const modes = [];
let current = null;
function addMode(m) { modes.unshift(m); }
const chosenMode = () => modes.find((m) => m.chosen());
const isRunning = () => !!current && current.running;
const hooks = {
  began(r) { current = r; sync(); },
  changed() { sync(); },
  ended(r) { if (current === r) current = null; sync(true); },
  status: (text, cls) => panel.status(text, cls),
  send: (t, data) => send(t, data),
  fallback(msg) { if (msg) panel.addDivider(msg); deviceMode.start(hooks); },
};

// The mic button shows the panel's line and the current run: whether it
// runs and is muted (state), and while it runs its levels, from one loop.
// Sent with every line, and whenever the run begins, stops, starts again,
// changes or ends. The session is told at once when voice comes to run
// (someone listens) and when it stops (no one does), here alone: once when
// a run stops, and once when one ends with none running, even one that
// never ran (a start that failed).
let shown = { text: '', cls: '' }, levelsOn = false, speaksWas = true;
// The current run's raw levels, as the bars show them.
const bars = (l) => l && { you: levelOf(l.you), it: levelOf(l.it) };
function sync(ended = false) {
  const on = isRunning(), muted = !!current && !!current.muted;
  send('state', { text: shown.text, cls: shown.cls, running: on, muted });
  panel.showMuted(muted); // the panel's Mute, for every mode alike
  const speaks = !current || current.speaks !== false;
  if (on && !levelsOn) { levelsOn = true; startLevels(() => (current ? bars(current.level()) : null)); listening(); }
  // Running, and whether it can say lines changed (speaks): told at once,
  // not at the next beat.
  else if (on && speaks !== speaksWas) listening();
  else if (!on && (levelsOn || ended)) {
    if (levelsOn) { levelsOn = false; stopLevels(); }
    notListening();
  }
  speaksWas = speaks;
}
panel.onStatusChange((text, cls) => { shown = { text, cls }; sync(); });

// Start, whichever button: a stopped run starts again while its mode is
// still the one chosen; otherwise it ends, and the chosen mode starts. A
// run getting ready (not running, no resume) is left to it.
function startPressed() {
  if (lacking) return;
  if (current && !current.running && current.resume) {
    if (chosenMode() === modeOf(current)) { current.resume(); sync(); return; }
    current.close();
  }
  if (current) return;
  chosenMode().start(hooks);
}
const modeOf = (r) => modes.find((m) => m.name === r.name);
function stopPressed() { if (isRunning()) { current.stop(); sync(); } }

// ---------- Mode: the one setting shown ----------
// Settings show one choice, always: Mode, whose values the other rows keep
// (voice.html: the .full rows stay hidden, their values in use). This
// device is its own option, in these words; a mode an add-on adds follows
// it with its own (modeOption), each with the line Mode shows when chosen.
const DEVICE_MODE = { label: 'Mode', name: 'On this device', sub: 'Hearing and the voice stay on this device, and only text is sent.' };
// Its value in Mode, and its mode's and run's name (voice.html's option).
const DEVICE_MODE_NAME = 'device';
$('modename').textContent = DEVICE_MODE.label;
$('modedevice').textContent = DEVICE_MODE.name;
$('modesub').textContent = DEVICE_MODE.sub;
const modeOptions = new Map();
// modeLine: Mode's line, for the option chosen.
function modeLine() {
  const o = modeOptions.get($('mode').value);
  $('modesub').textContent = o ? o.sub : DEVICE_MODE.sub;
}
// modeOption: mode name's option in Mode, in its words {name, sub}, chosen
// or not; with no words, none (and this device chosen if it was).
function modeOption(name, words, chosen) {
  let o = modeOptions.get(name);
  if (words) {
    if (!o) {
      o = { el: document.createElement('option') };
      o.el.value = name;
      $('mode').append(o.el);
      modeOptions.set(name, o);
    }
    o.el.textContent = words.name;
    o.sub = words.sub;
    $('mode').value = chosen ? name : DEVICE_MODE_NAME;
  } else if (o) {
    o.el.remove();
    modeOptions.delete(name);
    if ($('mode').value === name || !modeOptions.has($('mode').value)) $('mode').value = DEVICE_MODE_NAME;
  }
  modeLine();
}
// The person's choice: Mode's line, each mode told (picked), and the
// download note for it.
$('mode').addEventListener('change', () => {
  modeLine();
  for (const m of modes) if (m.picked) m.picked();
  downloadNote();
});
// The download note above Start is this device's voice's: hidden while
// another mode is chosen or running, and back once this device's voice
// starts or runs.
function downloadNote() {
  // Not this device's: the run there is (getting ready, running or
  // stopped), or with none the mode Start would start.
  const notDevice = current ? current.name !== deviceRun.name : chosenMode() !== deviceMode;
  $('load').hidden = notDevice;
}
// An AudioContext a mode made in a tap, lent to on-device voice as it takes
// over (lendAudio), so its sound is unlocked there too.
let lentCtx = null;
function takeLentAudio() {
  const c = lentCtx;
  lentCtx = null;
  return c && c.state !== 'closed' ? c : null;
}

// ---------- add-ons: a mode the viewer adds ----------
// The viewer may add a mode of its own: a message of a type this file does
// not take, naming a module of this folder (addon: 'name.js'), has it
// loaded and added (its addTo, given the frame below). Every message of a
// type this file does not take then goes to it, in order, those that come
// while it loads held until it has. This file knows no add-on by name, nor
// any of their messages or words.
// The name comes in a message, so: messages come only from the page that
// framed this one, on its own origin (bridge.js onMessage); a name is only
// a plain file of this folder (ADDON); one add-on a frame, named once (a
// second, different name is refused); and a module that fails to load,
// has no addTo, or gives back no onMessage is let go, logged, the frame
// going on as without it.
const ADDON = /^[a-z][a-z0-9]*\.js$/;
const frame = {
  addMode,
  modeOption,
  hooks,
  micStream,
  releaseMic,
  micLevel,
  downloadNote,
  lendAudio: (c) => { lentCtx = c; },
};
// addonName: the one add-on this frame was named (none yet: ''); addon:
// what its addTo gave back, once loaded; loading: while it loads, with
// the messages held meanwhile (held).
let addonName = '', addon = null, loading = false, held = [];
const loadAddon = (src) => import(`./${src}`);
function startAddon(name) {
  addonName = name;
  loading = true;
  loadAddon(name)
    .then((mod) => {
      const a = mod && typeof mod.addTo === 'function' ? mod.addTo(frame) : null;
      if (a && typeof a.onMessage === 'function') addon = a;
      else log('not an add-on', name);
    })
    .catch((e) => log('could not load', name, describe(e)))
    .finally(() => {
      loading = false;
      const h = held;
      held = [];
      h.forEach(toAddons);
    });
}
function toAddons(m) {
  if (typeof m.addon === 'string' && m.addon !== addonName) {
    if (addonName) log('refused a second add-on', m.addon);
    else if (ADDON.test(m.addon)) startAddon(m.addon);
  }
  if (loading) { held.push(m); return; }
  if (!addon) return;
  try { addon.onMessage(m); } catch (e) { log('add-on failed', describe(e)); }
}

// ---------- on-device voice, as a voice run ----------
// The run there is from Start (getting ready, not yet running) until Stop
// or a start that failed (shutDown ends it). Stop ends it: no resume.
const deviceRun = {
  name: DEVICE_MODE_NAME,
  get running() { return talk.running; },
  get muted() { return talk.muted; },
  get speaks() { return !voiceless; },
  level() { const you = micLevel(); return { you: talk.muted ? 0 : you, it: talk.agentLevel() }; },
  stop: () => stop(),
  close() { talk.close(); shutDown(true); },
  mute: () => talk.toggleMute(),
  hold: (on) => (on ? talk.holdDown : talk.holdUp)(),
  say: (text, how) => talk.agentSaid(how ? talk.line(text, how) : text),
};
const deviceMode = { name: deviceRun.name, chosen: () => true, start: () => { start(); } };

// ---------- start / stop ----------
async function start() {
  if (talk.running || starting || lacking) return;
  starting = true;
  hooks.began(deviceRun);
  downloadNote();
  const s = panel.settings();
  panel.startButton({ label: 'Start', disabled: true });
  panel.lockSettings(true);
  try {
    ctx = takeLentAudio() || new AudioContext();
    // Unlocks the device's voice while this is still a tap (Auto may fall back to it).
    if (s.voice !== 'kokoro') speechSynthesis.speak(new SpeechSynthesisUtterance(' '));
    panel.status('Loading');
    const t0 = performance.now();
    const wanted = keptKey(s, panel.naturalVoiceChosen());
    kept = await isKept(localStorage, wanted);
    netAtStart = fetchedBytes();
    await loadPageScripts();
    const { natural, speed, turnModel, stored } = await loadModels(s);
    speaker = new Speaker(speakerEvents());
    await speaker.open({ ctx, natural, tts, speed, guard: s.guard, pace: s.pace, voice: s.who });
    const runtime = await pageRuntime();
    mic = await vad.MicVAD.new({
      model: 'v5', baseAssetPath: VAD, startOnLoad: false,
      ortConfig: (o) => { o.env.wasm.wasmPaths = runtime; }, // its runtime, checked (it sets its own first)
      onFrameProcessed: talk.onFrame,
      getStream: micStream,
    });
    // A library may carry on without a file it was refused: any refusal, now or
    // later (whenRefused), stops voice, plainly.
    if (refusal()) throw new Error('refused ' + refusal());
    mic.start();
    try { wakeLock = await navigator.wakeLock.request('screen'); } catch (_) {}
    talk.start({ stt, restartStt: restartHearing, speaker, turnModel, nods: () => panel.settings().nods });
    panel.startButton({ label: 'Stop', stop: true });
    panel.showRunning(true);
    hooks.changed(); // it runs: the mic button shows it, and its levels
    if (refusal()) refusedWhileOn(); // refused while it was starting
    remember(s, wanted, natural, stored).catch(() => {});
    log('started', Math.round(performance.now() - t0) + ' ms', natural ? 'kokoro' : 'built-in', kept ? 'from storage' : 'downloaded');
  } catch (e) {
    starting = false;
    log('could not start', String((e && e.message) || e));
    shutDown();
    panel.status('Could not start');
    panel.loadingNote(plainError(e));
  } finally {
    starting = false;
  }
}

// A file refused once voice was on: it stops, and says which.
function refusedWhileOn() {
  stop();
  panel.status('Could not start');
  panel.loadingNote(plainError(new Error('refused ' + refusal())));
}

// A start that worked, and whose every file has its checked copy stored
// (here and in the workers), is remembered: the same start again downloads
// nothing, and the panel says so (stored.js: startsStored says which). A
// device that could not store them (out of space) is not told they are
// there. Then the browser is asked to keep the storage, and copies of files
// that have since changed are removed.
async function remember(s, wanted, natural, stored) {
  const here = await allStored();
  const keys = startsStored({ ran: keptKey(s, natural), chosen: wanted, ranStored: here && await stored.ran, allStored: here && await stored.all });
  if (!keys.length) { log('not all voice files could be stored on this device'); return; }
  keys.forEach((k) => noteKept(localStorage, k));
  keepForGood(localStorage);
  const dropped = await dropSuperseded();
  if (dropped) log('removed', dropped, 'older voice files');
}

function stop() {
  talk.stop();
  shutDown();
  panel.status('Stopped');
}

// The text model a Stop kept, for a Start with the same settings; one with
// other settings is ended (words it still owed go at their give-up).
function keptHearing(s) {
  const k = keptStt;
  keptStt = null;
  if (!k) return null;
  if (k.model === s.stt && k.gpu === s.gpu) return Promise.resolve(k);
  k.w.terminate();
  return null;
}

// A new text model for the run whose one went wrong (talk's modelGone): the
// same model and settings, loaded again. After a Stop it is kept for the
// words still owed, as the old one was; a Close or another run lets it go.
function restartHearing() {
  const run = sttRun || keptStt, dead = run && run.w;
  if (!run) return Promise.resolve(null);
  log('hearing started again');
  return loadWorker('stt-worker.js', { model: run.model, gpu: run.gpu }, (m) => talk.onWords(m)).then(({ w }) => {
    // The run that still has the old one: this one, kept by a Stop, or taken
    // again by a Start since.
    const now = [sttRun, keptStt].find((r) => r && r.w === dead);
    if (!now) { w.terminate(); return null; }
    now.w = w;
    if (now === sttRun) stt = w;
    return w;
  });
}

// closing: the frame is torn down, and the text model goes now. Otherwise
// (Stop) it is kept until the words it owes are in, then ended.
function shutDown(closing = false) {
  // Its destroy may be async and refuse when stopped as it was starting.
  try { const r = mic && mic.destroy(); if (r && r.catch) r.catch(() => {}); } catch (_) {}
  try { wakeLock && wakeLock.release(); } catch (_) {}
  kept = false;
  if (speaker) speaker.close();
  if (tts) tts.terminate();
  const k = sttRun;
  sttRun = null;
  if (k && closing) k.w.terminate();
  else if (k) { keptStt = k; talk.afterOwed(() => { if (keptStt === k) { keptStt = null; k.w.terminate(); } }); }
  try { ctx && ctx.close(); } catch (_) {}
  hooks.ended(deviceRun);
  if (!current) releaseMic(); // another run may hear with it
  mic = stt = tts = speaker = wakeLock = null;
  spoke = false; misses = 0;
  switching = voiceless = false; run++;
  panel.startButton({ label: 'Start' });
  panel.showRunning(false);
  downloadNote();
}

// Back from another app or a locked screen: the screen-awake lock was let go
// and the audio may have been suspended.
document.addEventListener('visibilitychange', async () => {
  if (document.visibilityState !== 'visible' || !talk.running) return;
  try { if (ctx.state !== 'running') await ctx.resume(); } catch (_) {}
  try { wakeLock = await navigator.wakeLock.request('screen'); } catch (_) {}
});

// Voice is on while a run runs, whichever mode (not stopped): the session
// is told every few seconds, so the agent's speak works only while someone
// listens, however long its turn takes.
// voice: false while the run cannot say its lines (speaks false), so speak
// tells the agent they were not heard rather than "Spoken."; with its why,
// when the run says one.
// LISTEN_BEAT_MS: how often; well under how long the receiving side holds
// one, so a lost beat does not end the listening.
const LISTEN_BEAT_MS = 3000;
function listening() {
  const speaks = !current || current.speaks !== false;
  const why = !speaks && typeof current.why === 'string' ? current.why : '';
  send('listening', { on: true, voice: speaks, ...(why ? { why } : {}) });
}
const notListening = () => send('listening', { on: false });
setInterval(() => { if (isRunning()) listening(); }, LISTEN_BEAT_MS);

// ---------- the device's voice failing ----------
const heard = (r) => { spoke = true; misses = 0; talk.replyHeard(r); };
const speakerEvents = () => ({ started: talk.replyStarted, heard, finished: talk.replyFinished, failed: deviceVoiceFailed });

// A line the device's voice could not say (a browser with no speech engine
// reports "synthesis-failed" for every line, and makes no sound): not heard,
// and the session is told. One failed line is not that (engine.js: afterMiss):
// the voice is kept. A voice that has said nothing and keeps failing has
// none: Auto uses the natural voice from then on, however slow it is here
// (slow speech is better than none), and a person who picked the device's
// voice is told it has none.
function deviceVoiceFailed(r, text, why) {
  if (!talk.running) return;
  talk.lineUnheard(r, text);
  if (switching || voiceless) return;
  misses++;
  const what = afterMiss({ choice: panel.settings().voice, spoke, misses });
  log('device voice failed:', why, what);
  if (what === 'stay') return;
  voiceless = true;
  listening();
  if (what === 'switch') switchToNatural();
  else panel.loadingNote('This device has no voice of its own, so the agent answers on screen, not out loud. Pick Natural or Auto in the settings, then Start again.');
}

async function switchToNatural() {
  const mine = run, s = panel.settings();
  switching = true; kept = false; // the natural voice may still have to download
  panel.loadingNote('This device has no voice of its own, so the natural voice is used. Getting it ready (it downloads once).');
  let w;
  try {
    const got = await loadWorker('tts-worker.js', { v: s.who }, (m) => speaker && speaker.onWorker(m));
    w = got.w;
    if (mine !== run) { w.terminate(); return; } // stopped meanwhile
    const next = new Speaker(speakerEvents());
    await next.open({ ctx, natural: true, tts: w, speed: got.m.speed, guard: s.guard, pace: s.pace, voice: s.who });
    if (mine !== run) { next.close(); w.terminate(); return; }
    speaker.close();
    tts = w; speaker = next;
    talk.useSpeaker(next);
    switching = voiceless = false;
    listening();
    panel.loadingNote('This device has no voice of its own, so the natural voice is used.' + (keepsUp(got.m.speed) ? '' : ' It is slow on this device, so answers take a while to start.'));
    log('switched to the natural voice', got.m.speed.toFixed(1) + 'x');
  } catch (e) {
    if (mine !== run) return;
    if (w) w.terminate();
    switching = false; // still voiceless
    log('natural voice failed too:', String((e && e.message) || e));
    panel.loadingNote('This device has no voice of its own, and the natural voice could not load either, so the agent answers on screen, not out loud. ' + plainError(e));
  }
}

// ---------- the panel's controls ----------
const typing = (e) => e.target.tagName === 'SELECT' || e.target.tagName === 'INPUT';
$('go').addEventListener('click', () => (isRunning() ? stopPressed() : startPressed()));
// Close only hides the panel: voice, whichever mode, runs on in the
// background until Stop (here, or the mic's dock) stops it.
$('close').addEventListener('click', () => send('close'));
// The frame torn down (its page left or reloaded): everything goes now,
// words still owed with it (on-device voice's, after a Stop), and nothing
// is sent after.
window.addEventListener('pagehide', () => {
  if (current) current.close();
  talk.close();
  if (keptStt) { keptStt.w.terminate(); keptStt = null; }
  if (sttRun || tts || mic || speaker) shutDown(true);
});
// Mute and Hold: the current run's (every run has them).
const mute = () => { if (current) { current.mute(); sync(); } };
const hold = (on) => { if (current) current.hold(on); };
$('hold').addEventListener('pointerdown', (e) => { e.preventDefault(); hold(true); });
['pointerup', 'pointercancel', 'pointerleave'].forEach((ev) => $('hold').addEventListener(ev, () => hold(false)));
$('mute').addEventListener('click', mute);
document.addEventListener('keydown', (e) => {
  if (e.repeat || !isRunning() || typing(e)) return;
  if (e.code === 'Space') { e.preventDefault(); hold(true); }
  else if (e.code === 'KeyM') mute();
});
document.addEventListener('keyup', (e) => { if (e.code === 'Space') hold(false); });
const lacking = missing();
// Start is off in the page until here, where everything it needs is wired:
// a tap before this would do nothing.
panel.startButton({ label: 'Start', disabled: !!lacking });
panel.initSettings().then(() => {
  if (!lacking) return;
  panel.startButton({ label: 'Start', disabled: true });
  panel.status('Voice does not work in this browser yet');
  panel.loadingNote(`It needs ${lacking}, which this browser does not have.`);
});

// ---------- the viewer ----------
onMessage((m) => {
  switch (m.t) {
    // (voice, pace: a line to be said in a voice of its own; the viewer sends neither.)
    case 'speak': {
      if (typeof m.text !== 'string') break;
      const voice = typeof m.voice === 'string' && /^[a-z]{2}_[a-z]{2,20}$/.test(m.voice) ? m.voice : '';
      const pace = +m.pace >= 0.5 && +m.pace <= 2 ? +m.pace : 0;
      if (current && current.say) current.say(m.text, voice || pace ? { voice, pace } : null);
      break;
    }
    case 'notice': talk.notTyped(String(m.why || '')); break;
    case 'agent': talk.agentStateIs(String(m.state || '')); break;
    case 'session': talk.sessionSwitched(String(m.id || ''), String(m.name || '')); break;
    case 'name': if (typeof m.name === 'string') panel.setAgentName(m.name); break;
    case 'stop': stopPressed(); break;
    // From the mic button's swipe-up dock: as the panel's own buttons.
    case 'cmd':
      if (m.c === 'start') { if (!isRunning()) startPressed(); }
      else if (m.c === 'stop') stopPressed();
      else if (m.c === 'mute') mute();
      else if (m.c === 'hold') hold(!!m.on);
      break;
    // Anything else is an add-on's (toAddons).
    default: toAddons(m);
  }
});

// The modes, newest asked first: on-device voice last, chosen always; an
// add-on's comes after.
addMode(deviceMode);
send('ready');

// For the end-to-end tests (addMode: a mode of a test's own, as these are added).
window.__voice = { T, Speakable, recentLevels, addMode, get parts() { return talk.partsSent; } };
