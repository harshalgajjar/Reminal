// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Full control from the page, end to end (run.sh): the page as this tree's
// relay serves it, in Chromium with a virtual passkey, opens a Windows
// computer's full-control service (harness.go: the real service code, its
// machine stood in for) through the relay, with its own owner key.
//
// The Host menu offers it; the first tap shows the first-time box; a wrong
// code is refused in the signed words and kept in the field; the right one
// pairs a passkey and full control starts (a passkey-confirmed start, the
// session sealed to the page's own key). The viewer shows the service's
// frames; a click lands on the screen pixel under it; Ctrl+Alt+Del and
// typed text reach the machine; the secure screen says so in the header;
// End full control ends it, and the start and end notices read in the
// signed words. Agents are then allowed for an hour (a passkey with user
// verification) and stopped. The host's session is stood in for (a Windows
// computer this device owns).
import { chromium } from 'playwright';

const H = 'http://127.0.0.1:8098';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const bad = [];
const want = (ok, what) => { if (!ok) bad.push(what); };
async function until(fn, ms, what) {
  const end = Date.now() + ms;
  for (;;) {
    const v = await fn();
    if (v) return v;
    if (Date.now() > end) { bad.push('timed out: ' + what); return null; }
    await sleep(100);
  }
}
const machineLog = async () => (await fetch(H + '/log')).json();
const shot = async (page, name) => { if (process.env.SHOTS) await page.screenshot({ path: process.env.SHOTS + '/' + name + '.png' }); };

const b = await chromium.launch();
const page = await b.newPage({ viewport: { width: 1440, height: 900 } });
// The clipboard, to check what each copy button puts there.
await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin: 'http://localhost:8099' });
const clip = async () => { await sleep(150); return page.evaluate(() => navigator.clipboard.readText()); };
const setClip = (t) => page.evaluate((x) => navigator.clipboard.writeText(x), t);
const errors = [];
page.on('pageerror', (e) => errors.push(String(e)));
// Not a first visit: no tour over the page.
await page.addInitScript(() => { try { localStorage.setItem('reminal-tour-v1', 'skipped'); } catch (_) {} });
// This device's passkey: a virtual authenticator that verifies the person.
const cdp = await page.context().newCDPSession(page);
await cdp.send('WebAuthn.enable');
await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } });
// localhost: the site the service's passkeys are pinned to.
await page.goto('http://localhost:8099/');
await page.waitForFunction(() => typeof window.FullControl === 'object' && typeof fcHostHTML === 'function');

// This browser's owner key, pinned by the service as its install would.
const pub = await page.evaluate(async () => { await ownDeviceId(); return u8ToBase64((await loadDeviceKeyPair()).pubRaw); });
const { id } = await (await fetch(H + '/start?pub=' + encodeURIComponent(pub), { method: 'POST' })).json();
await sleep(1500); // the service on the relay

// A session on a Windows computer this device owns, its Host menu open.
await page.evaluate(async (helper) => {
  ownFp = await deviceFingerprint((await loadDeviceKeyPair()).pubRaw);
  document.body.classList.add('connected');
  iOwnThisMachine = true;
  lastHostInfo = { hostname: 'winbox', os: 'Windows', arch: 'amd64', cpus: 4, helper };
  document.getElementById('host').open = true;
  renderHost();
}, id);
const menuText = () => page.$eval('#host-list', (e) => e.innerText);
await until(() => page.$('#host-list .fc-open'), 8000, 'the Full control button');
const menu = await menuText();
want(/Full control\nEvery screen, including sign-in and admin prompts/.test(menu), 'Host menu words: ' + JSON.stringify(menu));
want(/Let agents use full control/.test(menu), 'no agents toggle');
await shot(page, 'host-1440');

