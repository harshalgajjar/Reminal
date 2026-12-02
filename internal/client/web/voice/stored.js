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
