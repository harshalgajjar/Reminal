// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// run.sh: what a phone's soft keyboard types reaches the host exactly once.
// Each case is a phone of its own (a new page) typing into a real session,
// where `stty raw -echo; cat > file` keeps every byte that arrives: the file
// must be exactly the bytes the case typed.
//
// The keyboard, sent with CDP so the field really changes:
//   android  Pixel 7 Chrome (Gboard on the url keyboard): each key is keydown
//            (keyCode 229, "Unidentified"), the edit (beforeinput/input
//            insertText), keyup.
//   ios      iPhone user agent (the page tells iOS by it): the same for a
//            key, but a shifted letter is a real keydown carrying the letter
//            whose edit arrives all the same.
// A "stall" blocks the page's main thread for STALL ms while the next BURST
// keys arrive (a socket redial's handshake and screen replay, a slow phone).
import { chromium, devices } from 'playwright';
import fs from 'node:fs';
import { execSync } from 'node:child_process';

const url = process.env.URL;
const PLATFORMS = (process.env.PLATFORMS || 'android,ios').split(',');
const ALL = 'plain,burst,stall,drop,swipe,autocorrect,replace,emoji,midcomp,paste,pastebtn,keybar,hw,hwdrop,busydrop,hwjank';
const CASES = (process.env.CASES || ALL).split(',');
const STALL = Number(process.env.STALL || 250), BURST = Number(process.env.BURST || 3), EVERY = Number(process.env.EVERY || 9);
const MAXDROPS = Number(process.env.MAXDROPS || 4);
const DEVICE = { android: devices['Pixel 7'], ios: devices['iPhone 14'] };
const browser = await chromium.launch({ args: ['--disable-background-timer-throttling', '--disable-renderer-backgrounding'] });
const T0 = Date.now();
browser.on('disconnected', () => console.log(`(browser gone at ${((Date.now() - T0) / 1000).toFixed(1)} s)`));
const TEXT = 'Run commands: need to use reminal agent should gave you the output of every command now 42';
let fails = 0;

// A session of its own for each case, so what one case leaves behind (keys
// a dropped socket never got acked) is never the next case's. Its link as
// the page's (url): through the page's proxy.
let sessions = 0;
function newSession() {
  const out = execSync(`${process.env.BIN || '/out/reminal'} new "mobile input ${++sessions}" 2>&1`).toString();
  const m = out.match(/^\s*Join:\s*(\S+)/m);
  if (!m) throw new Error('no Join line: ' + out.split('\n')[0]);
  const port = (url.match(/:(\d+)/) || [])[1];
  return m[1].replace(':8080', ':' + port);
}

async function open(platform) {
  const ctx = await browser.newContext({ ...DEVICE[platform] });
  await ctx.addInitScript(() => { try { localStorage.setItem('reminal-tour-v1', '1'); } catch (_) {} });
  const page = await ctx.newPage();
  await page.goto(newSession(), { timeout: 120000 });
  await page.waitForFunction(() => window.__term && (() => { const b = window.__term.buffer.active; for (let i = 0; i < b.length; i++) if (b.getLine(i).translateToString(true).trim()) return true; return false; })(), null, { timeout: 60000 });
  await page.getByText('Skip', { exact: true }).click({ timeout: 2000 }).catch(() => {});
  await page.waitForTimeout(3000);
  const file = '/tmp/typed-' + Math.random().toString(36).slice(2, 10);
  // Raw mode: cat writes each byte as it arrives (Enter, Backspace and Ctrl
  // keys too), so the file is what reached the host.
  await page.evaluate(async (cmd) => { const t = window.__term; for (const c of cmd) { t.input(c, true); await new Promise((r) => setTimeout(r, 30)); } }, 'stty raw -echo; timeout 300 cat > ' + file + '; stty sane\r');
  await page.waitForTimeout(1500);
  await page.locator('.xterm-helper-textarea').focus();
  const cdp = await ctx.newCDPSession(page);
  return { ctx, page, cdp, file };
}

