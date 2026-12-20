// What a viewer shows while it switches to (or opens) a session whose
// program redraws on a change of size as a CLI does (fake-cli.sh, STYLE): run.sh.
//   node check.mjs <A id> <A pin> <B id> <B pin> <width> [max changes]
// Every animation frame from the switch until it settles, the terminal's
// visible rows are read as drawn (.xterm-rows). A "change" is a frame whose
// rows differ from the frame before; "tops" are the distinct first "pi NNNN"
// lines seen on screen, which is what a history scrolling past looks like.
// PASS: on every switch the session shows at most MAX distinct screens (the
// remembered screen, then the final one), the final screen ends on the last
// line, and the whole history is in the scrollback, in order. A switch back
// at the size the session already has sends its program no SIGWINCH: it
// redraws nothing (fake-cli.sh's pi-status redraws= does not move).
import { chromium } from 'playwright';
const [AID, APIN, BID, BPIN, WIDTH, MAX] = process.argv.slice(2);
const max = +(MAX || 2);
const width = +WIDTH || 1440;
const prof = width <= 500
  ? { viewport: { width, height: 915 }, deviceScaleFactor: 2.625, isMobile: true, hasTouch: true }
  : { viewport: { width, height: 900 } };
const LAST = +(process.env.LINES_N || 1500);
const STYLE = process.env.STYLE || 'pi';
const b = await chromium.launch({ args: ['--no-sandbox'] });
const init = () => { try { localStorage.setItem('reminal-tour-v1', 'skipped'); } catch (_) {} };
const url = (id, pin) => `http://127.0.0.1:18080/?s=${id}#p=${pin}`;
const shows = (p, m) => p.waitForFunction((m) => !document.getElementById('terminal').classList.contains('stale') && (document.querySelector('.xterm-rows')?.innerText || '').includes(m), m, { timeout: 30000, polling: 'raf' });

// Another viewer, of another size, has B for a moment: its PTY changes size,
// as when the person's own terminal or another device has it in between.
async function otherViewer(w, h) {
  const o = await (await b.newContext({ viewport: { width: w, height: h } })).newPage();
  await o.addInitScript(init);
  await o.goto(url(BID, BPIN)); await shows(o, 'pi '); await o.waitForTimeout(2500);
  await o.context().close();
  await new Promise(r => setTimeout(r, 1500));
}

