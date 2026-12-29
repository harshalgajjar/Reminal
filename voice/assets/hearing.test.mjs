// The voice frame's words still being heard (internal/client/web/voice/
// conversation.js): each thing said shows a "You (hearing)" row until its
// words are in, and every such row must end: in its words, or gone (no words,
// the text model failed, or it never answered). Stop stops listening but
// keeps what was already said: its words still come, show and go. Close
// (the frame torn down) cannot wait for them: each turn still owed is sent at
// once in the best words known for it (its live text so far), and the rest
// go with their rows.
// Talking faster than the text model keeps up, on a phone, left rows saying
// "(hearing)" for good, even after Stop.
// Driven on a made-up clock, with a text model that answers when the test says.
// Run: node --test voice/assets/hearing.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const frame = process.env.VOICE_FRAME || path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'internal', 'client', 'web', 'voice');

// ---------- a made-up clock ----------
let clock = 0, timers = [], nextId = 1;
globalThis.setTimeout = (f, ms = 0) => { const id = nextId++; timers.push({ id, at: clock + Math.max(0, ms), f }); return id; };
globalThis.clearTimeout = (id) => { timers = timers.filter((x) => x.id !== id); };
globalThis.setInterval = (f, ms) => { const id = nextId++; const tick = () => { f(); timers.push({ id, at: clock + ms, f: tick }); }; timers.push({ id, at: clock + ms, f: tick }); return id; };
globalThis.clearInterval = globalThis.clearTimeout;
Object.defineProperty(globalThis, 'performance', { value: { now: () => clock }, configurable: true });
function advanceTo(t) {
  let n = 0;
  for (;;) {
    timers.sort((a, b) => a.at - b.at || a.id - b.id);
    if (!timers.length || timers[0].at > t) break;
    if (++n > 200000) throw new Error('timers never settle at ' + clock + ' ms');
    const x = timers.shift();
    clock = Math.max(clock, x.at);
    x.f();
  }
  clock = t;
}
// Promises (a text model started again) settle between the test's steps.
const settle = async () => { for (let i = 0; i < 10; i++) await null; };

// ---------- the frame, with stand-ins for what it draws, sends and hears ----------
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'voice-hearing-'));
const copy = (name, to) => fs.writeFileSync(path.join(tmp, to), fs.readFileSync(path.join(frame, name), 'utf8').replace(/from '\.\/([\w-]+)\.js'/g, "from './$1.mjs'"));
copy('tuning.js', 'tuning.mjs');
copy('speakable.js', 'speakable.mjs');
copy('barge.js', 'barge.mjs');
copy('conversation.js', 'conversation.mjs');
fs.writeFileSync(path.join(tmp, 'level.mjs'), 'export function micFrame() {}\n');
fs.writeFileSync(path.join(tmp, 'bridge.mjs'), 'export const sent = [];\nexport function send(t, d = {}) { sent.push({ t, ...d }); }\n');
fs.writeFileSync(path.join(tmp, 'speaker.mjs'), `
let gen = 0;
export function newReply(f) { return { gen: ++gen, segs: [], sources: [], playHead: 0, playing: false, synthDone: false, heard: '', ...f }; }
`);
// Rows as panel.js draws them: a pending row is "(hearing)" in the partial
// style, as live text is; a row still in that style is words not yet in.
fs.writeFileSync(path.join(tmp, 'panel.mjs'), `
export const rows = [];
const row = (who) => { const r = { who, text: '', style: '', note: '', removed: false, remove() { r.removed = true; } }; rows.push(r); return r; };
export function setRowText(r, t, style = '') { r.text = t; r.style = style; }
export const addRow = row, pendingRow = () => { const r = row('you'); setRowText(r, '(hearing)', 'partial'); return r; };
export function setRowNote(r, n) { r.note = n; }
export function setRowHeard(r, a, b) { r.text = a + b; r.style = ''; }
export function setRowCut() {}
let cls = '', said = '';
export function status(t, c = '') { said = t; cls = c; }
export const statusClass = () => cls, statusText = () => said;
export const msText = (ms) => ms + ' ms';
export function addDivider() {} export function setAgentName() {} export function showHolding() {} export function showMuted() {}
export function timeDuck() {} export function timeStop() {} export function timeLiveText() {} export function timeReply() {}
`);
const talk = await import(pathToFileURL(path.join(tmp, 'conversation.mjs')));
const { sent } = await import(pathToFileURL(path.join(tmp, 'bridge.mjs')));
const { rows, statusText } = await import(pathToFileURL(path.join(tmp, 'panel.mjs')));
const { FRAME_MS } = await import(pathToFileURL(path.join(tmp, 'tuning.mjs')));

