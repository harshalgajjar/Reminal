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

test('ownsPinch finds the marker on the target or any ancestor', () => {
  const p = page(MAC);
  const api = vm.runInContext('GestureZoom', p.win);
  assert.equal(api.OWN_PINCH, 'data-own-pinch');
  assert.equal(api.ownsPinch(owned), true);
  assert.equal(api.ownsPinch(plain), false);
  assert.equal(api.ownsPinch(null), false);
  assert.equal(api.ownsPinch({}), false, 'a target without closest (a text node) owns nothing');
});
