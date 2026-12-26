// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// fullcontrol.js: the page's side of full control of a Windows computer
// (internal/helper). The plain parts live here, apart from app.js, so they
// can be read and tested on their own: every word a person sees, how an act
// is made and signed (internal/helper/act.go, crypto.HelperActTranscript),
// how the pane's window input becomes the helper's commands
// (internal/helper/commands.go), and how its answers and notices read.
//
// Nothing here touches the page or the network. app.js does: it opens the
// computer's full-control channel, signs every act through one function
// (fcAuthorize), and draws the frames in the full-desktop viewer.
//
// Words: only from the signed spec (ux/win-remote.md). The ones marked
// PLACEHOLDER have no signed words yet.
(function (root) {
  'use strict';

  // ---------------------------------------------------------------- words
  const WORDS = {
    // Host menu (section 1)
    open: 'Full control',
    openHint: 'Every screen, including sign-in and admin prompts',
    nobodySignedIn: 'Nobody is signed in on this computer. Use full control to sign in',
    // Not set up (section 4)
    notSetUpTitle: 'Full control isn’t set up on this computer',
    // PLACEHOLDER: notSetUpBody, installButton, the install* lines,
    // installCmd and notSetUpFoot have no signed words yet.
    notSetUpBody: 'It lets you use every screen, including sign-in and admin prompts. It sets up once, at the press of the button, and the computer asks before it changes anything.',
    installButton: 'Set up full control',
    installWaiting: (computer) => 'Waiting for you to say Yes on ' + computer,
    installDone: (computer) => 'Full control is set up on ' + computer + '. Type the code it shows here:',
    installDeclined: (computer) => 'Not set up: No was chosen on ' + computer,
    installBusy: (computer) => 'A setup is already waiting on ' + computer,
    installInstalled: (computer) => 'Full control is already set up on ' + computer + '. To pair this device, run reminal helper pair at ' + computer + '.',
    installNotConfirmed: 'Not confirmed, so full control wasn’t set up',
    installFailed: (computer, error) => 'Setup didn’t finish on ' + computer + (error ? ': ' + error : ''),
    installNoReply: 'it stopped answering',
    installFallback: 'This computer can’t set it up from here yet. On it, open PowerShell as administrator and run:',
    installCmd: 'reminal helper install --sas',
    notSetUpCode: 'It asks before it changes anything, and ends by showing a code. Type that code here:',
    notSetUpFoot: 'To remove it later: reminal helper uninstall',
    notAnswering: 'Full control isn’t answering on this computer right now',
    // Viewer header (section 2)
    title: (computer) => 'Full control of ' + computer,
    keys: 'Keys',
    end: 'End full control',
    deskWinlogon: 'On the secure screen: sign-in, lock or an admin prompt',
    deskScreenSaver: 'On the screen saver',
    deskLockPicture: 'On the lock picture. Anyone at the computer sees the banner once it’s dismissed',
    // Keys (section 3)
    keySAS: 'Ctrl+Alt+Del',
    keyWin: 'Windows key',
    keyAltTab: 'Alt+Tab',
    keyEsc: 'Esc',
    sasOff: 'Turned off at setup. Run the setup again with --sas to turn it on',
    // Agents (section 5)
    agentsToggle: 'Let agents use full control',
    allow1h: 'For 1 hour',
    allow4h: 'For 4 hours',
    allowDay: 'For a day',
    agentsUntil: (time) => 'Agents can use full control until ' + time,
    agentsStop: 'Stop',
    agentsFoot: 'It turns off by itself at that time, and when the computer restarts',
    // Other owners while someone is in control (added (c))
    controlling: (device) => device + ' is controlling this computer',
    controllingAgent: (agent, device) => agent + ' is controlling this computer, allowed by ' + device,
    endIt: 'End it',
    beingControlled: ' · being controlled',
    // Type text (added (b))
    typeInto: (computer) => 'Type into ' + computer,
    typeHint: 'It goes wherever the cursor is there, sign-in boxes too',
    typeTooLong: 'That’s too long to type in one go. Send it in parts',
    // Detection notice (added (f))
    noticeOpen: 'Open full control',
    noticeSetUp: 'Set up full control',
    // Notices (section 7, banner)
    started: (computer, device) => 'Full control of ' + computer + ' started from ' + device,
    ended: (computer, min) => 'Full control of ' + computer + ' ended after ' + min + ' min',
    agentStarted: (agent, computer) => agent + ' started full control of ' + computer,
    stoppedLocal: (computer, min) => 'Full control of ' + computer + ' was stopped on the computer itself after ' + min + ' min',
    bellDetail: (computer) => 'If this wasn’t you, open ' + computer + ' and choose End full control',
    // Passkey (Confirm it's you)
    confirmTitle: 'Confirm it’s you first',
    confirmBody: 'Full control asks for this device’s fingerprint, face or PIN each time, so nothing else on this device can start it by itself. Set it up once:',
    pairStep: (computer) => 'Type the code ' + computer + ' showed at the end of its setup:',
    pairAgain: (computer) => 'No code, or it ran out? On ' + computer + ', open PowerShell as administrator and run',
    pairAgainTail: 'for a new one.',
    pairCmd: 'reminal helper pair',
    pairField: (computer) => 'Code from ' + computer,
    pair: 'Pair',
    passkeyStep: 'Set up your fingerprint, face or PIN for full control',
    setUp: 'Set it up',
    cancel: 'Cancel',
    pairWrong: (computer) => 'That code doesn’t match. Check it on ' + computer + ' and try again',
    pairOld: (computer) => 'That code has run out. Run reminal helper pair on ' + computer + ' for a new one',
    confirming: 'Confirm it’s you',
    notSetUpStart: 'Not set up, so full control didn’t start',
    notSetUpAgents: 'Not set up, so agents still can’t use full control',
    notConfirmedStart: 'Not confirmed, so full control didn’t start',
    notConfirmedAgents: 'Not confirmed, so agents still can’t use full control',
    noPasskeys: 'Full control needs a device that can confirm it’s you with a fingerprint, face or PIN. This browser can’t, so use another of your devices',
    // A device with no label from install.
    thisDevice: 'this device',
    otherDevice: 'another of your devices',
    // Devices (Round 3 (1))
    devicesLink: 'Devices that can use full control',
    thisDeviceMark: '(this device)',
    remove: 'Remove',
    removeCancelled: (device) => 'Not confirmed, so ' + device + ' can still use full control',
    // Notices (Round 3 (4))
    agentsOn: (computer, time, device) => 'Agents can use full control of ' + computer + ' until ' + time + ', turned on from ' + device,
    agentsOff: (computer, device) => 'Agents can no longer use full control of ' + computer + ', turned off from ' + device,
    agentsExpired: (computer) => 'Agents can no longer use full control of ' + computer + ': the time set ran out',
    revoked: (device, computer) => device + ' can no longer use full control of ' + computer,
    registered: (device, computer) => device + ' can now use full control of ' + computer,
    available: (computer) => 'Full control of ' + computer + ' is working again',
    helperStopped: (computer) => 'Full control of ' + computer + ' isn’t answering right now',
  };

  // Agents' durations, in the order the dropdown shows them (section 5).
  const ALLOW = [
    { label: WORDS.allow1h, minutes: 60 },
    { label: WORDS.allow4h, minutes: 240 },
    { label: WORDS.allowDay, minutes: 1440 },
  ];

  // The helper's own limits (commands.go). Kept in step by the tests.
  const LIMITS = { maxFrameWidth: 4096, maxCoord: 32767, maxWheel: 2400, maxTextRunes: 512, maxChord: 4, maxAllowMinutes: 1440 };

  // -------------------------------------------------------------- bytes
  const utf8 = (s) => new TextEncoder().encode(s);
  function b64(u8) {
    let s = '';
    for (let i = 0; i < u8.length; i++) s += String.fromCharCode(u8[i]);
    return btoa(s);
  }
  function unb64url(s) {
    let t = String(s).replace(/-/g, '+').replace(/_/g, '/');
    while (t.length % 4) t += '=';
    const bin = atob(t);
    const u = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) u[i] = bin.charCodeAt(i);
    return u;
  }
  function be64(n) {
    const b = new Uint8Array(8);
    let v = BigInt(n);
    for (let i = 7; i >= 0; i--) { b[i] = Number(v & 0xffn); v >>= 8n; }
    return b;
  }

  // A helper id is "rmnl_" and the helper's Ed25519 key in base64url, as
  // reminal helper install prints it (helper.ID). null when it is not one.
  const ID_PREFIX = 'rmnl_';
  function parseHelperId(id) {
    const s = String(id || '').trim();
    if (!s.startsWith(ID_PREFIX)) return null;
    const rest = s.slice(ID_PREFIX.length);
    if (!/^[A-Za-z0-9_-]{43}$/.test(rest)) return null;
    try {
      const k = unb64url(rest);
      return k.length === 32 ? k : null;
    } catch (_) { return null; }
  }

  // The arguments as the text that is signed and sent, byte for byte.
  function argsText(args) {
    return args && Object.keys(args).length ? JSON.stringify(args) : '';
  }

  // The bytes an owner device signs for an act: crypto.HelperActTranscript,
  // made with the page's own ownerTranscript (the same ownerHash every other
  // owner proof uses), under the act's own tag.
  const ACT_TAG = 'reminal-helper-act-v1:';
  function actTranscript(ownerTranscript, helperPub, command, args, actor, nonce, unix) {
    return ownerTranscript(ACT_TAG, '', [helperPub, utf8(command), utf8(args), utf8(actor), nonce, be64(unix)]);
  }

  // buildAct makes one signed act (helper.Act) and gives back the bytes it
  // signed with it: { act, transcript }. d: { ownerTranscript, sign (bytes
  // -> signature), devicePub, helperId, command, args (object), actor (''
  // for the owner), now (ms), random (n -> bytes) }.
  async function buildAct(d) {
    const helperPub = parseHelperId(d.helperId);
    if (!helperPub) throw new Error('not a full-control id');
    const nonce = d.random(32);
    const unix = Math.floor(d.now / 1000);
    const args = argsText(d.args);
    const actor = d.actor || '';
    const tr = await actTranscript(d.ownerTranscript, helperPub, d.command, args, actor, nonce, unix);
    const sig = await d.sign(tr);
    // In helper.Act's order, its empty fields left out as its JSON does.
    const act = { helper: String(d.helperId).trim(), cmd: d.command };
    if (args) act.args = args;
    if (actor) act.actor = actor;
    Object.assign(act, { nonce: b64(nonce), unix, device_pub: b64(d.devicePub), sig: b64(sig) });
    return { act, transcript: tr, nonce, unix };
  }

  // ------------------------------------------------------------ passkeys
  // What a passkey signs for an act (crypto.HelperPresenceChallenge): the
  // act's transcript and the device, under the presence tag. A start,
  // agent_allow or revoke carries the assertion (act.presence).
  const PRESENCE_TAG = 'reminal-helper-presence-v1:';
  function presenceChallenge(ownerTranscript, transcript, devicePub) {
    return ownerTranscript(PRESENCE_TAG, '', [transcript, devicePub]);
  }
  // What navigator.credentials.create signs in a pair: the presence
  // challenge of the act with no arguments (they hold what create makes).
  async function registrationChallenge(ownerTranscript, helperPub, command, actor, nonce, unix, devicePub) {
    return presenceChallenge(ownerTranscript, await actTranscript(ownerTranscript, helperPub, command, '', actor, nonce, unix), devicePub);
  }
  // What navigator.credentials.create signs when the passkey is made before
  // the setup (Set up full control), when there is no service key yet to
  // bind: this device, the create's nonce and its time. The pair act then
  // carries that nonce and time (args.prereg) for the helper to check.
  const PREREG_TAG = 'reminal-helper-prereg-v1:';
  function preregChallenge(ownerTranscript, devicePub, nonce, unix) {
    return ownerTranscript(PREREG_TAG, '', [devicePub, nonce, be64(unix)]);
  }
  function b64url(u8) {
    return b64(u8 instanceof Uint8Array ? u8 : new Uint8Array(u8)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }
  // An assertion (navigator.credentials.get) as act.presence.
  function assertionFields(cred) {
    const r = cred.response;
    return { cred_id: b64url(cred.rawId), auth_data: b64url(r.authenticatorData), client_data: b64url(r.clientDataJSON), sig: b64url(r.signature) };
  }
  // A new credential (navigator.credentials.create) as a pair's passkey.
  function passkeyFields(cred) {
    const r = cred.response;
    return { cred_id: b64url(cred.rawId), public_key: b64url(r.getPublicKey()), alg: r.getPublicKeyAlgorithm(), auth_data: b64url(r.getAuthenticatorData()), client_data: b64url(r.clientDataJSON) };
  }
  // A pair's refusal in people's words: '' for one with no words of its own.
  const PAIR_WRONG = 'the code does not match';
  const PAIR_OLD = 'the code has expired or was used: run reminal-helper pair on that computer for a new one';
  const PAIR_HAS = 'this device has a passkey already: add another with that one';
  function pairError(err, computer) {
    if (err === PAIR_WRONG) return WORDS.pairWrong(computer);
    if (err === PAIR_OLD) return WORDS.pairOld(computer);
    return '';
  }

  // ------------------------------------------------------------ pointer
  // A point in the frame (0..1 each way) as the screen pixel the helper
  // takes: the screen's size comes with every frame (width, height).
  function toScreen(fx, fy, screen) {
    const w = Math.max(1, screen && screen.w || 1), h = Math.max(1, screen && screen.h || 1);
    const c = (v, n) => Math.max(0, Math.min(Math.min(n - 1, LIMITS.maxCoord), Math.round((Number(v) || 0) * (n - 1))));
    return { x: c(fx, w), y: c(fy, h) };
  }

  // ---------------------------------------------------------------- keys
  // Windows virtual-key codes for the names the pane sends (WIN_SPECIAL_KEYS
  // and winKeyChord in app.js).
  const VK = {
    shift: 0x10, ctrl: 0x11, alt: 0x12, win: 0x5B,
    return: 0x0D, tab: 0x09, escape: 0x1B, delete: 0x08, forwarddelete: 0x2E,
    up: 0x26, down: 0x28, left: 0x25, right: 0x27, space: 0x20,
    home: 0x24, end: 0x23, pageup: 0x21, pagedown: 0x22,
    ',': 0xBC, '.': 0xBE, '/': 0xBF, ';': 0xBA, '-': 0xBD, '=': 0xBB,
    '[': 0xDB, ']': 0xDD, '\\': 0xDC, '\'': 0xDE, '`': 0xC0,
  };
  for (let i = 1; i <= 12; i++) VK['f' + i] = 0x6F + i;
  function vkOf(name) {
    if (Object.prototype.hasOwnProperty.call(VK, name)) return VK[name];
    if (/^[a-z]$/.test(name)) return name.toUpperCase().charCodeAt(0);
    if (/^[0-9]$/.test(name)) return name.charCodeAt(0);
    return 0;
  }
  // A chord ("ctrl+shift+t", "return") as the keys it holds, in order. The
  // viewer's Cmd is Windows' Ctrl, so Cmd+C copies there as it does here;
  // the Windows key is in Keys. null when a key has no code.
  function chordVKs(chord) {
    const parts = String(chord || '').toLowerCase().split('+');
    // "+" itself, as the last key ("ctrl++"), splits into two empties.
    if (parts.length > 1 && parts[parts.length - 1] === '' && parts[parts.length - 2] === '') parts.splice(-2, 2, '=');
    const out = [];
    for (const p of parts) {
      const vk = vkOf(p === 'cmd' ? 'ctrl' : p);
      if (!vk) return null;
      out.push(vk);
    }
    return out.length ? out : null;
  }
  // Pressing keys together, as one act: the helper presses each in order and
  // lets them go the other way (a chord), so a lost act never leaves a key
  // held. At most four keys, each once (commands.go).
  function pressActs(vks) {
    const keys = [...new Set(vks)];
    if (!keys.length || keys.length > LIMITS.maxChord) return [];
    return [['key', { chord: keys }]];
  }

  // Text as the helper types it: at most 512 characters an act, Return and
  // Tab pressed as keys (an app takes a typed new line as a key, not a
  // character), and nothing else of the control characters.
  function textActs(text) {
    const out = [];
    let run = [];
    const flush = () => { if (run.length) { out.push(['text', { text: run.join('') }]); run = []; } };
    for (const ch of String(text || '').replace(/\r\n?/g, '\n')) {
      if (ch === '\n' || ch === '\t') { flush(); out.push(...pressActs([ch === '\n' ? VK.return : VK.tab])); continue; }
      const c = ch.codePointAt(0);
      if (c < 0x20 || (c >= 0x7f && c < 0xa0)) continue;
      run.push(ch);
      if (run.length >= LIMITS.maxTextRunes) flush();
    }
    flush();
    return out;
  }
  // What "Type into" refuses: more than one go's worth.
  function textTooLong(s) { return [...String(s || '')].length > LIMITS.maxTextRunes; }

  // The Keys menu (section 3), in its order.
  const KEYS_MENU = [
    { id: 'sas', label: WORDS.keySAS },
    { id: 'win', label: WORDS.keyWin },
    { id: 'alttab', label: WORDS.keyAltTab },
    { id: 'esc', label: WORDS.keyEsc },
  ];
  function menuActs(id) {
    switch (id) {
      case 'sas': return [['sas', {}]];
      case 'win': return pressActs([VK.win]);
      case 'alttab': return pressActs([VK.alt, VK.tab]);
      case 'esc': return pressActs([VK.escape]);
    }
    return [];
  }

  // -------------------------------------------------------- window input
  // inputActs turns one of the pane's window_input messages into the
  // helper's commands. st keeps what lasts between messages: the screen
  // (st.screen {w, h}), the window pixels per CSS pixel (st.scale), a held
  // button, and the wheel's remainder.
  const WHEEL_NOTCH = 120;   // one wheel notch, as Windows counts it
  const NOTCH_CSS_PX = 100;  // what a browser scrolls for one notch
  function at(m, st, fx, fy) { const p = toScreen(fx, fy, st.screen); return ['pointer', { x: p.x, y: p.y, act: 'move' }]; }
  function button(name) { return name === 'right' || name === 'middle' ? name : 'left'; }
  function inputActs(m, st) {
    if (!m || typeof m !== 'object') return [];
    const out = [];
    const ptr = (act, fx, fy, extra) => { const p = toScreen(fx, fy, st.screen); out.push(['pointer', Object.assign({ x: p.x, y: p.y, act }, extra || {})]); };
    switch (m.kind) {
      case 'click': {
        const b = button(m.button);
        const n = Math.max(1, Math.min(3, Number(m.count) || 1));
        ptr('move', m.x, m.y);
        for (let i = 0; i < n; i++) { ptr('down', m.x, m.y, { button: b }); ptr('up', m.x, m.y, { button: b }); }
        return out;
      }
      case 'drag': {
        const path = Array.isArray(m.path) ? m.path.filter((q) => Array.isArray(q) && q.length >= 2) : [];
        if (!m.phase) { // the whole drag at once (an older form)
          if (path.length < 2) return [];
          ptr('move', path[0][0], path[0][1]);
          ptr('down', path[0][0], path[0][1], { button: 'left' });
          for (const q of path.slice(1)) ptr('move', q[0], q[1]);
          const e = path[path.length - 1];
          ptr('up', e[0], e[1], { button: 'left' });
          return out;
        }
        if (m.phase === 'begin') { ptr('move', m.x, m.y); ptr('down', m.x, m.y, { button: 'left' }); st.held = true; return out; }
        for (const q of path) ptr('move', q[0], q[1]);
        if (m.phase === 'end') { ptr('move', m.x, m.y); ptr('up', m.x, m.y, { button: 'left' }); st.held = false; }
        return out;
      }
      case 'scroll': {
        // dy: window pixels the content should move, as the pane counts
        // them (down is positive, as a wheel's deltaY); Windows' wheel
        // turns the other way, in notches of 120.
        const css = (Number(m.dy) || 0) / (st.scale || 1);
        const acc = (st.wheel || 0) - css * WHEEL_NOTCH / NOTCH_CSS_PX;
        let delta = Math.trunc(acc);
        st.wheel = acc - delta;
        if (!delta) return [];
        delta = Math.max(-LIMITS.maxWheel, Math.min(LIMITS.maxWheel, delta));
        const p = toScreen(m.x, m.y, st.screen);
        out.push(['pointer', { x: p.x, y: p.y, act: 'move' }]);
        out.push(['pointer', { x: p.x, y: p.y, act: 'wheel', delta }]);
        return out;
      }
      case 'key': {
        if (typeof m.text === 'string' && m.text) return textActs(m.text);
        if (m.special) { const vks = chordVKs(m.special); return vks ? pressActs(vks) : []; }
        return [];
      }
    }
    return [];
  }

  // ------------------------------------------------------------- answers
  // The sub-line under the viewer's title: where the screen is now.
  // lockPicture: the reply's lock_picture (the lock screen's picture is up,
  // the sign-in box not yet).
  function deskLine(desktop, lockPicture) {
    if (lockPicture === true) return WORDS.deskLockPicture;
    if (desktop === 'Winlogon') return WORDS.deskWinlogon;
    if (desktop === 'Screen-saver') return WORDS.deskScreenSaver;
    return '';
  }

  // A notice's event (helper.Event) as the page reads it: { kind, device,
  // label, agent, minutes, until, computer, target, book, seq }, or null.
  // Kinds (events.go): started, ended, stopped (the banner's Stop),
  // agents_on, agents_off, agents_expired, revoked, registered, available,
  // helper_stopped.
  function parseEvent(reply) {
    const ev = reply && reply.event;
    if (!ev || typeof ev !== 'object' || typeof ev.kind !== 'string') return null;
    const s = (v) => (typeof v === 'string' ? v : '');
    return {
      kind: ev.kind, device: s(ev.device), label: s(ev.label), agent: s(ev.agent), computer: s(ev.computer),
      minutes: Number(ev.minutes) || 0, until: Number(ev.until) || 0, target: s(ev.target), targetLabel: s(ev.target_label),
      book: s(reply.book), seq: Number(reply.seq) || 0,
    };
  }

  // A device as people read it: this device, its label from install, or
  // (no label) another of the owner's devices. Never a key or an id.
  function deviceName(fp, label, ownFp) {
    if (fp && fp === ownFp) return WORDS.thisDevice;
    return label || WORDS.otherDevice;
  }
  // A line starts with a capital ("Another of your devices ...").
  const cap = (s) => s ? s[0].toUpperCase() + s.slice(1) : s;

  // noticeFor: what a person is told of an event, or null for none.
  // ctx: { computer, ownFp (this device's dv_), locale }. tone: grey on the
  // device that did it, amber on the others where they may need to act;
  // detail is the bell's second line. Each line starts with a capital.
  function noticeFor(ev, ctx) {
    if (!ev) return null;
    const mine = !!(ev.device && ev.device === ctx.ownFp);
    const computer = ev.computer || ctx.computer;
    const min = Math.max(1, Math.round(ev.minutes || 0));
    const who = deviceName(ev.device, ev.label, ctx.ownFp);
    const say = (text, others, detail) => ({ text: cap(text), tone: !mine && others === 'amber' ? 'amber' : 'grey', mine, detail: detail || '' });
    switch (ev.kind) {
      case 'started':
        return say(ev.agent ? WORDS.agentStarted(ev.agent, computer) : WORDS.started(computer, who), 'amber', mine ? '' : WORDS.bellDetail(computer));
      case 'ended':
        return say(WORDS.ended(computer, min), 'amber');
      case 'stopped':
        // Nobody at an owner device chose it: amber on every one of them.
        return { text: WORDS.stoppedLocal(computer, min), tone: 'amber', mine: false, detail: '' };
      case 'agents_on':
        return say(WORDS.agentsOn(computer, untilText(ev.until, ctx.locale), who), 'amber');
      case 'agents_off':
        return say(WORDS.agentsOff(computer, who), 'grey');
      case 'agents_expired':
        return say(WORDS.agentsExpired(computer), 'grey');
      case 'revoked':
        return say(WORDS.revoked(deviceName(ev.target, ev.targetLabel, ctx.ownFp), computer), 'amber');
      case 'registered':
        return say(WORDS.registered(who, computer), 'amber');
      case 'available':
        return say(WORDS.available(computer), 'grey');
      case 'helper_stopped':
        return say(WORDS.helperStopped(computer), 'grey');
    }
    return null;
  }

  // The amber line other owners see while someone is in control (added
  // (c)), from hello's control { device, label, agent, since }.
  function controllingLine(control, ctx) {
    if (!control || !control.device || control.device === ctx.ownFp) return '';
    const dev = deviceName(control.device, control.label, ctx.ownFp);
    return cap(control.agent ? WORDS.controllingAgent(control.agent, dev) : WORDS.controlling(dev));
  }

  // The devices list (Round 3 (1)), from hello's devices: [{ id, device,
  // label }] (id: the rmnl_ key a revoke names; device: its fingerprint).
  // This device first, then the others as the helper lists them.
  function deviceRows(devices, ownFp) {
    if (!Array.isArray(devices)) return [];
    // A row's name: its label, or the fallback; "(this device)" goes after
    // this one's label (with none, its name already says so).
    const rows = devices.filter((d) => d && typeof d.id === 'string' && parseHelperId(d.id)).map((d) => {
      const fp = String(d.device || ''), label = String(d.label || ''), mine = !!ownFp && fp === ownFp;
      const said = label || (mine ? WORDS.thisDevice : WORDS.otherDevice); // as within a line
      return { id: d.id, fp, mine, name: cap(said), said, mark: mine && !!label };
    });
    return rows.filter((r) => r.mine).concat(rows.filter((r) => !r.mine));
  }

  // "4:40 PM": when the agents' allow ends, in this device's own clock.
  function untilText(unix, locale) {
    return new Date(unix * 1000).toLocaleTimeString(locale || [], { hour: 'numeric', minute: '2-digit' });
  }

  // agent_allow's arguments for a duration from now (ms): the time agents
  // may act until, in unix seconds, never more than a day ahead.
  function allowArgs(minutes, nowMs) {
    const m = Math.max(1, Math.min(LIMITS.maxAllowMinutes, Math.round(Number(minutes) || 0)));
    return { until: Math.floor(nowMs / 1000) + m * 60 };
  }

  // A frame's width to ask for: what the pane shows at this screen's
  // pixel ratio, within the helper's limit.
  function frameWidth(cssWidth, dpr) {
    const w = Math.round((Number(cssWidth) || 0) * (Number(dpr) || 1));
    return Math.max(0, Math.min(LIMITS.maxFrameWidth, w));
  }

  const api = {
    WORDS, ALLOW, LIMITS, KEYS_MENU, ACT_TAG, PRESENCE_TAG, PAIR_HAS,
    parseHelperId, argsText, actTranscript, buildAct, b64url,
    presenceChallenge, registrationChallenge, preregChallenge, assertionFields, passkeyFields, pairError, deviceName, deviceRows,
    toScreen, chordVKs, pressActs, textActs, textTooLong, menuActs, inputActs,
    deskLine, parseEvent, noticeFor, controllingLine, untilText, allowArgs, frameWidth,
  };
  root.FullControl = api;
  if (typeof module === 'object' && module && module.exports) module.exports = api;
})(typeof window !== 'undefined' ? window : globalThis);