// The agent's voice: it never gets to speak here; only what it is asked.
const voice = {
  natural: false, ctx: { get currentTime() { return clock / 1000; } }, current: null,
  say() {}, cue: () => false, end() {}, cancel() {}, fadeOut() {}, audible: () => false, answering: () => false,
  heardWhole: () => '', nodding: () => false, nod: () => false, ack: () => false, pulse() {}, duck() {}, level: () => 0,
};

// ---------- the text model, as it runs in stt-worker.js ----------
// transformers.js (4.3.2, backends/onnx.js runInferenceSession) puts every
// run of the model in a worker on one chain, each after the one before
// ("webInferenceChain = webInferenceChain.then(run)"). So requests sent
// together are not refused: they all run at once, a step of each in turn,
// each holding its memory until it is done. And a run that fails leaves the
// chain failed (a .then with no catch): every later request fails too,
// without running. A run that never ends holds every later one for good.
// Here: requests are answered in the order sent, each when the test says
// (next), or paceMs after the one before when paced (40: a quick model).
let paced = true, paceMs = 40;
const models = [];  // every text model started, the one in use last
const sentAll = []; // every request sent, in order: {m, model}
const utts = [];    // the utterance of each final, in the order first sent
let most = 0;       // the most requests one model was given at once
const uttOf = (m) => m.id.slice(1).split(':')[0];
const turnOf = (m) => utts.indexOf(uttOf(m)) + 1;
const wordsOf = (u) => `words of turn ${utts.indexOf(u) + 1}`;
const label = (x) => x.m.id[0] + turnOf(x.m);
// Live text has no words unless the test gives some (how.live).
function reply(m, how = {}) {
  const text = !m.final ? how.live || '' : how.empty ? '' : wordsOf(uttOf(m));
  talk.onWords({ type: 'text', id: m.id, final: m.final, text, ms: 1, voiced: m.voiced, secs: m.audio.length / 16000 });
}
class Model {
  constructor() { this.chain = []; this.failed = false; this.stuck = false; this.dead = false; this.timer = 0; models.push(this); }
  postMessage(m) {
    if (this.dead) return;
    if (m.final && !utts.includes(uttOf(m))) utts.push(uttOf(m));
    sentAll.push({ m, model: this });
    this.chain.push(m);
    most = Math.max(most, this.chain.length);
    this.kick();
  }
  kick() {
    if (paced && !this.timer && this.chain.length && !this.stuck && !this.dead) this.timer = setTimeout(() => { this.timer = 0; this.next(); }, paceMs);
  }
  // The oldest request ends: its words (empty: none), or it fails (error),
  // or it never ends (stick).
  next(how = {}) {
    if (this.dead || this.stuck || !this.chain.length) return;
    if (how.stick) { this.stuck = true; return; }
    const m = this.chain.shift();
    if (how.error) this.failed = true;
    if (this.failed) talk.onWords({ type: 'error', id: m.id, message: 'the model failed' });
    else reply(m, how);
    this.kick();
  }
  terminate() { this.dead = true; }
  // The worker crashed (an error event after it loaded, or killed): it says
  // nothing more, and voice.js tells the conversation.
  lose() { this.dead = true; talk.onWords({ type: 'lost', message: 'the worker crashed' }); }
}
const model = () => models[models.length - 1];
const next = async (how) => { await settle(); model().next(how); };
// Every request answered, one at a time, in order, by whichever model is in
// use; hows: by turn (1-based), how its final ends.
async function drain(hows = {}) {
  for (let n = 0; n < 500; n++) {
    await settle();
    const md = model();
    if (!md.chain.length || md.stuck || md.dead) return;
    const m = md.chain[0];
    md.next(m.final ? hows[turnOf(m)] || {} : {});
  }
}

