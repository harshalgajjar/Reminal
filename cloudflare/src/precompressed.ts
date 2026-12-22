// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The viewer's page and its vendored libraries (/vendor/), as the Worker
// serves them from its assets: compressed once, when built (a .br and a .gz
// beside each: scripts/build-viewer.mjs precompress), and sent in the
// encoding the browser takes. The page's own rule says no-transform (the
// edge must write nothing into it), which also keeps the edge from
// compressing it, so without this every visit downloaded it whole.
//
// What is sent is the built file's bytes, only encoded: the page as stamped
// and every integrity hash in it are the same (a browser checks a script's
// hash after decoding it).
//
// Kept by the browser, not fetched afresh:
//   - the page: no-cache in place of its rule's no-store (the rest of the
//     rule, no-transform where it is said, kept), so a visit asks with its
//     ETag and an unchanged page answers 304, no body;
//   - a vendored file whose name carries its version (xterm-5.5.0.min.js):
//     kept a year, immutable, a new version being a new name;
//   - any other vendored file (ristretto255.js): as its rule says (no-cache):
//     its name stays when it changes, and the page pins its hash.
// Each encoding has its own ETag (the file's, with -br or -gzip), and the
// answer varies by Accept-Encoding.

// compressed is the file whose .br and .gz the build writes, for a request's
// path: a page (/, or a folder path a caller says is a page: serveAsset's
// page) as its index.html, and the vendored scripts and stylesheets. Fonts
// and pictures are compressed already; nothing else is asked for here.
export function compressedFile(pathname: string, page = pathname === "/"): string | null {
  if (page) return pathname.endsWith("/") ? pathname + "index.html" : null;
  if (/^\/vendor\/(?:[A-Za-z0-9_-][A-Za-z0-9._-]*\/)*[A-Za-z0-9_-][A-Za-z0-9._-]*\.(?:js|css)$/.test(pathname) && !pathname.includes("..")) return pathname;
  return null;
}

// versioned: a vendored file whose name says its version (name-1.2.3.ext,
// name-1.2.3-variant.ext), so a change is a new name.
export function versioned(pathname: string): boolean {
  if (!pathname.startsWith("/vendor/")) return false;
  const base = pathname.slice(pathname.lastIndexOf("/") + 1);
  return /-\d+\.\d+\.\d+[.-]/.test(base);
}

export const KEPT = "public, max-age=31536000, immutable";
const FRESHNESS = /^(?:no-store|no-cache|public|private|immutable|must-revalidate|(?:s-)?max-age=.*)$/i;

// cacheControl is how long the answer for pathname is kept, from what its
// rule (_headers) said: the rule's other directives are kept as they are.
export function cacheControl(pathname: string, rule: string | null, page = pathname === "/"): string | null {
  const fresh = page ? "no-cache" : versioned(pathname) ? KEPT : null;
  if (!fresh) return rule;
  const rest = (rule ?? "").split(",").map((d) => d.trim()).filter((d) => d && !FRESHNESS.test(d));
  return [fresh, ...rest].join(", ");
}

// accepted is the encodings the browser takes that a file is kept in, best
// first. Its own Accept-Encoding is request.cf.clientAcceptEncoding: the
// edge may put another in the header it hands the Worker.
const SUFFIX: Record<string, string> = { br: ".br", gzip: ".gz" };
// acceptEncoding is that Accept-Encoding, as the browser said it.
export function acceptEncoding(request: Request): string {
  const said = (request as { cf?: { clientAcceptEncoding?: unknown } }).cf?.clientAcceptEncoding;
  return typeof said === "string" ? said : request.headers.get("accept-encoding") ?? "";
}
export function accepted(request: Request): string[] {
  const header = acceptEncoding(request);
  const q = new Map<string, number>();
  for (const part of header.split(",")) {
    const [coding, ...params] = part.trim().toLowerCase().split(";");
    if (!coding) continue;
    let v = 1;
    for (const p of params) {
      const m = /^\s*q\s*=\s*([0-9.]+)\s*$/.exec(p);
      if (m) v = Number(m[1]);
    }
    q.set(coding.trim(), Number.isFinite(v) ? v : 0);
  }
  const takes = (c: string) => (q.get(c) ?? q.get("*") ?? 0) > 0;
  return ["br", "gzip"].filter(takes);
}

