// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// run.sh: the image preview zooms and pans on every device. Each profile
// joins the session as a person does, types `reminal send shot.png` in the
// terminal, and uses the preview: the zoom row's buttons (- + Fit and the
// four arrows), drag, pinch on a touch screen, Ctrl+wheel and plain wheel
// with a mouse, a trackpad pinch on Safari, double tap, the keys and Esc.
// Then a PDF (no zoom row), and the page's own pinch rules on the terminal,
// the header and a dialog (gesturezoom.js). Every step is logged as
// "step -> result"; a failed step says FAIL and the run exits 1.
//
// What a container cannot do, and is stood in for: WebKit here has no
// multi-touch input, so on the iPhone profile a pinch, a drag and a double
// tap are the pointer events (and Safari's gesture events) an iPhone sends,
// dispatched on the preview. Chromium's touch screen is real input (CDP
// Input.dispatchTouchEvent). WebKit here says maxTouchPoints is 0 where an
// iPhone says 5, so an init script says 5.
import { webkit, chromium, devices } from 'playwright';
import fs from 'node:fs';

const [ID, PIN] = fs.readFileSync('/p/join.txt', 'utf8').trim().split(' ');
const URL0 = `http://127.0.0.1:8080/?s=${ID}#p=${PIN}`;
const STEPS = [0.25, 0.5, 0.75, 1, 1.5, 2, 3, 4];
const DIRS = ['left', 'up', 'down', 'right'];

const IOS_TOUCH = () => { if (!(navigator.maxTouchPoints > 0)) Object.defineProperty(Navigator.prototype, 'maxTouchPoints', { get: () => 5 }); };
const PROFILES = [
  { name: 'webkit-iphone-412', engine: webkit, opts: { ...devices['iPhone 13'], viewport: { width: 412, height: 915 } }, input: 'synthetic', init: IOS_TOUCH, ios: true },
  { name: 'chromium-touch-412', engine: chromium, opts: { ...devices['Pixel 5'], viewport: { width: 412, height: 915 } }, input: 'cdp' },
  { name: 'chromium-mouse-1440', engine: chromium, opts: { viewport: { width: 1440, height: 900 } }, input: 'mouse' },
  { name: 'webkit-mouse-1440', engine: webkit, opts: { viewport: { width: 1440, height: 900 } }, input: 'mouse', safari: true },
];

// The test files, made once: a 1600x1200 picture of numbered squares, and a PDF.
async function makeFiles() {
  const b = await chromium.launch();
  const p = await b.newPage({ viewport: { width: 1600, height: 1200 }, deviceScaleFactor: 1 });
  await p.setContent('<body style="margin:0"><canvas id="c" width="1600" height="1200"></canvas></body>');
  await p.evaluate(() => {
    const x = document.getElementById('c').getContext('2d');
    for (let i = 0; i < 16; i++) for (let j = 0; j < 12; j++) {
      x.fillStyle = `hsl(${(i * 23 + j * 41) % 360},60%,${(i + j) % 2 ? 35 : 60}%)`;
      x.fillRect(i * 100, j * 100, 100, 100);
      x.fillStyle = '#fff'; x.font = '24px sans-serif'; x.fillText(i + ',' + j, i * 100 + 20, j * 100 + 55);
    }
  });
  await p.screenshot({ path: '/tmp/shot.png' });
  await p.setContent('<h1>A document</h1>');
  await p.pdf({ path: '/tmp/doc.pdf' });
  await b.close();
}

