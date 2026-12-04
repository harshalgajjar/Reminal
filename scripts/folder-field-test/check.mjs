// The folder field (folderField): a list under a typed folder path of the
// home folder, the recent folders and the folders the path could go on to,
// as a machine lists them (dir_folders, stood in for here by a made-up
// tree). Picking and going into a folder by mouse, keys and touch; the
// machine asked seldom (once a folder, a complete answer narrowed here),
// stale answers dropped; each state in quiet words; a combobox to a screen
// reader; long paths cut from the middle with no "…" (run.sh).
import { chromium, devices } from 'playwright';
import http from 'node:http';
import { readFileSync, mkdirSync } from 'node:fs';
const html = readFileSync('/t/index.html');
const srv = http.createServer((q, r) => {
  const path = decodeURIComponent(q.url.split('?')[0]);
  if (path !== '/' && !path.includes('..')) { try { const b = readFileSync('/t' + path); r.writeHead(200, { 'content-type': path.endsWith('.js') ? 'text/javascript' : path.endsWith('.css') ? 'text/css' : 'application/octet-stream' }); return r.end(b); } catch (_) {} }
  r.writeHead(200, { 'content-type': 'text/html' }); r.end(html);
}).listen(8099);
const SHOTS = !!process.env.SHOTS;
if (SHOTS) mkdirSync('/out', { recursive: true });
const fails = [];
const ok = (c, good, bad) => { if (c) console.log('ok   ' + good); else { console.log('FAIL ' + bad); fails.push(bad); } };
const b = await chromium.launch();

// A page with one folder field on it, the machine's listing made up: TREE
// (folder → names), DELAY (path → ms), OFFLINE (paths that time out), ERR
// (path → the machine's error), CAP (a folder named over the cap).
async function open(ctxOpts, fieldStyle) {
  const ctx = await b.newContext(ctxOpts);
  const p = await ctx.newPage();
  const errs = []; p.on('pageerror', e => errs.push(String(e)));
  p.errs = errs;
  await p.goto('http://127.0.0.1:8099/');
  await p.waitForFunction(() => typeof folderField === 'function');
  await p.evaluate((fieldStyle) => {
    localStorage.setItem('reminal-recent-folders', JSON.stringify({ QUJDRA: ['~/Desktop/JobSearch', '~/work/clients/acme-corporation/projects/site/api'] }));
    const TREE = window.TREE = {
      '~': ['Desktop', 'Documents', 'work', '.config'],
      '~/': ['Desktop', 'Documents', 'work', '.config'],
      '~/Desktop/': ['JobSearch', 'Jobs-old', 'notes'],
      '~/Desktop/JobSearch/': [],
      '~/work/': ['clients'],
      '~/n/': ['d10', 'd2', 'D1', 'b'],
      '~/big/': Array.from({ length: 300 }, (_, i) => 'd' + String(i).padStart(3, '0')),
    };
    window.DELAY = {}; window.OFFLINE = new Set(); window.ERR = { '~/Nope/': "~/Nope/: there's no folder there", '~/locked/': "~/locked/: this machine doesn't have permission to open it" };
    window.CALLS = [];
    // The machine: the folders typed could go on to, by prefix, capped at 50.
    queryDirectory = async (pub, opts) => {
      const path = opts.folders, i = Math.max(path.lastIndexOf('/'), -1);
      const dir = path === '' || path === '~' ? '~' : i < 0 ? '~' : path.slice(0, i + 1), prefix = path === '~' ? '' : i < 0 ? path : path.slice(i + 1);
      CALLS.push(path);
      await new Promise(r => setTimeout(r, DELAY[path] || 20));
      if (OFFLINE.has(path)) throw new Error('timeout');
      if (ERR[dir]) throw Object.assign(new Error(ERR[dir]), { reply: { error: ERR[dir] } });
      const all = (TREE[dir] || []).filter(n => n.toLowerCase().startsWith(prefix.toLowerCase()) && (prefix.startsWith('.') || !n.startsWith('.')));
      return { folders: all.slice(0, 50).sort((a, b) => a.toLowerCase() < b.toLowerCase() ? -1 : 1), more: all.length > 50 };
    };
    const box = document.createElement('div');
    box.style.cssText = 'position:fixed;left:40px;top:60px;width:520px;z-index:9999;background:#161b22;padding:16px;border-radius:8px';
    box.id = 'ffbox'; box.innerHTML = '<label style="color:#8b949e;font-size:12px;display:block;margin-bottom:6px">Folder</label><div class="ff-wrap"><input id="ff" type="text" autocomplete="off" spellcheck="false" style="' + fieldStyle + '"></div>' +
      // What the form behind the field heard, said where a picture shows it.
      '<div id="ffsent" style="margin-top:10px;color:#8b949e;font-size:12px">Enter reached the form 0 times</div>';
    document.body.appendChild(box);
    window.SUBMITS = 0; window.ESCS = 0;
    // What a dialog would hear: an Enter or an Escape the field did not keep.
    document.addEventListener('keydown', e => { if (e.key === 'Enter') { SUBMITS++; document.getElementById('ffsent').textContent = 'Enter reached the form ' + SUBMITS + (SUBMITS === 1 ? ' time' : ' times'); } if (e.key === 'Escape') ESCS++; });
    window.FF = folderField(document.getElementById('ff'), { machine: () => 'QUJDRA', machineName: () => 'box1' });
  }, fieldStyle || 'width:100%;box-sizing:border-box;font-size:14px;padding:8px 10px;background:#0d1117;color:#e6edf3;border:1px solid #30363d;border-radius:6px');
  return p;
}
const view = p => p.evaluate(() => {
  const l = document.querySelector('.of-list');
  return {
    open: !l.hidden, up: l.classList.contains('of-up'),
    items: [...l.querySelectorAll('.of-headrow, .of-row, .of-note')].map(e => (e.classList.contains('of-headrow') ? '# ' : e.classList.contains('of-note') ? '- ' : '') + e.textContent.trim()),
    marked: (l.querySelector('.of-row[aria-selected="true"]') || {}).textContent || '',
    value: document.getElementById('ff').value,
  };
});
const settle = (p, f, arg, ms = 4000) => p.waitForFunction(f, arg, { timeout: ms }).then(() => true, () => false);
const listed = (p, text) => settle(p, t => [...document.querySelectorAll('.of-list .of-headrow, .of-list .of-row, .of-list .of-note')].some(e => e.textContent.trim() === t), text);
const shot = (p, name) => SHOTS ? p.screenshot({ path: '/out/folder-field-' + name + '.png' }) : null;
const DESK = { viewport: { width: 1280, height: 860 } };

