// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The button that pastes a host's own clipboard into a window sits on the key
// bar, and only while a window pane has the keyboard: then the bar's keys go
// to that window, and so does this one, pressing the host's paste key there.
// With the terminal holding the keyboard the bar is exactly as it always was.
// The window pane's title bar no longer carries it. Run from app.js's own
// functions against a stand-in of index.html's key bar.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const html = readFileSync(new URL('../internal/client/web/index.html', import.meta.url), 'utf8');

const TITLE = 'Paste what was last copied on that computer into this window, not what’s copied on this device';

// The key bar's buttons as they are today, in order: by id, or by data-key.
const TODAY = [
  'key:up', 'key:down', 'key:left', 'key:right', 'key:tab', 'key:esc', 'key:backspace',
  'key:ctrl-c', 'key:ctrl-d', 'key:ctrl-r', 'key:ctrl-a', 'key:ctrl-e', 'key:ctrl-u', 'key:ctrl-w',
  'key:ctrl-k', 'key:ctrl-z', 'key:ctrl-l', 'key:ctrl-o', 'key:ctrl-x', 'key:ctrl-s', 'key:ctrl-q',
  'key:pipe', 'key:tilde', 'kb-focus-btn', 'font-down-btn', 'font-up-btn', 'copy-btn', 'paste-btn',
  'find-btn', 'upload-btn', 'settings-btn', 'voice-btn', 'snip-btn', 'keybar-toggle',
];

// The source of app.js's function name, up to its matching brace.
function fnSrc(name) {
  const at = app.indexOf('function ' + name + '(');
  assert.ok(at >= 0, 'app.js has no ' + name);
  let i = app.indexOf('{', at), depth = 0, q = '';
  for (; i < app.length; i++) {
    const ch = app[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && app[i + 1] === '/') { i = app.indexOf('\n', i); continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{') depth++;
    else if (ch === '}' && --depth === 0) return app.slice(at, i + 1);
  }
  throw new Error('no end to ' + name);
}

// app.js's one-line const name, as a var the test can run.
function constSrc(name) {
  const at = app.indexOf('const ' + name + ' = ');
  assert.ok(at >= 0, 'app.js has no ' + name);
  return app.slice(at, app.indexOf('\n', at)).replace('const ', 'var ');
}

// Just enough of an element for the key bar: children in order, attributes,
// listeners.
class El {
  constructor(tag) { this.tagName = tag.toUpperCase(); this.id = ''; this.dataset = {}; this.children = []; this.parent = null; this.attrs = {}; this.listeners = {}; this.title = ''; this.innerHTML = ''; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
  addEventListener(t, f) { (this.listeners[t] ||= []).push(f); }
  insertBefore(n, ref) {
    n.remove();
    const i = ref ? this.children.indexOf(ref) : -1;
    if (i < 0) this.children.push(n); else this.children.splice(i, 0, n);
    n.parent = this;
    return n;
  }
  appendChild(n) { return this.insertBefore(n, null); }
  remove() { if (this.parent) { this.parent.children.splice(this.parent.children.indexOf(this), 1); this.parent = null; } }
  fire(type) {
    const e = { type, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {} };
    for (const f of this.listeners[type] || []) f(e);
    return e;
  }
}

// index.html's key bar, one El per button.
function keybarFromHtml() {
  const at = html.indexOf('<div id="keybar">');
  assert.ok(at >= 0, 'index.html has no key bar');
  const markup = html.slice(at, html.indexOf('</div>', at));
  const bar = new El('div'); bar.id = 'keybar';
  for (const m of markup.matchAll(/<button\b([^>]*)>/g)) {
    const b = new El('button');
    const id = /\bid="([^"]+)"/.exec(m[1]); if (id) b.id = id[1];
    const key = /\bdata-key="([^"]+)"/.exec(m[1]); if (key) b.dataset.key = key[1];
    bar.appendChild(b);
  }
  return bar;
}

const names = (bar) => bar.children.map((b) => b.id || 'key:' + b.dataset.key);

function page({ kbdOpen, paneId, os = 'macOS' }) {
  const bar = keybarFromHtml();
  const classes = new Set(kbdOpen ? ['wkbd-open'] : []);
  const ctx = {
    sent: [], focusedPaneId: paneId, lastHostInfo: { os },
    document: {
      body: { classList: { contains: (c) => classes.has(c), add: (c) => classes.add(c), remove: (c) => classes.delete(c) } },
      createElement: (t) => new El(t),
      getElementById: (id) => (id === 'keybar' ? bar : bar.children.find((b) => b.id === id) || null),
    },
  };
  ctx.sendWin = (type, obj) => ctx.sent.push([type, obj]);
  vm.createContext(ctx);
  for (const c of ['ICON_PASTE', 'winKbdActive']) vm.runInContext(constSrc(c), ctx);
  for (const f of ['winPasteChord', 'winPasteRemote', 'winPasteKeyButton', 'syncWinPasteKey']) vm.runInContext(fnSrc(f), ctx);
  return { ctx, bar, classes };
}