// First time on this device: the box, a wrong code, then the right one.
await page.click('#host-list .fc-open');
await until(() => page.$('#host-list .fc-setup'), 3000, 'the first-time box');
want(/Confirm it’s you first/.test(await menuText()), 'first-time box words');
const goDisabled = await page.$eval('#host-list .fc-setup-go', (e) => e.disabled);
want(goDisabled, 'Set it up enabled before a code');
await page.fill('#host-list .fc-code', 'WRONG1');
await page.click('#host-list .fc-pair');
const { code } = await (await fetch(H + '/pair?pub=' + encodeURIComponent(pub), { method: 'POST' })).json();
await page.click('#host-list .fc-setup-go');
await until(() => page.$('#host-list .fc-code-err'), 8000, 'the wrong-code line');
want((await page.$eval('#host-list .fc-code-err', (e) => e.textContent)) === 'That code doesn’t match. Check it on winbox and try again', 'wrong-code words');
want((await page.$eval('#host-list .fc-code', (e) => e.value)) === 'WRONG1', 'the field did not keep the code');
await shot(page, 'pair-wrong-1440');
await page.fill('#host-list .fc-code', code);
await page.click('#host-list .fc-pair');
await page.click('#host-list .fc-setup-go');

// Paired: full control starts with the new passkey, and the viewer opens.
await until(() => page.$('.wpane'), 10000, 'the viewer');
// Painted: the frame's screen size is set once it is drawn.
await until(() => page.evaluate(() => { const p = [...panes.values()][0]; return p && p.gotFrame && p.w.w > 0; }), 8000, 'a frame');
const head = await page.evaluate(() => { const p = [...panes.values()][0]; return p ? { title: p.el.querySelector('.wpane-title').textContent, keys: !!p.el.querySelector('.fc-keys'), end: p.el.querySelector('.fc-end').textContent, w: p.w.w, h: p.w.h, cw: p.img.width, sealed: !!(fcLive && fcLive.sbox && fcLive.session) } : {}; });
want(head.title === 'Full control of winbox', 'title ' + head.title);
want(head.keys && head.end === 'End full control', 'header buttons');
want(head.w === 1600 && head.h === 900, 'screen size ' + head.w + 'x' + head.h);
want(head.cw > 0 && head.cw <= 1600, 'frame width ' + head.cw);
want(head.sealed, 'no sealed control session');
await until(() => page.evaluate(() => [...document.querySelectorAll('#viewer-notes .viewer-note')].some((n) => n.textContent === 'Full control of winbox started from this device')), 5000, 'the start notice');

// A click at the middle of the frame lands on the middle of the screen.
const box = await (await page.$('.wpane .wpane-img')).boundingBox();
await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
const clicked = await until(async () => (await machineLog()).filter((r) => r.Command === 'pointer' && r.Act === 'up').pop(), 5000, 'the click');
if (clicked) want(Math.abs(clicked.X - 800) <= 2 && Math.abs(clicked.Y - 450) <= 2 && clicked.Button === 'left', 'click at ' + clicked.X + ',' + clicked.Y);

// Keys: Ctrl+Alt+Del and the Windows key.
await page.click('.wpane .fc-keys');
const keys = await page.$$eval('.wpane .fc-key', (rows) => rows.map((r) => r.querySelector('.name').textContent));
want(JSON.stringify(keys) === JSON.stringify(['Ctrl+Alt+Del', 'Windows key', 'Alt+Tab', 'Esc']), 'Keys ' + JSON.stringify(keys));
await shot(page, 'viewer-keys-1440');
await page.click('.wpane .fc-key[data-key="sas"]');
await until(async () => (await machineLog()).some((r) => r.Command === 'sas'), 5000, 'Ctrl+Alt+Del');
await page.click('.wpane .fc-keys');
await page.click('.wpane .fc-key[data-key="win"]');
await until(async () => (await machineLog()).some((r) => r.Command === 'key' && JSON.stringify(r.Chord) === '[91]'), 5000, 'the Windows key');

