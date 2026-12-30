// Talking over the agent's reply: what you said over it decides what it
// does. Its own words back through the mic are an echo (it goes on, its voice
// back up), a short backchannel ("yeah", "mm-hm") only dips its voice, and a
// stop word or a sentence stops it. One rule for every voice the frame runs
// (conversation.js on this device, and any other engine), so a reply is
// talked over the same way whoever says it.
import { T } from './tuning.js';

export const BACKCHANNEL = new Set(['yeah', 'yes', 'yep', 'yup', 'mm', 'mhm', 'mmhmm', 'mmhm', 'hmm', 'uhhuh', 'uh', 'huh', 'okay', 'ok', 'right', 'sure', 'cool', 'nice', 'alright', 'true', 'exactly', 'got', 'it', 'i', 'see', 'go', 'on', 'oh', 'ah', 'great', 'wow']);
export const STOP_WORDS = new Set(['stop', 'wait', 'no', 'hold', 'pause', 'hang', 'quiet', 'shush', 'enough', 'cancel', 'actually', 'hey', 'sorry', 'but']);
export const COMMON = new Set(['the', 'a', 'an', 'of', 'to', 'in', 'on', 'and', 'or', 'is', 'it', 'its', 'i', 'you', 'this', 'that', 'for', 'with', 'be', 'are', 'was', 'so', 'but', 'my', 'your', 'me', 'we', 'at', 'as', 'all']);
// What the panel says while its voice is dipped under yours.
export const DUCKED_STATUS = ['Hearing you (lowered its voice)', 'duck'];
export const wordsOf =(s) => s.toLowerCase().replace(/[^a-z' ]/g, ' ').replace(/'/g, '').split(/\s+/).filter(Boolean);
// A hum as speech to text spells it: "Mm", "Mhmm", "Mm-hmm", "Hmmm", "Uh-huh",
// "Um", "Ah", or the letters it heard ("M a m."), joined.
export const HUM = /^(?:[mh]*m[mh]*|m+a+m+|u+h+(?:h*u+h+)?|u+m+|a+h+)$/;
// spokenOf: the words of what was heard, a run of single letters that spells
// a hum ("M a m.") as one word.
function spokenOf(s) {
  const w = wordsOf(String(s || '').replace(/-/g, ''));
  const out = [];
  for (let i = 0; i < w.length;) {
    let j = i;
    while (j < w.length && w[j].length === 1) j++;
    if (j - i >= 2 && HUM.test(w.slice(i, j).join(''))) { out.push(w.slice(i, j).join('')); i = j; } else out.push(w[i++]);
  }
  return out;
}
// A word of a backchannel: one of BACKCHANNEL, or a hum.
const backWord = (x) => BACKCHANNEL.has(x) || HUM.test(x);

// bargeOf: what words said over a reply mean. text: what was heard so far;
// voicedMs: how long you have talked over it; recent: the reply's words
// heard in the last few seconds (a Set), or null when not known.
//   'none'  no words yet
//   'echo'  its own words back through the mic: not you
//   'back'  a backchannel: its voice only dips
//   'stop'  a stop word, or a sentence (two words or more, with enough
//           speech in them): it stops
//   'wait'  words, but not yet enough to tell
export function bargeOf(text, voicedMs, recent) {
  let w = spokenOf(text);
  w = w.filter((x, i) => x !== w[i - 1]); // the text model loops on a fraction of a second ("list list list")
  if (!w.length) return 'none';
  if (recent) {
    const meaningful = [...new Set(w.filter((x) => !COMMON.has(x)))];
    if (meaningful.length >= 2 && meaningful.filter((x) => recent.has(x)).length / meaningful.length >= 0.6) return 'echo';
  }
  if (w.length <= 3 && w.every(backWord)) return 'back';
  // The first instant of a word reads as almost anything: a sentence counts
  // once there is enough speech in it.
  if (STOP_WORDS.has(w[0]) || (w.length >= 2 && voicedMs >= T.overlapWordsMs)) return 'stop';
  return 'wait';
}

// "Go on": after a reply was cut off, asking for the rest of it.
export const GO_ON = /^(ok(ay)?,? )?(go on|go ahead|continue|carry on|keep going|sorry,? go on|you were saying|what were you saying|never ?mind,? go on)[.!?]*$/i;

// resumeOf: what your turn after a cut-off reply means for the rest of it.
// text: your turn's words; sinceCutMs: how long ago the reply was cut.
//   'nothing'  no words, soon after the cut: the talk-over was nothing, so
//              the rest is said by itself
//   'resume'   "go on", or a short backchannel ("yeah", "mm-hm"), while the
//              cut is recent: the rest is said
//   null       anything else: a turn of its own
export function resumeOf(text, sinceCutMs) {
  const s = String(text || '').trim();
  if (!/[a-z0-9]/i.test(s)) return sinceCutMs < T.resumeNothingMs ? 'nothing' : null;
  if (!(sinceCutMs < T.resumeWithinMs)) return null;
  const w = spokenOf(s);
  return GO_ON.test(s) || (w.length <= 2 && w.every(backWord)) ? 'resume' : null;
}
