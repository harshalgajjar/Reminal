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
//
// panZoom: one element that zooms and pans its content, the same on every
// device (the image preview is one). It owns its pinch (above), so the page
// never zooms under it:
//  - pinch with two fingers (pointer events: iPhone, iPad, Android), a
//    trackpad pinch (Ctrl+wheel in Chrome, Edge and Firefox; Safari's
//    gesture events on a Mac) and Ctrl or Cmd+wheel zoom around the fingers
//    or the pointer;
//  - drag (any pointer) and a plain wheel pan, when there is anything to pan;
//  - a double tap or double click goes from Fit to 200% at that point, and
//    from any zoom back to Fit;
//  - keys: + or = in, - out, 0 Fit, 1 real size, arrows pan 10% of the frame
//    (Shift 50%), only when zoomed.
// Zoom is of the content's real size (an image's natural pixels: 1 is one
// image pixel per screen pixel). Fit is the size the page lays it out at;
// the lowest is the smaller of Fit and 25%, the highest 400%; buttons step
// through ZOOM_STEPS. The content moves inside the frame by a transform and
// is never dragged past its edges. Everything the controller sets on the two
// elements is put back by destroy(), and every listener goes with it.
//
//   const pz = GestureZoom.panZoom(frame, img, { keys: overlay, onChange: (state) => ... });
//   pz.zoomIn(); pz.zoomOut(); pz.fit(); pz.zoomTo(1); pz.pan('left');
//   pz.state()   // { zoom, fit, min, max, atFit, atMin, atMax, can: { left, up, down, right } }
//   pz.destroy()
// The math is pure and exported (zoomAbout, clampPan, zoomStep, wheelFactor)
// for unit tests: scripts/gesturezoom.test.mjs.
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

  // ---- panZoom: the math ----
  const ZOOM_STEPS = [0.25, 0.5, 0.75, 1, 1.5, 2, 3, 4];
  const ZOOM_MIN = 0.25;
  const ZOOM_MAX = 4;
  const DOUBLE_TAP_ZOOM = 2;
  const PAN_STEP = 0.1;           // of the frame, per arrow press or key
  const PAN_STEP_BIG = 0.5;       // with Shift
  const TAP_SLOP = 10;            // px a tap may move and still be a tap
  const DOUBLE_TAP_MS = 350;
  const DOUBLE_TAP_PX = 30;
  const EPS = 1e-3;

  const clamp = (x, lo, hi) => Math.min(hi, Math.max(lo, x));

  // The view {s, tx, ty} (a scale, then a translation of the content from
  // where it is laid out) scaled to s, keeping the point (px, py), in the
  // same coordinates, where it is on screen.
  function zoomAbout(v, s, px, py) {
    const k = s / v.s;
    return { s, tx: px - k * (px - v.tx), ty: py - k * (py - v.ty) };
  }

  // One axis of the translation: content of this size starting at t, in a
  // window from v0 to v1. Smaller than the window it is centred; larger, it
  // covers the window, with no gap at either edge.
  function clampPan(t, size, v0, v1) {
    if (size <= v1 - v0) return (v0 + v1 - size) / 2;
    return clamp(t, v1 - size, v0);
  }

  // The zoom one step from z, in (dir > 0) or out, held within [min, max].
  function zoomStep(z, dir, min, max) {
    const next = dir > 0 ? ZOOM_STEPS.find((s) => s > z + EPS) : ZOOM_STEPS.filter((s) => s < z - EPS).pop();
    return clamp(next === undefined ? (dir > 0 ? max : min) : next, min, max);
  }

  // How much one Ctrl+wheel event zooms, from its delta in pixels: a
  // trackpad pinch sends many small deltas, a mouse notch one big one, held
  // to x1.65 a notch.
  function wheelFactor(px) {
    return Math.exp(-clamp(px, -50, 50) / 100);
  }

  // ---- panZoom: the controller ----
  const PAN = { left: [1, 0], right: [-1, 0], up: [0, 1], down: [0, -1] };
  const ARROWS = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down' };

  function panZoom(frame, content, opts = {}) {
    const win = frame.ownerDocument.defaultView;
    const keys = opts.keys || frame;
    const onChange = opts.onChange || (() => {});
    const ac = new AbortController();
    const on = (el, type, fn) => el.addEventListener(type, fn, { passive: false, signal: ac.signal });
    const saved = { frame: frame.getAttribute('style'), tabindex: frame.getAttribute('tabindex'), content: content.getAttribute('style') };
    frame.setAttribute(OWN_PINCH, '');
    frame.setAttribute('tabindex', '0');
    frame.style.overflow = 'hidden';            // moved by a transform, never scrolled
    frame.style.touchAction = 'none';           // every finger is ours, none the browser's
    frame.style.setProperty('-webkit-user-select', 'none');
    frame.style.userSelect = 'none';
    content.style.transformOrigin = '0 0';

    let v = { s: 1, tx: 0, ty: 0 };             // s is of the laid-out (Fit) size
    const pts = new Map();                      // pointerId -> { x, y }, on screen
    let dragging = false, multi = false, tap = null, lastTap = null, gesture = null;

    // Where things are: the content's laid-out box (bx, by on screen; w, h)
    // and the frame's inside (x0..x1, y0..y1) from the content's laid-out
    // corner. None of it moves with the view.
    function geom() {
      const r = content.getBoundingClientRect();
      const f = frame.getBoundingClientRect();
      const bx = r.left - v.tx, by = r.top - v.ty, w = r.width / v.s, h = r.height / v.s;
      const x0 = f.left + frame.clientLeft - bx, y0 = f.top + frame.clientTop - by;
      const natural = content.naturalWidth || w;
      const fit = w > 0 && natural > 0 ? w / natural : 1;
      return { bx, by, w, h, x0, y0, x1: x0 + frame.clientWidth, y1: y0 + frame.clientHeight, fit, min: Math.min(fit, ZOOM_MIN), max: Math.max(fit, ZOOM_MAX) };
    }
    const pannable = (g) => g.w * v.s > g.x1 - g.x0 + 0.5 || g.h * v.s > g.y1 - g.y0 + 0.5;

    function state(g = geom()) {
      const zoom = v.s * g.fit, W = g.w * v.s, H = g.h * v.s;
      return {
        zoom, fit: g.fit, min: g.min, max: g.max,
        atFit: Math.abs(v.s - 1) < EPS, atMin: zoom <= g.min + EPS, atMax: zoom >= g.max - EPS,
        can: { left: v.tx < g.x0 - 0.5, right: v.tx + W > g.x1 + 0.5, up: v.ty < g.y0 - 0.5, down: v.ty + H > g.y1 + 0.5 },
      };
    }

    function set(nv, g = geom()) {
      const s = clamp(nv.s, g.min / g.fit, g.max / g.fit);
      v = { s, tx: clampPan(nv.tx, g.w * s, g.x0, g.x1), ty: clampPan(nv.ty, g.h * s, g.y0, g.y1) };
      content.style.transform = `translate(${v.tx}px, ${v.ty}px) scale(${v.s})`;
      frame.style.cursor = pannable(g) ? (dragging ? 'grabbing' : 'grab') : '';
      onChange(state(g));
    }

    // Zoom to z (of the real size) around a point on screen; the frame's
    // centre when none is given.
    function zoomTo(z, cx, cy) {
      const g = geom();
      const px = cx === undefined ? (g.x0 + g.x1) / 2 : cx - g.bx;
      const py = cy === undefined ? (g.y0 + g.y1) / 2 : cy - g.by;
      set(zoomAbout(v, clamp(z, g.min, g.max) / g.fit, px, py), g);
    }
    const move = (dx, dy) => set({ s: v.s, tx: v.tx + dx, ty: v.ty + dy });
    const step = (dir) => { const st = state(); zoomTo(zoomStep(st.zoom, dir, st.min, st.max)); };
    const fit = () => set({ s: 1, tx: 0, ty: 0 });
    function pan(dir, by = PAN_STEP) {
      const [x, y] = PAN[dir];
      move(x * by * frame.clientWidth, y * by * frame.clientHeight);
    }

    // Pointers: one drags, two pinch (zoom around their midpoint, which
    // also pans), a tap twice in place toggles Fit and 200%.
    on(frame, 'pointerdown', (e) => {
      if (e.pointerType === 'mouse' && e.button !== 0) return;
      e.preventDefault();
      try { frame.setPointerCapture(e.pointerId); } catch (_) { /* a pointer the browser no longer tracks */ }
      pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
      if (pts.size > 1) multi = true;
      tap = pts.size === 1 && !multi ? { x: e.clientX, y: e.clientY } : null;
    });
    on(frame, 'pointermove', (e) => {
      const p = pts.get(e.pointerId);
      if (!p) return;
      const [a0, b0] = [...pts.values()].map((q) => ({ x: q.x, y: q.y }));
      const dx = e.clientX - p.x, dy = e.clientY - p.y;
      p.x = e.clientX; p.y = e.clientY;
      if (tap && Math.hypot(p.x - tap.x, p.y - tap.y) > TAP_SLOP) tap = null;
      const g = geom();
      if (pts.size === 1) {
        if (pannable(g)) { dragging = true; move(dx, dy); }
        return;
      }
      const [a, b] = pts.values();
      const d0 = Math.hypot(a0.x - b0.x, a0.y - b0.y), d1 = Math.hypot(a.x - b.x, a.y - b.y);
      if (!d0) return;
      const m0x = (a0.x + b0.x) / 2, m0y = (a0.y + b0.y) / 2;
      const s = clamp(v.s * d1 / d0, g.min / g.fit, g.max / g.fit);
      const nv = zoomAbout(v, s, m0x - g.bx, m0y - g.by);
      set({ s, tx: nv.tx + (a.x + b.x) / 2 - m0x, ty: nv.ty + (a.y + b.y) / 2 - m0y }, g);
    });
    const up = (e) => {
      if (!pts.delete(e.pointerId)) return;
      if (e.type === 'pointerup' && tap && pts.size === 0) {
        const now = win.performance.now();
        if (lastTap && now - lastTap.t < DOUBLE_TAP_MS && Math.hypot(tap.x - lastTap.x, tap.y - lastTap.y) < DOUBLE_TAP_PX) {
          if (state().atFit) zoomTo(DOUBLE_TAP_ZOOM, tap.x, tap.y); else fit();
          lastTap = null;
        } else lastTap = { t: now, x: tap.x, y: tap.y };
      }
      tap = null;
      if (pts.size === 0) {
        multi = false;
        if (dragging) { dragging = false; set(v); }
      }
    };
    on(frame, 'pointerup', up);
    on(frame, 'pointercancel', up);
    on(frame, 'dragstart', (e) => e.preventDefault());
    on(frame, 'touchmove', (e) => { if (e.touches.length > 1 && e.cancelable) e.preventDefault(); });

    // Wheels: Ctrl or Cmd (a trackpad pinch is Ctrl+wheel) zooms at the
    // pointer; a plain wheel pans, when there is anything to pan.
    on(frame, 'wheel', (e) => {
      const px = (d) => d * (e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? frame.clientHeight : 1);
      if (e.ctrlKey || e.metaKey) {
        e.preventDefault();
        if (!gesture) zoomTo(state().zoom * wheelFactor(px(e.deltaY)), e.clientX, e.clientY);
        return;
      }
      if (!pannable(geom())) return;
      e.preventDefault();
      move(-px(e.deltaX), -px(e.deltaY));
    });
    // Safari's trackpad pinch on a Mac. On a touch screen its gesture events
    // come with the fingers' pointer events, which already zoom.
    on(frame, 'gesturestart', () => { gesture = pts.size > 1 ? null : { z: state().zoom }; });
    on(frame, 'gesturechange', (e) => { if (gesture && pts.size < 2) zoomTo(gesture.z * e.scale, e.clientX, e.clientY); });
    on(frame, 'gestureend', () => { gesture = null; });

    on(keys, 'keydown', (e) => {
      if (e.ctrlKey || e.metaKey || e.altKey || e.defaultPrevented) return;
      const k = e.key;
      if (k === '+' || k === '=') step(+1);
      else if (k === '-') step(-1);
      else if (k === '0') fit();
      else if (k === '1') zoomTo(1);
      else if (ARROWS[k] && pannable(geom())) pan(ARROWS[k], e.shiftKey ? PAN_STEP_BIG : PAN_STEP);
      else return;
      e.preventDefault();
    });
    on(content, 'load', () => set(v));         // Fit is known once the image is
    on(win, 'resize', () => set(v));
    set(v);

    const restore = (el, name, val) => (val === null ? el.removeAttribute(name) : el.setAttribute(name, val));
    return {
      zoomIn: () => step(+1),
      zoomOut: () => step(-1),
      fit,
      zoomTo: (z) => zoomTo(z),
      pan,
      state: () => state(),
      destroy() {
        ac.abort();
        frame.removeAttribute(OWN_PINCH);
        restore(frame, 'tabindex', saved.tabindex);
        restore(frame, 'style', saved.frame);
        restore(content, 'style', saved.content);
      },
    };
  }

  if (typeof window === 'object') install(window);
  return { OWN_PINCH, ownsPinch, install, panZoom, zoomAbout, clampPan, zoomStep, wheelFactor, ZOOM_STEPS };
})();