// Empty: Home folder, the recent folders, then the home folder's own.
{
  const p = await open(DESK);
  await p.focus('#ff');
  await listed(p, 'Desktop');
  let v = await view(p);
  ok(v.open && JSON.stringify(v.items) === JSON.stringify(['Home folder', '# Recent', '~/Desktop/JobSearch', '~/work/clients/acme-corporation/projects/site/api', '# In ~', 'Desktop', 'Documents', 'work']),
    'empty: Home folder, Recent, then the folders in ~ (no hidden one)', 'empty ' + JSON.stringify(v.items));
  ok(v.marked === '', 'empty: nothing marked, so Enter is the dialog’s', 'marked ' + v.marked);
  // A long recent path: cut from its middle under a fade, never "…"; whole on hover.
  const cut = await p.evaluate(() => { const r = [...document.querySelectorAll('.of-row')].find(x => /api$/.test(x.textContent)); return { cut: !!r.querySelector('.of-head.of-cut'), title: r.title, aria: r.getAttribute('aria-label'), dots: /…|\.\.\./.test(document.querySelector('.of-list').textContent) }; });
  await p.evaluate(() => { document.getElementById('ffbox').style.width = '300px'; FF.refresh(); });
  await p.waitForTimeout(100);
  const cut2 = await p.evaluate(() => { const r = [...document.querySelectorAll('.of-row')].find(x => /api$/.test(x.textContent)); return { cut: !!r.querySelector('.of-head.of-cut'), tail: r.querySelector('.of-tail').textContent }; });
  ok(cut.title === '~/work/clients/acme-corporation/projects/site/api' && cut.aria === cut.title && !cut.dots && cut2.cut && cut2.tail === '/api',
    'a long path: cut from its middle under a fade, its name kept, the whole of it on hover and to a screen reader, no “…”', 'cut ' + JSON.stringify({ cut, cut2 }));
  await p.evaluate(() => { document.getElementById('ffbox').style.width = '520px'; FF.refresh(); });
  await shot(p, 'empty');
  // ARIA: a combobox and its listbox, groups named by their heads.
  const aria = await p.evaluate(() => { const i = document.getElementById('ff'), l = document.querySelector('.of-list'); return { role: i.getAttribute('role'), exp: i.getAttribute('aria-expanded'), ctl: i.getAttribute('aria-controls') === l.id, lb: l.getAttribute('role'), groups: [...l.querySelectorAll('[role="group"]')].map(g => g.getAttribute('aria-label')), opts: l.querySelectorAll('[role="option"]').length, focus: document.activeElement === i }; });
  ok(aria.role === 'combobox' && aria.exp === 'true' && aria.ctl && aria.lb === 'listbox' && JSON.stringify(aria.groups) === JSON.stringify(['Recent', 'In ~']) && aria.opts === 6 && aria.focus,
    'a combobox: listbox, options, groups named by their heads; the field keeps the keyboard', 'aria ' + JSON.stringify(aria));
  ok(!p.errs.length, 'no page errors (empty)', p.errs.join(' | '));
  await p.context().close();
}