// Typed text, and the too-long words.
await page.fill('.wpane .fc-type-input', 'hunter2');
await page.click('.wpane .fc-type-send');
await until(async () => (await machineLog()).some((r) => r.Command === 'text' && r.Text === 'hunter2'), 5000, 'typed text');
await page.fill('.wpane .fc-type-input', 'x'.repeat(513));
await page.click('.wpane .fc-type-send');
const hint = await page.$eval('.wpane .fc-type-hint', (e) => e.textContent);
want(hint === 'That’s too long to type in one go. Send it in parts', 'too long: ' + hint);
want(!(await machineLog()).some((r) => r.Command === 'text' && r.Text.length > 512), 'a too-long text went');

// The secure screen: the header says so.
await fetch(H + '/desktop?d=Winlogon', { method: 'POST' });
const sub = await until(() => page.evaluate(() => { const s = document.querySelector('.wpane .fc-desk'); return s && s.textContent; }), 5000, 'the secure-screen line');
want(sub === 'On the secure screen: sign-in, lock or an admin prompt', 'sub-line ' + sub);
await page.setViewportSize({ width: 412, height: 860 });
await sleep(400);
await shot(page, 'viewer-412');
await page.setViewportSize({ width: 1440, height: 900 });
await fetch(H + '/desktop?d=Default', { method: 'POST' });

// End full control: the viewer closes and every owner hears it ended.
await page.click('.wpane .fc-end');
await until(async () => !(await page.$('.wpane')), 5000, 'the viewer to close');
await until(() => page.evaluate(() => [...document.querySelectorAll('#viewer-notes .viewer-note')].some((n) => /^Full control of winbox ended after \d+ min$/.test(n.textContent))), 5000, 'the end notice');
const after = (await machineLog()).length;
await sleep(800);
want((await machineLog()).length === after, 'frames still asked for after the end');

// Agents: an hour, with the passkey's user verification, then stopped.
await page.evaluate(() => { document.getElementById('host').open = true; renderHost(); });
await until(() => page.$('#host-list .fc-agents'), 3000, 'the agents toggle');
await page.click('#host-list .fc-agents');
await until(() => page.$('#host-list .fc-allow-pick'), 3000, 'the durations');
const durations = await page.$$eval('#host-list .fc-allow-pick', (rows) => rows.map((r) => r.textContent));
want(JSON.stringify(durations) === JSON.stringify(['For 1 hour', 'For 4 hours', 'For a day']), 'durations ' + JSON.stringify(durations));
await page.click('#host-list .fc-allow-pick[data-min="60"]');
const on = await until(() => page.$('#host-list .fc-agents-on'), 8000, 'the agents line');
if (on) want(/^Agents can use full control until \d+:\d\d\s[AP]M Stop$/.test((await on.textContent()).trim()), 'agents line ' + (await on.textContent()));
want((await page.$eval('#host-list .fc-agents', (e) => e.getAttribute('aria-checked'))) === 'true', 'the toggle is not on');
await shot(page, 'agents-on-1440');
const notes = () => page.evaluate(() => [...document.querySelectorAll('#viewer-notes .viewer-note')].map((n) => n.textContent));
await until(async () => (await notes()).some((t) => /^Agents can use full control of winbox until \S+ \S+, turned on from this device$/.test(t)), 5000, 'the agents-on notice');
await page.click('#host-list .fc-agents-stop');
await until(async () => !(await page.$('#host-list .fc-agents-on')), 5000, 'agents to stop');
await until(async () => (await notes()).includes('Agents can no longer use full control of winbox, turned off from this device'), 5000, 'the agents-off notice');