// variantTag is the ETag of one encoding of the file whose ETag is tag.
function variantTag(tag: string, coding: string): string {
  return coding ? tag.replace(/"$/, `-${coding}"`) : tag;
}

// matches: If-None-Match names tag (weakly compared, as RFC 9110 has it).
function matches(ifNoneMatch: string | null, tag: string): boolean {
  if (!ifNoneMatch) return false;
  const bare = (t: string) => t.trim().replace(/^W\//, "");
  return ifNoneMatch.split(",").some((t) => t.trim() === "*" || bare(t) === bare(tag));
}

// AssetOptions are a caller's own, for serveAsset:
//   - page: the request's path is a page (a folder path, its index.html
//     built beside it), sent as the viewer's page (/) is;
//   - own: sets the caller's own headers in place of the assets' rule's, on
//     every answer, before how long it is kept, its encoding and its ETag
//     are worked out.
export interface AssetOptions {
  page?: boolean;
  own?: (h: Headers) => void;
}

// serveAsset answers a request for the Worker's assets: the page and the
// vendored files as above, everything else as the assets serve it.
export async function serveAsset(request: Request, assets: Fetcher, opts: AssetOptions = {}): Promise<Response> {
  const url = new URL(request.url);
  const read = request.method === "GET" || request.method === "HEAD";
  const page = opts.page ?? url.pathname === "/";
  const own = opts.own;
  const asIs = async (): Promise<Response> => {
    const r = await assets.fetch(request);
    if (!own) return r;
    const out = new Response(r.body, r);
    own(out.headers);
    return out;
  };
  if (!read || request.headers.has("range") || !(page || url.pathname.startsWith("/vendor/"))) return asIs();
  const method = request.method;
  const file = compressedFile(url.pathname, page);
  const codings = file ? accepted(request) : [];
  // The file as the assets serve it, unasked-if-changed: its headers (its
  // rule's, its type, its ETag), and its body where it is sent as it is.
  const base = await assets.fetch(new Request(url.toString(), { method: codings.length ? "HEAD" : method }));
  if (base.status !== 200) {
    await base.body?.cancel();
    return asIs();
  }
  let body: Response = base, coding = "";
  for (const c of codings) {
    const r = await assets.fetch(new Request(new URL(file + SUFFIX[c], url).toString(), { method }));
    if (r.status === 200) {
      body = r;
      coding = c;
      break;
    }
    await r.body?.cancel();
  }
  if (codings.length && !coding) body = await assets.fetch(new Request(url.toString(), { method }));
  const h = new Headers(base.headers);
  own?.(h);
  h.delete("content-encoding");
  h.delete("content-length");
  const cc = cacheControl(url.pathname, h.get("cache-control"), page);
  if (cc) h.set("cache-control", cc);
  if (file) h.append("vary", "Accept-Encoding");
  const tag = base.headers.get("etag");
  if (tag) h.set("etag", variantTag(tag, coding));
  else h.delete("etag");
  if (tag && matches(request.headers.get("if-none-match"), variantTag(tag, coding))) {
    await body.body?.cancel();
    h.delete("content-type");
    return new Response(null, { status: 304, headers: h });
  }
  if (coding) h.set("content-encoding", coding);
  const length = body.headers.get("content-length");
  if (length) h.set("content-length", length);
  return new Response(method === "HEAD" ? null : body.body, { status: 200, headers: h, encodeBody: coding ? "manual" : "automatic" });
}