// Typing: the folder's matches, the machine asked once a folder; Enter picks.
{
  const p = await open(DESK);
  await p.focus('#ff');
  await p.keyboard.type('~/Desktop/Jo', { delay: 30 });
  await listed(p, 'Jobs-old');
  let v = await view(p);
  ok(JSON.stringify(v.items) === JSON.stringify(['# Recent', '~/Desktop/JobSearch', '# In ~/Desktop', 'Jobs-old']) && v.marked === '~/Desktop/JobSearch',
    'typed ~/Desktop/Jo: the matching recent one, then the matches in ~/Desktop (one under Recent is not repeated); the first marked', 'typed ' + JSON.stringify(v));
  const bold = await p.evaluate(() => [...document.querySelectorAll('.of-row b')].map(x => x.textContent));
  ok(bold.length && bold.every(x => x.toLowerCase() === 'jo'), 'the typed start of each name in bold', 'bold ' + JSON.stringify(bold));
  const calls = await p.evaluate(() => CALLS.slice());
  ok(calls.filter(c => c.startsWith('~/Desktop/')).length === 1, 'the machine asked once for ~/Desktop/, the rest narrowed here', 'calls ' + JSON.stringify(calls));
  const said = await p.evaluate(() => document.querySelector('.of-say').textContent);
  ok(/^1 folder in ~\/Desktop$/.test(said), 'a screen reader hears what came: “1 folder in ~/Desktop”', 'said ' + JSON.stringify(said));
  await shot(p, 'typed');
  await p.keyboard.press('Enter');
  v = await view(p);
  ok(v.value === '~/Desktop/JobSearch' && !v.open && (await p.evaluate(() => SUBMITS)) === 0, 'Enter picks the marked folder, no trailing “/”, closes, and the dialog does not hear it', 'enter ' + JSON.stringify(v));
  ok(!p.errs.length, 'no page errors (typing)', p.errs.join(' | '));
  await p.context().close();
}

