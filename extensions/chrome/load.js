// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Whether a page asked for loaded, apart from the browser (background.js
// gives it chrome.webNavigation). A site that is down (its address not
// found, the connection refused or timed out, this computer offline) still
// "loads" in the tab: as the browser's own error page. So the tab's status
// alone says the page loaded, and the agent, or a workflow's next step,
// went on and found nothing it looked for. The browser says such a failure
// of the tab's own page (its main frame) as it happens: that is what is
// watched. A page the site answered, even with an error of its own (404,
// 500), did load: the site is up and said something. One it answered with
// an error and nothing to show did not: the browser shows its own page.

// A navigation given up because another took its place, or because what it
// led to was a download or nothing to show (a 204), is no failure of the
// page: the tab shows what it showed.
const NOT_A_FAILURE = new Set(['net::ERR_ABORTED']);

// What each common failure means, in plain words.
const PLAIN = [
  [/^net::ERR_NAME_(NOT_RESOLVED|RESOLUTION_FAILED)$/, 'its address was not found'],
  [/^net::ERR_CONNECTION_REFUSED$/, 'the site refused the connection'],
  [/^net::ERR_(CONNECTION_)?TIMED_OUT$/, 'the site took too long to answer'],
  [/^net::ERR_INTERNET_DISCONNECTED$/, 'this computer is not connected to the internet'],
  [/^net::ERR_(ADDRESS_UNREACHABLE|CONNECTION_FAILED|NETWORK_CHANGED)$/, 'the site could not be reached'],
  [/^net::ERR_(CONNECTION_RESET|CONNECTION_CLOSED|EMPTY_RESPONSE)$/, 'the site closed the connection'],
  [/^net::ERR_(CERT_|SSL_)/, 'the site\'s secure connection failed'],
  [/^net::ERR_BLOCKED_BY_(CLIENT|ADMINISTRATOR)$/, 'the browser blocked it'],
  [/^net::ERR_UNSAFE_PORT$/, 'the browser does not open that port'],
  // An error status with nothing to show (an empty 500 or 404): the browser
  // shows its own error page, and none of the site's.
  [/^net::ERR_HTTP_RESPONSE_CODE_FAILURE$/, 'the site answered with an error and no page'],
];
const TOO_SLOW = 'the site took too long to answer';

// didNotLoad: what the agent is told of a page that did not load. why is
// the browser's error ("net::ERR_NAME_NOT_RESOLVED"), or none when nothing
// of the page came before the wait for it ended.
export function didNotLoad(url, why) {
  const code = String(why || '');
  const plain = code ? (PLAIN.find(([re]) => re.test(code)) || [])[1] : TOO_SLOW;
  const said = [plain, code].filter(Boolean).join(', ');
  return `The page did not load${said ? ` (${said})` : ''}: ${url}. The site may be down, or the address wrong.`;
}

// watchLoad: the failures and arrivals of tabs' own pages from now on, until
// stop(). Watched before the navigation starts, so none is missed; by tab,
// as a new tab's id is known only once it is made. An arrival (the page
// committed: it is the one showing) clears a failure seen before it, as the
// tab moved on; a failure after it (a client redirect that failed) is kept.
// nav is chrome.webNavigation; with none (a browser without it), nothing is
// ever said to have failed.
export function watchLoad(nav) {
  // tabId -> { failed: {url, error} | null, ended: the tab's page came, or
  // the navigation was given up and the tab shows what it showed }
  const seen = new Map();
  const of = (tabId) => { if (!seen.has(tabId)) seen.set(tabId, { failed: null, ended: false }); return seen.get(tabId); };
  const onError = (d) => {
    if (!d || d.frameId !== 0) return;
    if (NOT_A_FAILURE.has(d.error)) of(d.tabId).ended = true;
    else of(d.tabId).failed = { url: d.url, error: d.error };
  };
  const onCommitted = (d) => {
    if (!d || d.frameId !== 0) return;
    const s = of(d.tabId);
    s.ended = true;
    s.failed = null;
  };
  const on = !!(nav && nav.onErrorOccurred && nav.onCommitted);
  if (on) {
    nav.onErrorOccurred.addListener(onError);
    nav.onCommitted.addListener(onCommitted);
  }
  return {
    // failure: why the tab's page did not load (didNotLoad's words), or
    // null when it did. timedOut: the wait for the page ended before the
    // browser said it loaded; with nothing of it shown by then (and the
    // navigation not given up, as a download's is), it did not.
    failure(tabId, url, timedOut) {
      const s = seen.get(tabId);
      if (s && s.failed) return didNotLoad(s.failed.url || url, s.failed.error);
      if (on && timedOut && !(s && s.ended)) return didNotLoad(url, '');
      return null;
    },
    stop() {
      if (!on) return;
      nav.onErrorOccurred.removeListener(onError);
      nav.onCommitted.removeListener(onCommitted);
    },
  };
}

// errorPageSays: an error from a step on a tab its site's error page is
// showing in (a page that did not load, before or after the step that
// opened it), in plain words. The browser says it of a script run in such a
// tab as "Frame with ID 0 is showing error page": no element is there to
// find, click or read. Any other error is as it was.
export const ERROR_PAGE_SAYS = 'The page did not load: the tab shows the browser\'s error page (the site may be down, or the address wrong). Open the page again with browser_navigate.';
export function errorPageSays(message) {
  return /\bFrame with ID 0 is showing error page\b/.test(String(message)) ? ERROR_PAGE_SAYS : message;
}
