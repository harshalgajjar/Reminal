// The page as served keeps its scale on an iPhone and an iPad
// (gesturezoom.js; its rules one by one are scripts/gesturezoom.test.mjs): a
// pinch (Safari's gesture events, a move of two fingers) is cancelled on the
// terminal, the header, a dialog and the file preview; inside an element
// marked data-own-pinch (a mirrored window is one) two fingers reach the
// element uncancelled while the page still does not zoom. Double tap is off
// (touch-action manipulation) and the zoom on focusing a small field is off
// (maximum-scale=1). Safari on a Mac and Android are as they were (run.sh).
//
// WebKit in this container is not iOS: it has Safari's gesture events, but
// with a touch screen it still says navigator.maxTouchPoints is 0, where an
// iPhone or iPad says 5, so an init script says 5 for those. A pinch cannot
// be made by hand here, so the events Safari sends for one are dispatched.
import { webkit, chromium, devices } from 'playwright';
import http from 'node:http';
import { readFileSync, statSync } from 'node:fs';
import { join, normalize, extname } from 'node:path';
const ROOT = process.env.PAGE_DIR || '/t';
const TYPES = { '.js': 'text/javascript', '.css': 'text/css', '.json': 'application/json', '.webmanifest': 'application/manifest+json', '.png': 'image/png', '.svg': 'image/svg+xml', '.html': 'text/html' };
const srv = http.createServer((q, r) => {
  const p = normalize(decodeURIComponent(q.url.split('?')[0])).replace(/^(\.\.[/\\])+/, '');
  let f = join(ROOT, p);
  try { if (statSync(f).isDirectory()) f = join(ROOT, 'index.html'); } catch (_) { f = join(ROOT, 'index.html'); }
  r.writeHead(200, { 'content-type': TYPES[extname(f)] || 'application/octet-stream' });
  r.end(readFileSync(f));
}).listen(8099);

// An iPhone's or iPad's touch screen, as Safari there reports it.
const IOS_TOUCH = () => { if (!(navigator.maxTouchPoints > 0)) Object.defineProperty(Navigator.prototype, 'maxTouchPoints', { get: () => 5 }); };

// name, browser, context, init script, keeps its scale, is Safari.
const PROFILES = [
  ['iphone', webkit, devices['iPhone 13'], IOS_TOUCH, true, true],
  ['ipad', webkit, devices['iPad (gen 7)'], IOS_TOUCH, true, true],
  // Safari on a Mac: gesture events for its trackpad, no touch screen.
  ['mac-safari', webkit, { viewport: { width: 1440, height: 900 } }, null, false, true],
  ['android', chromium, devices['Pixel 5'], null, false, false],
];

// What the page did with each gesture, read from defaultPrevented after the
// page's own listeners ran. touches is set on the event as a touch screen
// would; the guard reads only its length.
const probe = () => {
  const fire = (el, type, fingers) => {
    const ev = new Event(type, { bubbles: true, cancelable: true });
    if (fingers) {
      const r = el.getBoundingClientRect();
      const t = Array.from({ length: fingers }, (_, i) => ({ identifier: 900 + i, target: el, clientX: r.left + 10 + 20 * i, clientY: r.top + 10, pageX: r.left + 10 + 20 * i, pageY: r.top + 10 }));
      Object.defineProperty(ev, 'touches', { value: t });
      Object.defineProperty(ev, 'targetTouches', { value: t });
      Object.defineProperty(ev, 'changedTouches', { value: t });
    }
    el.dispatchEvent(ev);
    return ev.defaultPrevented;
  };
  const gestures = (el) => ({ gesturestart: fire(el, 'gesturestart'), gesturechange: fire(el, 'gesturechange'), pinch: fire(el, 'touchmove', 2), oneFinger: fire(el, 'touchmove', 1) });
  const own = document.createElement('div');
  own.setAttribute('data-own-pinch', '');
  own.style.cssText = 'position:fixed;left:0;top:0;width:50px;height:50px';
  const inner = document.createElement('span');
  own.appendChild(inner);
  document.body.appendChild(own);
  const dialog = document.getElementById('clsheet');
  dialog.hidden = false;
  let pane = null;
  try { openWinView({ id: 'scale-test', app: 'App', title: 'T', w: 100, h: 60 }); pane = document.querySelector('.wpane'); } catch (e) { pane = null; }
  const vp = document.querySelector('meta[name="viewport"]').content;
  return {
    maxTouchPoints: navigator.maxTouchPoints, gestureEvents: typeof GestureEvent === 'function',
    terminal: gestures(document.getElementById('terminal-wrap')),
    header: gestures(document.querySelector('header')),
    dialog: gestures(dialog),
    ownPinch: gestures(inner),
    preview: gestures(document.getElementById('preview-frame')),
    pane: pane ? gestures(pane.querySelector('.wpane-img')) : null,
    paneOwnsPinch: pane ? pane.hasAttribute('data-own-pinch') : null,
    maxScale1: /maximum-scale=1/.test(vp),
    bodyTouchAction: getComputedStyle(document.body).touchAction,
    htmlTouchAction: getComputedStyle(document.documentElement).touchAction,
  };
};

