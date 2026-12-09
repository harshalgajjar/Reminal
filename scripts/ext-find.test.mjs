// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// browser_find (extensions/chrome/find.js) on a page that gives nothing back:
// a find on a large page read while it loaded (Wikipedia's main page)
// crashed ("Cannot read properties of null (reading 'split')"). Its whole
// tree null or failed: the interactive one searched; that null too: said
// plainly, never a crash.
//   node --test scripts/ext-find.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findIn } from '../extensions/chrome/find.js';

const TREE = 'Wikipedia (https://en.wikipedia.org/wiki/Main_Page)\n- searchbox "Search Wikipedia" [ref_37]\n- button "Search" [ref_38]\n- heading "Welcome" level=1';
const reader = (all, some) => async (whole) => { const r = whole ? all : some; if (r instanceof Error) throw r; return r; };

test('find searches the whole tree', async () => {
  assert.equal(await findIn(reader(TREE, null), 'searchbox'), '- searchbox "Search Wikipedia" [ref_37]');
  assert.equal(await findIn(reader(TREE, null), 'heading welcome'), '- heading "Welcome" level=1');
  assert.equal(await findIn(reader(TREE, null), 'nothing here'), 'Nothing on the page matches "nothing here".');
});

test('a whole tree that came back null, empty or failed: the interactive one is searched', async () => {
  const some = 'Wikipedia (https://en.wikipedia.org/wiki/Main_Page)\n- searchbox "Search Wikipedia" [ref_37]';
  for (const all of [null, undefined, '', '  ', new Error('The page could not be read.')]) {
    assert.equal(await findIn(reader(all, some), 'searchbox'), '- searchbox "Search Wikipedia" [ref_37]', String(all));
  }
});

test('neither tree came back: said plainly, never a crash on nothing', async () => {
  await assert.rejects(findIn(reader(null, null), 'search'), /gave nothing back to search: it may still be loading/);
  // The interactive tree's own failure is said as it is.
  await assert.rejects(findIn(reader(null, new Error('reminal cannot work in this page')), 'search'), /cannot work in this page/);
});

test('a find with no words is refused, as before', async () => {
  await assert.rejects(findIn(reader(TREE, null), '  '), /query is required/);
});