// Everything a step reads, in one go; missing parts read as null.
const READ = () => {
  const f = document.getElementById('preview-frame');
  const img = f && f.querySelector('img');
  const r = img && img.getBoundingClientRect();
  const fr = f.getBoundingClientRect();
  const row = document.getElementById('preview-zoom');
  const lvl = document.getElementById('preview-zoom-level');
  const btn = (k) => document.querySelector(`#preview-zoom button[data-zoom="${k}"]`);
  const box = (e) => { if (!e) return null; const b = e.getBoundingClientRect(); return { l: b.left, t: b.top, w: b.width, h: b.height }; };
  const dis = {}; const boxes = {};
  for (const k of ['out', 'in', 'fit', 'left', 'up', 'down', 'right']) {
    const e = btn(k); dis[k] = e ? e.getAttribute('aria-disabled') === 'true' : null; boxes[k] = box(e);
  }
  const ae = document.activeElement;
  return {
    open: document.getElementById('preview').classList.contains('visible'),
    zoom: r && img.naturalWidth ? r.width / img.naturalWidth : null,
    img: r ? { l: r.left, t: r.top, r: r.right, b: r.bottom } : null,
    frame: { l: fr.left + f.clientLeft, t: fr.top + f.clientTop, w: f.clientWidth, h: f.clientHeight },
    iframe: !!f.querySelector('iframe'),
    row: row ? { shown: !row.hidden && row.offsetParent !== null, box: box(row) } : { shown: false },
    text: lvl ? lvl.textContent : null,
    label: lvl ? lvl.getAttribute('aria-label') : null,
    status: lvl ? lvl.getAttribute('role') + '/' + lvl.getAttribute('aria-live') : null,
    dis, boxes,
    native: [...document.querySelectorAll('#preview-zoom button')].some((e) => e.disabled),
    focus: ae === f ? 'frame' : (ae && ae.dataset && ae.dataset.zoom) || (ae && ae.tagName),
    a11y: { role: f.getAttribute('role'), label: f.getAttribute('aria-label'), desc: (document.getElementById(f.getAttribute('aria-describedby') || '-') || {}).textContent || null, tab: f.getAttribute('tabindex') },
    ownPinch: f.hasAttribute('data-own-pinch'),
    inline: f.getAttribute('style') || '',
    cursor: getComputedStyle(f).cursor,
    vv: window.visualViewport ? visualViewport.scale : 1,
    vw: innerWidth,
  };
};

// Pointer events a touch screen sends, dispatched on the preview (the
// iPhone profile's stand-in for fingers). pts: [[id, x, y], ...].
const SYN = ([type, pts, scale]) => {
  const f = document.getElementById('preview-frame');
  const at = f.querySelector('img') || f;
  for (const [id, x, y] of pts) {
    at.dispatchEvent(new PointerEvent(type, { pointerId: id, pointerType: 'touch', isPrimary: id === 1, clientX: x, clientY: y, button: 0, buttons: type === 'pointerup' ? 0 : 1, bubbles: true, cancelable: true, composed: true }));
  }
  // An iPhone sends its gesture events for a pinch too: they must not zoom twice.
  if (scale) {
    const g = new Event(scale.type, { bubbles: true, cancelable: true });
    Object.defineProperty(g, 'scale', { value: scale.v });
    Object.defineProperty(g, 'clientX', { value: pts[0][1] });
    Object.defineProperty(g, 'clientY', { value: pts[0][2] });
    at.dispatchEvent(g);
  }
};