// Into a folder by Tab, by Right, by its chevron; Use and Up; Escape.
{
  const p = await open(DESK);
  await p.focus('#ff');
  await p.keyboard.type('~/Desktop/Job', { delay: 20 });
  await listed(p, 'Jobs-old');
  await p.keyboard.press('Tab');
  await listed(p, 'No folders inside ~/Desktop/JobSearch');
  let v = await view(p);
  ok(v.value === '~/Desktop/JobSearch/' && v.open && JSON.stringify(v.items) === JSON.stringify(['Use ~/Desktop/JobSearch', 'Up to ~/Desktop', '# In ~/Desktop/JobSearch', '- No folders inside ~/Desktop/JobSearch']) && v.marked === '',
    'Tab goes into the marked folder: Use it, Up to its parent, and what is inside (nothing)', 'tab ' + JSON.stringify(v));
  await shot(p, 'walked');
  await p.keyboard.press('ArrowDown'); await p.keyboard.press('ArrowDown'); await p.keyboard.press('Enter');
  await listed(p, 'JobSearch');
  v = await view(p);
  ok(v.value === '~/Desktop/' && v.open, 'Up to ~/Desktop goes up and keeps the list open', 'up ' + JSON.stringify(v));
  // Past Use ~/Desktop and Up to ~, to the first folder.
  await p.keyboard.press('ArrowDown'); await p.keyboard.press('ArrowDown'); await p.keyboard.press('ArrowDown');
  ok((await view(p)).marked === 'JobSearch', 'down moves the mark past Use and Up to the first folder (as a person reads them: “JobSearch” before “Jobs-old”)', 'marked ' + JSON.stringify(await view(p)));
  await p.keyboard.press('ArrowRight');
  await listed(p, 'Use ~/Desktop/JobSearch');
  ok((await view(p)).value === '~/Desktop/JobSearch/', 'Right at the end goes into the marked folder', 'right ' + JSON.stringify(await view(p)));
  await p.keyboard.press('ArrowDown'); await p.keyboard.press('Enter');
  v = await view(p);
  ok(v.value === '~/Desktop/JobSearch' && !v.open, 'Use picks the folder walked into', 'use ' + JSON.stringify(v));
  // The chevron: into the folder, the list kept open.
  await p.fill('#ff', ''); await p.keyboard.type('~/', { delay: 20 });
  await listed(p, 'work');
  await p.evaluate(() => [...document.querySelectorAll('.of-row')].find(x => x.textContent.trim() === 'work').querySelector('.of-walk').click());
  await listed(p, 'clients');
  ok((await view(p)).value === '~/work/' && (await view(p)).open, 'a chevron goes into its folder and keeps the list open', 'chevron ' + JSON.stringify(await view(p)));
  // Escape: the list closes; a second Escape is the dialog's.
  await p.evaluate(() => { ESCS = 0; });
  await p.keyboard.press('Escape');
  const after1 = await p.evaluate(() => ({ escs: ESCS, open: !document.querySelector('.of-list').hidden }));
  await p.keyboard.press('Escape');
  const after2 = await p.evaluate(() => ESCS);
  ok(!after1.open && after1.escs === 0 && after2 === 1, 'Escape closes the list; a second Escape is the dialog’s', 'esc ' + JSON.stringify({ after1, after2 }));
  ok(!p.errs.length, 'no page errors (walking)', p.errs.join(' | '));
  await p.context().close();
}