const K229 = { key: 'Unidentified', code: '', windowsVirtualKeyCode: 229, nativeVirtualKeyCode: 229 };
// One soft-keyboard key, its events queued without waiting for each other
// (as the browser queues them for a busy page).
function softKey(platform, cdp, c) {
  if (platform === 'ios' && /^[A-Z]$/.test(c)) {
    // iOS: a shifted letter is a real keydown with the letter (xterm sends
    // it from its keypress), and its edit still follows (the page takes that
    // as the keydown's echo). xterm does not cancel the keypress, so the
    // keyDown with text below makes that edit itself: one keydown, one edit.
    const kc = c.charCodeAt(0);
    return [
      cdp.send('Input.dispatchKeyEvent', { type: 'keyDown', key: c, code: 'Key' + c, text: c, unmodifiedText: c.toLowerCase(), windowsVirtualKeyCode: kc, modifiers: 8 }),
      cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: c, code: 'Key' + c, windowsVirtualKeyCode: kc, modifiers: 8 }),
    ];
  }
  return [
    cdp.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', ...K229 }),
    cdp.send('Input.insertText', { text: c }),
    cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', ...K229 }),
  ];
}
// A hardware keyboard's key (real keyCode and text, no IME): the control.
function hwKey(cdp, c) {
  const kc = c === ' ' ? 32 : c.toUpperCase().charCodeAt(0);
  return [
    cdp.send('Input.dispatchKeyEvent', { type: 'keyDown', key: c, text: c, unmodifiedText: c, windowsVirtualKeyCode: kc }),
    cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: c, windowsVirtualKeyCode: kc }),
  ];
}
// A key with a name (Enter, Backspace) from the soft keyboard: Android and
// iOS both send these as real keydowns.
function namedKey(cdp, key, kc, text) {
  return [
    cdp.send('Input.dispatchKeyEvent', { type: 'keyDown', key, code: key, windowsVirtualKeyCode: kc, ...(text ? { text } : {}) }),
    cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key, code: key, windowsVirtualKeyCode: kc }),
  ];
}

// Types text a key at a time, 110 ms apart; every EVERY keys, as opt says,
// the page is stalled, its socket closed, and/or the next BURST keys sent at
// once.
async function type(s, platform, text, opt = {}) {
  const { page, cdp } = s;
  const one = (c) => (opt.hw ? hwKey(cdp, c) : softKey(platform, cdp, c));
  const chars = Array.from(text);
  const every = opt.every || EVERY;
  for (let i = 0; i < chars.length;) {
    if ((opt.stall || opt.drop || opt.burst) && i > 0 && i % every === 0) {
      const ps = [];
      // At most MAXDROPS closes a case (opt.maxDrops for a case of its own).
      // Many closes in a row spend the PIN handshake allowance, and the next
      // handshake waits out "busy" on an open socket: busydrop tests that.
      if (opt.drop && (s.drops || 0) < (opt.maxDrops || MAXDROPS)) { s.drops = (s.drops || 0) + 1; await page.evaluate(() => { try { ws.close(); } catch (_) {} }); }
      if (opt.stall) { s.stalls = (s.stalls || 0) + 1; ps.push(cdp.send('Runtime.evaluate', { expression: `{const t=performance.now();while(performance.now()-t<${STALL});}` })); }
      for (let j = 0; j < BURST && i < chars.length; j++, i++) ps.push(...one(chars[i]));
      await Promise.all(ps);
    } else {
      await Promise.all(one(chars[i])); i++;
    }
    await page.waitForTimeout(opt.gap || 110);
  }
}
// A composition: each step a keydown 229, the composition's new text, keyup;
// then committed (compositionend) with its final text.
async function compose(s, steps, commit) {
  const { page, cdp } = s;
  for (const t of steps) {
    await cdp.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', ...K229 });
    await cdp.send('Input.imeSetComposition', { text: t, selectionStart: t.length, selectionEnd: t.length });
    await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', ...K229 });
    await page.waitForTimeout(70);
  }
  await cdp.send('Input.insertText', { text: commit });
  await page.waitForTimeout(110);
}
// A beforeinput the browser cannot be driven to send from CDP, dispatched on
// the field as the browser would (cancelable), with the field's selection
// over its last `sel` characters.
async function edit(s, inputType, data, sel = 0) {
  await s.page.evaluate(({ inputType, data, sel }) => {
    const ta = document.querySelector('.xterm-helper-textarea');
    const n = ta.value.length;
    ta.setSelectionRange(Math.max(0, n - sel), n);
    ta.dispatchEvent(new InputEvent('beforeinput', { bubbles: true, cancelable: true, inputType, data }));
    // A keyboard leaves no selection behind it: the caret at the end again
    // (the page does so itself for an edit it applies; this is for one it
    // drops).
    ta.setSelectionRange(ta.value.length, ta.value.length);
  }, { inputType, data, sel });
  await s.page.waitForTimeout(150);
}
async function keybar(s, key) {
  await s.page.evaluate((key) => {
    const b = document.querySelector('#keybar [data-key="' + key + '"]');
    if ('repeat' in b.dataset) {
      // A held-to-repeat key: pressed and let go at once, one key.
      b.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true }));
      b.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, cancelable: true }));
    } else b.click();
  }, key);
  await s.page.waitForTimeout(200);
}

