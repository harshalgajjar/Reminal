// Where a phone plays the agent's voice. Chrome on Android treats an open
// microphone as a call, and a call nobody chose a device for plays in the
// earpiece, at call volume. It lists the places a call can play as
// microphones, under fixed English names, and the sound goes with the one
// the microphone is opened on. So voice opens it on the first of: a wired
// headset, a USB one, Bluetooth (a headset, a car), the loudspeaker; never
// the earpiece. Browsers without that list keep their own choice.
const ORDER = ['Wired headset', 'USB audio', 'Bluetooth headset', 'Speakerphone'];
const NAMES = [...ORDER, 'Headset earpiece'];

// The id of the microphone to open, from enumerateDevices(); '' to leave the
// choice to the browser (no such list here, or its names are still hidden).
export function pickRoute(devices) {
  const mics = (devices || []).filter((d) => d && d.kind === 'audioinput' && d.deviceId && NAMES.includes(d.label));
  if (!mics.some((d) => d.label === 'Speakerphone')) return '';
  for (const name of ORDER) {
    const d = mics.find((x) => x.label === name);
    if (d) return d.deviceId;
  }
  return '';
}

// The microphone, opened where pickRoute says. The names show only once the
// microphone is allowed, so a first run opens it, reads them, and opens it
// again on the one picked. A pick that cannot be opened falls back to the
// browser's own choice. media: navigator.mediaDevices, or a stand-in.
export async function openMic(media, audio) {
  const list = async () => { try { return await media.enumerateDevices(); } catch (_) { return []; } };
  const on = (id) => media.getUserMedia({ audio: { ...audio, deviceId: { exact: id } } });
  const plain = () => media.getUserMedia({ audio });
  const first = pickRoute(await list());
  if (first) { try { return await on(first); } catch (_) {} }
  const stream = await plain();
  if (first) return stream;
  const id = pickRoute(await list());
  const track = stream.getAudioTracks()[0];
  const now = track && track.getSettings ? track.getSettings().deviceId : '';
  if (!id || id === now) return stream;
  stream.getTracks().forEach((t) => t.stop());
  try { return await on(id); } catch (_) { return plain(); }
}

// Whether the place picked has changed since `id` was opened (a headset or a
// car joined or left).
export async function routeChanged(media, id) {
  let devices = [];
  try { devices = await media.enumerateDevices(); } catch (_) {}
  const next = pickRoute(devices);
  return !!next && next !== id ? next : '';
}