const sent = (ctx) => JSON.parse(JSON.stringify(ctx.sent));

test('the key bar in index.html is today\'s, with no paste button of its own', () => {
  assert.deepEqual(names(keybarFromHtml()), TODAY);
});

test('a window pane holding the keyboard puts the paste button on the key bar, before the mic', () => {
  const { ctx, bar } = page({ kbdOpen: true, paneId: 'w1' });
  ctx.syncWinPasteKey();
  ctx.syncWinPasteKey();
  const want = TODAY.slice();
  want.splice(want.indexOf('voice-btn'), 0, 'win-paste-btn');
  assert.deepEqual(names(bar), want, 'once, just left of the mic');
  const btn = bar.children.find((b) => b.id === 'win-paste-btn');
  assert.equal(btn.title, TITLE);
  assert.equal(btn.getAttribute('aria-label'), TITLE);
  assert.match(btn.innerHTML, /^<svg[^>]*width="16" height="16"[^>]*stroke="currentColor"/, 'icon only, the mic\'s size, drawn in the bar\'s own colour');
  assert.ok(btn.innerHTML.includes('<path d="M12 9.5v7M9 13.5l3 3 3-3"/>'), 'the paste icon');
  assert.equal(btn.innerHTML.replace(/^<svg[\s\S]*<\/svg>$/, ''), '', 'no label beside the icon');
});

test('pressing it pastes the host\'s clipboard into the window that has the keyboard, by the host\'s own paste key', () => {
  for (const [os, chord] of [['macOS', 'cmd+v'], ['Linux', 'ctrl+v'], ['Windows', 'ctrl+v']]) {
    const { ctx, bar } = page({ kbdOpen: true, paneId: 'w2', os });
    ctx.syncWinPasteKey();
    const btn = bar.children.find((b) => b.id === 'win-paste-btn');
    assert.ok(btn.fire('mousedown').defaultPrevented, 'a click keeps the window\'s keyboard up');
    btn.fire('click');
    assert.deepEqual(sent(ctx), [['window_input', { id: 'w2', kind: 'key', special: chord }]], os + ' click');
    ctx.sent.length = 0;
    assert.ok(btn.fire('touchend').defaultPrevented, 'a tap keeps the keyboard up and is not clicked again');
    assert.deepEqual(sent(ctx), [['window_input', { id: 'w2', kind: 'key', special: chord }]], os + ' tap');
  }
});

test('with the terminal holding the keyboard the key bar is exactly today\'s', () => {
  for (const s of [{ kbdOpen: false, paneId: 'w1' }, { kbdOpen: false, paneId: null }, { kbdOpen: true, paneId: null }]) {
    const { ctx, bar } = page(s);
    ctx.syncWinPasteKey();
    assert.deepEqual(names(bar), TODAY, JSON.stringify(s));
  }
});

test('the button leaves the key bar when the window pane lets the keyboard go', () => {
  const { ctx, bar, classes } = page({ kbdOpen: true, paneId: 'w1' });
  ctx.syncWinPasteKey();
  assert.ok(names(bar).includes('win-paste-btn'));
  classes.delete('wkbd-open');
  ctx.syncWinPasteKey();
  assert.deepEqual(names(bar), TODAY);
  classes.add('wkbd-open');
  ctx.syncWinPasteKey();
  ctx.focusedPaneId = null;
  ctx.syncWinPasteKey();
  assert.deepEqual(names(bar), TODAY, 'and when no pane is focused');
});