// States: none matching, missing, refused, offline, over the cap, slow, stale.
{
  const p = await open(DESK);
  await p.focus('#ff');
  const typed = async t => { await p.fill('#ff', ''); await p.keyboard.type(t, { delay: 10 }); };
  await typed('~/Desktop/zz');
  ok(await listed(p, 'No folder starting with “zz” in ~/Desktop'), 'none matching: “No folder starting with “zz” in ~/Desktop”', 'zz ' + JSON.stringify(await view(p)));
  await typed('~/Nope/');
  ok(await listed(p, 'No folder named Nope in ~'), 'missing: “No folder named Nope in ~”', 'nope ' + JSON.stringify(await view(p)));
  await typed('~/locked/');
  ok(await listed(p, 'Can’t open ~/locked on this machine'), 'refused: “Can’t open ~/locked on this machine”', 'locked ' + JSON.stringify(await view(p)));
  await p.evaluate(() => OFFLINE.add('~/work/c'));
  await typed('~/work/c');
  ok(await listed(p, 'Can’t list folders on box1 right now. You can type the path.'), 'offline: said, and typing goes on', 'offline ' + JSON.stringify(await view(p)));
  await typed('~/big/');
  ok(await listed(p, 'Showing 50. Type more of the name to narrow it.'), 'over the cap: “Showing 50. Type more of the name to narrow it.”', 'cap ' + JSON.stringify((await view(p)).items.slice(-2)));
  const capRows = await p.evaluate(() => document.querySelectorAll('.of-row').length);
  await shot(p, 'cap');
  await p.evaluate(() => { CALLS.length = 0; });
  await p.keyboard.type('d1', { delay: 10 });
  await listed(p, 'd199');
  ok(capRows === 52 && (await p.evaluate(() => CALLS.includes('~/big/d1'))), 'a capped answer is asked again, narrowed: the machine asked for ~/big/d1', 'cap rows ' + capRows + ' calls ' + JSON.stringify(await p.evaluate(() => CALLS)));
  // Slow: no spinner for a quick answer, one after 300 ms for a slow one.
  await p.evaluate(() => { DELAY['~/work/'] = 900; });
  await typed('~/work/');
  await p.waitForTimeout(150);
  const early = await p.evaluate(() => ({ slow: document.querySelector('.of-list').classList.contains('of-slow'), text: document.querySelector('.of-list').textContent }));
  await p.waitForTimeout(350);
  const late = await p.evaluate(() => { const s = document.querySelector('.of-list .of-note.of-loading .of-spin'); const l = document.querySelector('.of-list'), last = [...l.children].pop(), ph = l.querySelector('.of-ph'); return { slow: l.classList.contains('of-slow'), spin: !!s && getComputedStyle(s).display !== 'none', blank: Math.round(l.getBoundingClientRect().bottom - 4 - last.getBoundingClientRect().bottom), row: ph ? Math.round(ph.getBoundingClientRect().height) : 0, kept: l.style.minHeight }; });
  await shot(p, 'loading');
  ok(!early.slow && /Looking for folders/.test(early.text) && late.slow && late.spin && late.row > 0 && late.blank < late.row / 2, 'loading: “Looking for folders”, its spinner only after 300 ms, bars filling the kept height (no blank row)', 'slow ' + JSON.stringify({ early, late }));
  await listed(p, 'clients');
  // Stale: a slow answer for what is no longer typed is not drawn.
  await p.evaluate(() => { DELAY['~/Documents/'] = 700; TREE['~/Documents/'] = ['old']; TREE['~/Desktop/'] = ['JobSearch', 'Jobs-old', 'notes']; });
  await typed('~/Documents/');
  await p.waitForTimeout(200);
  await typed('~/Desktop/n');
  await listed(p, 'notes');
  await p.waitForTimeout(800);
  const st = await view(p);
  ok(JSON.stringify(st.items) === JSON.stringify(['# In ~/Desktop', 'notes']) && st.value === '~/Desktop/n', 'a slow answer for what is no longer typed is dropped', 'stale ' + JSON.stringify(st));
  ok(!p.errs.length, 'no page errors (states)', p.errs.join(' | '));
  await p.context().close();
}

// As a person reads names: A to Z whatever the case, numbers by value.
{
  const p = await open(DESK);
  await p.focus('#ff'); await p.keyboard.type('~/n/', { delay: 10 });
  await listed(p, 'd10');
  const order = await p.evaluate(() => [...document.querySelectorAll('.of-row')].filter(r => !r.classList.contains('of-link') && !/^Up to/.test(r.textContent)).map(r => r.textContent.trim()));
  ok(JSON.stringify(order) === JSON.stringify(['b', 'D1', 'd2', 'd10']), 'folders in the order a person reads them: b, D1, d2, d10', 'order ' + JSON.stringify(order));
  await p.context().close();
}

