// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The header's Session and PIN fields are in the page only while no session is
// connected. A PIN field left hidden in the connected toolbar made the whole
// header read as a sign-in form to the browser extension (extensions/chrome/
// rules.js), which then paused its actions (Share, Voice, Disconnect, ...).
// setBtnDisconnect takes the fields out of the page (domHold off); setBtnConnect
// brings the same nodes back (with what was typed and their listeners). This
// lifts those functions from app.js and runs them against a small fake DOM.
//   node --test scripts/header-pin-fields-hold.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const lift = (head) => {
  const i = app.indexOf(head); if (i < 0) return '';
  let d = 0, j = app.indexOf('{', i);
  for (; j < app.length; j++) { if (app[j] === '{') d++; else if (app[j] === '}' && --d === 0) break; }
  return app.slice(i, j + 1);
};

// As much of the DOM as domHold and the two setBtn functions touch.
function classList() {
  const s = new Set();
  return { add: (x) => s.add(x), remove: (x) => s.delete(x), contains: (x) => s.has(x) };
}
function node(id) { return { id, value: '', parent: null }; }
function box(kids) {
  const b = { hidden: false, childNodes: [] };
  Object.defineProperty(b, 'firstChild', { get: () => b.childNodes[0] || null });
  b.append = (...n) => { for (const k of n) { k.parent = b; b.childNodes.push(k); } };
  b.replaceChildren = () => { for (const k of b.childNodes) k.parent = null; b.childNodes = []; };
  b.append(...kids);
  return b;
}

function page() {
  const sid = node('session-input'), pin = node('pin-input');
  const sessionFields = box([sid, pin]);
  const w = {
    connectBtn: { textContent: '', disabled: false, classList: classList() },
    document: { body: { classList: classList() } },
    sessionFields,
  };
  vm.createContext(w);
  for (const head of ['function domHold(', 'function setBtnConnect(', 'function setBtnDisconnect(']) {
    const src = lift(head);
    assert.ok(src, 'app.js has ' + head.slice(9, -1));
    vm.runInContext(src, w);
  }
  // Export the three for the test to call.
  vm.runInContext('this.domHold = domHold; this.setBtnConnect = setBtnConnect; this.setBtnDisconnect = setBtnDisconnect;', w);
  return { w, sid, pin, sessionFields };
}

test('setBtnDisconnect takes the fields out of the page; setBtnConnect brings them back', () => {
  const { w, sid, pin, sessionFields } = page();

  w.setBtnDisconnect();
  assert.equal(sessionFields.childNodes.length, 0, 'no fields in the header while connected');
  assert.equal(sid.parent, null, 'the Session field is out of the page');
  assert.equal(pin.parent, null, 'the PIN field is out of the page');
  assert.ok(w.document.body.classList.contains('connected'));

  // A value written while held (as the initial ?s=/#p= fill and later writes
  // do, through the same node) survives.
  sid.value = 'ABC12345';
  pin.value = '48291607';

  w.setBtnConnect();
  assert.deepEqual(sessionFields.childNodes, [sid, pin], 'the same nodes back, in order');
  assert.equal(sessionFields.childNodes[0].value, 'ABC12345', 'what was typed is kept');
  assert.equal(sessionFields.childNodes[1].value, '48291607');
  assert.equal(w.document.body.classList.contains('connected'), false);
});

test('connect then connect, disconnect then disconnect: nothing doubled or lost', () => {
  const { w, sid, pin, sessionFields } = page();
  w.setBtnDisconnect(); w.setBtnDisconnect();
  assert.equal(sessionFields.childNodes.length, 0);
  w.setBtnConnect(); w.setBtnConnect();
  assert.deepEqual(sessionFields.childNodes, [sid, pin]);
});

test('the two setBtn functions drive the fields through domHold, never a bare hidden', () => {
  const conn = lift('function setBtnConnect(');
  const disc = lift('function setBtnDisconnect(');
  assert.match(conn, /domHold\(sessionFields,\s*true\)/, 'setBtnConnect brings the fields back');
  assert.match(disc, /domHold\(sessionFields,\s*false\)/, 'setBtnDisconnect takes them out');
  assert.doesNotMatch(conn, /sessionFields\.hidden\s*=/, 'never just hidden');
  assert.doesNotMatch(disc, /sessionFields\.hidden\s*=/, 'never just hidden');
});
