// Which engine speaks when Engine is Auto, and what happens when the
// device's own voice fails a line. Decides only: voice.js acts on it.
//
// The natural voice sounds best but has to be made on the device. A phone
// makes it at a fraction of real time, so every answer would start late:
// Auto uses the device's own voice there, and anywhere the natural voice
// measures slower than T.naturalMinSpeed times real time. The one place a
// slow natural voice is still used under Auto is a device with no voice of
// its own: slow speech is better than none.
import { T } from './tuning.js';

// A phone or a tablet. A browser asked for the desktop site says it is a
// computer in every name it gives, so a device whose main pointer is a touch
// screen (coarse) and that has no mouse or trackpad at all (no fine pointer)
// counts too. A laptop with a touch screen, or a tablet with a keyboard and
// trackpad attached, is a computer: the speed rule looks after a slow one.
// matches: whether a media query holds here.
export function isPhone(nav, matches = () => false) {
  if (nav.userAgentData && nav.userAgentData.mobile) return true;
  if (/Android|iPhone|iPad|Mobile/i.test(nav.userAgent || '')) return true;
  return nav.maxTouchPoints > 0 && matches('(pointer: coarse)') && !matches('(any-pointer: fine)');
}

// Whether a start loads the natural voice.
export const naturalChosen = (choice, phone) => choice === 'kokoro' || (choice === 'auto' && !phone);

// Whether the natural voice keeps up here.
export const keepsUp = (speed) => speed >= T.naturalMinSpeed;

// Whether the natural voice, loaded and measured at a start, is the one
// used: always when it was picked by name, and under Auto only when it
// keeps up (the device's own voice is there to use instead).
export const naturalKept = (choice, speed) => choice !== 'auto' || keepsUp(speed);

// A natural voice that could not start at all (for example, not enough memory
// for its model: an iPad asked for the desktop site looks like a computer, so
// Auto tries it). Under Auto the device's own voice is used instead, as it is
// for one measured too slow; picked by name there is nothing to fall back to,
// so it stays an error.
export const naturalFailFallsBack = (choice) => choice === 'auto';

// A device whose browser caps WebAssembly memory tightly, where the big
// hearing model may not fit beside the runtime: the smaller one is used by
// default there. iOS and iPadOS Safari are the case we know of, and an iPad
// asks for the desktop site (a Macintosh name with a touch screen), so it is
// matched that way too. Decides only: panel.js sets the default from it.
export const tightMemory = (nav) => {
  const ua = nav.userAgent || '';
  return /iPhone|iPad|iPod/i.test(ua) || (/Macintosh/i.test(ua) && nav.maxTouchPoints > 1);
};

// After the device's voice failed a line:
//   'stay'    keep its voice: it has spoken in this run, or this may be a
//             one-off (its speech service was busy or still starting)
//   'switch'  Auto, and its voice has said nothing and keeps failing: the
//             natural voice is the only one there is, however slow
//   'tell'    its voice was picked by name: say that it has none
export function afterMiss({ choice, spoke, misses }) {
  if (spoke || misses < T.missesBeforeSwitch) return 'stay';
  return choice === 'auto' ? 'switch' : 'tell';
}
