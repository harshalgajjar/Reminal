// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package cloudflare

import (
	"strings"
	"testing"
)

// The page and its vendored files through the Worker's real fetch
// (src/index.ts to src/precompressed.ts), from stand-in assets that serve
// as the platform does: a file at its path, "/" as index.html, each path's
// rule's headers (_headers: no-store, no-transform everywhere; no-cache under
// /vendor/), an ETag, and a 304 for it. The build's .br and .gz are made here
// from the same bytes. The script checks every answer itself and says
// "precompressed: ok" last.
const precompressedScript = `
import worker from "SRC/index.ts";
import assert from "node:assert/strict";
import { brotliCompressSync, gzipSync, brotliDecompressSync, gunzipSync } from "node:zlib";
import { createHash } from "node:crypto";

const enc = new TextEncoder();
const page = Buffer.from("<!doctype html><title>reminal</title>" + "<script src=\"/assets/app.0123456789abcdef.js\" integrity=\"sha384-x\"></script>".repeat(200));
const xterm = Buffer.from("/* xterm 5.5.0 */" + "var a=1;".repeat(500));
const rist = Buffer.from("/* ristretto */" + "var b=2;".repeat(500));
const font = Buffer.from([0x77, 0x4f, 0x46, 0x32, 1, 2, 3]);
const app = Buffer.from("console.log(1)");
const files = {
  "/index.html": [page, "text/html"],
  "/vendor/xterm-5.5.0.min.js": [xterm, "text/javascript"],
  "/vendor/ristretto255.js": [rist, "text/javascript"],
  "/vendor/geist-1.3.1-sans-variable.woff2": [font, "font/woff2"],
  "/assets/app.0123456789abcdef.js": [app, "text/javascript"],
};
for (const p of ["/index.html", "/vendor/xterm-5.5.0.min.js", "/vendor/ristretto255.js"]) {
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
    if (u.pathname === "/index.html") return new Response(null, { status: 307, headers: { location: "/" } });
    const f = files[u.pathname === "/" ? "/index.html" : u.pathname];
    if (!f) return new Response("not found", { status: 404 });
    const headers = { "content-type": f[1], "content-length": String(f[0].length), "cache-control": rule(u.pathname), etag: tagOf(f[0]),
      "content-security-policy": CSP, "x-frame-options": "DENY" };
    if (req.headers.get("if-none-match") === headers.etag) return new Response(null, { status: 304, headers: { etag: headers.etag } });
    return new Response(req.method === "HEAD" ? null : f[0], { status: 200, headers });
  },
};
const env = { ASSETS: assets };
async function ask(path, headers = {}, init = {}) {
  asked = [];
  const req = new Request("https://live.reminal.app" + path, { headers, method: init.method || "GET" });
  if (init.cf) Object.defineProperty(req, "cf", { value: init.cf });
  const r = await worker.fetch(req, env, { waitUntil() {}, passThroughOnException() {} });
  return { r, body: Buffer.from(await r.arrayBuffer()) };
}
const E = tagOf(page);
const variant = (t, c) => t.replace(/"$/, "-" + c + '"');

// The page, in brotli: its exact bytes once decoded, its rule's headers but
// no-cache in place of no-store, no-transform kept, an ETag of its own.
{
  const { r, body } = await ask("/", { "accept-encoding": "gzip, deflate, br, zstd" });
  assert.equal(r.status, 200);
  assert.equal(r.headers.get("content-encoding"), "br");
  assert.ok(brotliDecompressSync(body).equals(page), "the br body is the page");
  assert.ok(body.length < page.length / 4, "the br body is smaller");
  assert.equal(r.headers.get("content-length"), String(files["/index.html.br"][0].length));
  assert.equal(r.headers.get("cache-control"), "no-cache, no-transform");
  assert.match(r.headers.get("vary") || "", /accept-encoding/i);
  assert.equal(r.headers.get("etag"), variant(E, "br"));
  assert.equal(r.headers.get("content-type"), "text/html");
  assert.equal(r.headers.get("content-security-policy"), CSP);
  assert.equal(r.headers.get("x-frame-options"), "DENY");
}
// gzip where brotli is not taken; and what the browser said is what counts
// (request.cf.clientAcceptEncoding), not what the edge put in the header.
for (const [hdr, cf] of [[{ "accept-encoding": "gzip" }, null], [{ "accept-encoding": "br;q=0, gzip;q=0.5" }, null], [{ "accept-encoding": "gzip, br" }, { clientAcceptEncoding: "gzip, deflate" }]]) {
  const { r, body } = await ask("/", hdr, { cf });
  assert.equal(r.headers.get("content-encoding"), "gzip", JSON.stringify(hdr));
  assert.ok(gunzipSync(body).equals(page));
  assert.equal(r.headers.get("etag"), variant(E, "gzip"));
  assert.equal(r.headers.get("cache-control"), "no-cache, no-transform");
  assert.match(r.headers.get("vary") || "", /accept-encoding/i);
}
// As it is where neither is taken.
for (const ae of [undefined, "identity", "br;q=0, gzip;q=0", "deflate"]) {
  const { r, body } = await ask("/", ae === undefined ? {} : { "accept-encoding": ae });
  assert.equal(r.headers.get("content-encoding"), null, String(ae));
  assert.ok(body.equals(page));
  assert.equal(r.headers.get("etag"), E);
  assert.equal(r.headers.get("cache-control"), "no-cache, no-transform");
  assert.match(r.headers.get("vary") || "", /accept-encoding/i);
}
// Unchanged: 304, nothing sent; changed (another build's tag, or another
// encoding's): the page.
{
  const { r, body } = await ask("/", { "accept-encoding": "br", "if-none-match": variant(E, "br") });
  assert.equal(r.status, 304);
  assert.equal(body.length, 0);
  assert.equal(r.headers.get("etag"), variant(E, "br"));
  assert.equal(r.headers.get("cache-control"), "no-cache, no-transform");
  assert.match(r.headers.get("vary") || "", /accept-encoding/i);
  assert.equal(r.headers.get("content-encoding"), null);
  const w = await ask("/", { "accept-encoding": "br", "if-none-match": "W/" + variant(E, "br") });
  assert.equal(w.r.status, 304, "weakly compared");
  const id = await ask("/", { "if-none-match": E });
  assert.equal(id.r.status, 304);
  for (const inm of ['"0000"', variant(E, "gzip")]) {
    const s = await ask("/", { "accept-encoding": "br", "if-none-match": inm });
    assert.equal(s.r.status, 200, inm);
    assert.ok(brotliDecompressSync(s.body).equals(page));
  }
}
// HEAD: the headers alone.
{
  const { r, body } = await ask("/", { "accept-encoding": "br" }, { method: "HEAD" });
  assert.equal(r.status, 200);
  assert.equal(body.length, 0);
  assert.equal(r.headers.get("content-encoding"), "br");
  assert.equal(r.headers.get("etag"), variant(E, "br"));
}
// A build without the compressed files (an older one): the page as it is.
{
  const br = files["/index.html.br"], gz = files["/index.html.gz"];
  delete files["/index.html.br"]; delete files["/index.html.gz"];
  const { r, body } = await ask("/", { "accept-encoding": "br, gzip" });
  files["/index.html.br"] = br; files["/index.html.gz"] = gz;
  assert.equal(r.status, 200);
  assert.equal(r.headers.get("content-encoding"), null);
  assert.ok(body.equals(page));
  assert.equal(r.headers.get("etag"), E);
}
// A versioned library: kept a year, immutable, compressed.
{
  const { r, body } = await ask("/vendor/xterm-5.5.0.min.js", { "accept-encoding": "br, gzip" });
  assert.equal(r.status, 200);
  assert.equal(r.headers.get("cache-control"), "public, max-age=31536000, immutable");
  assert.equal(r.headers.get("content-encoding"), "br");
  assert.ok(brotliDecompressSync(body).equals(xterm));
  assert.equal(r.headers.get("content-type"), "text/javascript");
  assert.equal(r.headers.get("etag"), variant(tagOf(xterm), "br"));
  const g = await ask("/vendor/xterm-5.5.0.min.js", { "accept-encoding": "gzip" });
  assert.ok(gunzipSync(g.body).equals(xterm));
}
// One whose name carries no version: revalidated, as its rule says; compressed.
{
  const { r, body } = await ask("/vendor/ristretto255.js", { "accept-encoding": "br" });
  assert.equal(r.headers.get("cache-control"), "no-cache");
  assert.equal(r.headers.get("content-encoding"), "br");
  assert.ok(brotliDecompressSync(body).equals(rist));
}
// A font: compressed already, sent as it is, kept a year (versioned).
{
  const { r, body } = await ask("/vendor/geist-1.3.1-sans-variable.woff2", { "accept-encoding": "br, gzip" });
  assert.equal(r.headers.get("content-encoding"), null);
  assert.equal(r.headers.get("cache-control"), "public, max-age=31536000, immutable");
  assert.equal(r.headers.get("vary"), null);
  assert.ok(body.equals(font));
  assert.deepEqual(asked, ["GET /vendor/geist-1.3.1-sans-variable.woff2"]);
}
// The page's scripts (/assets/) and everything else: as the assets serve them.
{
  const { r, body } = await ask("/assets/app.0123456789abcdef.js", { "accept-encoding": "br" });
  assert.equal(r.headers.get("cache-control"), "public, max-age=31536000, immutable");
  assert.equal(r.headers.get("content-encoding"), null);
  assert.equal(r.headers.get("vary"), null);
  assert.ok(body.equals(app));
  assert.deepEqual(asked, ["GET /assets/app.0123456789abcdef.js"]);
  const m = await ask("/vendor/missing.js", { "accept-encoding": "br" });
  assert.equal(m.r.status, 404);
  const rg = await ask("/", { "accept-encoding": "br", range: "bytes=0-9" });
  assert.equal(rg.r.headers.get("content-encoding"), null);
  assert.ok(rg.body.equals(page));
}
console.log("precompressed: ok");
`

// The page is sent compressed (brotli, else gzip, else as it is) with no
// change to its bytes, kept by the browser and revalidated (an ETag per
// encoding, a 304 when unchanged), its rule's no-transform kept; versioned
// vendored files are kept a year; nothing else changes.
func TestThePageIsSentCompressedAndRevalidated(t *testing.T) {
	out := runWorkerTS(t, precompressedScript)
	if !strings.Contains(out, "precompressed: ok") {
		t.Fatalf("the script did not finish:\n%s", out)
	}
}
