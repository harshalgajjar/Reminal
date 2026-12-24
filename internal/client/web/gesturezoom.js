// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// gesturezoom.js: the page keeps its scale on an iPhone or iPad. Two fingers
// on the terminal used to zoom the whole page, leaving the terminal and its
// bars half off screen and the page stuck zoomed until pinched back.
//
// Why it takes more than the viewport tag. Since iOS 10, Safari ignores
// user-scalable=no and maximum-scale for a pinch and a double tap (an
// accessibility choice: a person can always zoom), and touch-action:none on
// an element does not stop a pinch that lands on it either. What Safari does
// honour:
//  - cancelling its gesture events (gesturestart, gesturechange), which are
//    what drive a pinch zoom of the page;
//  - cancelling a touchmove that carries two fingers;
//  - touch-action: manipulation, which turns off double-tap zoom (an
//    element's touch-action is narrowed by every ancestor's, so on <html>
//    and <body> it reaches the whole page);
//  - maximum-scale=1 for the zoom Safari makes by itself when a field whose
//    text is under 16px is focused (the terminal's hidden input and the
//    page's smaller fields). That keeps fields as they look, where a 16px
//    floor would restyle them.
//
// The rules:
//  - On a touch screen with Safari's gesture events (iPhone, iPad; Chrome
//    and every other browser on iOS are Safari underneath): gesture events
//    are cancelled everywhere, a two-finger touchmove is cancelled outside an
//    element that owns its pinch, double-tap zoom and focus zoom are off.
//  - An element marked data-own-pinch handles a pinch itself (a mirrored
//    window zooms its picture; it may be anything that pans and zooms its
//    own content). Its two-finger moves reach it as they come, uncancelled,
//    for it to cancel or not; the page still never zooms under it, on any
//    Safari, including a Mac's trackpad pinch over it.
//  - A one-finger move is never touched: scrolling, selection and long
//    press stay with whoever handles them.
//  - Everywhere else (a Mac's Safari outside such an element, Chrome,
//    Firefox, Android) nothing changes: a pinch there is the person's to make.
//
//   <div data-own-pinch>...</div>          // or el.setAttribute(GestureZoom.OWN_PINCH, '')
//   GestureZoom.ownsPinch(target)          // true inside such an element
//   GestureZoom.install(window)            // done once when this file loads
const GestureZoom = (() => {
  const OWN_PINCH = 'data-own-pinch';
  const LISTEN = { capture: true, passive: false };

  function ownsPinch(target) {
    return !!(target && target.closest && target.closest('[' + OWN_PINCH + ']'));
  }

  function cancel(e) { if (e.cancelable) e.preventDefault(); }

  // Returns whether the page now keeps its scale (a touch screen with
  // Safari's gesture events).
  function install(win) {
    if (typeof win.GestureEvent !== 'function') return false;   // not Safari: no gesture events to answer
    const doc = win.document;
    const touch = win.navigator.maxTouchPoints > 0;
    const onGesture = (e) => { if (touch || ownsPinch(e.target)) cancel(e); };
    doc.addEventListener('gesturestart', onGesture, LISTEN);
    doc.addEventListener('gesturechange', onGesture, LISTEN);
    if (!touch) return false;
    doc.addEventListener('touchmove', (e) => { if (e.touches.length > 1 && !ownsPinch(e.target)) cancel(e); }, LISTEN);
    for (const el of [doc.documentElement, doc.body]) if (el) el.style.touchAction = 'manipulation';
    const vp = doc.querySelector('meta[name="viewport"]');
    if (vp && !/maximum-scale/.test(vp.content)) vp.content += ', maximum-scale=1';
    return true;
  }

  if (typeof window === 'object') install(window);
  return { OWN_PINCH, ownsPinch, install };
})();