test('the key bar follows every change of where the keys go', () => {
  for (const f of ['focusPane', 'closeOnHost', 'closePane']) {
    assert.ok(fnSrc(f).includes('syncWinPasteKey()'), f + ' moves focusedPaneId, so it updates the key bar');
  }
  assert.match(app, /wkey\.addEventListener\('focus', \(\) => \{[^\n]*syncWinPasteKey\(\)/, 'the window keyboard opening');
  assert.match(app, /wkey\.addEventListener\('blur', \(\) => \{[^\n]*syncWinPasteKey\(\)/, 'the window keyboard closing');
});

// index.html's CSS rules (selector and body) whose selector names sel.
function cssRules(sel) {
  const style = html.slice(html.indexOf('<style'), html.indexOf('</style>'));
  return [...style.replace(/\/\*[\s\S]*?\*\//g, '').matchAll(/([^{}]+)\{([^{}]*)\}/g)]
    .filter((m) => m[1].includes(sel)).map((m) => ({ sel: m[1].trim(), body: m[2].trim() }));
}

test('it looks exactly like its key-bar neighbours: the bar\'s own grey key, the old pane button\'s icon', () => {
  const { ctx, bar } = page({ kbdOpen: true, paneId: 'w1' });
  ctx.syncWinPasteKey();
  const btn = bar.children.find((b) => b.id === 'win-paste-btn');
  // No class and no inline style: its colours, border, size and font are the
  // "#keybar button" rule's, the same as the settings and Upload keys beside it.
  assert.equal(btn.className || '', '', 'no class of its own');
  assert.equal(btn.getAttribute('style'), null, 'no inline style');
  for (const id of ['#settings-btn', '#upload-btn']) {
    for (const r of cssRules(id)) assert.match(r.sel, /\.on\b/, id + ' is grey by "#keybar button" alone, but for its on state: ' + r.sel);
  }
  const own = cssRules('#win-paste-btn');
  assert.ok(own.length > 0);
  for (const r of own) {
    for (const decl of r.body.split(';').map((d) => d.trim()).filter(Boolean)) {
      const prop = decl.split(':')[0].trim();
      assert.ok(['display', 'align-items', 'justify-content'].includes(prop), 'only centres its icon, never restyles it: ' + r.sel + ' { ' + decl + ' }');
    }
  }
  const keybar = cssRules('#keybar button').find((r) => r.sel === '#keybar button');
  assert.match(keybar.body, /background: #21262d;/, 'the bar\'s grey key');
  assert.equal(btn.innerHTML, vm.runInContext('ICON_PASTE', ctx).replace('width="14" height="14"', 'width="16" height="16"'), 'the old pane button\'s icon, at the mic\'s size');
});

test('its words are the designer\'s, with a typographic apostrophe', () => {
  assert.equal(TITLE.includes('’'), true);
  assert.equal(TITLE.includes("'"), false);
  const { ctx, bar } = page({ kbdOpen: true, paneId: 'w1' });
  ctx.syncWinPasteKey();
  const btn = bar.children.find((b) => b.id === 'win-paste-btn');
  assert.equal(btn.title, 'Paste what was last copied on that computer into this window, not what’s copied on this device');
  assert.equal(btn.getAttribute('aria-label'), btn.title);
});

test('coming and going, it moves neither the pinned mic, ✂ and ≡ nor the bar\'s scroll', () => {
  // The pinned three hold their place by CSS (sticky to the bar's right
  // edge); the paste button is not pinned, so it scrolls with the keys.
  const rights = ['#keybar-toggle', '#snip-btn', '#voice-btn'].map((id) => {
    const r = cssRules(id).find((x) => x.sel === id && /position: sticky;/.test(x.body));
    assert.ok(r, id + ' pinned');
    return parseFloat(/right: ([\d.]+)(px)?;/.exec(r.body)[1]);
  });
  assert.ok(rights[0] < rights[1] && rights[1] < rights[2], '≡, ✂ and the mic pinned right to left: ' + rights);
  assert.ok(!cssRules('#win-paste-btn').some((r) => /position/.test(r.body)), 'the paste button is not pinned');
  // A stand-in bar that scrolls like a browser's: 52px a key (44 + the 4px
  // gap), 300px wide, scrollLeft clamped to its max; anything scrolling a
  // key into view would move it.
  const { ctx, bar, classes } = page({ kbdOpen: true, paneId: 'w1' });
  let left = 0;
  bar.clientWidth = 300;
  Object.defineProperty(bar, 'scrollWidth', { get: () => bar.children.length * 52 });
  Object.defineProperty(bar, 'scrollLeft', {
    get: () => Math.min(left, bar.scrollWidth - bar.clientWidth),
    set: (v) => { left = Math.max(0, Math.min(v, bar.scrollWidth - bar.clientWidth)); },
  });
  El.prototype.scrollIntoView = function () { bar.scrollLeft = bar.children.indexOf(this) * 52; };
  try {
    for (const at of [0, 400, 'max']) {
      bar.scrollLeft = at === 'max' ? 1e9 : at;
      const was = bar.scrollLeft;
      classes.add('wkbd-open');
      ctx.syncWinPasteKey();
      assert.ok(names(bar).includes('win-paste-btn'));
      assert.equal(bar.scrollLeft, was, 'added at ' + at);
      bar.scrollLeft = at === 'max' ? 1e9 : at;
      const before = bar.scrollLeft;
      classes.delete('wkbd-open');
      ctx.syncWinPasteKey();
      assert.ok(!names(bar).includes('win-paste-btn'));
      assert.equal(bar.scrollLeft, Math.min(before, bar.scrollWidth - bar.clientWidth), 'removed at ' + at + ': as it was, clamped to the new max');
    }
  } finally {
    delete El.prototype.scrollIntoView;
  }
});

test('the window pane\'s title bar no longer has the paste button', () => {
  const view = fnSrc('openWinView');
  assert.ok(!view.includes('wpane-paste-remote'), 'no paste button built in the title bar');
  assert.ok(!view.includes('winPasteRemote'), 'nothing in the title bar pastes the host\'s clipboard');
  assert.ok(!html.includes('wpane-paste'), 'and no style left for it');
});