const BS = '\x7f';
const cases = {
  // Typing, nothing else going on.
  plain: { want: TEXT, run: (s, p) => type(s, p, TEXT) },
  // BURST keys at once every EVERY keys: no stall, no drop.
  burst: { want: TEXT, run: (s, p) => type(s, p, TEXT, { burst: true }) },
  // The page busy for STALL ms every EVERY keys, the next keys queued behind.
  stall: { want: TEXT, run: (s, p) => type(s, p, TEXT, { stall: true }) },
  // The socket closed every EVERY keys, the next keys typed while it redials.
  drop: { want: TEXT, run: (s, p) => type(s, p, TEXT, { drop: true }) },
  // A word swiped (glide typing): one composition of the whole word, after a
  // pause, then a space and more keys.
  swipe: {
    want: 'git status -s',
    run: async (s, p) => {
      await type(s, p, 'git ');
      await s.page.waitForTimeout(1800);
      await compose(s, ['status'], 'status');
      await type(s, p, ' -s');
    },
  },
  // Autocorrect replacing the word typed: the keyboard selects it and
  // inserts the correction over it. The shell's line ends up "the ".
  autocorrect: {
    want: 'teh' + BS + BS + 'he ',
    run: async (s, p) => {
      await type(s, p, 'teh');
      await s.page.evaluate(() => { const ta = document.querySelector('.xterm-helper-textarea'); const n = ta.value.length; ta.setSelectionRange(n - 3, n); });
      await Promise.all(softKey(p, s.cdp, 'the'));
      await s.page.waitForTimeout(110);
      await type(s, p, ' ');
    },
  },
  // A replacement edit (insertReplacementText) over the word typed: on
  // Android the keyboard rewriting text on its own, dropped; on iOS a
  // suggestion tapped, sent.
  replace: {
    want: { android: 'teh ', ios: 'teh' + BS + BS + 'he ' },
    run: async (s, p) => {
      await type(s, p, 'teh');
      await edit(s, 'insertReplacementText', 'the', 3);
      await type(s, p, ' ');
    },
  },
  // Emoji: surrogate pairs, and one with a skin-tone modifier.
  emoji: { want: 'ok 😀👍🏽 x', run: (s, p) => type(s, p, 'ok 😀👍🏽 x') },
  // Backspace inside a composition (the composition shrinks), then committed.
  midcomp: {
    want: 'help me',
    run: async (s, p) => {
      await compose(s, ['h', 'he', 'hel', 'hell', 'hel', 'help'], 'help');
      await type(s, p, ' ');
      await s.page.waitForTimeout(1800);
      await compose(s, ['m', 'me'], 'me');
    },
  },
  // A paste: as an edit (insertFromPaste), then as a paste event (a long
  // press's Paste), each line break an Enter.
  paste: {
    want: 'a' + 'ls -la\recho hi' + 'pasted\rline',
    run: async (s, p) => {
      await type(s, p, 'a');
      await edit(s, 'insertFromPaste', 'ls -la\necho hi');
      await s.page.evaluate(() => {
        const dt = new DataTransfer();
        dt.setData('text/plain', 'pasted\nline');
        document.querySelector('.xterm-helper-textarea').dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: dt }));
      });
      await s.page.waitForTimeout(300);
    },
  },
  // The key bar's Paste (the clipboard read stood in for), then typing.
  pastebtn: {
    want: 'x' + 'from clipboard\rline 2' + 'yz',
    run: async (s, p) => {
      await type(s, p, 'x');
      await s.page.evaluate(() => { navigator.clipboard.readText = async () => 'from clipboard\nline 2'; document.getElementById('paste-btn').click(); });
      await s.page.waitForTimeout(500);
      await type(s, p, 'yz');
    },
  },
  // The keyboard's Backspace and Enter, and the key bar's ⌫, ^C, Tab.
  keybar: {
    want: 'abc' + BS + 'x' + BS + '\x03' + '\t' + 'ls' + BS + BS + BS + '\r',
    run: async (s, p) => {
      await type(s, p, 'abc');
      await Promise.all(namedKey(s.cdp, 'Backspace', 8)); await s.page.waitForTimeout(110);
      await type(s, p, 'x');
      await keybar(s, 'backspace');
      await keybar(s, 'ctrl-c');
      await keybar(s, 'tab');
      await type(s, p, 'ls');
      // Three Backspaces: two with text in the field, one with none.
      for (let i = 0; i < 3; i++) { await Promise.all(namedKey(s.cdp, 'Backspace', 8)); await s.page.waitForTimeout(110); }
      await Promise.all(namedKey(s.cdp, 'Enter', 13, '\r')); await s.page.waitForTimeout(110);
    },
  },
  // Control: a hardware keyboard on the phone, with the stalls.
  hw: { want: 'run commands now and then type more of them', run: (s, p) => type(s, p, 'run commands now and then type more of them', { hw: true, stall: true }) },
  // Control for drop: a hardware keyboard on the phone, the same socket drops
  // (no soft keyboard involved: what is lost here is the link's, not input's).
  // The same text as drop (so the same drops at the same keys).
  hwdrop: { want: TEXT.toLowerCase(), run: (s, p) => type(s, p, TEXT.toLowerCase(), { hw: true, drop: true }) },
  // Nine quick closes while typing (a hardware keyboard: the link's case, not
  // the keyboard's). Each reconnect runs a PIN handshake, and nine in a few
  // seconds spend the allowance the machine and the relay keep for them: the
  // last handshake is answered "busy" (by the machine, then by the relay, for
  // about 40 s) while its socket stays open. The keys typed after the last
  // close are held through that wait and must still arrive, once each: the
  // page once set them aside as held too long. Waited on for up to waitS s.
  busydrop: { want: TEXT.toLowerCase(), waitS: 150, run: (s, p) => type(s, p, TEXT.toLowerCase(), { hw: true, drop: true, maxDrops: 9, every: 9 }) },
  // Hardware keys through four socket closes on a slow phone: each key's
  // own dispatch takes 8 ms more (work after xterm's keypress, before the
  // browser's edit). A space goes from xterm's keypress, and the browser's
  // edit of it reaches the field mirror after that: held while the socket
  // was down, the echo once came more than 5 ms late and was held as a
  // second space ("commands:  need  to  use").
  hwjank: {
    want: TEXT.toLowerCase(),
    run: async (s, p) => {
      await s.page.evaluate((ms) => { document.addEventListener('keypress', () => { const t = performance.now(); while (performance.now() - t < ms); }); }, 8);
      await type(s, p, TEXT.toLowerCase(), { hw: true, drop: true, maxDrops: 4, every: 9 });
    },
  },
};

