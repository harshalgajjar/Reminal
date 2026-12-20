// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// browser_navigate and browser_tabs_create on a site that is down (its
// address not found, the connection refused or timed out): the browser shows
// its own error page and says the tab loaded, so the agent was told the page
// opened, and a workflow went on to its next step and stopped there with
// "it wasn't on the page". The browser's failure of the tab's own page is
// watched for (extensions/chrome/load.js) and said in place of the page; a
// page the site answered, even with a 404 or a 500, did load.
//   node --test scripts/ext-load.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { watchLoad, didNotLoad, errorPageSays, ERROR_PAGE_SAYS } from '../extensions/chrome/load.js';

// fakeNav: chrome.webNavigation's two events, fired by the test as the
// browser would.
function fakeNav() {
  const ev = () => { const ls = new Set(); return { ls, addListener: (f) => ls.add(f), removeListener: (f) => ls.delete(f), fire: (d) => { for (const f of ls) f(d); } }; };
  return { onErrorOccurred: ev(), onCommitted: ev() };
}
const URL_ = 'https://down.example/jobs';

test('a site that is down: the tab\'s page did not load, and says why', () => {
  const cases = [
    ['net::ERR_NAME_NOT_RESOLVED', 'its address was not found'],
    ['net::ERR_CONNECTION_REFUSED', 'the site refused the connection'],
    ['net::ERR_CONNECTION_TIMED_OUT', 'the site took too long to answer'],
    ['net::ERR_INTERNET_DISCONNECTED', 'this computer is not connected to the internet'],
    ['net::ERR_CERT_AUTHORITY_INVALID', 'the site\'s secure connection failed'],
    ['net::ERR_HTTP_RESPONSE_CODE_FAILURE', 'the site answered with an error and no page'],
    ['net::ERR_SOMETHING_NEW', ''],
  ];
  for (const [error, plain] of cases) {
    const nav = fakeNav();
    const w = watchLoad(nav);
    nav.onErrorOccurred.fire({ tabId: 7, frameId: 0, url: URL_, error });
    const said = w.failure(7, URL_, false);
    assert.ok(said && said.startsWith('The page did not load ('), `${error}: ${said}`);
    assert.ok(said.includes(error) && said.includes(URL_), said);
    if (plain) assert.ok(said.includes(plain), `${error}: ${said}`);
    w.stop();
  }
});

test('a page that loaded, even an error page of the site\'s own (404, 500), is no failure', () => {
  const nav = fakeNav();
  const w = watchLoad(nav);
  nav.onCommitted.fire({ tabId: 7, frameId: 0, url: URL_ });
  assert.equal(w.failure(7, URL_, false), null);
  // Nothing heard at all (a page from the back-forward cache, a fragment): loaded.
  assert.equal(w.failure(8, URL_, false), null);
});

test('only the tab\'s own page counts: a frame in it, another tab, a navigation given up', () => {
  const nav = fakeNav();
  const w = watchLoad(nav);
  nav.onErrorOccurred.fire({ tabId: 7, frameId: 3, url: 'https://ads.example/', error: 'net::ERR_NAME_NOT_RESOLVED' });
  nav.onErrorOccurred.fire({ tabId: 9, frameId: 0, url: 'https://other.example/', error: 'net::ERR_CONNECTION_REFUSED' });
  // Replaced by another navigation, or a download: the tab shows what it showed.
  nav.onErrorOccurred.fire({ tabId: 7, frameId: 0, url: URL_, error: 'net::ERR_ABORTED' });
  assert.equal(w.failure(7, URL_, false), null);
  assert.ok(w.failure(9, 'https://other.example/', false));
});

test('a page that showed and then went to one that failed (a redirect of its own) did not load; a failure then a page shown did', () => {
  let nav = fakeNav(), w = watchLoad(nav);
  nav.onCommitted.fire({ tabId: 7, frameId: 0, url: URL_ });
  nav.onErrorOccurred.fire({ tabId: 7, frameId: 0, url: 'https://gone.example/', error: 'net::ERR_NAME_NOT_RESOLVED' });
  assert.match(w.failure(7, URL_, false), /gone\.example/);
  nav = fakeNav(); w = watchLoad(nav);
  nav.onErrorOccurred.fire({ tabId: 7, frameId: 0, url: URL_, error: 'net::ERR_CONNECTION_RESET' });
  nav.onCommitted.fire({ tabId: 7, frameId: 0, url: URL_ });
  assert.equal(w.failure(7, URL_, false), null);
});

