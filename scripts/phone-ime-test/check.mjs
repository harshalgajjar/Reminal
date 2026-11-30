// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// See run.sh. URL is the session's join link through the delaying proxy.
// Each case types `echo "@:` as keys, then what a phone's keyboard composes,
// then `:@"` and Enter: the shell prints "@:<what it got>:@", read back.
import { chromium, devices } from 'playwright';
const url = process.env.URL;
const fails = [];
const browser = await chromium.launch({ args: ['--disable-background-timer-throttling', '--disable-renderer-backgrounding'] });

// A word composed a letter at a time, as a phone's keyboard does.
const grow = (s) => Array.from({ length: s.length }, (_, i) => ({ comp: s.slice(0, i + 1) }));
// live: on a phone, the first letter is on the line before the keyboard
// commits it (false: only when it commits, as before).
const CASES = [
  { name: 'words, committed at each space', want: '@:pls check now:@', live: true,
    steps: [...grow('pls'), { commit: 'pls ' }, ...grow('check'), { commit: 'check ' }, ...grow('now'), { commit: 'now' }] },
  { name: 'a whole sentence in one composition', want: '@:please run the parallel check again:@', live: true,
    steps: [...grow('please run the parallel check again'), { commit: 'please run the parallel check again' }] },
  { name: 'an autocorrect rewriting the word', want: '@:the end:@', live: true,
    steps: [...grow('teh'), { comp: 'the' }, { commit: 'the ' }, ...grow('end'), { commit: 'end' }] },
  { name: 'a backspace inside the composition', want: '@:hello world:@', live: true,
    steps: [...grow('hellp'), { comp: 'hell' }, { comp: 'hello' }, { commit: 'hello ' }, ...grow('wrld'), { comp: 'wrl' }, { comp: 'wr' }, { comp: 'w' }, ...grow('world').slice(1), { commit: 'world' }] },
  { name: 'a composition taken back whole', want: '@:ok:@', live: true,
    steps: [...grow('ok'), { commit: 'ok ' }, ...grow('zzx'), { comp: 'zz' }, { comp: 'z' }, { comp: '' }, { commit: '' }, { key: 'Backspace' }] },
  // A letter with a combining mark is one character: one DEL takes it back.
  { name: 'a letter with a combining mark, then taken back', want: '@:cafe:@', live: true,
    steps: [...grow('cafe'), { comp: 'café' }, { comp: 'caf' }, { comp: 'cafe' }, { commit: 'cafe' }] },
  // A hardware arrow key and a letter straight after a word.
  { name: 'an arrow key straight after a word', want: '@:lXs:@', live: true,
    steps: [...grow('ls'), { commit: 'ls' }, { key: 'ArrowLeft' }, { key: 'X' }, { input: '\x05' }] },
  // The keyboard re-opens the word before (backspacing into it, or to
  // correct it): the composition starts with the word the session has.
  { name: 'a word re-opened and changed', want: '@:help me:@', live: true,
    steps: [...grow('hello'), { commit: 'hello' }, { reopen: 'hello', comp: 'hell' }, { comp: 'help' }, { commit: 'help ' }, ...grow('me'), { commit: 'me' }] },
  // A slow phone (CPU 6x slower) with output streaming as the word commits.
  { name: 'a slow phone, output streaming at the commit', want: '@:jumpy brown fox:@', live: true, throttle: 6, stream: true,
    steps: [...grow('jumpy'), { commit: 'jumpy ' }, ...grow('brown'), { commit: 'brown ' }, ...grow('fox'), { commit: 'fox' }] },
  // Enter pressed with the word still being composed: xterm ends it in its
  // keydown and sends it whole; the line runs.
  { name: 'Enter with a composition open', want: '@:abc', live: true, open: 'echo @:', close: null,
    steps: [...grow('abc'), { key: 'Enter' }] },
  // A keybar arrow and a paste right after a commit: both reach the shell.
  { name: 'a keybar arrow and a paste after a commit', want: '@:abzzc:@', live: true,
    steps: [...grow('abc'), { commit: 'abc' }, { input: '\x1b[D' }, { paste: 'zz' }, { input: '\x05' }] },
  // A keybar arrow in the middle of a composition: what was sent stays, the
  // rest goes when the word ends.
  { name: 'a keybar arrow inside a composition', want: '@:abdec:@', live: true,
    steps: [...grow('abc'), { input: '\x1b[D' }, { comp: 'abcd' }, { comp: 'abcde' }, { commit: 'abcde' }, { input: '\x05' }] },
  // A full-screen program (the alternate screen): a word goes when it is
  // committed, as before.
  { name: 'the alternate screen', want: '@:abc:@', live: false, alt: true,
    steps: [...grow('abc'), { commit: 'abc' }] },
  // ?liveime=0: as before.
  { name: '?liveime=0', want: '@:pls go:@', live: false, query: 'liveime=0',
    steps: [...grow('pls'), { commit: 'pls ' }, ...grow('go'), { commit: 'go' }] },
  // The keyboard puts a space in the field right after the word, before
  // xterm's timer has read it (a busy phone: its timers 40 ms late, CPU 6x
  // slower, output streaming): xterm sends "word " in one piece.
  { name: 'a space in the field before xterm reads the word', want: '@:word next:@', live: true, throttle: 6, stream: true, slowTimers: true,
    steps: [...grow('word'), { commit: 'word', then: ' ' }, ...grow('next'), { commit: 'next' }] },
  // The same short word typed again at once: never taken for xterm's send.
  { name: '"a a" typed fast', want: '@:a a:@', live: true,
    steps: [{ comp: 'a', wait: 60 }, { commit: 'a', wait: 60 }, { text: ' ', wait: 60 }, { comp: 'a', wait: 60 }, { commit: 'a' }] },
  { name: '"no no" typed fast', want: '@:no no:@', live: true,
    steps: [{ comp: 'n', wait: 60 }, { comp: 'no', wait: 60 }, { commit: 'no', wait: 60 }, { text: ' ', wait: 60 }, { comp: 'n', wait: 60 }, { comp: 'no', wait: 60 }, { commit: 'no' }] },
  { name: 'a letter as a key right after the same letter composed', want: '@:aa:@', live: true,
    steps: [{ comp: 'a', wait: 60 }, { commit: 'a', wait: 80 }, { text: 'a' }] },
  // Rewritten from its first letters after a key bar key that leaves the
  // cursor where it was (Ctrl-L, a redraw): the rewrite replaces what was sent.
  { name: 'a rewrite after a key bar key', want: '@:the:@', live: true,
    steps: [...grow('tge'), { input: '\x0c' }, { comp: 'the' }, { commit: 'the' }] },
  // A re-opened word that does not end at the caret (a space after it): not
  // sent live; what the shell gets is as it was before live typing.
  { name: 'a word re-opened before a space', want: null, first: 'h', live: true,
    steps: [...grow('hello'), { commit: 'hello ' }, { reopen: 'hello', before: 1, comp: 'hell' }, { comp: 'help' }, { commit: 'help' }] },
];
const DESKTOP = new Set(['words, committed at each space', 'a whole sentence in one composition', 'an autocorrect rewriting the word', 'a backspace inside the composition']);

