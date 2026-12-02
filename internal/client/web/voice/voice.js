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
//   route.js         a phone in a car or on a Bluetooth headset: which voice is heard there
//   panel.js         what is shown; tuning.js: every timing and threshold
//
// The voice-activity model (Silero, through vad-web) and the ONNX runtime it
// uses run in the page; every file comes from /voice-assets/, checked first.
import { ORT_PAGE_SCRIPT, VAD, VAD_SCRIPT, pageRuntime } from './assets.js';
import { guardFetch, guardWorklets, loadScript, describe, refusal, whenRefused, keptKey, isKept, noteKept, keepForGood, fetchedBytes } from './integrity.js';
import { T } from './tuning.js';
import { Speakable } from './speakable.js';
import { Speaker } from './speaker.js';
import { loadTurnModel } from './turn-model.js';
import { startLevels, stopLevels, recentLevels } from './level.js';
import { routeNow, changeNote, listsRoutes } from './route.js';
import { send, onMessage } from './bridge.js';
import * as panel from './panel.js';
import * as talk from './conversation.js';

const { $ } = panel;
const log = (...a) => console.log('[voice]', ...a);

let ctx, mic, stt, tts, speaker, wakeLock, starting = false;
// held: the microphone opened early on a phone (route.js needs its list of
// names), kept for the voice-activity model. routed: which note about a car or a
// Bluetooth headset is showing. usesNatural: the voice this run speaks with;
// guarded: it plays through the echo guard's audio element. LISTS: this
// browser lists the places a call can play (route.js).
let held = null, routed = '', usesNatural = false, guarded = false, guardWanted = false;
// kept: this start's files are all stored here already (integrity.js), so
// nothing should be downloaded and no download is shown, unless bytes do
// come from the server after all (netAtStart: how many had, in this page,
// when this start began).
let kept = false, netAtStart = 0;
const LISTS = listsRoutes(navigator);
const MIC = { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true };
const IN_CAR = 'A car or a Bluetooth headset is connected, so the natural voice is used: the phone\'s own voice is not heard there.';
const IN_CAR_OWN = 'A car or a Bluetooth headset is connected, and the phone\'s own voice may not be heard there. Pick Auto or Natural in the settings, then Start again.';
const CAR_JOINED = 'A car or a Bluetooth headset has connected. Tap Stop, then Start, to hear the agent there.';
const CAR_LEFT = 'The car or Bluetooth headset has disconnected. Tap Stop, then Start, so the agent does not hear its own voice from the loudspeaker.';
// The device's voice failed this run: switching (Auto: the natural voice is
// being got ready) or voiceless (nothing can say the agent's lines). run
// counts starts and stops, so a switch that ends after a Stop is dropped.
let switching = false, voiceless = false, run = 0;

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

// The viewer's mic button shows the same state as the panel.
panel.onStatusChange((text, cls) => send('state', { text, cls, running: talk.running, muted: talk.muted }));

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
function loadWorker(file, load, onMsg) {
  return new Promise((resolve, reject) => {
    const w = new Worker(file, { type: 'module' });
    let ready = false;
    w.onerror = (e) => reject(new Error(file + ' failed: ' + (e.message || 'error')));
    w.onmessage = ({ data: m }) => {
      if (m.type === 'progress') progress(file, m);
      else if (m.type === 'ready') { ready = true; resolve({ w, m }); }
      else if (m.type === 'error' && !ready) reject(new Error(m.message));
      else onMsg(m);
    };
    w.postMessage({ type: 'load', ...load });
  });
}

// Your words, the natural voice if it is used, and the turn model, at once.
// The natural voice slower than 1.5x real time cannot keep ahead of itself
// (every answer starts late): Auto uses the device's voice then.
async function loadModels(s, route) {
  let natural = panel.naturalVoiceChosen() || route.natural;
  const notes = [];
  const hearing = loadWorker('stt-worker.js', { model: s.stt, gpu: s.gpu }, (m) => talk.onWords(m)).then(({ w, m }) => {
    stt = w; notes.push(`hearing ${m.device} (${(m.ms / 1000).toFixed(1)} s)`);
  });
  const voice = !natural ? Promise.resolve(notes.push('voice built-in')) : loadWorker('tts-worker.js', { v: s.who }, (m) => speaker.onWorker(m)).then(({ w, m }) => {
    let note = `Kokoro ${m.device}${m.device === 'wasm' ? (m.isolated ? ' multi-thread' : ' one thread') : ''}, ${m.speed.toFixed(1)}x real time (${(m.ms / 1000).toFixed(1)} s)`;
    if (m.speed < 1.5 && s.voice === 'auto' && !route.natural) { note += ': too slow here, so the built-in voice is used'; natural = false; w.terminate(); }
    else { tts = w; if (m.speed < 1.5) note += ' (slow here: the built-in voice will feel quicker)'; }
    notes.push(note);
    return m.speed;
  });
  const [, speed, turnModel] = await Promise.all([hearing, voice, loadTurnModel()]);
  turnModel.slow = turnModel.ms > T.slowTurnModelMs;
  notes.push(`turn model ${Math.round(turnModel.ms)} ms${turnModel.slow ? ' (slow here: pauses end turns)' : ''}`);
  panel.timeModels(notes.join(', '));
  panel.loadingNote('');
  return { natural, speed: natural ? speed : 0, turnModel };
}