// A field narrower than the list's least width, near the screen's edge in a
// dialog: the list right-aligned to the field, growing left, inside the
// dialog and 16 px clear of the screen's edges. With room, it is its least
// width, the field's right edge its own.
{
  const p = await open({ ...devices['iPhone 13'], viewport: { width: 390, height: 844 } });
  await p.evaluate(() => {
    const box = document.getElementById('ffbox');
    box.setAttribute('role', 'dialog');
    Object.assign(box.style, { left: 'auto', right: '8px', width: '260px', padding: '8px' });
    document.getElementById('ff').style.width = '180px';
    document.querySelector('.ff-wrap').style.textAlign = 'right';
  });
  await p.tap('#ff');
  await listed(p, 'Desktop');
  const at = await p.evaluate(() => { const l = document.querySelector('.of-list').getBoundingClientRect(), f = document.getElementById('ff').getBoundingClientRect(), d = document.getElementById('ffbox').getBoundingClientRect(); return { l: [Math.round(l.left), Math.round(l.right), Math.round(l.width)], f: [Math.round(f.left), Math.round(f.right)], d: [Math.round(d.left), Math.round(d.right)], vw: innerWidth }; });
  ok(at.l[1] <= at.vw - 16 && at.l[0] >= 16 && at.l[0] >= at.d[0] && at.l[1] <= at.d[1] && at.l[1] === Math.min(at.f[1], at.d[1], at.vw - 16) && at.l[2] >= at.f[1] - at.f[0],
    'a narrow field near the edge: its list right-aligned to it, inside the dialog and 16 px clear of the screen', 'inside ' + JSON.stringify(at));
  await shot(p, 'inside-390');
  await p.context().close();
  const q = await open(DESK, 'width:200px;box-sizing:border-box;font-size:14px;padding:8px 10px');
  await q.evaluate(() => { document.getElementById('ffbox').style.left = '400px'; });
  await q.focus('#ff');
  await listed(q, 'Desktop');
  const room = await q.evaluate(() => { const l = document.querySelector('.of-list').getBoundingClientRect(), f = document.getElementById('ff').getBoundingClientRect(); return { lw: Math.round(l.width), lr: Math.round(l.right), fr: Math.round(f.right) }; });
  ok(room.lw === 280 && room.lr === room.fr, 'with room: the list its least width (280 px), right-aligned to its field', 'room ' + JSON.stringify(room));
  await q.context().close();
}

// The list's text follows its field (13 px on a board, 14 in a dialog).
{
  const p = await open(DESK, 'width:100%;box-sizing:border-box;font-size:13px;padding:6px 8px');
  await p.focus('#ff');
  await listed(p, 'Desktop');
  const fs = await p.evaluate(() => getComputedStyle(document.querySelector('.of-row')).fontSize);
  const h = await p.evaluate(() => Math.round(document.querySelector('.of-row').getBoundingClientRect().height));
  ok(fs === '13px' && h === 32, 'the list’s text is its field’s size (13 px here), rows 32 px with a fine pointer', 'font ' + fs + ' row ' + h);
  await p.context().close();
}

// A finger: rows 44 px, the field 16 px (no zoom), a tap picks, a tap on a
// chevron goes in; near the keyboard the list opens over the field.
{
  const p = await open({ ...devices['iPad Mini'], viewport: { width: 820, height: 1180 } });
  await p.tap('#ff');
  await listed(p, 'Desktop');
  const t = await p.evaluate(() => ({ row: Math.round(document.querySelector('.of-row').getBoundingClientRect().height), field: getComputedStyle(document.getElementById('ff')).fontSize }));
  ok(t.row === 44 && t.field === '16px', 'a finger: rows 44 px, the field’s text 16 px', 'touch ' + JSON.stringify(t));
  await p.locator('.of-row').filter({ hasText: /^Desktop$/ }).locator('.of-walk').tap();
  await listed(p, 'Jobs-old');
  const inside = await view(p);
  await p.locator('.of-row').filter({ hasText: /^Jobs-old$/ }).tap();
  const v = await view(p);
  ok(inside.value === '~/Desktop/' && inside.open && v.value === '~/Desktop/Jobs-old' && !v.open,
    'a tap on a chevron goes in, the list kept; a tap on a row picks it and closes the list', 'tap ' + JSON.stringify({ inside, v }));
  await p.evaluate(() => { const box = document.getElementById('ffbox'); box.style.top = 'auto'; box.style.bottom = '20px'; });
  await p.tap('#ff');
  await settle(p, () => !document.querySelector('.of-list').hidden);
  ok((await view(p)).up, 'near the screen’s edge (a keyboard up): the list opens over the field', 'up ' + JSON.stringify(await view(p)) + ' ' + JSON.stringify(await p.evaluate(() => { const r = document.getElementById('ff').getBoundingClientRect(), vv = window.visualViewport; return { top: r.top, bottom: r.bottom, vvTop: vv && vv.offsetTop, vvH: vv && vv.height, ih: innerHeight, mh: document.querySelector('.of-list').style.maxHeight }; })));
  await shot(p, 'tablet-up');
  ok(!p.errs.length, 'no page errors (touch)', p.errs.join(' | '));
  await p.context().close();
}