async function open(dev, query) {
  const ctx = await browser.newContext(dev === 'android' ? { ...devices['Pixel 7'] } : { viewport: { width: 1000, height: 800 } });
  const page = await ctx.newPage();
  await page.goto(query ? url.replace('?', '?' + query + '&') : url);
  await page.waitForFunction(() => window.__term && (() => { const b = window.__term.buffer.active; for (let i = 0; i < b.length; i++) if (b.getLine(i).translateToString(true).trim()) return true; return false; })(), null, { timeout: 30000 });
  await page.getByText('Skip', { exact: true }).click({ timeout: 2000 }).catch(() => {});
  await page.waitForTimeout(2500);
  return { ctx, page, cdp: await ctx.newCDPSession(page) };
}
// Keys typed into the terminal, a few ms apart: typed this way (no key
// event with them) the page takes a character repeated within 5 ms for one
// key reported twice and drops it.
const keys = (page, s) => page.evaluate(async (s) => { const t = window.__term; for (const ch of s) { t.input(ch, true); await new Promise((r) => setTimeout(r, 8)); } }, s);

async function run(dev, c, v) {
  const { page, cdp } = v;
  await page.evaluate(() => { const t = window.__term; t.input('\x15', true); t.input('clear\r', true); });
  await page.waitForTimeout(800);
  if (c.alt) {
    // The composition goes to cat, on the alternate screen.
    await keys(page, "printf '\\e[?1049h'; cat > /tmp/alt\r");
    await page.waitForTimeout(800);
  } else if (c.stream) {
    await keys(page, '(sleep 1; for i in $(seq 1 400); do echo stream $i; sleep 0.004; done) &\r');
    await page.waitForTimeout(500);
    await keys(page, c.open ?? 'echo "@:');
  } else {
    await keys(page, c.open ?? 'echo "@:');
  }
  await page.waitForTimeout(600);
  await page.evaluate(() => document.querySelector('.xterm-helper-textarea').focus());
  if (c.throttle) await cdp.send('Emulation.setCPUThrottlingRate', { rate: c.throttle });
  // When the first composed letter is on the cursor's row, and when the
  // first commit was made.
  // Output streaming under the line puts the letters echoed after it, on a
  // row of their own: looked for alone (no letter of it is in that output).
  const lead = c.alt || c.stream ? '' : (c.open ?? 'echo "@:');
  await page.evaluate(({ first, lead }) => {
    const t = window.__term; window.__first = null; window.__t0 = 0; window.__commit = null;
    const d = t.onWriteParsed(() => { const b = t.buffer.active; let on = false; for (let y = 0; y < t.rows && !on; y++) { const l = b.getLine(b.baseY + y); on = !!l && l.translateToString(true).includes(lead + first); } if (window.__t0 && window.__first == null && on) { window.__first = performance.now() - window.__t0; d.dispose(); } });
  }, { first: c.first ?? c.want.replace(/^@:/, '')[0], lead });
  // A busy phone: timers set for "now" run 40 ms late.
  if (c.slowTimers) await page.evaluate(() => { const st = window.setTimeout; window.__st = st; window.setTimeout = (f, ms, ...a) => st(f, (ms || 0) < 1 ? 40 : ms, ...a); });
  let box = '';
  for (const [i, s] of c.steps.entries()) {
    if (i === 0) await page.evaluate(() => { window.__t0 = performance.now(); });
    const atCommit = () => page.evaluate(() => { if (window.__commit == null) window.__commit = performance.now() - window.__t0; });
    if (s.reopen) {
      // The word before, re-opened: the composition replaces it in the field.
      const len = await page.evaluate(() => document.querySelector('.xterm-helper-textarea').value.length);
      const end = len - (s.before || 0);
      await cdp.send('Input.imeSetComposition', { text: s.comp, selectionStart: s.comp.length, selectionEnd: s.comp.length, replacementStart: Math.max(0, end - s.reopen.length), replacementEnd: end });
    } else if ('comp' in s) await cdp.send('Input.imeSetComposition', { text: s.comp, selectionStart: s.comp.length, selectionEnd: s.comp.length });
    else if ('commit' in s) {
      await atCommit();
      await cdp.send('Input.insertText', { text: s.commit });
      // More put in the field at once, before xterm reads the word.
      if (s.then) await cdp.send('Input.insertText', { text: s.then });
    } else if ('text' in s) await cdp.send('Input.insertText', { text: s.text });
    else if (s.key) { if (s.key === 'Enter') await atCommit(); await page.keyboard.press(s.key); }
    else if (s.input) await page.evaluate((d) => window.__term.input(d, true), s.input);
    else if (s.paste) await page.evaluate((d) => window.__term.paste(d), s.paste);
    if (i === Math.floor(c.steps.length / 2)) box = await page.evaluate(() => { const v = document.querySelector('.composition-view'); if (!v || !v.classList.contains('active')) return 'not shown'; return getComputedStyle(v).opacity === '0' ? 'kept empty to the eye' : 'shown'; });
    await page.waitForTimeout(s.wait ?? 110);
  }
  if (c.slowTimers) await page.evaluate(() => { window.setTimeout = window.__st; });
  if (c.throttle) await cdp.send('Emulation.setCPUThrottlingRate', { rate: 1 });
  await page.waitForTimeout(c.stream ? 3000 : 600);
  if (c.alt) {
    await keys(page, "\r\x04");
    await page.waitForTimeout(400);
    await keys(page, "printf '\\e[?1049l'; echo \"@:$(cat /tmp/alt):@\"\r");
  } else if (c.close !== null) {
    await keys(page, ':@"\r');
  }
  await page.waitForTimeout(1200);
  const r = await page.evaluate(() => {
    const b = window.__term.buffer.active, rows = [];
    for (let i = 0; i < b.length; i++) { const l = b.getLine(i); const s = l.translateToString(true); if (l.isWrapped && rows.length) rows[rows.length - 1] += s; else rows.push(s); }
    return { first: window.__first, commit: window.__commit, rows };
  });
  const out = r.rows.filter((x) => x.startsWith('@:'));
  const got = out.length ? out[out.length - 1].trimEnd() : '(nothing printed)';
  const first = r.first == null ? 'not before it' : `${Math.round(r.first)} ms`;
  if (c.want === null) console.log(`info ${dev}, ${c.name}: the shell got ${JSON.stringify(got)}; first letter ${first}`);
  else check(got === c.want, `${dev}, ${c.name}: the shell got ${JSON.stringify(got)} (want ${JSON.stringify(c.want)}); first letter ${first}, first commit at ${Math.round(r.commit)} ms; the composition box ${box}`);
  if (c.want !== null && got !== c.want) console.log('     the screen ended: ' + JSON.stringify(r.rows.filter((x) => x.trim()).slice(-4)));
  if (dev === 'android') {
    const early = r.first != null && r.first < r.commit;
    check(early === c.live, `${dev}, ${c.name}: the first letter is on the line ${c.live ? 'before' : 'only when'} the keyboard commits it`);
  }
}
function check(ok, what) { console.log((ok ? 'ok   ' : 'FAIL ') + what); if (!ok) fails.push(what); }

for (const dev of ['android', 'desktop']) {
  let v = await open(dev);
  for (const c of CASES) {
    if (dev === 'desktop' && !DESKTOP.has(c.name)) continue;
    if (c.query) { const q = await open(dev, c.query); await run(dev, c, q); await q.ctx.close(); continue; }
    await run(dev, c, v);
  }
  await v.ctx.close();
}
await browser.close();
console.log(fails.length ? `${fails.length} failed` : 'all passed');
process.exit(fails.length ? 1 : 0);