const hush = new Float32Array(512), loud = new Float32Array(512).fill(0.2);
function mic(ms, speaking) {
  const end = clock + ms;
  while (clock + FRAME_MS <= end) {
    advanceTo(clock + FRAME_MS);
    talk.onFrame({ isSpeech: speaking ? 0.95 : 0.02 }, speaking ? loud : hush);
  }
  advanceTo(end);
}
// One short thing said, and the pause that ends the turn (the turn model is
// too slow to wait for, as on a phone; with no words in yet, it is silence
// that ends it).
const sayOne = () => { mic(900, true); mic(1400, false); };

const hearing = () => rows.filter((r) => r.who === 'you' && !r.removed && r.style === 'partial');
const shown = () => rows.filter((r) => r.who === 'you' && !r.removed).map((r) => r.text);
const toAgent = () => sent.filter((s) => s.t === 'said' || s.t === 'part');

// restartStt: how a new text model comes (by default, one that works).
function begin(isPaced, restartStt = async () => new Model()) {
  sent.length = 0; rows.length = 0; models.length = 0; sentAll.length = 0; utts.length = 0; most = 0;
  paced = isPaced; paceMs = 40;
  talk.start({ stt: new Model(), restartStt, speaker: voice, turnModel: { slow: true, finished: async () => 0.9 }, nods: () => false });
}
const end = (t) => t.after(() => { (talk.close || talk.stop)(); timers = []; });

test('talking faster than it hears: every "(hearing)" row ends once the answers come, late, with words or none', async (t) => {
  end(t);
  begin(false);
  for (let i = 0; i < 6; i++) sayOne();
  assert.equal(hearing().length, 6, 'six rows say "(hearing)" while the text model is behind');
  await drain({ 2: { empty: true }, 6: { empty: true } });
  mic(5000, false);
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1', 'words of turn 3', 'words of turn 4', 'words of turn 5'], 'each turn with words went once, none without');
  assert.deepEqual(shown(), ['words of turn 1', 'words of turn 3', 'words of turn 4', 'words of turn 5'], 'in the order said; the empty rows are gone');
});

test('one request at a time, in order: finals first, then live text, and only for what is still being said', async (t) => {
  end(t);
  begin(false);
  sayOne();
  sayOne();
  mic(600, true);   // a third turn under way
  await next();     // the first request (live text of turn 1) answers late
  mic(400, true);   // turn 3 goes on: its live text is asked for
  mic(1400, false); // and it ends
  await drain();
  mic(3000, false);
  assert.equal(most, 1, `the text model is given one request at a time (it had ${most} at once)`);
  assert.deepEqual(sentAll.map(label), ['p1', 'f1', 'f2', 'f3'], 'the finals in the order said, before live text; live text of a turn already over is never sent');
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1', 'words of turn 2', 'words of turn 3']);
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
});

// Its final starts at 100 ms of quiet, and the part goes at 150 ms (a phone),
// both for the same stretch: asked for twice, the second replaced the first,
// and what waited on the first was lost (and the model heard it twice).
test('the same stretch of talk is asked for once: long talk sent as a part at the pause its final started at', async (t) => {
  end(t);
  begin(false);
  mic(12500, true); // long talk: at its first pause a part goes
  mic(400, false);
  await drain();
  mic(3000, false);
  const finals = sentAll.filter((x) => x.m.final).map((x) => x.m.id);
  assert.equal(new Set(finals).size, finals.length, `no stretch asked for twice (${finals.join(', ')})`);
  assert.deepEqual(toAgent().map((s) => [s.t, s.text]).slice(0, 1), [['part', 'words of turn 1']], 'the part went, once');
});

