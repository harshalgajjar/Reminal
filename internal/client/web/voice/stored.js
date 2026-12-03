// What is already on this device. A start that worked has every file it used
// in the Cache that integrity.js keeps, so the same start again downloads
// nothing. Which starts those were is remembered by their settings (the
// hearing model, the GPU, which voice), so the panel can say "stored on this
// device" rather than a download size. The browser is asked to keep this
// origin's storage for good, so the models are not cleared when the device
// runs short of space.
import { PINNED } from './hashes.js';
import { CHECKED_CACHE, Sha256 } from './integrity.js';

const KEPT = 'reminal.voice.stored';
// The files' hashes are part of what is remembered: when reminal expects
// another version of any file, nothing counts as stored until a start with
// the new ones has worked.
export function pinsDigest(pins = PINNED) {
  const h = new Sha256();
  h.update(new TextEncoder().encode(Object.keys(pins).sort().map((p) => p + ' ' + pins[p][0]).join('\n')));
  return h.hex().slice(0, 16);
}
export const keptKey = (s, natural, pins = PINNED) => `${pinsDigest(pins)}|${s.stt}|${s.gpu ? 'gpu' : 'cpu'}|${natural ? 'natural' : 'own'}`;
const keptList = (store) => { try { const l = JSON.parse(store.getItem(KEPT) || '[]'); return Array.isArray(l) ? l : []; } catch (_) { return []; } };
// Starts remembered under other hashes (an earlier release's files) are
// dropped as one is added: they can never be asked about again.
const digestOf = (key) => key.split('|')[0];
export function noteKept(store, key) {
  try {
    const l = keptList(store).filter((k) => digestOf(k) === digestOf(key));
    if (!l.includes(key)) l.push(key);
    store.setItem(KEPT, JSON.stringify(l));
  } catch (_) {}
}
// Whether a start with these settings has everything stored: it worked here
// before, and the Cache is still there (the browser clears both together,
// but a person can clear one).
export async function isKept(store, key) {
  try { return keptList(store).includes(key) && !!self.caches && await caches.has(CHECKED_CACHE); } catch (_) { return false; }
}
// A worker's answer to whether every file it fetched has its copy stored,
// which comes a little after it is ready (integrity.js: storedMessage). No
// answer within waitMs of expect() (the worker failed or was ended) counts
// as no: nothing is remembered as stored on a guess.
export function storedAnswer(waitMs) {
  let settle, timer = 0;
  const answer = new Promise((r) => { settle = r; });
  return {
    answer,
    expect() { timer = setTimeout(() => settle(false), waitMs); },
    tell(ok) { clearTimeout(timer); settle(ok !== false); },
  };
}
// Whether every worker asked said yes.
export const allSaidStored = (answers) => Promise.all(answers).then((all) => all.every(Boolean));

// Which starts to remember after one that worked. ran: the start as it
// ran (the voice it ended up with); chosen: as the settings asked for it,
// which differs when the natural voice was loaded and then dropped as too
// slow. The one that ran is remembered when its own files were stored; the
// one chosen only when the dropped voice's files were stored too. So a
// natural voice that could not be stored does not cost the start that works.
export function startsStored({ ran, chosen, ranStored, allStored }) {
  if (!ranStored) return [];
  return allStored && chosen !== ran ? [ran, chosen] : [ran];
}

// Asked once a start has stored its files (there is something to keep),
// and only while the browser has not already said yes. Firefox asks the
// person, so there it is asked once and the fact remembered; a browser that
// decides by itself may say no at first and yes once the site is used more.
const ASKED = 'reminal.voice.keepAsked';
export async function keepForGood(store, nav = self.navigator) {
  try {
    if (!nav || !nav.storage || !nav.storage.persist) return;
    if (nav.storage.persisted && await nav.storage.persisted()) return;
    if (/Firefox\//.test(nav.userAgent || '')) {
      if (store.getItem(ASKED)) return;
      store.setItem(ASKED, '1');
    }
    await nav.storage.persist();
  } catch (_) {}
}
