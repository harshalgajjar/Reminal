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
import { startLevels, stopLevels, recentLevels } from './level.js';
import { send, onMessage } from './bridge.js';
import { afterMiss, naturalKept, keepsUp, naturalFailFallsBack } from './engine.js';
import * as panel from './panel.js';
import * as talk from './conversation.js';

const { $ } = panel;
const log = (...a) => console.log('[voice]', ...a);

let ctx, mic, stt, tts, speaker, wakeLock, starting = false;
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
  if (isMemoryError(why)) return "This device ran out of memory while getting voice ready. It's already using the lighter setup, so voice can't run in the browser here yet. Everything else works as usual.";
  return why;
}

// A start that failed for want of memory (so the panel offers Try again, since
// how much a tablet has free varies), told apart from a refusal or a download.
function isMemoryError(e) {
  return /out of memory|no available backend|initWasm/i.test(typeof e === 'string' ? e : describe(e));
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
// stored: whether every file it fetched has its copy stored, which it says
// a little later (stored.js: storedAnswer).
function loadWorker(file, load, onMsg) {
  return new Promise((resolve, reject) => {
    const w = new Worker(file, { type: 'module' });
    let ready = false;
    const kept = storedAnswer(T.storedAnswerMs);
    w.onerror = (e) => reject(new Error(file + ' failed: ' + (e.message || 'error')));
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

// Your words, the natural voice if it is used, and the turn model. The models
// load one after another, not all at once: each worker's warm-up buffers are
// freed by the time it says 'ready', so the next model is not instantiated on
// top of them. That keeps the peak memory down, which is what a device with a
// tight WebAssembly cap (an iPad asked for the desktop site) runs short of.
// The natural voice slower than 1.5x real time cannot keep ahead of itself
// (every answer starts late): Auto uses the device's voice then.
// onStage names the model being loaded, for a start that fails (start()).
async function loadModels(s, onStage) {
  let natural = panel.naturalVoiceChosen();
  // From each worker, whether every file it fetched has its copy stored: ran,
  // the workers this start runs with; all, those and a natural voice dropped as too slow.
  const stored = { ran: [], all: [] };
  const notes = [];

  // Hearing first: a start always needs to hear, whatever the voice setting.
  onStage('hearing');
  {
    const { w, m, stored: kept } = await loadWorker('stt-worker.js', { model: s.stt, gpu: s.gpu }, (m) => talk.onWords(m));
    stt = w; stored.ran.push(kept); stored.all.push(kept); notes.push(`hearing ${m.device} (${(m.ms / 1000).toFixed(1)} s)`);
  }

  // Then the natural voice, if it is used, on its own rather than beside hearing.
  let speed = 0;
  if (!natural) notes.push('voice built-in');
  else {
    onStage('voice');
    try {
      const { w, m, stored: kept } = await loadWorker('tts-worker.js', { v: s.who }, (m) => speaker && speaker.onWorker(m));
      let note = `Kokoro ${m.device}${m.device === 'wasm' ? (m.isolated ? ' multi-thread' : ' one thread') : ''}, ${m.speed.toFixed(1)}x real time (${(m.ms / 1000).toFixed(1)} s)`;
      // Dropped as too slow, but it fetched its files: it is ended once it has said whether they were stored.
      if (!naturalKept(s.voice, m.speed)) { note += ': too slow here, so the built-in voice is used'; natural = false; stored.all.push(kept); kept.then(() => w.terminate()); }
      else { tts = w; stored.ran.push(kept); stored.all.push(kept); if (!keepsUp(m.speed)) note += ' (slow here: the built-in voice will feel quicker)'; }
      notes.push(note);
      speed = m.speed;
    } catch (e) {
      // The natural voice could not start at all (for example, not enough memory
      // for its model). engine.js decides: under Auto the device's own voice is
      // used instead, as it is for one too slow; picked by name, it is an error.
      if (!naturalFailFallsBack(s.voice)) throw e;
      natural = false;
      notes.push('the natural voice could not start here, so the built-in voice is used');
      log('natural voice could not start, using built-in', String((e && e.message) || e));
    }
  }

  // The turn model is small and runs in the page; it loads last, on its own.
  onStage('turn-model');
  const turnModel = await loadTurnModel();
  turnModel.slow = turnModel.ms > T.slowTurnModelMs;
  notes.push(`turn model ${Math.round(turnModel.ms)} ms${turnModel.slow ? ' (slow here: pauses end turns)' : ''}`);
  panel.timeModels(notes.join(', '));
  panel.loadingNote('');
  return { natural, speed: natural ? speed : 0, turnModel, stored: { ran: allSaidStored(stored.ran), all: allSaidStored(stored.all) } };
}

// ---------- start / stop ----------
async function start() {
  if (talk.running || starting || lacking) return;
  starting = true;
  const s = panel.settings();
  panel.startButton({ label: 'Start', disabled: true });
  panel.lockSettings(true);
  // The model being loaded (loadModels names its own), so a start that fails
  // can say where. diagnose() turns it into a line for the person on a device
  // we cannot reach otherwise.
  let stage = 'init';
  const setStage = (at) => { stage = at; };
  try {
    ctx = new AudioContext();
    // Unlocks the device's voice while this is still a tap (Auto may fall back to it).
    if (s.voice !== 'kokoro') speechSynthesis.speak(new SpeechSynthesisUtterance(' '));
    panel.status('Loading');
    const t0 = performance.now();
    const wanted = keptKey(s, panel.naturalVoiceChosen());
    kept = await isKept(localStorage, wanted);
    netAtStart = fetchedBytes();
    setStage('page-scripts');
    await loadPageScripts();
    const { natural, speed, turnModel, stored } = await loadModels(s, setStage);
    setStage('speaker');
    speaker = new Speaker(speakerEvents());
    await speaker.open({ ctx, natural, tts, speed, guard: s.guard, pace: s.pace, voice: s.who });
    setStage('runtime');
    const runtime = await pageRuntime();
    setStage('mic');
    mic = await vad.MicVAD.new({
      model: 'v5', baseAssetPath: VAD, startOnLoad: false,
      ortConfig: (o) => { o.env.wasm.wasmPaths = runtime; }, // its runtime, checked (it sets its own first)
      onFrameProcessed: talk.onFrame,
      getStream: async () => {
        const stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true } });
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
    remember(s, wanted, natural, stored).catch(() => {});
    log('started', Math.round(performance.now() - t0) + ' ms', natural ? 'kokoro' : 'built-in', kept ? 'from storage' : 'downloaded');
  } catch (e) {
    starting = false;
    log('could not start', 'at', stage, String((e && e.message) || e));
    shutDown();
    panel.status('Could not start');
    panel.loadingNote(plainError(e));
    diagnose(stage, e);
    // How much memory a tablet has free varies, so a memory failure offers a
    // quiet Try again rather than leaving the bordered Start.
    if (isMemoryError(e)) panel.startButton({ label: 'Try again', link: true });
  } finally {
    starting = false;
  }
}

// A start that failed, said plainly for whoever is on the device: which model
// it was loading, the browser's raw words, whether the page is cross-origin
// isolated (so WebAssembly can use more than one thread) and what the browser
// says about its memory and cores. Appended, visibly, under the plain message,
// so a device we cannot reach otherwise can be read from a photo of the panel.
function diagnose(stage, e) {
  const raw = String((e && e.name ? e.name + ': ' : '') + ((e && e.message) || e));
  const line = [
    'stage ' + stage,
    'isolated ' + (self.crossOriginIsolated === true),
    'deviceMemory ' + (navigator.deviceMemory || '?'),
    'cores ' + (navigator.hardwareConcurrency || '?'),
    raw.slice(0, 400),
  ].join(' · ');
  $('load').textContent += '  —  [ ' + line + ' ]';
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

function shutDown() {
  // Its destroy may be async and refuse when stopped as it was starting.
  try { const r = mic && mic.destroy(); if (r && r.catch) r.catch(() => {}); } catch (_) {}
  try { wakeLock && wakeLock.release(); } catch (_) {}
  kept = false;
  if (speaker) speaker.close();
  [stt, tts].forEach((w) => w && w.terminate());
  try { ctx && ctx.close(); } catch (_) {}
  mic = stt = tts = speaker = wakeLock = null;
  spoke = false; misses = 0;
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

// Voice is on while this runs: the session is told every few seconds, so the
// agent's speak works only while someone listens.
// voice: false while nothing here can say its lines, so speak tells the agent
// they were not heard rather than "Spoken.".
const listening = () => send('listening', { on: true, voice: !voiceless });
setInterval(() => { if (talk.running) listening(); }, 3000);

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
