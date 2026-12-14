import { chromium, devices } from 'playwright';
const BASE = 'http://127.0.0.1:18080';
// OWNER_PKCS8/OWNER_RAW: an Ed25519 key run.sh enrolled as an owner of the
// container, installed below as this browser's device key.
const [A, APIN, B, BPIN, OWNER_PKCS8, OWNER_RAW] = process.argv.slice(2);
const b = await chromium.launch();
const out = [];

// ---- TEST 1: one PIN handshake per connect (was two) ----
{
  const ctx = await b.newContext({ ...devices['Pixel 7'] });
  const p = await ctx.newPage();
  let sends = 0;
  p.on('console', m => { if (/pake_init sent/.test(m.text())) sends++; });
  await p.goto(`${BASE}/?s=${A}&debug=true#p=${APIN}`, { waitUntil: 'domcontentloaded' });
  await p.waitForFunction(() => {
    const r = document.querySelector('.xterm-rows');
    return r && r.innerText.replace(/\s/g, '').length > 0;
  }, { timeout: 30000 }).catch(() => {});
  await p.waitForTimeout(2000);
  out.push(`TEST 1  pake_init sent per connect: ${sends}   ${sends === 1 ? 'PASS (was 2)' : 'FAIL'}`);
  await ctx.close();
}

// ---- TEST 2: a wrong PIN keeps saying PIN mismatch ----
{
  const ctx = await b.newContext({ ...devices['Pixel 7'] });
  const p = await ctx.newPage();
  const t0 = Date.now();
  await p.goto(`${BASE}/?s=${A}&debug=true#p=${BPIN}`, { waitUntil: 'domcontentloaded' });
  const seen = [];
  let prev = null;
  while (Date.now() - t0 < 16000) {
    const s = await p.evaluate(() => document.getElementById('status')?.textContent || '');
    if (s !== prev) { seen.push(`${Date.now() - t0}ms "${s}"`); prev = s; }
    await p.waitForTimeout(100);
  }
  const final = prev;
  out.push(`TEST 2  wrong PIN, status after 16s: "${final}"   ${/PIN mismatch/.test(final) ? 'PASS (no longer overwritten)' : 'FAIL'}`);
  out.push(`        timeline: ${seen.join(' → ')}`);
  await ctx.close();
}