test('Stop in the middle of it keeps what was said: late words show and go once, empty rows go, none is left "(hearing)"', async (t) => {
  end(t);
  begin(false);
  for (let i = 0; i < 5; i++) sayOne();
  await next(); // turn 1's live text
  await next(); // turn 1's words
  mic(900, true); // talking again as Stop is pressed: a sixth turn, ended by Stop
  talk.stop();
  assert.equal(hearing().length, 5, `what they were saying at Stop is waiting for its words too (${hearing().length} rows)`);
  // The text model answers after Stop: words, and one empty.
  await drain({ 3: { empty: true } });
  mic(5000, false);
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1', 'words of turn 2', 'words of turn 4', 'words of turn 5', 'words of turn 6'], 'each turn with words went once, after Stop too');
  assert.deepEqual(shown(), ['words of turn 1', 'words of turn 2', 'words of turn 4', 'words of turn 5', 'words of turn 6'], 'in the order said; the empty row is gone');
  mic(120000, false);
  assert.equal(toAgent().length, 5, 'and nothing more');
});

test('speaking and pressing Stop at once: the late words still show and go, once', async (t) => {
  end(t);
  begin(false);
  mic(900, true);
  talk.stop();
  assert.equal(hearing().length, 1, 'what they were saying waits for its words');
  assert.equal(toAgent().length, 0, 'nothing yet');
  mic(3000, false);
  await drain();
  mic(2000, false);
  assert.deepEqual(toAgent().map((s) => [s.t, s.text]), [['said', 'words of turn 1']], 'sent once');
  assert.deepEqual(shown(), ['words of turn 1'], 'and shown');
  reply(sentAll.find((x) => x.m.final).m); // the same answer again
  mic(120000, false);
  assert.equal(toAgent().length, 1, 'still once');
});

test('Stop with words that never come: the row goes, not early, and is never left', async (t) => {
  end(t);
  begin(false);
  sayOne();
  talk.stop();
  assert.equal(hearing().length, 1, 'still waiting for its words right after Stop');
  mic(9000, false);
  assert.equal(hearing().length, 1, 'not given up on early: the words could still come');
  mic(120000, false);
  await settle();
  assert.deepEqual(hearing().map((r) => r.text), [], 'given up on: no row is left "(hearing)"');
  assert.deepEqual(shown(), [], 'its row is gone');
  assert.equal(toAgent().length, 0, 'nothing sent');
});

test('nothing is heard after Stop', (t) => {
  end(t);
  begin(true);
  sayOne();
  mic(500, false);
  talk.stop();
  const asks = sentAll.length, said = toAgent().length, n = rows.length;
  for (let i = 0; i < 3; i++) sayOne();
  mic(3000, false);
  assert.equal(sentAll.length, asks, 'nothing more asked of the text model');
  assert.equal(rows.length, n, 'no new row');
  assert.equal(toAgent().length, said, 'nothing more sent');
});

test('Close in the middle of it sends each turn still owed in the words known so far, once; one with none known goes with its row; nothing is sent after', async (t) => {
  end(t);
  begin(false);
  mic(600, true);
  await next({ live: 'heard so far of turn 1' }); // turn 1's live text, while it is said
  mic(300, true);
  mic(1400, false);
  for (let i = 0; i < 3; i++) sayOne(); // no words known for these
  mic(900, true);
  assert.equal(toAgent().length, 0, 'nothing sent before Close');
  talk.close();
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  assert.deepEqual(toAgent().map((s) => [s.t, s.text]), [['said', 'heard so far of turn 1']], 'turn 1 went in the words known so far; turns with none known send nothing');
  assert.deepEqual(shown(), ['heard so far of turn 1'], 'its row shows them; the rest are gone');
  for (const x of sentAll.slice()) reply(x.m); // their answers come anyway
  await drain();
  mic(120000, false);
  assert.deepEqual(shown(), ['heard so far of turn 1'], 'no row comes back');
  assert.equal(toAgent().length, 1, 'nothing more is sent');
});

