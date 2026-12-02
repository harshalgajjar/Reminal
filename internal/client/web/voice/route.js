// Where a phone plays the agent's voice. Chrome on Android treats an open
// microphone as a call and plays the call where it thinks best: a car or a
// Bluetooth headset when one is connected, else the loudspeaker. It moves the
// call by itself when one joins or leaves, as long as the microphone was
// opened without naming a device, so voice never names one.
//
// What it does not move is the phone's own voice (speechSynthesis): that is
// spoken by the phone's speech engine, outside the call. Measured on Chrome
// 158 with a car connected: the phone's voice was not heard in any state of
// the microphone, a sound played by an audio element was not heard either,
// and Web Audio was heard from the car. So with a car or a Bluetooth headset
// connected, Auto speaks with the natural voice, straight through Web Audio.
//
// Chrome for Android lists the places a call can play as microphones, under
// fixed English names; the names show once the microphone is allowed.
const BLUETOOTH = 'Bluetooth headset', PHONE = 'Speakerphone';

// Whether a car or a Bluetooth headset is among Chrome for Android's list.
export function onBluetooth(devices) {
  const names = (devices || []).filter((d) => d && d.kind === 'audioinput').map((d) => d.label);
  return names.includes(PHONE) && names.includes(BLUETOOTH);
}

// What a start does about it. choice: the Engine setting (auto, kokoro,
// builtin). phone: this is a phone.
//   natural  Auto uses the natural voice, even where it is slow
//   direct   the voice plays straight through Web Audio, not the echo guard's audio element
//   warn     the person picked the phone's own voice, which may not be heard there
export function routePlan(choice, phone, devices) {
  const there = !!phone && onBluetooth(devices);
  return { there, natural: there && choice === 'auto', direct: there, warn: there && choice === 'builtin' };
}

// The same, from the browser's own list. media: navigator.mediaDevices, or a
// stand-in. A list that cannot be read changes nothing.
export async function routeNow(media, choice, phone) {
  let devices = [];
  try { devices = await media.enumerateDevices(); } catch (_) {}
  return routePlan(choice, phone, devices);
}

// Whether this browser gives that list at all: Chrome for Android, and the
// browsers built on it. Only there is the microphone opened before loading
// (to read the list); every other phone opens it when it always did.
// nav: navigator, or a stand-in.
export function listsRoutes(nav) {
  return !!nav && /Android/i.test(nav.userAgent || '') && !!nav.userAgentData;
}

// What to say when a car or a Bluetooth headset joins or leaves a run under way.
// plan: routePlan now. natural: the run speaks with the natural voice.
// guarded: that voice plays through the echo guard's audio element, which
// is not heard there either. guardWanted: the Echo guard setting is on.
//   'own'     the person picked the phone's own voice: it may not be heard
//   'restart' Stop, then Start, moves the voice to where it is heard
//   'left'    it has left a run playing straight through Web Audio though the
//             echo guard is wanted: the loudspeaker now plays it unguarded, and
//             Stop, then Start, puts the guard back
//   ''        nothing to say
export function changeNote(plan, natural, guarded, guardWanted) {
  if (!plan) return '';
  if (!plan.there) return natural && !guarded && guardWanted ? 'left' : '';
  if (!natural) return plan.warn ? 'own' : 'restart';
  return guarded ? 'restart' : '';
}