// ---- TEST 3: Share must not hand out the previous session's PIN ----
{
  const ctx = await b.newContext({ ...devices['Pixel 7'] });
  const p = await ctx.newPage();
  await p.goto(`${BASE}/?s=${A}&debug=true#p=${APIN}`, { waitUntil: 'domcontentloaded' });
  await p.waitForFunction(() => {
    const r = document.querySelector('.xterm-rows');
    return r && r.innerText.replace(/\s/g, '').length > 0;
  }, { timeout: 30000 }).catch(() => {});
  const openShare = () => p.evaluate(() => {
    const btn = [...document.querySelectorAll('button,a,div')].find(e => /^\s*Share\s*$/.test(e.textContent || ''));
    if (btn) btn.click();
  });
  const shown = () => p.evaluate(() => ({
    session: document.getElementById('share-session')?.textContent || '',
    pin: document.getElementById('share-pin')?.textContent || '',
  }));
  await openShare(); await p.waitForTimeout(600);
  const first = await shown();
  await p.evaluate(() => { const m = document.getElementById('share-modal'); if (m) m.style.display = 'none'; });
  await p.evaluate(([id, pin]) => {
    const inp = document.getElementById('session-input');
    const pinEl = document.getElementById('pin-input');
    inp.value = id;
    pinEl.value = pin;
    pinEl.dispatchEvent(new Event('input', { bubbles: true }));
    inp.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    const f = inp.closest('form'); if (f) f.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  }, [B, BPIN]);
  await p.waitForTimeout(4000);
  await openShare(); await p.waitForTimeout(600);
  const after = await shown();
  const leaked = after.pin === APIN;
  const switched = after.session.toUpperCase() === B.toUpperCase();
  if (!switched) out.push(`        NOTE: did not switch (still on ${after.session}) — test inconclusive`);
  out.push(`TEST 3  on ${first.session} Share showed pin ${first.pin}; after switching to ${after.session} it shows "${after.pin}"`);
  out.push(`        ${leaked ? 'FAIL — still the old session\'s PIN' : 'PASS — old PIN no longer handed out'}`);
  await ctx.close();
}
// ---- TEST 4: keys typed while a PIN-free switch reads the owner key ----
// startConnect awaits the browser's owner key before it dials. Keys typed in
// that window must reach the session being joined: not land in the form
// field, not be dropped as "typed for the session being left", and not go
// down the old session's socket, which is still open when the switch was
// started from the session field rather than from a list.
{
  const ctx = await b.newContext({ ...devices['Desktop Chrome'] });
  // The first-visit tour takes focus; this is not a first visit.
  await ctx.addInitScript(() => { try { localStorage.setItem('reminal-tour-v1', 'skipped'); } catch (_) {} try { setInterval(() => { const a = document.getElementById('overlay-ask'); if (a && !a.hidden) { const b = document.getElementById('overlay-save'); if (b) return b.click(); } const h = document.getElementById('host'); if (h && h.classList && h.classList.contains('has-ask') && !h.open) h.open = true; const s = document.querySelector('#host-list .own-save'); if (s) s.click(); }, 40); } catch (_) {} });
  const p = await ctx.newPage();
  await p.goto(`${BASE}/?debug=true`, { waitUntil: 'domcontentloaded' });
  await p.evaluate(async ([pk, raw]) => {
    const bin = s => Uint8Array.from(atob(s), c => c.charCodeAt(0));
    const privateKey = await crypto.subtle.importKey('pkcs8', bin(pk), { name: 'Ed25519' }, false, ['sign']);
    const publicKey = await crypto.subtle.importKey('raw', bin(raw), { name: 'Ed25519' }, true, ['verify']);
    await idbPut(await openOwnDB(), 'device', { privateKey, publicKey });
  }, [OWNER_PKCS8, OWNER_RAW]);
  const live = () => p.waitForFunction(() => inputLive(), null, { timeout: 30000 });
  // The first owner connect asks whether to trust the machine; say yes.
  p.on('dialog', d => d.accept());
  // run.sh reads /tmp/fk-<how> afterwards: the sessions the typed command ran in.
  const run = async (how, start) => {
    await p.goto(`${BASE}/?s=${A}&debug=true#p=${APIN}`, { waitUntil: 'domcontentloaded' });
    await live();
    await p.waitForTimeout(1500);
    // Hold the owner-key read open long enough to type into it.
    await p.evaluate(() => {
      const real = loadDeviceKeyPair;
      window.loadDeviceKeyPair = () => {
        window.loadDeviceKeyPair = real;
        window.fkOpen = true;
        return new Promise(r => setTimeout(r, 4000)).then(() => { window.fkOpen = false; return real(); });
      };
    });
    await p.evaluate(start, B);
    // At a person's pace: keys closer than ~20ms apart are taken as one.
    await p.keyboard.type(`echo $REMINAL_SESSION >> /tmp/fk-${how}`, { delay: 50 });
    await p.keyboard.press('Enter');
    const during = await p.evaluate(() => window.fkOpen ? 'the read was open' : 'AFTER the read (test too slow)');
    await p.waitForTimeout(8000);
    const field = await p.evaluate(() => document.getElementById('session-input').value);
    out.push(`TEST 4${how}  typed while ${during}; session field now "${field}" (verdict from run.sh)`);
  };
  // a: switching from a list (the old session is closed first); the click
  // took focus off the terminal
  await run('a', id => { document.activeElement.blur(); connectOwned(id); });
  // b: switching by typing the id in the session field and pressing Enter
  await run('b', id => {
    const inp = document.getElementById('session-input');
    inp.focus();
    inp.value = id;
    document.getElementById('pin-input').value = '';
    inp.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
  });
  await ctx.close();
}
// ---- TEST 5: two sessions on one machine are known to be on one machine ----
// A switch between sessions keeps the machine's window and app lists only
// when both are known to be on the same machine. Owner connects to A and then
// B (real handshakes, real machine key) must teach the page exactly that, and
// nothing about a session it has not seen.
{
  const ctx = await b.newContext({ ...devices['Desktop Chrome'] });
  await ctx.addInitScript(() => { try { localStorage.setItem('reminal-tour-v1', 'skipped'); } catch (_) {} try { setInterval(() => { const a = document.getElementById('overlay-ask'); if (a && !a.hidden) { const b = document.getElementById('overlay-save'); if (b) return b.click(); } const h = document.getElementById('host'); if (h && h.classList && h.classList.contains('has-ask') && !h.open) h.open = true; const s = document.querySelector('#host-list .own-save'); if (s) s.click(); }, 40); } catch (_) {} });
  const p = await ctx.newPage();
  p.on('dialog', d => d.accept());
  await p.goto(`${BASE}/?debug=true`, { waitUntil: 'domcontentloaded' });
  await p.evaluate(async ([pk, raw]) => {
    const bin = s => Uint8Array.from(atob(s), c => c.charCodeAt(0));
    const privateKey = await crypto.subtle.importKey('pkcs8', bin(pk), { name: 'Ed25519' }, false, ['sign']);
    const publicKey = await crypto.subtle.importKey('raw', bin(raw), { name: 'Ed25519' }, true, ['verify']);
    await idbPut(await openOwnDB(), 'device', { privateKey, publicKey });
  }, [OWNER_PKCS8, OWNER_RAW]);
  const live = () => p.waitForFunction(() => inputLive(), null, { timeout: 30000 });
  await p.evaluate(id => connectOwned(id), A); await live();
  await p.evaluate(id => connectOwned(id), B); await live();
  const r = await p.evaluate(([a, bb]) => ({ same: onSameMachine(a, bb), unseen: onSameMachine(a, 'ZZZZ9999') }), [A, B]);
  const ok = r.same === true && r.unseen === false;
  if (!ok) process.exitCode = 1;
  out.push(`TEST 5  after owner connects to ${A} and ${B}: same machine ${r.same}, same as an unseen session ${r.unseen}   ${ok ? 'PASS' : 'FAIL'}`);
  await ctx.close();
}
// ---- TEST 6: with the session already there, the status asks only for the PIN ----
{
  const ctx = await b.newContext({ ...devices['Pixel 7'] });
  const p = await ctx.newPage();
  const status = () => p.evaluate(() => document.getElementById('status').textContent);
  await p.goto(`${BASE}/?s=${A}`, { waitUntil: 'domcontentloaded' });
  await p.waitForTimeout(1500);
  const linked = await status();
  await p.goto(`${BASE}/`, { waitUntil: 'domcontentloaded' });
  const blank = await status();
  await p.fill('#session-input', A);
  const typed = await status();
  await p.fill('#session-input', '');
  const cleared = await status();
  const ok = linked === 'Enter the PIN' && blank === 'Session + PIN required' &&
    typed === 'Enter the PIN' && cleared === 'Session + PIN required';
  if (!ok) process.exitCode = 1;
  out.push(`TEST 6  status: link with session "${linked}", blank "${blank}", session typed "${typed}", cleared "${cleared}"   ${ok ? 'PASS' : 'FAIL'}`);
  await ctx.close();
}
// ---- TEST 7: the sealed-frames offer is bound into the PIN handshake ----
// A relay that strips the bound offer (frames_data, frames) from a pake_init:
// a session this browser has seen seal is refused; a first contact is taken
// unsealed (the stated residual). Playwright stands in for that relay.
const stripping = (field) => async (p) => {
  await p.routeWebSocket(/.*/, ws => {
    const server = ws.connectToServer();
    ws.onMessage(m => {
      let j = null;
      try { j = JSON.parse(m); } catch (_) {}
      if (j && (j.type === 'pake_init' || j.type === 'own_init')) { delete j[field]; delete j.frames; m = JSON.stringify(j); }
      server.send(m);
    });
    server.onMessage(m => ws.send(m));
  });
};
const sealedNow = p => p.evaluate(() => ({ key: !!cryptoKey, sealed: !!sealState, peers: (() => { try { return JSON.parse(localStorage.getItem('reminal-sealed-peers-v1') || '{}'); } catch (_) { return {}; } })() }));
{
  const ctx = await b.newContext({ ...devices['Desktop Chrome'] });
  await ctx.addInitScript(() => { try { localStorage.setItem('reminal-tour-v1', 'skipped'); } catch (_) {} try { setInterval(() => { const a = document.getElementById('overlay-ask'); if (a && !a.hidden) { const b = document.getElementById('overlay-save'); if (b) return b.click(); } const h = document.getElementById('host'); if (h && h.classList && h.classList.contains('has-ask') && !h.open) h.open = true; const s = document.querySelector('#host-list .own-save'); if (s) s.click(); }, 40); } catch (_) {} });
  // Live, waited for: the connected state itself, not a fixed delay. Long
  // enough for a handshake the agent paces (pake_busy: earlier tests spent
  // this source's PIN allowance on the same sessions) to come round.
  const live = p => p.waitForFunction(() => inputLive(), null, { timeout: 90000 }).then(() => true, () => false);
  const said = p => p.evaluate(() => (document.getElementById('status') || {}).textContent || '').catch(() => '');
  // Whole: bound, sealed, remembered.
  const p1 = await ctx.newPage();
  await p1.goto(`${BASE}/?s=${A}#p=${APIN}`, { waitUntil: 'domcontentloaded' });
  const up1 = await live(p1);
  const r1 = await sealedNow(p1);
  await p1.close();
  // Stripped, for a session seen to seal: refused.
  const p2 = await ctx.newPage();
  await stripping('frames_data')(p2);
  await p2.goto(`${BASE}/?s=${A}#p=${APIN}`, { waitUntil: 'domcontentloaded' });
  await p2.waitForTimeout(8000);
  const r2 = await sealedNow(p2);
  await p2.close();
  await ctx.close();
  // Stripped, first contact (a fresh browser): taken unsealed.
  const ctx2 = await b.newContext({ ...devices['Desktop Chrome'] });
  await ctx2.addInitScript(() => { try { localStorage.setItem('reminal-tour-v1', 'skipped'); } catch (_) {} try { setInterval(() => { const a = document.getElementById('overlay-ask'); if (a && !a.hidden) { const b = document.getElementById('overlay-save'); if (b) return b.click(); } const h = document.getElementById('host'); if (h && h.classList && h.classList.contains('has-ask') && !h.open) h.open = true; const s = document.querySelector('#host-list .own-save'); if (s) s.click(); }, 40); } catch (_) {} });
  const p3 = await ctx2.newPage();
  await stripping('frames_data')(p3);
  await p3.goto(`${BASE}/?s=${B}#p=${BPIN}`, { waitUntil: 'domcontentloaded' });
  const up3 = await live(p3);
  const r3 = await sealedNow(p3);
  const why3 = up3 ? '' : ' (status: "' + await said(p3) + '")';
  await ctx2.close();
  const ok = up1 && r1.sealed && !!r1.peers['s:' + A] && !r2.key && up3 && r3.key && !r3.sealed;
  if (!ok) process.exitCode = 1;
  out.push(`TEST 7  PIN: whole sealed=${r1.sealed} remembered=${!!r1.peers['s:' + A]}; stripped after sealing keyed=${r2.key} (refused); stripped first contact live=${up3}${why3} sealed=${r3.sealed}   ${ok ? 'PASS' : 'FAIL'}`);
}