const fails = [];
for (const [name, engine, opts, init, keeps, safari] of PROFILES) {
  const b = await engine.launch();
  const ctx = await b.newContext(opts);
  if (init) await ctx.addInitScript(init);
  const page = await ctx.newPage();
  const errs = [];
  page.on('pageerror', (e) => errs.push(String(e)));
  await page.goto('http://127.0.0.1:8099/');
  await page.waitForFunction(() => typeof openWinView === 'function', null, { timeout: 15000 }).catch(() => errs.push('app did not load'));
  const got = await page.evaluate(probe);
  console.log(name, JSON.stringify(got));
  const bad = [];
  const want = (cond, what) => { if (!cond) bad.push(what); };
  for (const where of ['terminal', 'header', 'dialog', 'preview']) {
    const g = got[where];
    want(g.gesturestart === keeps, `${where}: gesturestart ${keeps ? 'not ' : ''}cancelled`);
    want(g.gesturechange === keeps, `${where}: gesturechange ${keeps ? 'not ' : ''}cancelled`);
    want(g.pinch === keeps, `${where}: two-finger move ${keeps ? 'not ' : ''}cancelled`);
    want(g.oneFinger === false, `${where}: one-finger move cancelled`);
  }
  // Inside data-own-pinch: two fingers reach the element as they come; the
  // page does not zoom under it on any Safari.
  want(got.ownPinch.pinch === false, 'ownPinch: two-finger move cancelled by the page');
  want(got.ownPinch.oneFinger === false, 'ownPinch: one-finger move cancelled');
  want(got.ownPinch.gesturestart === safari && got.ownPinch.gesturechange === safari, `ownPinch: gesture events ${safari ? 'not ' : ''}cancelled`);
  // A mirrored window owns its pinch: it zooms its picture, the page does not.
  want(got.paneOwnsPinch === true, 'a mirrored window is not marked data-own-pinch');
  want(got.pane && got.pane.gesturestart === safari, `mirrored window: gesturestart ${safari ? 'not ' : ''}cancelled`);
  want(got.pane && got.pane.pinch === true, 'mirrored window: its own handler no longer takes two fingers');
  want(got.maxScale1 === keeps, `viewport maximum-scale=1 ${keeps ? 'missing' : 'added'}`);
  want((got.bodyTouchAction === 'manipulation') === keeps, `body touch-action is ${got.bodyTouchAction}`);
  if (errs.length) bad.push('page errors: ' + errs.join(' | '));
  console.log(name, bad.length ? 'BAD ' + bad.join('; ') : 'ok');
  if (bad.length) fails.push(`${name}: ${bad.join('; ')}`);
  await b.close();
}
console.log(fails.length ? 'FAIL  ' + fails.join(' || ') : 'PASS  the page keeps its scale on an iPhone and an iPad, a data-own-pinch element gets its two fingers, and a Mac and Android are as they were');
srv.close();
process.exit(fails.length ? 1 : 0);
