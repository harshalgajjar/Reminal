// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// gesturezoom.js's rules, one test each: the page's real file runs in node's
// vm on a stand-in window (a browser run of the page as served is
// scripts/keep-page-scale-test).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const src = readFileSync(new URL('../internal/client/web/gesturezoom.js', import.meta.url), 'utf8');
const VIEWPORT = 'width=device-width, initial-scale=1.0';

// A window as a browser would give it: Safari has GestureEvent; an iPhone or
// iPad has touch points, a Mac none.
function page({ safari, touch }) {
  const listeners = {};
  const meta = { content: VIEWPORT };
  const document = {
    documentElement: { style: {} },
    body: { style: {} },
    addEventListener: (type, fn, opts) => { (listeners[type] = listeners[type] || []).push({ fn, opts }); },
    querySelector: (sel) => (sel === 'meta[name="viewport"]' ? meta : null),
  };
  const win = { document, navigator: { maxTouchPoints: touch ? 5 : 0 } };
  if (safari) win.GestureEvent = function GestureEvent() {};
  win.window = win;
  vm.createContext(win);
  vm.runInContext(src, win);
  // Whether the page cancelled an event of this type on this target.
  const fire = (type, target, fingers) => {
    const e = { type, target, cancelable: true, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } };
    if (fingers) e.touches = { length: fingers };
    for (const l of listeners[type] || []) l.fn(e);
    return e.defaultPrevented;
  };
  return { win, document, meta, listeners, fire };
}

// An element, inside an element that owns its pinch or not.
const plain = { closest: () => null };
const owned = { closest: (sel) => (sel === '[data-own-pinch]' ? {} : null) };

const IPHONE = { safari: true, touch: true };
const MAC = { safari: true, touch: false };
const ANDROID = { safari: false, touch: true };

test('iPhone/iPad: a pinch outside an element that owns it is cancelled', () => {
  const p = page(IPHONE);
  assert.equal(p.fire('gesturestart', plain), true);
  assert.equal(p.fire('gesturechange', plain), true);
  assert.equal(p.fire('touchmove', plain, 2), true);
});

test('iPhone/iPad: inside data-own-pinch, two fingers reach the element uncancelled', () => {
  const p = page(IPHONE);
  assert.equal(p.fire('touchmove', owned, 2), false);
  assert.equal(p.fire('touchmove', owned, 3), false);
});

test('every Safari: the page never zooms under an element that owns its pinch', () => {
  for (const kind of [IPHONE, MAC]) {
    const p = page(kind);
    assert.equal(p.fire('gesturestart', owned), true);
    assert.equal(p.fire('gesturechange', owned), true);
  }
});

test('a one-finger move is never cancelled', () => {
  for (const kind of [IPHONE, MAC, ANDROID]) {
    const p = page(kind);
    assert.equal(p.fire('touchmove', plain, 1), false);
    assert.equal(p.fire('touchmove', owned, 1), false);
  }
});

test('listeners are capturing and not passive, so a cancel counts before any element stops the event', () => {
  const p = page(IPHONE);
  for (const type of ['gesturestart', 'gesturechange', 'touchmove']) {
    assert.equal(p.listeners[type].length, 1, type);
    assert.deepEqual({ ...p.listeners[type][0].opts }, { capture: true, passive: false }, type);
  }
});

test('iPhone/iPad: no double-tap zoom and no zoom on focusing a small field', () => {
  const p = page(IPHONE);
  assert.equal(p.document.documentElement.style.touchAction, 'manipulation');
  assert.equal(p.document.body.style.touchAction, 'manipulation');
  assert.equal(p.meta.content, VIEWPORT + ', maximum-scale=1');
  assert.equal(p.win.GestureZoom, undefined, 'a const, not a window property');
  vm.runInContext('GestureZoom.install(window)', p.win);
  assert.equal(p.meta.content, VIEWPORT + ', maximum-scale=1', 'installed twice, said once');
});

test('Mac Safari: a pinch outside such an element, double tap and focus are as they were', () => {
  const p = page(MAC);
  assert.equal(p.fire('gesturestart', plain), false);
  assert.equal(p.fire('gesturechange', plain), false);
  assert.equal(p.listeners.touchmove, undefined);
  assert.equal(p.document.body.style.touchAction, undefined);
  assert.equal(p.meta.content, VIEWPORT);
});