test('the wait ended with nothing of the page shown: it did not load; with the page shown, a slow one did', () => {
  const nav = fakeNav();
  const w = watchLoad(nav);
  assert.equal(w.failure(7, URL_, true), `The page did not load (the site took too long to answer): ${URL_}. The site may be down, or the address wrong.`);
  nav.onCommitted.fire({ tabId: 7, frameId: 0, url: URL_ });
  assert.equal(w.failure(7, URL_, true), null);
  // A download (the navigation given up, the tab where it was): no failure.
  nav.onErrorOccurred.fire({ tabId: 8, frameId: 0, url: URL_, error: 'net::ERR_ABORTED' });
  assert.equal(w.failure(8, URL_, true), null);
});

test('stop leaves the browser\'s events; a browser without them never says a page failed', () => {
  const nav = fakeNav();
  const w = watchLoad(nav);
  assert.equal(nav.onErrorOccurred.ls.size + nav.onCommitted.ls.size, 2);
  w.stop();
  assert.equal(nav.onErrorOccurred.ls.size + nav.onCommitted.ls.size, 0);
  const none = watchLoad(undefined);
  assert.equal(none.failure(7, URL_, true), null);
  none.stop();
});

test('the words, as the agent reads them', () => {
  assert.equal(didNotLoad(URL_, 'net::ERR_NAME_NOT_RESOLVED'), `The page did not load (its address was not found, net::ERR_NAME_NOT_RESOLVED): ${URL_}. The site may be down, or the address wrong.`);
});

// A step on a tab its site's error page shows in (the site went down after
// the page opened, or a step before this fix opened it): the browser's own
// error, seen in a real run ("error: Frame with ID 0 is showing error
// page", then "stopped at: fill textbox Job name"), is said as a page that
// did not load. Any other error, a frame inside the page's among them, as it was.
test('a step on the browser\'s error page: the page did not load', () => {
  assert.equal(errorPageSays('Frame with ID 0 is showing error page'), ERROR_PAGE_SAYS);
  assert.match(ERROR_PAGE_SAYS, /^The page did not load: /);
  for (const other of ['Frame with ID 4 is showing error page', 'Nothing on the page matches "Job name".', 'Tab 3 is not in this session\'s tab group.']) assert.equal(errorPageSays(other), other);
});

// The extension uses it: the permission for the browser's navigation
// events, and navigate and tabs_create watching from before the page starts
// to load.
test('the extension watches each page it opens', () => {
  const dir = new URL('../extensions/chrome/', import.meta.url);
  const manifest = JSON.parse(fs.readFileSync(new URL('manifest.json', dir), 'utf8'));
  assert.ok(manifest.permissions.includes('webNavigation'), 'webNavigation permission');
  const bg = fs.readFileSync(new URL('background.js', dir), 'utf8');
  assert.match(bg, /import \{ watchLoad, errorPageSays \} from '\.\/load\.js';/);
  assert.match(bg, /ok: false, error: errorPageSays\(/, 'every tool\'s error goes through errorPageSays');
  const body = (name) => { const at = bg.indexOf(`async function ${name}(`); assert.ok(at >= 0, name); return bg.slice(at, bg.indexOf('\n}\n', at)); };
  const nav = body('navigate');
  assert.ok(nav.indexOf('watchLoad(chrome.webNavigation)') >= 0 && nav.indexOf('watchLoad(chrome.webNavigation)') < nav.indexOf('chrome.tabs.update('), 'navigate watches before it navigates');
  assert.match(nav, /if \(failed\) throw new Error\(failed\)/);
  const create = body('tabsCreate');
  assert.ok(create.indexOf('watchLoad(chrome.webNavigation)') >= 0 && create.indexOf('watchLoad(chrome.webNavigation)') < create.indexOf('openTab('), 'tabs_create watches before it opens the tab');
  assert.match(create, /finally \{\n\s+if \(watch\) watch\.stop\(\);/);
  assert.match(body('openTab'), /const failed = watch\.failure\(tab\.id, href, await loaded\(tab\.id\)\);[^]*if \(failed\) throw new Error/);
});