// Again, now with the passkey this device has: then the person at the
// computer presses the banner's Stop. The viewer leaves full control and
// says so in its header, and asks for nothing more.
await page.evaluate(() => { document.getElementById('host').open = true; renderHost(); });
await page.click('#host-list .fc-open');
await until(() => page.evaluate(() => { const p = [...panes.values()][0]; return p && p.gotFrame; }), 10000, 'the second session');
await fetch(H + '/stoplocal', { method: 'POST' });
const stopped = 'Full control of winbox was stopped on the computer itself after 1 min';
await until(() => page.evaluate((w) => { const s = document.querySelector('.wpane .fc-desk'); return s && s.textContent === w; }, stopped), 5000, 'the stopped line in the header');
await until(async () => (await notes()).includes(stopped), 5000, 'the stopped notice');
await sleep(500);
const stillAt = (await machineLog()).length;
await sleep(800);
want((await machineLog()).length === stillAt, 'frames still asked for after the Stop');
await shot(page, 'stopped-1440');

// Remove the other device (Old phone), with this device's passkey; then
// its next act is refused.
const secondAct = async () => (await fetch(H + '/second-act', { method: 'POST' })).json();
want((await secondAct()).ok === true, 'Old phone refused before it was removed');
await page.evaluate(() => { document.getElementById('host').open = true; fcInfo = null; renderHost(); });
await until(() => page.$('#host-list .fc-devices'), 8000, 'the devices link');
await page.click('#host-list .fc-devices');
const rows = await page.$$eval('#host-list .fc-devices-list .own-label', (els) => els.map((e) => e.innerText.replace(/\s+/g, ' ').trim()));
want(JSON.stringify(rows) === JSON.stringify(['Test browser (this device) Remove', 'Old phone Remove']), 'device rows ' + JSON.stringify(rows));
await shot(page, 'devices-1440');
await page.click('#host-list .fc-remove[data-name="Old phone"]');
await until(async () => (await notes()).includes('Old phone can no longer use full control of winbox'), 8000, 'the removed notice');
await until(async () => { const r = await page.$$eval('#host-list .fc-devices-list .own-label', (els) => els.map((e) => e.innerText)); return r.length && !r.some((t) => /Old phone/.test(t)); }, 8000, 'the row to go');
const refused = await secondAct();
want(refused.ok !== true && refused.error === 'the signing device is not an owner pinned at install', 'Old phone after removal: ' + JSON.stringify(refused));
// This page goes on after the channel's new key: a hello on it answers.
await page.evaluate(() => { fcInfo = null; renderHost(); });
await until(() => page.$('#host-list .fc-open'), 15000, 'the Host menu after the new channel key');