test('not Safari (Android, desktop Chrome, Firefox): nothing is listened to or changed', () => {
  for (const kind of [ANDROID, { safari: false, touch: false }]) {
    const p = page(kind);
    assert.deepEqual(Object.keys(p.listeners), []);
    assert.equal(p.document.body.style.touchAction, undefined);
    assert.equal(p.meta.content, VIEWPORT);
  }
});

// panZoom's math (the controller itself runs in a browser:
// scripts/preview-zoom-test).
const math = () => vm.runInContext('GestureZoom', page(MAC).win);

test('zoomAbout keeps the point under the fingers where it is', () => {
  const { zoomAbout } = math();
  const v = { s: 1.5, tx: -40, ty: 10 };
  const [px, py] = [120, 80];
  const n = zoomAbout(v, 3, px, py);
  assert.equal(n.s, 3);
  // The content point under (px, py) before is under it after.
  assert.ok(Math.abs((px - v.tx) / v.s - (px - n.tx) / n.s) < 1e-9);
  assert.ok(Math.abs((py - v.ty) / v.s - (py - n.ty) / n.s) < 1e-9);
  assert.deepEqual({ ...zoomAbout(v, 1.5, px, py) }, v, 'the same scale moves nothing');
});

test('clampPan centres what fits and never leaves a gap at an edge of what does not', () => {
  const { clampPan } = math();
  assert.equal(clampPan(37, 100, 0, 300), 100, 'smaller than the window: centred');
  assert.equal(clampPan(50, 600, 0, 300), 0, 'a gap at the left: held at the left edge');
  assert.equal(clampPan(-500, 600, 0, 300), -300, 'a gap at the right: held at the right edge');
  assert.equal(clampPan(-120, 600, 0, 300), -120, 'inside: as it is');
  assert.equal(clampPan(5, 300, 10, 310), 10, 'exactly the window: centred, which is its edge');
});

test('zoomStep goes to the next step, held to the lowest and the highest', () => {
  const { zoomStep, ZOOM_STEPS } = math();
  assert.deepEqual([...ZOOM_STEPS], [0.25, 0.5, 0.75, 1, 1.5, 2, 3, 4]);
  assert.equal(zoomStep(0.37, +1, 0.25, 4), 0.5, 'from Fit at 37%: up to 50%');
  assert.equal(zoomStep(0.37, -1, 0.25, 4), 0.25, 'and down to 25%');
  assert.equal(zoomStep(0.5, +1, 0.25, 4), 0.75, 'from a step: the next one');
  assert.equal(zoomStep(0.5, -1, 0.25, 4), 0.25);
  assert.equal(zoomStep(0.5004, -1, 0.25, 4), 0.25, 'within rounding of a step counts as on it');
  assert.equal(zoomStep(4, +1, 0.25, 4), 4, 'at the highest: stays');
  assert.equal(zoomStep(3.4, +1, 0.25, 4), 4);
  assert.equal(zoomStep(0.2, -1, 0.2, 4), 0.2, 'Fit below 25% is the lowest: stays');
  assert.equal(zoomStep(0.25, -1, 0.2, 4), 0.2, 'and 25% steps down to it');
  assert.equal(zoomStep(0.2, +1, 0.2, 4), 0.25);
});

test('wheelFactor: a pinch delta zooms a little, a mouse notch is held to x1.65', () => {
  const { wheelFactor } = math();
  assert.equal(wheelFactor(0), 1);
  assert.ok(Math.abs(wheelFactor(-3) - Math.exp(0.03)) < 1e-12, 'a pinch step in');
  assert.ok(wheelFactor(3) < 1, 'a pinch step out');
  assert.equal(wheelFactor(-100), wheelFactor(-50), 'a notch in, held');
  assert.equal(wheelFactor(400), wheelFactor(50), 'a notch out, held');
  assert.ok(Math.abs(wheelFactor(-50) * wheelFactor(50) - 1) < 1e-12, 'in then out is where it was');
});

test('ownsPinch finds the marker on the target or any ancestor', () => {
  const p = page(MAC);
  const api = vm.runInContext('GestureZoom', p.win);
  assert.equal(api.OWN_PINCH, 'data-own-pinch');
  assert.equal(api.ownsPinch(owned), true);
  assert.equal(api.ownsPinch(plain), false);
  assert.equal(api.ownsPinch(null), false);
  assert.equal(api.ownsPinch({}), false, 'a target without closest (a text node) owns nothing');
});