// ---------- start / stop ----------
async function start() {
  if (talk.running || starting || lacking) return;
  starting = true;
  const s = panel.settings();
  panel.startButton({ label: 'Start', disabled: true });
  panel.lockSettings(true);
  try {
    ctx = new AudioContext();
    // Unlocks the device's voice while this is still a tap (Auto may fall back to it).
    if (s.voice !== 'kokoro') speechSynthesis.speak(new SpeechSynthesisUtterance(' '));
    panel.status('Loading');
    const t0 = performance.now();
    // Chrome for Android lists a car or a Bluetooth headset only once the microphone is
    // allowed, and the voice is chosen from that list: so it opens the
    // microphone first, and the voice-activity model is handed the same one.
    if (LISTS) held = await navigator.mediaDevices.getUserMedia({ audio: MIC });
    const route = await routeNow(navigator.mediaDevices, s.voice, LISTS);
    const wanted = keptKey(s, panel.naturalVoiceChosen() || route.natural);
    kept = await isKept(localStorage, wanted);
    netAtStart = fetchedBytes();
    await loadPageScripts();
    const { natural, speed, turnModel } = await loadModels(s, route);
    usesNatural = natural; guardWanted = s.guard; guarded = natural && s.guard && !route.direct;
    routed = route.warn ? 'own' : route.natural ? 'start' : '';
    if (routed) panel.loadingNote(routed === 'own' ? IN_CAR_OWN : IN_CAR);
    speaker = new Speaker(speakerEvents());
    await speaker.open({ ctx, natural, tts, speed, guard: guarded, pace: s.pace, voice: s.who });
    const runtime = await pageRuntime();
    mic = await vad.MicVAD.new({
      model: 'v5', baseAssetPath: VAD, startOnLoad: false,
      ortConfig: (o) => { o.env.wasm.wasmPaths = runtime; }, // its runtime, checked (it sets its own first)
      onFrameProcessed: talk.onFrame,
      getStream: async () => {
        // No device is named: the browser then moves the sound by itself
        // when a car or a headset joins or leaves.
        const early = held && held.getAudioTracks().some((t) => t.readyState === 'live') ? held : null;
        held = null;
        const stream = early || await navigator.mediaDevices.getUserMedia({ audio: MIC });
        // A phone call or another app can take the mic away: say so, never
        // sit there looking like it is listening.
        stream.getAudioTracks().forEach((t) => { t.onended = () => { if (talk.running) panel.status('The microphone was taken away (a call?). Tap Stop, then Start.'); }; });
        return stream;
      },
    });
    // A library may carry on without a file it was refused: any refusal, now or
    // later (whenRefused), stops voice, plainly.
    if (refusal()) throw new Error('refused ' + refusal());
    mic.start();
    try { wakeLock = await navigator.wakeLock.request('screen'); } catch (_) {}
    talk.start({ stt, speaker, turnModel, nods: () => panel.settings().nods });
    panel.startButton({ label: 'Stop', stop: true });
    panel.showRunning(true);
    startLevels({ agentLevel: talk.agentLevel, muted: () => talk.muted });
    if (refusal()) refusedWhileOn(); // refused while it was starting
    // Everything this start used is stored now: the same start again downloads nothing.
    noteKept(localStorage, wanted); noteKept(localStorage, keptKey(s, natural));
    keepForGood(localStorage); // now that there is something to keep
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

function stop() {
  talk.stop();
  shutDown();
  panel.status('Stopped');
}

function shutDown() {
  // Its destroy may be async and refuse when stopped as it was starting.
  try { const r = mic && mic.destroy(); if (r && r.catch) r.catch(() => {}); } catch (_) {}
  try { wakeLock && wakeLock.release(); } catch (_) {}
  try { held && held.getTracks().forEach((t) => t.stop()); } catch (_) {} // opened early, never handed on
  held = null; routed = ''; usesNatural = guarded = guardWanted = kept = false;
  if (speaker) speaker.close();
  [stt, tts].forEach((w) => w && w.terminate());
  try { ctx && ctx.close(); } catch (_) {}
  mic = stt = tts = speaker = wakeLock = null;
  switching = voiceless = false; run++;
  stopLevels();
  panel.startButton({ label: 'Start' });
  panel.showRunning(false);
  send('listening', { on: false });
}

// Back from another app or a locked screen: the screen-awake lock was let go
// and the audio may have been suspended.
document.addEventListener('visibilitychange', async () => {
  if (document.visibilityState !== 'visible' || !talk.running) return;
  try { if (ctx.state !== 'running') await ctx.resume(); } catch (_) {}
  try { wakeLock = await navigator.wakeLock.request('screen'); } catch (_) {}
});

// A car or a Bluetooth headset that joins while voice is on. The browser
// moves the call there by itself; the phone's own voice does not follow, and
// neither does the echo guard's audio element, so a run on either says how
// to be heard there (route.js: changeNote). The note goes when the
// car or headset does.
if (navigator.mediaDevices && navigator.mediaDevices.addEventListener) {
  navigator.mediaDevices.addEventListener('devicechange', async () => {
    if (!talk.running) return;
    const mine = run, s = panel.settings();
    const route = await routeNow(navigator.mediaDevices, s.voice, LISTS);
    if (mine !== run || !talk.running) return;
    const note = changeNote(route, usesNatural, guarded, guardWanted);
    if (note) { routed = note; panel.loadingNote({ own: IN_CAR_OWN, restart: CAR_JOINED, left: CAR_LEFT }[note]); }
    else if (routed && (routed === 'left') === route.there) { routed = ''; panel.loadingNote(''); } // what the note was about is over
  });
}

// Voice is on while this runs: the session is told every few seconds, so the
// agent's speak works only while someone listens.
// voice: false while nothing here can say its lines, so speak tells the agent
// they were not heard rather than "Spoken.".
const listening = () => send('listening', { on: true, voice: !voiceless });
setInterval(() => { if (talk.running) listening(); }, 3000);

// ---------- the device's voice failing ----------
const speakerEvents = () => ({ started: talk.replyStarted, heard: talk.replyHeard, finished: talk.replyFinished, failed: deviceVoiceFailed });

// A line the device's voice could not say (a browser with no speech engine
// reports "synthesis-failed" for every line, and makes no sound): not heard,
// and the session is told. The first time, Auto switches to the natural
// voice for the rest of the run; a person who picked the device's voice is
// told it has none.
function deviceVoiceFailed(r, text, why) {
  if (!talk.running) return;
  talk.lineUnheard(r, text);
  if (switching || voiceless) return;
  log('device voice failed:', why);
  voiceless = true;
  listening();
  if (panel.settings().voice === 'auto') switchToNatural();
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
    // In a car the echo guard's audio element is not heard: straight through Web Audio there.
    const route = await routeNow(navigator.mediaDevices, s.voice, LISTS);
    await next.open({ ctx, natural: true, tts: w, speed: got.m.speed, guard: s.guard && !route.direct, pace: s.pace, voice: s.who });
    if (mine !== run) { next.close(); w.terminate(); return; }
    speaker.close();
    tts = w; speaker = next; usesNatural = true; guardWanted = s.guard; guarded = s.guard && !route.direct;
    talk.useSpeaker(next);
    switching = voiceless = false;
    listening();
    panel.loadingNote('This device has no voice of its own, so the natural voice is used.');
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
$('go').addEventListener('click', () => (talk.running ? stop() : start()));
$('close').addEventListener('click', () => send('close')); // voice stays on until Stop
$('hold').addEventListener('pointerdown', (e) => { e.preventDefault(); talk.holdDown(); });
['pointerup', 'pointercancel', 'pointerleave'].forEach((ev) => $('hold').addEventListener(ev, talk.holdUp));
$('mute').addEventListener('click', talk.toggleMute);
document.addEventListener('keydown', (e) => {
  if (e.repeat || !talk.running || typing(e)) return;
  if (e.code === 'Space') { e.preventDefault(); talk.holdDown(); }
  else if (e.code === 'KeyM') talk.toggleMute();
});
document.addEventListener('keyup', (e) => { if (e.code === 'Space') talk.holdUp(); });
$('pace').addEventListener('change', () => speaker && speaker.setPace(+$('pace').value));
$('who').addEventListener('change', () => speaker && speaker.setVoice($('who').value));
const lacking = missing();
// Start is off in the page until here, where everything it needs is wired:
// a tap before this would do nothing.
panel.startButton({ label: 'Start', disabled: !!lacking });
panel.initSettings(() => talk.running || starting).then(() => {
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
      talk.agentSaid(voice || pace ? talk.line(m.text, { voice, pace }) : m.text);
      break;
    }
    case 'notice': talk.notTyped(String(m.why || '')); break;
    case 'agent': talk.agentStateIs(String(m.state || '')); break;
    case 'session': talk.sessionSwitched(String(m.id || ''), String(m.name || '')); break;
    case 'name': if (typeof m.name === 'string') panel.setAgentName(m.name); break;
    case 'stop': if (talk.running) stop(); break;
    // From the mic button's swipe-up dock: as the panel's own buttons.
    case 'cmd':
      if (m.c === 'start') start();
      else if (m.c === 'stop' && talk.running) stop();
      else if (m.c === 'mute') talk.toggleMute();
      else if (m.c === 'hold') (m.on ? talk.holdDown : talk.holdUp)();
      break;
  }
});
send('ready');

// For the end-to-end tests.
window.__voice = { stats: panel.stats, T, Speakable, recentLevels, get parts() { return talk.partsSent; } };