// Layout (the UX review of the real UI), at 412 and at 1440, with a shot
// of each state: not set up, first-time box, control view, Keys, agents on.
const box412 = async (sel) => page.$eval(sel, (e) => { const r = e.getBoundingClientRect(); return { x: r.left, y: r.top, w: r.width, h: r.height, b: r.bottom }; });
const css = (sel, prop) => page.$eval(sel, (e, p) => getComputedStyle(e)[p], prop);
const openHost = () => page.evaluate(() => { document.getElementById('host').open = true; renderHost(); });
for (const width of [412, 1440]) {
  await page.setViewportSize({ width, height: width === 412 ? 860 : 900 });
  await page.evaluate(() => { for (const id of [...panes.keys()]) closePane(id); });
  await sleep(300);
  const tag = (what) => what + ' at ' + width;
  // Not set up: Set up full control, no command to copy, the code box kept.
  const helperId = await page.evaluate(() => { const h = lastHostInfo.helper; lastHostInfo = Object.assign({}, lastHostInfo, { helper: '' }); fcUI.install = ''; renderHost(); return h; });
  await openHost();
  await until(() => page.$('#host-list .fc-notsetup'), 3000, tag('the not-set-up box'));
  want((await page.$eval('#host-list .fc-notsetup .fc-install', (b) => b.textContent)) === 'Set up full control', tag('no Set up full control button'));
  want(!(await page.$('#host-list .fc-notsetup .copy-cmd')), tag('a copy chip is still on the card'));
  want(!(await page.$eval('#host-list .fc-notsetup', (b) => /reminal-helper|--sas/.test(b.textContent))), tag('the old command is still on the card'));
  want(!!(await page.$('#host-list .fc-notsetup .fc-code')) && !!(await page.$('#host-list .fc-notsetup .fc-pair')), tag('the code box is gone from the card'));
  // The button is the panel's own size (as Set it up is).
  want((await css('#host-list .fc-notsetup .fc-install', 'fontSize')) === '12.5px', tag('Set up full control is not the panel button size'));
  await shot(page, 'layout-notsetup-' + width);
  // No answer in 15 s (this rig's computer has no helper_install): the command
  // to run there, which copies exactly as shown.
  await page.evaluate(() => { fcUI.install = 'unsupported'; renderHost(); });
  await until(() => page.$('#host-list .fc-notsetup .copy-cmd'), 3000, tag('the fallback command'));
  want((await page.$eval('#host-list .fc-notsetup code', (c) => c.textContent)) === 'reminal helper install --sas', tag('the fallback chip is not the plain command'));
  want((await css('#host-list .fc-notsetup code', 'wordBreak')) !== 'break-all', tag('the install command breaks mid-word'));
  // A --flag moves down whole: "--sas" on one line, never "-- / sas".
  const flagLines = await page.$eval('#host-list .fc-notsetup code', (code) => {
    const walk = document.createTreeWalker(code, NodeFilter.SHOW_TEXT);
    for (let n = walk.nextNode(); n; n = walk.nextNode()) {
      const at = n.data.indexOf('--sas');
      if (at < 0) continue;
      const r = document.createRange(); r.setStart(n, at); r.setEnd(n, at + 5);
      return new Set([...r.getClientRects()].map((x) => Math.round(x.top))).size;
    }
    return -1;
  });
  want(flagLines === 1, tag('"--sas" splits over ' + flagLines + ' lines'));
  await setClip('before');
  await page.click('#host-list .fc-notsetup .copy-cmd');
  const copiedInstall = await clip();
  want(copiedInstall === 'reminal helper install --sas', tag('the install chip copied ' + JSON.stringify(copiedInstall)));
  await shot(page, 'layout-notsetup-fallback-' + width);
  await page.evaluate(() => { fcUI.install = ''; renderHost(); });
  await page.evaluate((h) => { lastHostInfo = Object.assign({}, lastHostInfo, { helper: h }); fcInfo = null; renderHost(); }, helperId);
  // The first-time box (this browser's passkey set aside): Pair as tall as
  // its code box, Set it up at the panel's button size.
  const kept = await page.evaluate((h) => { const k = 'reminal:fc:passkey:' + h, v = localStorage.getItem(k); localStorage.removeItem(k); return v; }, helperId);
  await until(() => page.$('#host-list .fc-open'), 8000, tag('the Full control button'));
  await page.click('#host-list .fc-open');
  await until(() => page.$('#host-list .fc-setup'), 3000, tag('the first-time box'));
  const pairB = await box412('#host-list .fc-setup .fc-pair'), codeB = await box412('#host-list .fc-setup .fc-code');
  want(Math.abs(pairB.h - codeB.h) <= 1, tag('Pair ' + pairB.h + 'px tall by a ' + codeB.h + 'px code box'));
  want((await css('#host-list .fc-setup-go', 'fontSize')) === (await css('#host-list .fc-open', 'fontSize')), tag('Set it up is not the panel button size'));
  await setClip('before');
  await page.click('#host-list .fc-setup .copy-cmd');
  const copiedPair = await clip();
  want(copiedPair === 'reminal helper pair', tag('the pair chip copied ' + JSON.stringify(copiedPair)));
  await shot(page, 'layout-firsttime-' + width);
  await page.click('#host-list .fc-setup-cancel');
  await page.evaluate(([h, v]) => { localStorage.setItem('reminal:fc:passkey:' + h, v); }, [helperId, kept]);
  // Agents on: the toggle is the page's green switch; the time stays whole.
  await page.click('#host-list .fc-agents');
  await until(() => page.$('#host-list .fc-allow-pick'), 3000, tag('the durations'));
  await page.click('#host-list .fc-allow-pick[data-min="60"]');
  await until(() => page.$('#host-list .fc-agents-on'), 8000, tag('the agents line'));
  want(await page.$eval('#host-list .fc-agents', (e) => e.classList.contains('al-switch') && e.getAttribute('aria-checked') === 'true'), tag('the agents toggle is not the green switch, on'));
  const timeWhole = await page.$eval('#host-list .fc-agents-on', (e) => !/\d \n?[AP]M/.test(e.innerText.replace(/ /g, '~')) && !/\d\n[AP]M/.test(e.innerText));
  want(timeWhole, tag('the agents time can break before AM/PM'));
  await shot(page, 'layout-agents-on-' + width);
  await page.click('#host-list .fc-agents-stop');
  await until(async () => !(await page.$('#host-list .fc-agents-on')), 5000, tag('agents to stop'));
  // The control view: at 412 the full width less 8px each side, its header
  // one row (title, Keys, End full control, x), its buttons the panel's size.
  await page.click('#host-list .fc-open');
  await until(() => page.evaluate(() => { const p = [...panes.values()][0]; return p && p.gotFrame && p.w.w > 0; }), 10000, tag('the control view'));
  const pane = await box412('.wpane');
  if (width === 412) want(Math.round(pane.x) === 8 && Math.round(pane.w) === 396, tag('the viewer at ' + Math.round(pane.x) + 'px, ' + Math.round(pane.w) + 'px wide'));
  else want(Math.round(pane.w) === 480, tag('the viewer is ' + Math.round(pane.w) + 'px wide, not as before'));
  const t = await box412('.wpane .wpane-title'), k = await box412('.wpane .fc-keys'), en = await box412('.wpane .fc-end'), x = await box412('.wpane .wpane-close');
  want(Math.abs(k.y - t.y) < t.h && Math.abs(en.y - t.y) < t.h && Math.abs(x.y - t.y) < t.h, tag('the header is not one row'));
  want((await css('.wpane .fc-keys', 'fontSize')) === '12.5px' && (await css('.wpane .fc-end', 'fontSize')) === '12.5px', tag('Keys and End full control are not the panel button size'));
  await shot(page, 'layout-control-' + width);
  await page.click('.wpane .fc-keys');
  await shot(page, 'layout-keys-' + width);
  await page.click('.wpane .fc-keys');
  await page.click('.wpane .fc-end');
  await until(async () => !(await page.$('.wpane')), 5000, tag('the viewer to close'));
}