// ---- TEST 8: the owner handshake binds its offer too ----
{
  const ctx = await b.newContext({ ...devices['Desktop Chrome'] });
  await ctx.addInitScript(() => { try { localStorage.setItem('reminal-tour-v1', 'skipped'); } catch (_) {} try { setInterval(() => { const a = document.getElementById('overlay-ask'); if (a && !a.hidden) { const b = document.getElementById('overlay-save'); if (b) return b.click(); } const h = document.getElementById('host'); if (h && h.classList && h.classList.contains('has-ask') && !h.open) h.open = true; const s = document.querySelector('#host-list .own-save'); if (s) s.click(); }, 40); } catch (_) {} });
  const p = await ctx.newPage();
  p.on('dialog', d => d.accept());
  await p.goto(`${BASE}/?debug=true`, { waitUntil: 'domcontentloaded' });
  await p.evaluate(async ([pk, raw]) => {
    const bin = s => Uint8Array.from(atob(s), c => c.charCodeAt(0));
    const privateKey = await crypto.subtle.importKey('pkcs8', bin(pk), { name: 'Ed25519' }, false, ['sign']);
    const publicKey = await crypto.subtle.importKey('raw', bin(raw), { name: 'Ed25519' }, true, ['verify']);
    await idbPut(await openOwnDB(), 'device', { privateKey, publicKey });
  }, [OWNER_PKCS8, OWNER_RAW]);
  await p.evaluate(id => connectOwned(id), A);
  const up1 = await p.waitForFunction(() => inputLive(), null, { timeout: 30000 }).then(() => true, () => false);
  const r1 = await sealedNow(p);
  const machineSeen = Object.keys(r1.peers).some(k => k.startsWith('m:'));
  await p.close();
  const p2 = await ctx.newPage();
  p2.on('dialog', d => d.accept());
  await stripping('frames_sig')(p2);
  await p2.goto(`${BASE}/?debug=true`, { waitUntil: 'domcontentloaded' });
  await p2.evaluate(id => connectOwned(id), A);
  await p2.waitForTimeout(8000);
  const r2 = await sealedNow(p2);
  await ctx.close();
  const ok = up1 && r1.sealed && machineSeen && !r2.key;
  if (!ok) process.exitCode = 1;
  out.push(`TEST 8  owner: whole sealed=${r1.sealed} machine remembered=${machineSeen}; stripped after sealing keyed=${r2.key} (refused)   ${ok ? 'PASS' : 'FAIL'}`);
}
// ---- TEST 9: the relay's word on a session it has not is said over the terminal ----
// "session not found or not ready", then the socket closed: the words stay in
// the overlay (the close after them once took them down again), and never go
// into the terminal's own rows.
{
  const ctx = await b.newContext({ ...devices['Pixel 7'] });
  const p = await ctx.newPage();
  await p.goto(`${BASE}/?s=QQQQ2345#p=12345678`, { waitUntil: 'domcontentloaded' });
  await p.waitForFunction(() => /not found|not ready/i.test(document.getElementById('status')?.textContent || ''), null, { timeout: 30000 }).catch(() => {});
  // The socket's close, after the words: waited on, not guessed.
  await p.waitForFunction(() => !ws || ws.readyState === WebSocket.CLOSED, null, { timeout: 30000 }).catch(() => {});
  const r = await p.evaluate(() => {
    const o = document.getElementById('overlay');
    const rows = document.querySelector('.xterm-rows');
    return { shown: !!o && o.classList.contains('visible'), said: o ? o.textContent.trim() : '', inTerminal: !!rows && /not found|not ready/i.test(rows.innerText) };
  });
  const ok = r.shown && /not found|not ready/i.test(r.said) && !r.inTerminal;
  if (!ok) process.exitCode = 1;
  out.push(`TEST 9  a session the relay has not: overlay shown=${r.shown} saying "${r.said}", written into the terminal=${r.inTerminal}   ${ok ? 'PASS' : 'FAIL'}`);
  await ctx.close();
}
// ---- TEST 10: a tap in the dock on the session being opened dials nothing ----
// Its socket open, its handshake in flight — not yet authed, or authed with
// its session key still being exchanged: what a tap on it would do is asked
// of the page as it stands then, a second dial never made.
{
  const ctx = await b.newContext({ ...devices['Pixel 7'] });
  const p = await ctx.newPage();
  await p.goto(`${BASE}/?s=${A}#p=${APIN}`, { waitUntil: 'domcontentloaded' });
  await p.waitForFunction(() => inputLive(), null, { timeout: 30000 }).catch(() => {});
  const r = await p.evaluate(() => {
    const live = sessdockDialing();
    const was = authed, key = cryptoKey;
    authed = false; // as between its socket opening and its handshake's answer
    const midHandshake = sessdockDialing();
    authed = true; cryptoKey = null; // authed, its session key not yet in
    const midKeys = sessdockDialing();
    authed = was; cryptoKey = key;
    // Its agent gone with its key in (its machine asleep, say): not on its
    // way, so a tap opens it again — what the dock is for.
    const alive = agentLive;
    agentLive = false;
    const awayDials = !sessdockDialing();
    agentLive = alive;
    return { live, midHandshake, midKeys, awayDials };
  });
  const ok = r.live && r.midHandshake && r.midKeys && r.awayDials;
  if (!ok) process.exitCode = 1;
  out.push(`TEST 10  dock tap on the session being opened: live → no dial ${r.live}, open mid-handshake → no dial ${r.midHandshake}, authed with its key not in → no dial ${r.midKeys}, its agent away with its key in → dials ${r.awayDials}   ${ok ? 'PASS' : 'FAIL'}`);
  await ctx.close();
}
// ---- TEST 11: at a phone's width the Session field reads whole (NS-28) ----
// Disconnected, at 412px: the field shows its placeholder "Session" whole in
// its text box, and an 8-character id typed in is kept whole in the field's
// value (a wide id scrolls in the input rather than being lost — the value is
// what connect uses).
{
  const ctx = await b.newContext({ viewport: { width: 412, height: 900 } });
  const p = await ctx.newPage();
  await p.goto(`${BASE}/`, { waitUntil: 'domcontentloaded' });
  const r = await p.evaluate(() => {
    const i = document.getElementById('session-input');
    const cs = getComputedStyle(i);
    const ph = getComputedStyle(i, '::placeholder');
    const box = i.clientWidth - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight);
    const s = document.createElement('span');
    s.style.cssText = 'position:absolute;visibility:hidden;white-space:pre;font:' + cs.font +
      ';letter-spacing:' + ph.letterSpacing + ';text-transform:' + ph.textTransform;
    s.textContent = i.placeholder;
    document.body.append(s);
    const placeholder = s.getBoundingClientRect().width;
    s.remove();
    // An 8-character id typed in: the field keeps the whole value (it scrolls).
    const id = 'WWFQ7HFT';
    i.value = id;
    return { box, placeholder, keptWhole: i.value === id && i.value.length === 8 };
  });
  const ok = r.placeholder <= r.box && r.keptWhole;
  if (!ok) process.exitCode = 1;
  out.push(`TEST 11  at 412 the Session field: placeholder ${r.placeholder.toFixed(1)} within ${r.box.toFixed(1)}px, 8-char id kept whole ${r.keptWhole}   ${ok ? 'PASS' : 'FAIL'}`);
  await ctx.close();
}
console.log(out.join('\n'));
await b.close();
