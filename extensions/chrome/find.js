// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// browser_find, apart from the browser (background.js calls it with the
// page's own tree reader, readTree(all)): the lines of the page's tree that
// hold every word asked for.

const usable = (t) => typeof t === 'string' && t.trim() !== '';

// findIn: the whole tree searched; when the page gives none back, or reading
// it failed (a page still loading, its document being replaced, page code
// that failed there), the part of it that can be acted on, which is what a
// find is for; and when that gives none either, said plainly. Never a crash
// on a page that gave nothing back.
export async function findIn(readTree, query) {
  const words = String(query ?? '').toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) throw new Error('query is required (words from the element\'s role or name, e.g. "button order").');
  let tree = null;
  try { tree = await readTree(true); } catch (_) { tree = null; }
  if (!usable(tree)) tree = await readTree(false);
  if (!usable(tree)) throw new Error('The page gave nothing back to search: it may still be loading. Wait for it (browser_wait_for) and try again, or read it with browser_read_page.');
  const lines = tree.split('\n').slice(1).filter((l) => { const s = l.toLowerCase(); return words.every((w) => s.includes(w)); }).map((l) => l.trim());
  if (!lines.length) return `Nothing on the page matches "${query}".`;
  return lines.slice(0, 40).join('\n') + (lines.length > 40 ? `\n(${lines.length - 40} more: narrow the words)` : '');
}