// SHOTS: the pictures a sign-off asks for. The typed state at a phone, a
// tablet (a finger) and a desktop; each state once on a desktop; and a short
// recording: typed, Down, Tab into a folder, Enter to pick, nothing sent.
if (SHOTS) {
  const typedAt = async (name, ctx) => {
    const p = await open(ctx);
    await p.evaluate(() => { const box = document.getElementById('ffbox'); box.style.left = '16px'; box.style.right = '16px'; box.style.width = 'auto'; box.style.maxWidth = '520px'; });
    if (ctx.hasTouch) await p.tap('#ff'); else await p.focus('#ff');
    await p.keyboard.type('~/Desktop/Jo', { delay: 10 });
    await listed(p, 'Jobs-old');
    await shot(p, 'typed-' + name);
    await p.context().close();
  };
  await typedAt('390', { ...devices['iPhone 13'], viewport: { width: 390, height: 844 } });
  await typedAt('820', { ...devices['iPad Mini'], viewport: { width: 820, height: 1180 } });
  await typedAt('1280', DESK);
  const state = async (name, typed, wait, before, after) => {
    const p = await open(DESK);
    if (before) await p.evaluate(before);
    await p.focus('#ff');
    if (typed) await p.keyboard.type(typed, { delay: 10 });
    if (wait) await listed(p, wait);
    await p.waitForTimeout(400);
    if (after) { await p.evaluate(after); await p.waitForTimeout(150); }
    await shot(p, 'state-' + name);
    await p.context().close();
  };
  await state('empty', '', 'Desktop');
  await state('walked', '~/Desktop/', 'notes');
  await state('nothing-inside', '~/Desktop/JobSearch/', 'No folders inside ~/Desktop/JobSearch');
  await state('loading', '~/work/', null, () => { DELAY['~/work/'] = 5000; });
  await state('cant-open', '~/locked/', 'Can’t open ~/locked on this machine');
  await state('offline', '~/work/c', 'Can’t list folders on box1 right now. You can type the path.', () => { OFFLINE.add('~/work/c'); });
  await state('cap', '~/big/', 'Showing 50. Type more of the name to narrow it.');
  await state('cap-bottom', '~/big/', 'Showing 50. Type more of the name to narrow it.', null, () => { const l = document.querySelector('.of-list'); l.scrollTop = l.scrollHeight; });
  await state('long-path', '', 'Desktop', () => { document.getElementById('ffbox').style.width = '320px'; });
  {
    const p = await open(DESK);
    await p.focus('#ff'); await p.keyboard.type('~/Desktop/', { delay: 10 }); await listed(p, 'notes');
    await p.keyboard.press('ArrowDown'); await p.keyboard.press('ArrowDown'); await p.keyboard.press('ArrowDown'); await p.keyboard.press('ArrowDown');
    await shot(p, 'state-keyboard-marked');
    await p.context().close();
  }
  {
    const p = await open({ ...DESK, recordVideo: { dir: '/out/video', size: { width: 1280, height: 520 } } });
    await p.waitForTimeout(500);
    await p.focus('#ff');
    await p.keyboard.type('~/Desktop/Jo', { delay: 140 });
    await listed(p, 'Jobs-old'); await p.waitForTimeout(600);
    await p.keyboard.press('ArrowDown'); await p.waitForTimeout(600);
    await p.keyboard.press('Tab'); await listed(p, 'No folders inside ~/Desktop/Jobs-old'); await p.waitForTimeout(900);
    await shot(p, 'still-1-walked-in');
    await p.keyboard.press('ArrowDown'); await p.waitForTimeout(600);
    await shot(p, 'still-2-use-marked');
    await p.keyboard.press('Enter'); await p.waitForTimeout(1200);
    await shot(p, 'still-3-picked');
    const rec = await p.evaluate(() => ({ sent: SUBMITS, value: document.getElementById('ff').value }));
    ok(rec.sent === 0 && rec.value === '~/Desktop/Jobs-old', 'the recording: Enter picked the folder walked into, and nothing was sent', 'the recording ' + JSON.stringify(rec));
    await p.context().close();
  }
}

await b.close(); srv.close();
if (fails.length) { console.log(fails.length + ' failed'); process.exit(1); }
console.log('folder field: all passed');