test('Close with a turn\'s words still owed sends what was heard of it so far, once, and not again when its words come', async (t) => {
  end(t);
  begin(false);
  mic(600, true);
  await next({ live: 'what I was saying' }); // its live text
  mic(300, true);
  mic(1400, false);                           // the turn ends: its words are owed
  while (!model().chain[0].final) await next(); // newer live text, empty: then its final is with the text model
  assert.ok(sentAll.some((x) => x.m.final), 'its final was asked for');
  assert.equal(hearing().length, 1, 'still waiting for its words');
  assert.equal(toAgent().length, 0, 'nothing sent yet');
  talk.close();
  assert.deepEqual(toAgent().map((s) => [s.t, s.text]), [['said', 'what I was saying']], 'sent at once, in the words known so far');
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  await drain();                              // its final comes after all
  mic(120000, false);
  assert.deepEqual(toAgent().map((s) => s.text), ['what I was saying'], 'not sent again, nor its later words');
});

test('Close with no words owed sends nothing more', async (t) => {
  end(t);
  begin(true);
  sayOne();
  mic(3000, false);
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1'], 'the turn went as ever');
  talk.close();
  mic(120000, false);
  await settle();
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1'], 'nothing more at Close');
  assert.deepEqual(shown(), ['words of turn 1']);
});

// The text model gone wrong, with no Stop: it is started again, and every
// later turn is heard by the new one. A run that failed ends in no words; a
// final it had when it crashed or got stuck is asked of the new one, once.
// Left as it was, a failed one failed every later turn (rows gone, words
// lost), and a stuck or crashed one held every row at "(hearing)" until its
// give-up, or for good; then, its final ended in none, that turn was lost.
test('a text model that failed is started again: later turns are still heard', async (t) => {
  end(t);
  begin(false);
  for (let i = 0; i < 4; i++) sayOne();
  await drain({ 2: { error: true } });
  mic(3000, false);
  await drain();
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1', 'words of turn 3', 'words of turn 4'], 'only the failed turn has no words');
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  assert.equal(models.length, 2, 'a new text model was started');
  assert.ok(models[0].dead, 'and the failed one ended');
});

test('a text model stuck on a request is started again: that turn and later ones are heard by the new one', async (t) => {
  end(t);
  begin(false);
  for (let i = 0; i < 4; i++) sayOne();
  await next();               // turn 1's live text
  await next();               // turn 1's words
  await next({ stick: true }); // turn 2's run never ends
  mic(14000, false); // under its give-up, a while over a phone's longest run
  await settle();
  assert.equal(models.length, 2, 'a new text model was started within 14 s');
  await drain();
  mic(3000, false);
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1', 'words of turn 2', 'words of turn 3', 'words of turn 4'], 'turn 2 asked again, and 3 and 4, of the new model');
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  assert.ok(models[0].dead, 'the stuck one ended');
});

test('a text model that crashed is started again: the turn it had and later ones are heard by the new one', async (t) => {
  end(t);
  begin(false);
  for (let i = 0; i < 3; i++) sayOne();
  await next(); // turn 1's live text; it has turn 1's final now
  model().lose();
  await settle();
  assert.equal(hearing().length, 3, `the turn it had waits for the new model too (${hearing().length} "(hearing)")`);
  await drain();
  mic(3000, false);
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1', 'words of turn 2', 'words of turn 3']);
  assert.deepEqual(shown(), ['words of turn 1', 'words of turn 2', 'words of turn 3'], 'each turn shows its words');
  assert.equal(models.length, 2, 'a new text model was started');
});

// A request that crashes every model it is given is asked once more, not
// for good: the second time it ends in no words, and the rest go on.
test('a final that crashes the new model too ends in no words: later turns are still heard', async (t) => {
  end(t);
  begin(false);
  for (let i = 0; i < 3; i++) sayOne();
  await next(); // turn 1's live text; it has turn 1's final now
  model().lose();
  await settle();
  assert.equal(model().chain[0].id, sentAll.find((x) => x.m.final).m.id, 'the new model is asked for turn 1 first');
  model().lose(); // and it crashes on it too
  await settle();
  await drain();
  mic(3000, false);
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 2', 'words of turn 3'], 'turn 1 ends in no words; 2 and 3 are heard');
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  assert.equal(models.length, 3, 'one more model for the rest');
});

