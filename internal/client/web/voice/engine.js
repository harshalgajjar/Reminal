// Which engine speaks when Engine is Auto, and what happens when the
// device's own voice fails a line. Decides only: voice.js acts on it.
//
// The natural voice sounds best but has to be made on the device. A phone
// makes it at a fraction of real time, so every answer would start late:
// Auto uses the device's own voice there, and anywhere the natural voice
// measures slower than NATURAL_MIN_SPEED times real time.

// Slower than this, the natural voice cannot keep ahead of itself.
export const NATURAL_MIN_SPEED = 1.5;
// Lines in a row the device's voice must fail, having said none in this
// run, before it counts as having no voice. One failed line is common on a
// device whose voice works (its speech service was busy or still starting).
export const MISSES_BEFORE_SWITCH = 2;

// A phone or a tablet. A browser asked for the desktop site says it is a
// computer in every name it gives, so a touch screen as the main pointer
// (coarse) counts too.
export function isPhone(nav, coarse = false) {
  if (nav.userAgentData && nav.userAgentData.mobile) return true;
  if (/Android|iPhone|iPad|Mobile/i.test(nav.userAgent || '')) return true;
  return !!coarse && nav.maxTouchPoints > 0;
}

// Whether a start loads the natural voice.
export const naturalChosen = (choice, phone) => choice === 'kokoro' || (choice === 'auto' && !phone);

// Whether the natural voice, loaded and measured, is the one used: always
// when it was picked by name, and under Auto only when it keeps up.
export const naturalKept = (choice, speed) => choice !== 'auto' || speed >= NATURAL_MIN_SPEED;

// After the device's voice failed a line:
//   'stay'    keep its voice: it has spoken in this run, or this may be a
//             one-off, or the natural voice is known to be too slow here
//   'switch'  Auto: get the natural voice ready and use it if it keeps up
//   'tell'    its voice was picked by name: say that it has none
export function afterMiss({ choice, spoke, misses, slow }) {
  if (spoke || misses < MISSES_BEFORE_SWITCH) return 'stay';
  if (choice !== 'auto') return 'tell';
  return slow ? 'stay' : 'switch';
}