async function run(platform, name) {
  const c = cases[name];
  const want = typeof c.want === 'string' ? c.want : c.want[platform];
  const s = await open(platform);
  await c.run(s, platform);
  await s.page.waitForTimeout(2500);
  // Keys held while the socket redials go once it is back (with backoff after
  // a run of drops): waited on, not timed, up to 60 s (a case's waitS).
  // sending: sent, not acked yet. Waited on as well: the keys a busy wait
  // held go the moment its handshake is through, and read then, the file
  // did not have them yet.
  const st = () => s.page.evaluate(() => { try { const l = typedLedger(); return { live: inputLive(), held: heldInput.length, undelivered: l.undelivered.length, sending: l.pieces.filter((p) => p.state === 'sending').length, focus: document.activeElement && document.activeElement.className }; } catch (e) { return { err: String(e) }; } });
  let state = await st();
  // Sent but not acked yet (undelivered) is waited on too: the page sends
  // those again on its own (TERM_RESEND_MS), and that is still once.
  for (let i = 0; i < (c.waitS || 60) * 2 && (state.held || state.undelivered || state.sending || state.live === false); i++) { await s.page.waitForTimeout(500); state = await st(); }
  await s.page.waitForTimeout(500); // acked is typed into the terminal: a moment for cat to write it
  let got = '';
  try { got = fs.readFileSync(s.file, 'utf8'); } catch (_) {}
  // End this case's cat (the only cat in this container), so the next
  // case's command reaches the shell.
  try { execSync('pkill -x cat'); } catch (_) {}
  await s.page.waitForTimeout(1000);
  const same = got === want;
  if (!same) fails++;
  const extra = [s.stalls ? 'stalls ' + s.stalls : '', s.drops ? 'socket drops ' + s.drops : ''].filter(Boolean).join(', ');
  console.log(`${platform.padEnd(7)} ${name.padEnd(11)} | want ${Buffer.byteLength(want)} bytes, host got ${Buffer.byteLength(got)} bytes | ${same ? 'EXACT' : 'DIFFERENT'}${extra ? ' | ' + extra : ''}`);
  if (!same) {
    const esc = (x) => JSON.stringify(x).replace(/\x7f/g, '\\x7f');
    console.log('        want: ' + esc(want));
    console.log('        got : ' + esc(got));
    console.log('        page: ' + JSON.stringify(state));
  }
  await Promise.race([s.ctx.close(), new Promise((r) => setTimeout(r, 5000))]);
}

console.log(`STALL ${STALL} ms, BURST ${BURST} keys, EVERY ${EVERY} keys`);
for (const p of PLATFORMS) for (const n of CASES) {
  try { await run(p, n); } catch (e) { fails++; console.log(`${p.padEnd(7)} ${n.padEnd(11)} | rig error: ${String(e).split('\n')[0]}`); try { execSync('pkill -x cat'); } catch (_) {} }
}
await browser.close();
console.log(fails ? `FAIL (${fails})` : 'PASS');
process.exit(fails ? 1 : 0);