// Each short pause in one long thought asks for its final (at 100 ms of
// quiet), each for the whole of it. Asked of a slow text model oldest
// first, it heard every one, the newest last: the turn's words came after
// their give-up, and the turn was lost.
test('many short pauses in one thought, to a slow text model: only the newest final is heard, and the turn goes', async (t) => {
  end(t);
  begin(true);
  paceMs = 2500; // a slow phone
  for (let i = 0; i < 20; i++) { mic(300, true); mic(150, false); }
  mic(1400, false);
  mic(60000, false);
  await drain();
  const posts = sentAll.filter((x) => x.m.final).length;
  // (Its words may come in two stretches: one heard is settled, the rest after it.)
  assert.deepEqual([toAgent().map((s) => [s.t, s.text.startsWith('words of turn 1')]), posts <= 6], [[['said', true]], true],`the turn went, and a final superseded before it was sent is not sent (${posts} sent)`);
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
});

// Stop keeps what was said: words still owed are heard by a new model.
test('a text model that failed after Stop is started again for the words still owed', async (t) => {
  end(t);
  begin(false);
  for (let i = 0; i < 4; i++) sayOne();
  talk.stop();
  let ended = false;
  talk.afterOwed(() => { ended = true; });
  await drain({ 2: { error: true } });
  mic(3000, false);
  await drain();
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1', 'words of turn 3', 'words of turn 4'], 'only the failed turn has no words');
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  assert.equal(models.length, 2, 'a new text model was started');
  assert.ok(ended, 'once no words are owed, voice.js is told (it ends the text model)');
});

test('a text model lost after Stop with nothing owed: no new one is started', async (t) => {
  end(t);
  begin(true);
  sayOne();
  mic(1000, false);
  talk.stop();
  model().lose();
  await settle();
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1']);
  assert.equal(models.length, 1, 'stopped, nothing owed: none started again');
});

// A text model that fails every time it is started (out of memory, say) was
// started again on every request, for good, with only a console warning;
// and one that could not be started again left hearing off with nothing on
// screen to say so. Either way, it now stops and says to Stop and Start.
const failing = async () => { const m = new Model(); m.failed = true; return m; };
test('a text model that keeps failing is not started again for good: hearing stops, and says so', async (t) => {
  end(t);
  begin(true, failing);
  model().failed = true;
  for (let i = 0; i < 8; i++) { sayOne(); await settle(); mic(500, false); await settle(); }
  mic(3000, false);
  assert.ok(models.length <= 4, `started again a few times, not on every request (${models.length} models)`);
  assert.match(statusText(), /Stop, then Start/, 'the status says what to do');
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  assert.equal(toAgent().length, 0, 'nothing sent');
});

test('a text model that could not be started again: hearing stops, says so, and a Stop and Start hears again', async (t) => {
  end(t);
  begin(false, async () => { throw new Error('could not load'); });
  sayOne();
  model().lose();
  await settle();
  sayOne(); // said with no text model
  assert.match(statusText(), /Stop, then Start/, 'the status says what to do');
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  talk.stop();
  begin(true);
  sayOne();
  mic(1500, false);
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1'], 'after Stop and Start it hears again');
  assert.doesNotMatch(statusText(), /Stop, then Start/);
});

test('control: talking at a normal pace, each turn\'s words go once and no row is left "(hearing)"', (t) => {
  end(t);
  begin(true);
  for (let i = 0; i < 4; i++) { sayOne(); mic(1500, false); }
  assert.deepEqual(toAgent().map((s) => s.text), ['words of turn 1', 'words of turn 2', 'words of turn 3', 'words of turn 4']);
  assert.deepEqual(hearing().map((r) => r.text), [], 'no row is left "(hearing)"');
  assert.deepEqual(shown(), ['words of turn 1', 'words of turn 2', 'words of turn 3', 'words of turn 4'], 'each turn shows its words');
});