// The probe: from now, each frame's visible rows, for ms.
const PROBE = (ms) => {
  window.__fr = [];
  const t0 = performance.now();
  // Every write, reset and resize of the terminal from now, for TRACE: what
  // a screen seen came from.
  window.__w = [];
  window.__t0 = t0;
  if (typeof term !== 'undefined' && !window.__hooked) {
    window.__hooked = true;
    const show = (d) => {
      const s = typeof d === 'string' ? d : String.fromCharCode(...(d || []).slice(0, 4096));
      const e = (x) => x.replace(/\x1b/g, '\\e').replace(/\r/g, '\\r').replace(/\n/g, '\\n').replace(/[\x00-\x1f]/g, (c) => '^' + c.charCodeAt(0));
      return s.length > 140 ? e(s.slice(0, 90)) + ' ... ' + e(s.slice(-50)) : e(s);
    };
    for (const k of ['write', 'reset', 'resize']) {
      const f = term[k].bind(term);
      term[k] = (...a) => {
        window.__w.push({ t: Math.round(performance.now() - window.__t0), k, n: a[0] && a[0].length, s: k === 'write' ? show(a[0]) : JSON.stringify(a) });
        return f(...a);
      };
    }
  }
  const tick = () => {
    const el = document.querySelector('.xterm-rows');
    // The fake's status line (its redraw count) is not part of what is compared.
    const text = el ? el.innerText.split('\n').filter(l => !l.includes('pi-status')).join('\n') : '';
    const b = typeof term !== 'undefined' ? term.buffer.active : null;
    const m = text.match(/pi (\d{4}) /);
    window.__fr.push({ t: Math.round(performance.now() - t0), text, top: m ? +m[1] : 0, vy: b ? b.viewportY : -1, by: b ? b.baseY : -1, bt: b ? b.type[0] : '', stale: !!document.getElementById('terminal')?.classList.contains('stale') });
    if (performance.now() - t0 < ms) requestAnimationFrame(tick);
  };
  requestAnimationFrame(tick);
};
async function measure(p, label, go) {
  await p.evaluate(PROBE, 6000);
  await go();
  await p.waitForTimeout(6300);
  return collect(p, label);
}
async function collect(p, label) {
  const r = await p.evaluate((LAST) => {
    const fr = window.__fr;
    const buf = term.buffer.active, nums = [];
    for (let i = 0; i < buf.length; i++) { const m = (buf.getLine(i)?.translateToString(true) || '').match(/^\W{0,4}pi (\d{4}) /); if (m) nums.push(+m[1]); }
    let ordered = nums.length > 0;
    for (let i = 1; i < nums.length; i++) if (nums[i] !== nums[i - 1] + 1) { ordered = false; break; }
    let redraws = -1;
    for (let i = 0; i < buf.length; i++) { const m = (buf.getLine(i)?.translateToString(true) || '').match(/pi-status redraws=(\d+)/); if (m) redraws = +m[1]; }
    const vis = [];
    for (let i = buf.viewportY; i < buf.viewportY + term.rows; i++) vis.push(buf.getLine(i)?.translateToString(true) || '');
    return { fr: fr.map(f => ({ t: f.t, top: f.top, vy: f.vy, by: f.by, bt: f.bt, stale: f.stale, h: f.text })), writes: window.__w || [], first: nums[0], last: nums[nums.length - 1], held: nums.length, ordered, atBottom: buf.viewportY === buf.baseY, scrollable: buf.baseY > 0, lastShown: vis.some(l => l.includes('pi ' + String(LAST).padStart(4, '0') + ' ')), redraws };
  }, LAST);
  // Frames from the first that shows this session's program.
  const from = r.fr.findIndex(f => f.top > 0);
  const fr = from < 0 ? [] : r.fr.slice(from);
  let changes = 0;
  for (let i = 1; i < fr.length; i++) if (fr[i].h !== fr[i - 1].h) changes++;
  const tops = [...new Set(fr.map(f => f.top))];
  let lastChange = 0;
  for (let i = 1; i < fr.length; i++) if (fr[i].h !== fr[i - 1].h) lastChange = fr[i].t;
  const res = { label, frames: r.fr.length, redraws: r.redraws, changes, tops: tops.length, topsSeen: tops.slice(0, 12), firstShownMs: fr.length ? fr[0].t : null, lastChangeMs: lastChange, held: r.held, first: r.first, last: r.last, ordered: r.ordered, scrollable: r.scrollable, lastShown: r.lastShown };
  // What each screen shown was: when, its first pi line, dimmed (remembered), how many rows had text.
  res.screens = fr.filter((f, i) => i === 0 || f.h !== fr[i - 1].h).map(f => [f.t, f.top, f.stale ? 1 : 0, f.h.split("\n").filter(l => l.trim()).length, f.vy, f.by, f.bt]);
  if (process.env.TRACE && res.changes > 1) res.writes = r.writes.filter(w => w.t <= (res.lastChangeMs || 0) + 50);
  // On the alternate screen the history is the program's, not the terminal's.
  const history = STYLE === 'alt' || STYLE === 'pifull' || (r.ordered && r.first === 1 && r.last === LAST && r.scrollable);
  res.ok = changes + 1 <= max && tops.length <= max && history && r.lastShown;
  return res;
}

const out = { style: STYLE, width, max, runs: [] };
const ctx = await b.newContext(prof);
await ctx.addInitScript(init);
const p = await ctx.newPage();
await p.goto(url(AID, APIN)); await shows(p, 'SHELL-OK'); await p.waitForTimeout(1500);
await otherViewer(1000, 380);
out.runs.push(await measure(p, 'switch A->B (fresh)', () => p.evaluate(([id, pin]) => sessdockConnect({ id, pin }), [BID, BPIN])));
await p.evaluate(([id, pin]) => sessdockConnect({ id, pin }), [AID, APIN]);
await shows(p, 'SHELL-OK'); await p.waitForTimeout(1500);
await otherViewer(1000, 380);
out.runs.push(await measure(p, 'switch A->B (warm)', () => p.evaluate(([id, pin]) => sessdockConnect({ id, pin }), [BID, BPIN])));
// Back at the same size: B's PTY is not resized, so its program is sent no
// SIGWINCH and redraws nothing (pi-status redraws= unchanged).
const before = out.runs[out.runs.length - 1].redraws;
await p.evaluate(([id, pin]) => sessdockConnect({ id, pin }), [AID, APIN]);
await shows(p, 'SHELL-OK'); await p.waitForTimeout(1500);
const same = await measure(p, 'switch A->B (same size)', () => p.evaluate(([id, pin]) => sessdockConnect({ id, pin }), [BID, BPIN]));
same.redrawsSince = same.redraws - before;
same.ok = same.ok && same.redrawsSince === 0;
out.runs.push(same);
await ctx.close();
// An attach: a page opened straight on B.
await otherViewer(1000, 380);
const c2 = await b.newContext(prof);
await c2.addInitScript(init);
const p2 = await c2.newPage();
await p2.goto('about:blank');
await p2.addInitScript(PROBE, 9000);
await p2.goto(url(BID, BPIN));
await p2.waitForTimeout(9300);
out.runs.push(await collect(p2, "attach B"));
out.ok = out.runs.every(r => r.ok);
console.log(JSON.stringify(out, null, 1));
await b.close();
process.exit(out.ok ? 0 : 1);