// One profile's hands: tap, drag, pinch, double tap, wheels.
function hands(page, prof, cdp) {
  const vw = prof.opts.viewport.width, vh = prof.opts.viewport.height;
  const cx = (x) => Math.max(1, Math.min(vw - 1, x)), cy = (y) => Math.max(1, Math.min(vh - 1, y));
  const touch = (type, pts) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: pts.map(([id, x, y]) => ({ id, x: cx(x), y: cy(y) })) });
  const syn = (type, pts, scale) => page.evaluate(SYN, [type, pts.map(([id, x, y]) => [id, cx(x), cy(y)]), scale]);
  const lerp = (a, b, t) => a + (b - a) * t;
  return {
    // force: a disabled button is aria-disabled, which Playwright will not
    // press, where a person can; the press still lands where it is drawn.
    async press(sel) { const l = page.locator(sel); if (prof.input === 'mouse') await l.click({ force: true }); else await l.tap({ force: true }); },
    async drag(x0, y0, x1, y1) {
      const n = 8;
      if (prof.input === 'mouse') {
        await page.mouse.move(x0, y0); await page.mouse.down();
        await page.mouse.move(cx(x1), cy(y1), { steps: n }); await page.mouse.up();
      } else if (prof.input === 'cdp') {
        await touch('touchStart', [[1, x0, y0]]);
        for (let i = 1; i <= n; i++) await touch('touchMove', [[1, lerp(x0, x1, i / n), lerp(y0, y1, i / n)]]);
        await touch('touchEnd', []);
      } else {
        await syn('pointerdown', [[1, x0, y0]]);
        for (let i = 1; i <= n; i++) await syn('pointermove', [[1, lerp(x0, x1, i / n), lerp(y0, y1, i / n)]]);
        await syn('pointerup', [[1, x1, y1]]);
      }
    },
    // Two fingers on a line through (x, y), from d0 apart to d1 apart.
    async pinch(x, y, d0, d1) {
      const n = 10;
      const at = (d) => [[1, x - d / 2, y], [2, x + d / 2, y]];
      if (prof.input === 'cdp') {
        await touch('touchStart', [at(d0)[0]]); await touch('touchStart', at(d0));
        for (let i = 1; i <= n; i++) await touch('touchMove', at(lerp(d0, d1, i / n)));
        await touch('touchEnd', [at(d1)[1]]); await touch('touchEnd', []);
      } else {
        await syn('pointerdown', at(d0), { type: 'gesturestart', v: 1 });
        for (let i = 1; i <= n; i++) { const d = lerp(d0, d1, i / n); await syn('pointermove', at(d), { type: 'gesturechange', v: d / d0 }); }
        await syn('pointerup', at(d1), { type: 'gestureend', v: d1 / d0 });
      }
    },
    async doubleTap(x, y) {
      if (prof.input === 'mouse') return page.mouse.dblclick(x, y);
      for (let k = 0; k < 2; k++) {
        if (prof.input === 'cdp') { await touch('touchStart', [[1, x, y]]); await touch('touchEnd', []); }
        else { await syn('pointerdown', [[1, x, y]]); await syn('pointerup', [[1, x, y]]); }
        await page.waitForTimeout(60);
      }
    },
    async wheel(x, y, dx, dy, ctrl) {
      await page.mouse.move(x, y);
      if (ctrl) await page.keyboard.down('Control');
      await page.mouse.wheel(dx, dy);
      if (ctrl) await page.keyboard.up('Control');
    },
    // Safari's trackpad pinch on a Mac: its gesture events, at the pointer.
    async trackpad(x, y, scale) {
      await page.evaluate(([x, y, scale]) => {
        const f = document.getElementById('preview-frame');
        for (const [type, v] of [['gesturestart', 1], ['gesturechange', scale], ['gestureend', scale]]) {
          const g = new Event(type, { bubbles: true, cancelable: true });
          Object.defineProperty(g, 'scale', { value: v });
          Object.defineProperty(g, 'clientX', { value: x });
          Object.defineProperty(g, 'clientY', { value: y });
          f.dispatchEvent(g);
        }
      }, [x, y, scale]);
    },
  };
}

const pct = (z) => Math.round(z * 100) + '%';
const near = (a, b, tol = 1.5) => a != null && b != null && Math.abs(a - b) <= tol;
const nextStep = (z, dir, min) => {
  if (dir > 0) return STEPS.find((s) => s > z + 1e-3) ?? 4;
  const lower = STEPS.filter((s) => s < z - 1e-3);
  return lower.length ? Math.max(lower[lower.length - 1], min) : min;
};
const enabledDirs = (s) => DIRS.filter((d) => s.dis[d] === false).join(',') || 'none';