// The Host panel's own copy (Own this machine's enroll command) still
// copies the owner command.
await page.setViewportSize({ width: 1440, height: 900 });
const ownerCmd = await page.evaluate(async () => {
  iOwnThisMachine = false; ownIdShown = await ownDeviceId(); ownRevealed = true; renderHost();
  return 'sudo reminal add owner ' + ownIdShown;
});
await setClip('before');
// Pressed where it is now: the panel redraws as the connection is measured.
await page.$eval('#host-list .own-copy-main', (b) => b.click());
const copiedOwner = await clip();
want(copiedOwner === ownerCmd, 'the enroll copy copied ' + JSON.stringify(copiedOwner));
await page.evaluate(() => { iOwnThisMachine = true; ownIdShown = null; renderHost(); });

want(errors.length === 0, 'page errors: ' + errors.join(' | '));
console.log(bad.length ? 'FAIL  ' + bad.join('; ') : 'PASS  Host menu; first-time pairing (wrong code kept and refused, right code pairs); passkey start, sealed session, frames, click to pixel, Ctrl+Alt+Del, Windows key, text, secure-screen line, end and notices; agents allowed with UV and stopped, their notices; a second start with the kept passkey, the banner Stop shown in the header; another device removed with the passkey and its next act refused');
await b.close();
process.exit(bad.length ? 1 : 0);
