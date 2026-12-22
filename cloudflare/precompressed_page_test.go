// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package cloudflare

import (
	"strings"
	"testing"
)

// serveAsset (src/precompressed.ts) asked by a caller of its own: a page at
// a path of its own (page: its built index.html beside it, sent as the
// viewer's page is), and the caller's own headers (own) in place of the
// assets' rule's, on every answer. From stand-in assets that serve as the
// platform does (precompressed_test.go's). The script checks every answer
// itself and says "precompressed page: ok" last.
const precompressedPageScript = `
import { serveAsset, acceptEncoding } from "SRC/precompressed.ts";
import assert from "node:assert/strict";
import { brotliCompressSync, gzipSync, brotliDecompressSync, gunzipSync } from "node:zlib";
import { createHash } from "node:crypto";

const page = Buffer.from("<!doctype html><title>a page</title>" + "<p>words</p>".repeat(400));
const lib = Buffer.from("/* lib 1.0.0 */" + "var a=1;".repeat(500));
const js = Buffer.from("console.log(1)");
const files = {
  "/docs/index.html": [page, "text/html"],
  "/vendor/lib-1.0.0.min.js": [lib, "text/javascript"],
  "/assets/app.0123456789abcdef.js": [js, "text/javascript"],
};
for (const p of ["/docs/index.html", "/vendor/lib-1.0.0.min.js"]) {
  files[p + ".br"] = [brotliCompressSync(files[p][0]), "application/octet-stream"];
  files[p + ".gz"] = [gzipSync(files[p][0]), "application/gzip"];
}
const CSP = "default-src 'none'; script-src 'self'";
const rule = (p) => p.startsWith("/assets/") ? "public, max-age=31536000, immutable" : p.startsWith("/vendor/") ? "no-cache" : "no-store, no-transform";
const tagOf = (b) => '"' + createHash("md5").update(b).digest("hex") + '"';
let asked = [];
const assets = {
  async fetch(req) {
    const u = new URL(req.url);
    asked.push(req.method + " " + u.pathname);
    if (u.pathname.endsWith("/index.html")) return new Response(null, { status: 307, headers: { location: u.pathname.slice(0, -10) } });
    const f = files[u.pathname.endsWith("/") ? u.pathname + "index.html" : u.pathname];
    if (!f) return new Response("not found", { status: 404, headers: { "content-security-policy": CSP } });
    const headers = { "content-type": f[1], "content-length": String(f[0].length), "cache-control": rule(u.pathname), etag: tagOf(f[0]),
      "content-security-policy": CSP, "x-frame-options": "DENY" };
    if (req.headers.get("if-none-match") === headers.etag) return new Response(null, { status: 304, headers: { etag: headers.etag } });
    return new Response(req.method === "HEAD" ? null : f[0], { status: 200, headers });
  },
};
async function ask(path, headers = {}, opts, method = "GET") {
  asked = [];
  const r = await serveAsset(new Request("https://example.test" + path, { headers, method }), assets, opts);
  return { r, body: Buffer.from(await r.arrayBuffer()) };
}
const E = tagOf(page);
const variant = (t, c) => t.replace(/"$/, "-" + c + '"');
const all = (r) => Object.fromEntries([...r.headers].map(([k, v]) => [k.toLowerCase(), v]));

// A page at a path of its own: as the viewer's page is (compressed, no-cache
// in place of no-store, no-transform kept, an ETag per encoding, 304).
{
  const { r, body } = await ask("/docs/", { "accept-encoding": "br, gzip" }, { page: true });
  assert.equal(r.status, 200);
  assert.equal(r.headers.get("content-encoding"), "br");
  assert.ok(brotliDecompressSync(body).equals(page));
  assert.equal(r.headers.get("cache-control"), "no-cache, no-transform");
  assert.match(r.headers.get("vary") || "", /accept-encoding/i);
  assert.equal(r.headers.get("etag"), variant(E, "br"));
  assert.equal(r.headers.get("content-security-policy"), CSP);
  assert.deepEqual(asked, ["HEAD /docs/", "GET /docs/index.html.br"]);
  const g = await ask("/docs/", { "accept-encoding": "gzip" }, { page: true });
  assert.ok(gunzipSync(g.body).equals(page));
  assert.equal(g.r.headers.get("etag"), variant(E, "gzip"));
  const id = await ask("/docs/", {}, { page: true });
  assert.equal(id.r.headers.get("content-encoding"), null);
  assert.ok(id.body.equals(page));
  assert.equal(id.r.headers.get("etag"), E);
  const n = await ask("/docs/", { "accept-encoding": "br", "if-none-match": variant(E, "br") }, { page: true });
  assert.equal(n.r.status, 304);
  assert.equal(n.body.length, 0);
}
// Not said to be a page: as the assets serve it, as before.
{
  const { r, body } = await ask("/docs/", { "accept-encoding": "br" });
  assert.equal(r.headers.get("content-encoding"), null);
  assert.equal(r.headers.get("cache-control"), "no-store, no-transform");
  assert.ok(body.equals(page));
  assert.deepEqual(asked, ["GET /docs/"]);
}
// own: the caller's headers in place of the rule's, on every answer; how
// long it is kept is worked out from the caller's own cache-control.
const OWN = { "content-type": "text/html; charset=utf-8", "cache-control": "no-store, no-transform", "x-own": "1" };
const replace = (h) => { for (const k of [...h.keys()]) h.delete(k); for (const [k, v] of Object.entries(OWN)) h.set(k, v); };
{
  const { r, body } = await ask("/docs/", { "accept-encoding": "br" }, { page: true, own: replace });
  assert.ok(brotliDecompressSync(body).equals(page));
  assert.deepEqual(all(r), { ...OWN, "cache-control": "no-cache, no-transform", "content-encoding": "br",
    "content-length": String(files["/docs/index.html.br"][0].length), vary: "Accept-Encoding", etag: variant(E, "br") });
  const n = await ask("/docs/", { "accept-encoding": "br", "if-none-match": variant(E, "br") }, { page: true, own: replace });
  assert.equal(n.r.status, 304);
  const want = { ...OWN, "cache-control": "no-cache, no-transform", vary: "Accept-Encoding", etag: variant(E, "br") };
  delete want["content-type"];
  assert.deepEqual(all(n.r), want);
}
const mark = (h) => h.set("x-own", "1");
{
  // A versioned library: kept a year, compressed, and the caller's header.
  const { r, body } = await ask("/vendor/lib-1.0.0.min.js", { "accept-encoding": "br" }, { own: mark });
  assert.equal(r.headers.get("x-own"), "1");
  assert.equal(r.headers.get("cache-control"), "public, max-age=31536000, immutable");
  assert.ok(brotliDecompressSync(body).equals(lib));
  // What is sent as the assets serve it, and what they do not have: the same, with the caller's header.
  const a = await ask("/assets/app.0123456789abcdef.js", { "accept-encoding": "br" }, { own: mark });
  assert.equal(a.r.headers.get("x-own"), "1");
  assert.equal(a.r.headers.get("cache-control"), "public, max-age=31536000, immutable");
  assert.equal(a.r.headers.get("content-encoding"), null);
  assert.ok(a.body.equals(js));
  const m = await ask("/vendor/missing.js", { "accept-encoding": "br" }, { own: mark });
  assert.equal(m.r.status, 404);
  assert.equal(m.r.headers.get("x-own"), "1");
  const p = await ask("/docs/", {}, { own: mark }, "POST");
  assert.equal(p.r.headers.get("x-own"), "1");
}
// acceptEncoding: what the browser said (request.cf) over the header.
{
  const said = new Request("https://example.test/", { headers: { "accept-encoding": "br, gzip" } });
  assert.equal(acceptEncoding(said), "br, gzip");
  Object.defineProperty(said, "cf", { value: { clientAcceptEncoding: "gzip" } });
  assert.equal(acceptEncoding(said), "gzip");
  assert.equal(acceptEncoding(new Request("https://example.test/")), "");
}
console.log("precompressed page: ok");
`

// A caller's page at a path of its own is sent as the viewer's page is
// (compressed, revalidated), and a caller's own headers replace the
// assets' rule's on every answer, how long it is kept worked out from them.
func TestACallersPageAndHeadersAreSentCompressed(t *testing.T) {
	out := runWorkerTS(t, precompressedPageScript)
	if !strings.Contains(out, "precompressed page: ok") {
		t.Fatalf("the script did not finish:\n%s", out)
	}
}