let fails = 0;
await makeFiles();
for (const prof of PROFILES) {
  const b = await prof.engine.launch();
  const ctx = await b.newContext({ ...prof.opts, acceptDownloads: true });
  if (prof.init) await ctx.addInitScript(prof.init);
  await ctx.addInitScript(() => { try { localStorage.setItem('reminal-tour-v1', 'skipped'); } catch (_) {} });
  const page = await ctx.newPage();
  page.setDefaultTimeout(4000);   // a control that is not there fails its step quickly
  const errs = [];
  page.on('pageerror', (e) => errs.push(String(e)));
  const cdp = prof.engine === chromium ? await ctx.newCDPSession(page) : null;
  const h = hands(page, prof, cdp);
  const read = () => page.evaluate(READ);
  const log = (step, result) => console.log(`${prof.name}: ${step} -> ${result}`);
  const want = (cond, what) => { if (!cond) throw new Error(what); };
  let fit = null, min = null;
  // A step: run it, log its result or its failure; a later step still runs.
  const step = async (name, fn) => {
    try { log(name, await fn()); } catch (e) { fails++; log(name, 'FAIL ' + String(e.message || e).split('\n')[0]); }
  };
  const center = (s) => [s.frame.l + s.frame.w / 2, s.frame.t + s.frame.h / 2];
  const lvl = (s) => `${s.text}, ${s.label}`;
  // A disabled button keeps focus: it is aria-disabled, never disabled (which
  // drops focus). WebKit does not focus a button on a click at all, so there
  // only the second half is seen.
  const kept = (s, k) => s.native === false && (s.focus === k || prof.engine === webkit);
  // Type a command in the terminal, as a person does.
  const type = async (cmd) => {
    await page.locator('#terminal').click({ position: { x: 40, y: 20 } }).catch(() => {});
    const focused = await page.evaluate(() => document.activeElement && document.activeElement.classList.contains('xterm-helper-textarea'));
    if (!focused) await page.focus('.xterm-helper-textarea');
    await page.keyboard.type(cmd); await page.keyboard.press('Enter');
  };
  const send = async (file) => {
    await type('reminal send ' + file);
    await page.waitForFunction(() => document.getElementById('preview').classList.contains('visible'), null, { timeout: 15000 });
    await page.waitForFunction(() => { const i = document.querySelector('#preview-frame img'); return !i || (i.complete && i.naturalWidth > 0); }, null, { timeout: 15000 });
    await page.waitForTimeout(150);
  };
  const zoomTo = async (target) => {
    for (let i = 0; i < 12; i++) { const s = await read(); if (s.text === pct(target)) return s; await page.keyboard.press(s.zoom < target ? '+' : '-'); }
    throw new Error('could not reach ' + pct(target));
  };
  // Drag the same way until the image stops moving (at most 40 drags).
  const toEdge = async (dx, dy) => {
    let s = await read();
    for (let i = 0; i < 40; i++) {
      const [x, y] = center(s);
      await h.drag(x, y, x + dx * s.frame.w * 0.45, y + dy * s.frame.h * 0.45);
      const n = await read();
      const still = near(n.img.l, s.img.l, 0.1) && near(n.img.t, s.img.t, 0.1);
      s = n;
      if (still) break;
    }
    return s;
  };

  await step('open the viewer and join the session', async () => {
    await page.goto(URL0);
    await page.waitForFunction(() => (document.querySelector('.xterm-rows')?.innerText || '').trim().length > 0, null, { timeout: 30000 });
    return 'terminal shows the shell';
  });

  // a) Opens at Fit, with the %.
  await step('type `reminal send /tmp/shot.png`', async () => {
    await send('/tmp/shot.png');
    const s = await read();
    fit = s.zoom; min = Math.min(fit, 0.25);
    want(s.open && !s.iframe && s.zoom, 'no image preview');
    want(s.row.shown, 'no zoom row');
    want(s.text === pct(fit), `% says ${s.text}, image is at ${pct(fit)}`);
    want(s.label === 'Zoom ' + pct(fit) && s.status === 'status/polite', `status is ${s.status} ${s.label}`);
    want(s.focus === 'frame' && s.a11y.tab === '0', `focus is on ${s.focus}, tabindex ${s.a11y.tab}`);
    want(s.a11y.role === 'img' && s.a11y.label === 'shot.png' && /plus and minus to zoom/.test(s.a11y.desc || ''), 'frame a11y ' + JSON.stringify(s.a11y));
    want(s.ownPinch, 'frame does not own its pinch');
    // e) Fit disabled at Fit, and every arrow too.
    want(s.dis.fit === true && DIRS.every((d) => s.dis[d] === true), 'at Fit: ' + JSON.stringify(s.dis));
    want(s.vv === 1, 'page scale ' + s.vv);
    return `preview at Fit ${lvl(s)}, Fit and arrows disabled, frame focused`;
  });

  await step('look at the zoom row', async () => {
    const s = await read(); const bx = s.boxes;
    want(DIRS.concat(['out', 'in', 'fit']).every((k) => bx[k] && bx[k].h >= 44), 'a button under 44px tall');
    want(DIRS.every((d) => bx[d].w >= 44 && Math.abs(bx[d].w - bx[d].h) <= 1), 'arrow buttons not square');
    const second = bx.left.t > bx.in.t + bx.in.h - 1;
    if (s.vw <= 500) want(second, 'arrows not on a second row at ' + s.vw);
    else want(Math.abs(bx.left.t - bx.in.t) < 2 && bx.left.l - (bx.fit.l + bx.fit.w) >= 15, 'arrows not after Fit in the same row');
    const mid = (k1, k2) => (bx[k1].l + bx[k2].l + bx[k2].w) / 2;
    want(Math.abs(mid('out', s.vw > 500 ? 'right' : 'fit') - s.vw / 2) < 3, 'zoom row not centred');
    want(s.row.box.t > s.frame.t + s.frame.h, 'zoom row over the image');
    return second ? 'zoom row centred, arrows on a second row, buttons 44px' : 'one row: - % + Fit, then the arrows, buttons 44px';
  });

  await step('press Fit at Fit', async () => {
    await h.press('#preview-zoom button[data-zoom="fit"]');
    const s = await read();
    want(s.text === pct(fit) && kept(s, 'fit'), `${s.text}, focus on ${s.focus}`);
    return `${s.text}, nothing moved, focus kept on Fit`;
  });

  // b) + to 200%, then drag with the edges held.
  let z = null;
  for (let i = 0; i < 8; i++) {
    const expect = nextStep(z ?? fit, +1, min);
    await step('press +', async () => {
      await h.press('#preview-zoom button[data-zoom="in"]');
      const s = await read(); z = s.zoom;
      want(s.text === pct(expect) && near(s.zoom, expect, 0.01), `${s.text}, wanted ${pct(expect)}`);
      want(s.dis.fit === false, 'Fit still disabled');
      return `${lvl(s)}, Fit enabled, arrows enabled: ${enabledDirs(s)}`;
    });
    if (!z || z >= 2 - 1e-3) break;
  }

  await step('drag the image right and down, far', async () => {
    const s = await toEdge(+1, +1);
    want(near(s.img.l, s.frame.l) && near(s.img.t, s.frame.t), `image at ${s.img.l},${s.img.t}, frame at ${s.frame.l},${s.frame.t}`);
    want(s.dis.left && s.dis.up && !s.dis.right && !s.dis.down, 'arrows ' + JSON.stringify(s.dis));
    return 'top-left corner held at the frame, Move left and up disabled';
  });
  for (const [d, ax, sign] of [['right', 'l', -1], ['down', 't', -1], ['left', 'l', +1], ['up', 't', +1]]) {
    await step(`press Move ${d}`, async () => {
      const a = await read();
      await h.press(`#preview-zoom button[data-zoom="${d}"]`);
      const s = await read();
      const moved = s.img[ax] - a.img[ax], want10 = 0.1 * (ax === 'l' ? s.frame.w : s.frame.h);
      want(near(moved, sign * want10, 2), `moved ${moved.toFixed(1)}px, wanted ${(sign * want10).toFixed(1)}`);
      return `image moved ${Math.round(moved)}px (10% of the frame), arrows enabled: ${enabledDirs(s)}`;
    });
  }
  await step('drag the image left and up, far', async () => {
    const s = await toEdge(-1, -1);
    want(near(s.img.r, s.frame.l + s.frame.w) && near(s.img.b, s.frame.t + s.frame.h), `image ends at ${s.img.r},${s.img.b}`);
    want(s.dis.right && s.dis.down && !s.dis.left && !s.dis.up, 'arrows ' + JSON.stringify(s.dis));
    return 'bottom-right corner held at the frame, Move right and down disabled';
  });
  await step('press -', async () => {
    await h.press('#preview-zoom button[data-zoom="out"]');
    const s = await read();
    want(s.text === '150%', s.text);
    return lvl(s);
  });
  await step('press Fit', async () => {
    await h.press('#preview-zoom button[data-zoom="fit"]');
    const s = await read();
    want(s.text === pct(fit) && s.dis.fit && DIRS.every((d) => s.dis[d]), `${s.text} ${JSON.stringify(s.dis)}`);
    return `${s.text}, Fit and arrows disabled`;
  });

  // c) Pinch on touch; Ctrl+wheel and a trackpad pinch with a mouse.
  if (prof.input !== 'mouse') {
    await step('pinch out with two fingers on the image', async () => {
      const a = await read(); const [x, y] = center(a);
      await h.pinch(x, y, 80, 200);
      const s = await read();
      want(s.zoom > fit * 2 && s.zoom < fit * 3, `zoom ${s.zoom && s.zoom.toFixed(3)} from ${fit.toFixed(3)}`);
      want(s.vv === 1, 'page zoomed to ' + s.vv);
      return `${s.text} (x${(s.zoom / fit).toFixed(2)}), page scale still 1`;
    });
    await step('pinch in past Fit', async () => {
      const a = await read(); const [x, y] = center(a);
      await h.pinch(x, y, 200, 40);
      const s = await read();
      want(near(s.zoom, min, 0.005) && s.dis.out, `zoom ${s.text}, - disabled ${s.dis.out}`);
      want(s.vv === 1, 'page zoomed to ' + s.vv);
      return `${s.text} (the lowest), - disabled, page scale still 1`;
    });
  } else {
    await step('Ctrl+wheel up over a point of the image', async () => {
      await h.press('#preview-zoom button[data-zoom="fit"]');
      const a = await read();
      const x = a.img.l + (a.img.r - a.img.l) * 0.3, y = a.img.t + (a.img.b - a.img.t) * 0.3;
      const u = (x - a.img.l) / a.zoom, v = (y - a.img.t) / a.zoom;
      await h.wheel(x, y, 0, -100, true);
      const s = await read();
      want(s.zoom > a.zoom * 1.2, `zoom ${s.text}`);
      const u2 = (x - s.img.l) / s.zoom, v2 = (y - s.img.t) / s.zoom;
      want(near(u, u2, 2) && near(v, v2, 2), `point moved from ${u.toFixed(0)},${v.toFixed(0)} to ${u2.toFixed(0)},${v2.toFixed(0)}`);
      want(s.vv === 1, 'page zoomed to ' + s.vv);
      return `${s.text}, the image pixel under the pointer stayed under it, page scale 1`;
    });
    await step('plain wheel down while zoomed', async () => {
      const a = await read(); const [x, y] = center(a);
      await h.wheel(x, y, 0, 60, false);
      const s = await read();
      want(near(s.img.t, a.img.t - 60, 1.5) && s.text === a.text, `moved ${(s.img.t - a.img.t).toFixed(1)}`);
      return `image moved up 60px, still ${s.text}`;
    });
    await step('grab cursor while zoomed', async () => {
      const s = await read();
      want(s.cursor === 'grab', 'cursor ' + s.cursor);
      return 'cursor: grab';
    });
    await step('plain wheel at Fit', async () => {
      await h.press('#preview-zoom button[data-zoom="fit"]');
      const a = await read(); const [x, y] = center(a);
      await h.wheel(x, y, 0, 80, false);
      const s = await read();
      want(s.text === a.text && near(s.img.t, a.img.t, 0.5), 'moved at Fit');
      return 'nothing moved';
    });
    if (prof.safari) {
      await step('trackpad pinch (Safari) x2 at a point', async () => {
        const a = await read();
        const x = a.img.l + 40, y = a.img.t + 40;
        await h.trackpad(x, y, 2);
        const s = await read();
        want(near(s.zoom, a.zoom * 2, 0.01), `zoom ${s.text} from ${a.text}`);
        want(near(x - s.img.l, 80, 2), 'not around the pointer');
        return `${s.text}, around the pointer`;
      });
    }
  }

  await step('double tap a point at Fit', async () => {
    await page.keyboard.press('0');
    const a = await read();
    const x = a.img.l + (a.img.r - a.img.l) * 0.25, y = a.img.t + (a.img.b - a.img.t) * 0.25;
    const u = (x - a.img.l) / a.zoom;
    await h.doubleTap(x, y);
    const s = await read();
    want(s.text === '200%' && near((x - s.img.l) / s.zoom, u, 2), `${s.text}, point ${((x - s.img.l) / s.zoom).toFixed(0)} was ${u.toFixed(0)}`);
    return '200%, around that point';
  });
  await step('double tap again', async () => {
    const a = await read(); const [x, y] = center(a);
    await h.doubleTap(x, y);
    const s = await read();
    want(s.text === pct(fit), s.text);
    return `${s.text} (Fit)`;
  });

  // d) Keys + - 0 1 and the arrows.
  await step('keys: + then - then 1 then 0', async () => {
    const seen = [];
    for (const k of ['+', '-', '1', '0']) { await page.keyboard.press(k); seen.push(`${k}=${(await read()).text}`); }
    const want4 = [`+=${pct(nextStep(fit, +1, min))}`, `-=${pct(fit < 0.25 ? fit : nextStep(nextStep(fit, +1, min), -1, min))}`, '1=100%', `0=${pct(fit)}`];
    want(seen.join(' ') === want4.join(' '), seen.join(' ') + ', wanted ' + want4.join(' '));
    return seen.join(', ');
  });
  await step('keys: arrows at Fit', async () => {
    const a = await read();
    await page.keyboard.press('ArrowRight');
    const s = await read();
    want(near(s.img.l, a.img.l, 0.5), 'moved at Fit');
    return 'nothing moved';
  });
  // At 150% the image has room for a 50% move from the centre at both widths.
  await step('keys: 1, +, ArrowRight, Shift+ArrowDown', async () => {
    await page.keyboard.press('1');
    await page.keyboard.press('+');
    const a = await read();
    want(a.text === '150%', '1 then + is ' + a.text);
    await page.keyboard.press('ArrowRight');
    const b1 = await read();
    await page.keyboard.press('Shift+ArrowDown');
    const s = await read();
    want(near(b1.img.l - a.img.l, -0.1 * a.frame.w, 2), `ArrowRight moved ${(b1.img.l - a.img.l).toFixed(1)}`);
    want(near(s.img.t - b1.img.t, -0.5 * a.frame.h, 2), `Shift+ArrowDown moved ${(s.img.t - b1.img.t).toFixed(1)}`);
    return `ArrowRight moved ${Math.round(b1.img.l - a.img.l)}px (10%), Shift+ArrowDown ${Math.round(s.img.t - b1.img.t)}px (50%)`;
  });

  // e) + disabled at 400%, - at the lowest.
  await step('zoom to 400% and press + again', async () => {
    await zoomTo(4);
    let s = await read();
    want(s.dis.in === true && s.dis.out === false, '+ not disabled at 400%');
    await h.press('#preview-zoom button[data-zoom="in"]');
    s = await read();
    want(s.text === '400%' && kept(s, 'in'), `${s.text}, focus on ${s.focus}`);
    return '400%, + disabled, a press does nothing and keeps focus';
  });
  await step('zoom to the lowest', async () => {
    await page.keyboard.press('0');
    await page.keyboard.press('-'); await page.keyboard.press('-');
    const s = await read();
    want(s.text === pct(min) && s.dis.out === true, `${s.text}, - disabled ${s.dis.out}`);
    return `${s.text}, - disabled`;
  });

  await step('press Save', async () => {
    const dl = page.waitForEvent('download', { timeout: 5000 });
    await h.press('#preview-save');
    const d = await dl;
    want(d.suggestedFilename() === 'shot.png', d.suggestedFilename());
    return 'downloads shot.png';
  });
  await step('press Esc', async () => {
    await page.locator('#preview-frame').focus();
    await page.keyboard.press('Escape');
    const s = await read();
    want(!s.open, 'still open');
    want(!s.ownPinch && s.a11y.tab === null && s.inline === '', `left behind: own-pinch ${s.ownPinch}, tabindex ${s.a11y.tab}, style "${s.inline}"`);
    return 'closed, the frame is as it was';
  });
  await step('send the image again, press + once', async () => {
    await send('/tmp/shot.png');
    let s = await read();
    want(s.text === pct(fit), 'did not open at Fit: ' + s.text);
    await page.keyboard.press('+');
    s = await read();
    want(s.text === pct(nextStep(fit, +1, min)), `one + went to ${s.text}: a listener left from before`);
    return `opens at Fit ${pct(fit)}, one + is one step (${s.text})`;
  });
  await step('press Close', async () => {
    await h.press('#preview-close');
    const s = await read();
    want(!s.open && !s.ownPinch, 'not closed cleanly');
    return 'closed';
  });

  // f) A PDF gets no zoom row.
  await step('type `reminal send /tmp/doc.pdf`', async () => {
    await send('/tmp/doc.pdf');
    const s = await read();
    want(s.iframe && !s.row.shown && !s.ownPinch && s.a11y.role === null, `iframe ${s.iframe}, row ${s.row.shown}, own-pinch ${s.ownPinch}, role ${s.a11y.role}`);
    await h.press('#preview-close');
    return 'PDF in its own viewer, no zoom row';
  });

  // The page's own pinch rules (gesturezoom.js) on the same page.
  await step('pinch the terminal, the header and a dialog', async () => {
    const got = await page.evaluate(() => {
      const fire = (el, type, fingers) => {
        const ev = new Event(type, { bubbles: true, cancelable: true });
        if (fingers) {
          const r = el.getBoundingClientRect();
          const t = Array.from({ length: fingers }, (_, i) => ({ identifier: 900 + i, target: el, clientX: r.left + 10 + 20 * i, clientY: r.top + 10 }));
          for (const k of ['touches', 'targetTouches', 'changedTouches']) Object.defineProperty(ev, k, { value: t });
        }
        el.dispatchEvent(ev);
        return ev.defaultPrevented;
      };
      const dialog = document.getElementById('clsheet');
      dialog.hidden = false;
      const out = {};
      for (const [k, el] of [['terminal', document.getElementById('terminal-wrap')], ['header', document.querySelector('header')], ['dialog', dialog]]) {
        out[k] = fire(el, 'gesturestart') && fire(el, 'gesturechange') && fire(el, 'touchmove', 2) && !fire(el, 'touchmove', 1);
      }
      dialog.hidden = true;
      return out;
    });
    let real = '';
    if (prof.input === 'cdp') {
      // A real pinch on the terminal: Android keeps the browser's own zoom.
      const r = await page.locator('#terminal-wrap').boundingBox();
      await h.pinch(r.x + r.width / 2, r.y + 80, 60, 160);
      real = `, a real pinch leaves the page at scale ${(await read()).vv.toFixed(2)} (Android keeps its own zoom)`;
      await page.evaluate(() => window.scrollTo(0, 0));
    }
    const vv = (await read()).vv;
    if (prof.ios) {
      want(got.terminal && got.header && got.dialog, 'not cancelled: ' + JSON.stringify(got));
      want(vv === 1, 'page scale ' + vv);
      return 'terminal, header and dialog: pinch cancelled, page scale 1';
    }
    return `pinch left to the browser (not touch Safari): ${JSON.stringify(got)}${real}`;
  });

  if (errs.length) { fails++; log('page errors', 'FAIL ' + errs.join(' | ')); }
  await b.close();
}
console.log(fails ? `FAIL  ${fails} step(s)` : 'PASS  the image preview zooms and pans on every profile');
process.exit(fails ? 1 : 0);
