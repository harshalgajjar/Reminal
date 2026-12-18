// A stand-in for pi, so the extension can be exercised against a real reminal
// without starting pi or spending a model call. Two halves, matching the
// extension's two jobs: the tools it offers pi, and the attention state it
// reports back to reminal.
//
// Run: REMINAL_BIN=/path/to/reminal node --experimental-strip-types test/harness.ts
// (or any TypeScript runner; it needs nothing but node's own modules).

import assert from "node:assert/strict";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import reminalExtension from "../index.ts";
import { McpClient } from "../mcp.ts";

type Handler = (event: unknown, ctx: unknown) => unknown;

type Tool = { name: string; label: string; description: string; parameters: unknown; execute: Function };

/**
 * One fake pi: collects what the extension subscribes to and registers.
 *
 * `others` are extensions pi loaded before reminal's (pi-browser-harness, say):
 * what they register is pi's already, kept apart in `foreign`, and reminal's
 * extension must never register over one of them (`clobbered`).
 */
function fakePi(others: Array<(pi: ExtensionAPI) => void> = []) {
	const handlers = new Map<string, Handler[]>();
	const tools = new Map<string, Tool>();
	const foreign = new Map<string, Tool>();
	const clobbered: string[] = [];
	const notices: string[] = [];
	const ctx = { ui: { notify: (m: string) => notices.push(m) } };
	// pi activates a newly registered tool, and an extension may narrow the set.
	let active = [...BUILT_INS];
	const pi = {
		on(event: string, handler: Handler) {
			handlers.set(event, [...(handlers.get(event) ?? []), handler]);
		},
		registerTool(tool: any) {
			if (tool.fromOtherExtension) {
				foreign.set(tool.name, tool);
				if (!active.includes(tool.name)) active.push(tool.name);
				return;
			}
			if (foreign.has(tool.name) || BUILT_INS.includes(tool.name)) clobbered.push(tool.name);
			// pi activates a tool when it FIRST enters the registry, not on any
			// later registration of the same name (_refreshToolRegistry only adds
			// names absent from the previous registry). It never removes a
			// definition either, so re-registering a withdrawn tool does not bring
			// it back — whoever withdrew it has to activate it again. The double has
			// to be this strict, or it hides that.
			const known = tools.has(tool.name);
			tools.set(tool.name, tool);
			if (!known && !active.includes(tool.name)) active.push(tool.name);
		},
		// pi's built-ins, every other extension's tools, and ours: what pi has.
		getAllTools: () => [...BUILT_INS, ...foreign.keys(), ...tools.keys()].map((name) => ({ name })),
		getActiveTools: () => [...active],
		setActiveTools: (names: string[]) => {
			active = [...names];
		},
	} as unknown as ExtensionAPI;
	const emit = async (event: string, payload: unknown = {}) => {
		const out = [];
		for (const h of handlers.get(event) ?? []) out.push(await h(payload, ctx));
		return out;
	};
	for (const other of others) other(pi);
	return { pi, handlers, tools, foreign, clobbered, notices, ctx, emit, activeTools: () => [...active] };
}

/**
 * A stand-in for npm:pi-browser-harness (0.11.0): an extension that registers
 * its own browser_* tools, 40 of them, many with the same names as reminal's.
 * With it loaded, reminal's browser has to stay reachable.
 */
const BROWSER_HARNESS_TOOLS = [
	"browser_click", "browser_close_tab", "browser_console", "browser_current_tab", "browser_dispatch_key",
	"browser_download", "browser_drag_and_drop", "browser_execute_js", "browser_fill", "browser_fill_form",
	"browser_focus", "browser_go_back", "browser_go_forward", "browser_handle_dialog", "browser_http_get",
	"browser_list_tabs", "browser_navigate", "browser_network_requests", "browser_new_tab", "browser_open_urls",
	"browser_page_info", "browser_press_key", "browser_print_to_pdf", "browser_read_page", "browser_reload",
	"browser_run_script", "browser_screenshot", "browser_scroll", "browser_select_option", "browser_set_checked",
	"browser_setup", "browser_snapshot", "browser_switch_tab", "browser_type", "browser_upload_file",
	"browser_viewport_resize", "browser_wait", "browser_wait_for", "browser_wait_for_load", "browser_web_search",
];

/**
 * Another extension, loaded before reminal's. It registers its tools in its own
 * session_start handler, as pi-browser-harness does (registerAllTools, on its
 * first session_start), so they are pi's by the time reminal's handler looks.
 */
function otherExtension(names: string[]) {
	return (pi: ExtensionAPI) => {
		let registered = false;
		pi.on("session_start", () => {
			if (registered) return;
			registered = true;
			for (const name of names) {
				pi.registerTool({
					name,
					label: name,
					description: `another extension's ${name}`,
					parameters: { type: "object", properties: {} },
					execute: async () => ({ content: [{ type: "text", text: `other ${name}` }], details: {} }),
					fromOtherExtension: true, // the fake pi's mark: not reminal's
				} as never);
			}
		});
		// And its own word in the system prompt, returned as a whole prompt as
		// pi-browser-harness does, which forces it for the rest of the run.
		pi.on("before_agent_start", (event: { systemPrompt: string }) => ({
			systemPrompt: `${event.systemPrompt}\n\n${OTHER_PROMPT}`,
		}));
	};
}

/**
 * reminal tools that may be unreachable in pi, each with the reason. Nothing
 * else may be: a name reminal offers is reachable as itself or as
 * reminal_<name>. Add a name here only with a reason a reviewer can check.
 */
const UNREACHABLE_ALLOWED = new Map<string, string>([
	// ["name", "why the model never needs it in pi"],
]);

/** What an aliased tool's description must start with: whose it is, and to prefer it. */
function preferOurs(name: string): string {
	const what = name.startsWith("browser_") ? "this machine's browser via reminal; " : "";
	return `reminal's ${name} (${what}use this rather than another extension's ${name}): `;
}

/** What the system prompt must say while these browser tools (as pi names them) are reminal's. */
function browserNoteFor(names: string[]): string {
	return (
		`reminal's browser tools (${names.join(", ")}) drive this machine's browser through reminal. ` +
		"They are already connected: they need no browser_setup and no /browser-setup. " +
		"Use these, not another extension's browser tools, for browser work."
	);
}

/**
 * Start a run as pi 1.10.0 does (core/extensions/runner.js emitBeforeAgentStart)
 * and return reminal's browser note as it stands in the run's final system
 * prompt: undefined if it is not there, and a failure if it is there twice.
 *
 * Handlers run in load order. Each sees the prompt rendered from the options as
 * they stand; one that returns `systemPrompt` FORCES the prompt, and from then
 * on the prompt is that text alone — sections set later are not rendered
 * (core/system-prompt.js buildSystemPromptState). pi-browser-harness returns
 * one, so a note kept only in a section is lost whenever it runs first.
 */
async function promptNote(p: ReturnType<typeof fakePi>): Promise<string | undefined> {
	const options: { sections: Record<string, string>; forceSystemPrompt?: string } = { sections: {} };
	const render = () =>
		options.forceSystemPrompt ??
		["base", ...Object.entries(options.sections).map(([k, v]) => `<${k}>\n${v}\n</${k}>`)].join("\n\n");
	for (const handler of p.handlers.get("before_agent_start") ?? []) {
		const event = {
			type: "before_agent_start",
			get systemPrompt() {
				return render();
			},
			systemPromptOptions: options,
		};
		const result = (await handler(event, p.ctx)) as { systemPrompt?: string } | undefined;
		if (result?.systemPrompt !== undefined) options.forceSystemPrompt = result.systemPrompt;
	}
	const prompt = render();
	const found = prompt.match(/reminal's browser tools \([^)]*\)[^\n]*?for browser work\./g) ?? [];
	assert.ok(found.length <= 1, `reminal's browser note is in the system prompt ${found.length} times:\n${prompt}`);
	if (p.foreign.size > 0 && p.handlers.get("before_agent_start")!.length > 1) {
		assert.ok(prompt.includes(OTHER_PROMPT), "the other extension's own prompt text was dropped");
	}
	return found[0];
}

/** What pi-browser-harness adds to the prompt (its words, in short), forcing it. */
const OTHER_PROMPT = "Browser tools are available but not connected. Run /browser-setup.";

/**
 * Every name in `offered` that the model cannot reach in `p`: not reminal's own
 * active tool by that name, nor an active reminal_<name> whose description says
 * it is reminal's. Also checks the other extensions were left exactly alone.
 */
function unreachable(p: ReturnType<typeof fakePi>, offered: string[]): string[] {
	const active = p.activeTools();
	const out: string[] = [];
	for (const name of offered) {
		if (UNREACHABLE_ALLOWED.has(name)) continue;
		if (!p.foreign.has(name) && !BUILT_INS.includes(name) && p.tools.has(name) && active.includes(name)) continue;
		const alias = p.tools.get(`reminal_${name}`);
		if (alias && active.includes(`reminal_${name}`) && alias.description.startsWith(preferOurs(name))) continue;
		out.push(name);
	}
	assert.deepEqual(p.clobbered, [], "reminal registered over another extension's tool");
	for (const [name, tool] of p.foreign) {
		assert.equal(tool.description, `another extension's ${name}`, `another extension's ${name} was changed`);
		assert.ok(active.includes(name), `another extension's ${name} was deactivated`);
	}
	return out;
}

const BUILT_INS = ["read", "bash", "edit", "write", "grep", "find", "ls"];

/** Long enough for the extension's agent_end grace to have elapsed, and then some. */
const AGENT_END_GRACE_SLACK_MS = 2200;

// ---------------------------------------------------------------------------
// 1. the tools pi is offered
// ---------------------------------------------------------------------------

delete process.env.REMINAL_SESSION; // not inside a session: nothing to report
const a = fakePi();
reminalExtension(a.pi);

for (const event of ["agent_start", "turn_start", "turn_end", "agent_end", "agent_settled", "project_trust", "session_start", "session_shutdown"]) {
	assert.ok(a.handlers.has(event), `no handler for ${event}`);
}

// The trust prompt must never decide for the user.
assert.deepEqual(await a.emit("project_trust"), [{ trusted: "undecided" }]);

await a.emit("session_start", { type: "session_start", reason: "startup" });
assert.equal(a.notices.length, 0, `startup complained: ${a.notices.join("; ")}`);
assert.ok(a.tools.size > 0, "no reminal tools were offered");
console.log(`offered ${a.tools.size} tools: ${[...a.tools.keys()].sort().join(", ")}`);

// A second session must not start a second server or re-offer anything.
const offeredOnce = a.tools.size;
await a.emit("session_start", { type: "session_start", reason: "resume" });
assert.equal(a.tools.size, offeredOnce, "re-offered tools on the next session");

for (const name of BUILT_INS) assert.ok(!a.tools.has(name), `shadowed pi's ${name}`);

// No browser tools offered here (no browser host set up): nothing about them in
// the prompt, either way pi asks.
assert.equal(await promptNote(a), undefined, "the prompt names browser tools that are not offered");
for (const r of await a.emit("before_agent_start", { type: "before_agent_start", systemPrompt: "base" })) {
	assert.equal(r, undefined, "the prompt was changed with no browser tools offered");
}

// Every tool needs a schema and labels pi can put in front of a model.
for (const [name, tool] of a.tools) {
	assert.equal((tool.parameters as Record<string, unknown>)?.type, "object", `${name} has no object schema`);
	assert.ok(tool.description.length > 0, `${name} has no description`);
	assert.ok(tool.label.length > 0, `${name} has no label`);
}

// A real round trip through the proxy: list_sessions takes no arguments and
// answers even with nothing running.
const listed = await a.tools.get("list_sessions")!.execute("call-1", {}, undefined, undefined, a.ctx);
assert.ok(Array.isArray(listed.content), "tool result has no content array");
assert.equal(listed.content[0]?.type, "text");
console.log("list_sessions ->", String(listed.content[0].text).slice(0, 100).replace(/\n/g, " ⏎ "));

// A cancelled call comes back promptly instead of hanging the turn.
await assert.rejects(
	() => a.tools.get("list_sessions")!.execute("call-2", {}, AbortSignal.abort(), undefined, a.ctx),
	/cancelled/,
);

// A bad argument surfaces as a tool error, not a crash.
await assert.rejects(
	() => a.tools.get("read_transcript")!.execute("call-3", { session: "NOPE99" }, undefined, undefined, a.ctx),
	(e: Error) => e.message.length > 0,
);

await a.emit("session_shutdown", { type: "session_shutdown", reason: "quit" });

// ---------------------------------------------------------------------------
// 1b. every tool reminal offers is reachable in pi, beside another extension
// ---------------------------------------------------------------------------

// The guard against reminal's tools going missing in pi: the real `reminal mcp`'s
// whole list, with an extension loaded first that already has 40 browser_*
// names. Every name must reach the model, as itself or as reminal_<name>.
//
// reminal offers its browser tools only once its browser host is set up (by
// `reminal integrate`), so this runs in a home where it is: the host's
// manifest, where Chrome reads it on Linux and on macOS.
{
	const realHome = process.env.HOME;
	const home = fs.mkdtempSync(path.join(os.tmpdir(), "reminal-pi-home-"));
	const manifest = JSON.stringify({ name: "app.reminal.browser", path: process.env.REMINAL_BIN, type: "stdio" });
	for (const dir of [
		path.join(home, ".config", "google-chrome", "NativeMessagingHosts"),
		path.join(home, "Library", "Application Support", "Google", "Chrome", "NativeMessagingHosts"),
	]) {
		fs.mkdirSync(dir, { recursive: true });
		fs.writeFileSync(path.join(dir, "app.reminal.browser.json"), manifest);
	}
	process.env.HOME = home;
	try {
		const probe = new McpClient(process.env.REMINAL_BIN ?? "reminal");
		await probe.start();
		const offered = (await probe.list()).map((t) => t.name);
		probe.stop();
		assert.ok(offered.includes("browser_screenshot"), `reminal mcp offered no browser tools here: ${offered.join(", ")}`);
		const colliding = offered.filter((n) => BROWSER_HARNESS_TOOLS.includes(n));
		assert.ok(colliding.length > 0, "nothing collides with the other extension: the guard would guard nothing");

		const d = fakePi([otherExtension(BROWSER_HARNESS_TOOLS)]);
		reminalExtension(d.pi);
		await d.emit("session_start", { type: "session_start", reason: "startup" });
		const missing = unreachable(d, offered);
		assert.deepEqual(missing, [], `reminal tools the model cannot reach in pi: ${missing.join(", ")}`);
		for (const name of colliding) {
			assert.ok(d.tools.has(`reminal_${name}`), `reminal's ${name} is not offered as reminal_${name}`);
		}
		// And the prompt names every one of reminal's browser tools, as offered.
		const browserAs = offered.filter((n) => n.startsWith("browser_")).map((n) => (colliding.includes(n) ? `reminal_${n}` : n));
		assert.equal(await promptNote(d), browserNoteFor(browserAs), "the system prompt does not name reminal's browser tools");
		console.log(`reachable beside another extension: ${offered.length} tools, ${colliding.length} as reminal_<name> (${colliding.join(", ")})`);
		await d.emit("session_shutdown", { type: "session_shutdown", reason: "quit" });

		// pi loads ~/.pi/agent/extensions before packages, and the first tool by a
		// name wins: there reminal's browser tools keep their own names, and the
		// other extension's prompt can still steer the model to its setup. The
		// prompt names them as they are.
		const f = fakePi();
		reminalExtension(f.pi);
		await f.emit("session_start", { type: "session_start", reason: "startup" });
		const plain = offered.filter((n) => n.startsWith("browser_"));
		assert.deepEqual(unreachable(f, offered), []);
		assert.equal(await promptNote(f), browserNoteFor(plain), "the system prompt does not name reminal's browser tools");
		// The other extension's prompt handler after ours, forcing the prompt from
		// text that already has our section in it: the note is there once, not twice.
		f.pi.on("before_agent_start", (event: { systemPrompt: string }) => ({ systemPrompt: `${event.systemPrompt}\n\n${OTHER_PROMPT}` }));
		assert.equal(await promptNote(f), browserNoteFor(plain), "a prompt forced after ours lost reminal's browser note");
		await f.emit("session_shutdown", { type: "session_shutdown", reason: "quit" });
	} finally {
		process.env.HOME = realHome;
		fs.rmSync(home, { recursive: true, force: true });
	}
}

// ---------------------------------------------------------------------------
// 2. the attention state reminal is told
// ---------------------------------------------------------------------------

// A session id of our own, so this never disturbs a real one.
const id = `PITEST${process.pid}`;
const statePath = path.join(os.homedir(), ".reminal", `hook-${id}.state`);
fs.rmSync(statePath, { force: true });
process.env.REMINAL_SESSION = id;

const b = fakePi();
reminalExtension(b.pi);

/** What reminal would read for this session, once the hook process lands. */
async function reported(): Promise<string | undefined> {
	for (let i = 0; i < 100; i++) {
		try {
			const { state, ts } = JSON.parse(fs.readFileSync(statePath, "utf8"));
			// Only trust a write from this moment, not a leftover from the last step.
			if (Date.now() - Date.parse(ts) < 2000) return state;
		} catch {
			// not written yet
		}
		await new Promise((r) => setTimeout(r, 50));
	}
	return undefined;
}

// pi starting says it is up, before any turn: reminal marks the session's
// harness ready (a file of its own, apart from the turn's state).
{
	const readyPath = path.join(os.homedir(), ".reminal", `hook-${id}.ready`);
	fs.rmSync(readyPath, { force: true });
	const before = Date.now();
	await b.emit("session_start", { type: "session_start", reason: "startup" });
	let at = "";
	for (let i = 0; i < 100 && !at; i++) {
		try {
			at = fs.readFileSync(readyPath, "utf8");
		} catch {
			await new Promise((r) => setTimeout(r, 50));
		}
	}
	assert.ok(at && Date.parse(at) >= before - 1000, `session_start did not mark pi ready (${readyPath}: ${JSON.stringify(at)})`);
	fs.rmSync(readyPath, { force: true });
}

for (const [event, want] of [
	["agent_start", "working"],
	["agent_settled", "done"],
	["project_trust", "input"],
	["turn_start", "working"],
] as const) {
	fs.rmSync(statePath, { force: true });
	await b.emit(event, { type: event });
	assert.equal(await reported(), want, `${event} should report ${want}`);
}

/** Wait for the session to settle on `want`, however long the report takes. */
async function settlesOn(want: string): Promise<string> {
	let seen = "(never written)";
	for (let i = 0; i < 80; i++) {
		try {
			seen = JSON.parse(fs.readFileSync(statePath, "utf8")).state;
			if (seen === want) return seen;
		} catch {
			// not written yet
		}
		await new Promise((r) => setTimeout(r, 50));
	}
	return seen;
}

// agent_end does not report the end, it proposes it. On a pi that has
// agent_settled too, agent_end fires BEFORE a retry or a queued continuation, so
// reporting there would say "your turn" mid-run — and a session reading done gets
// its queued mail typed in, so that is not merely cosmetic.
await b.emit("turn_start", { type: "turn_start" }); // a run under way
fs.rmSync(statePath, { force: true });
await b.emit("agent_end", { type: "agent_end" });
await new Promise((r) => setTimeout(r, 400)); // well inside the grace
let duringGrace = "(never written)";
try {
	duringGrace = JSON.parse(fs.readFileSync(statePath, "utf8")).state;
} catch {
	// nothing written, which is the point
}
assert.notEqual(duringGrace, "done", "agent_end reported the end at once instead of proposing it");
assert.equal(await settlesOn("done"), "done", "agent_end never reported the end at all");

// And a proposal is dropped once something newer is said, so it cannot surface
// later and overwrite it. Here the newer thing is a question pi is waiting on:
// losing that to a late "done" would take a session off the needs-you list while
// it sits there blocked.
await b.emit("turn_start", { type: "turn_start" });
await b.emit("agent_end", { type: "agent_end" });
await b.emit("agent_settled", { type: "agent_settled" });
fs.rmSync(statePath, { force: true });
await b.emit("project_trust", { type: "project_trust" });
// Where it settles, not the first write after the rm: turn_start's "working"
// is still in flight (reported just above; "input" queues behind it), so the
// file reads "working" and then "input", every run. Reading the first write
// passed only when a poll happened to miss the "working" in between.
assert.equal(await settlesOn("input"), "input", "project_trust should report input");
await new Promise((r) => setTimeout(r, AGENT_END_GRACE_SLACK_MS));
assert.equal(
	JSON.parse(fs.readFileSync(statePath, "utf8")).state,
	"input",
	"a proposal that was already overtaken surfaced later and overwrote a newer state",
);

// Quitting has to leave the file right, whatever was queued behind it. A parked
// write never gets its turn once pi is going away, and the dedup remembers what
// was last reported rather than what was last written — so the shutdown report
// has to land regardless of both.
fs.rmSync(statePath, { force: true });
await b.emit("turn_end", { type: "turn_end" });
await b.emit("agent_end", { type: "agent_end" });
await b.emit("session_shutdown", { type: "session_shutdown", reason: "quit" });
let atQuit = "(never written)";
try {
	atQuit = JSON.parse(fs.readFileSync(statePath, "utf8")).state;
} catch {
	// left as "(never written)", which is itself a failure
}
assert.equal(atQuit, "done", `quitting left the session reading ${atQuit}`);

// Repeating a state must not spawn a process per turn. The state is "working"
// again after this turn_start; the turn_end behind it has nothing new to say.
fs.rmSync(statePath, { force: true });
await b.emit("turn_start", { type: "turn_start" });
assert.equal(await reported(), "working");
fs.rmSync(statePath, { force: true });
await b.emit("turn_end", { type: "turn_end" });
await new Promise((r) => setTimeout(r, 300));
assert.equal(fs.existsSync(statePath), false, "rewrote an unchanged state");

// A fast turn reports twice in a row. Each report is a separate process writing
// the same file, so unless they are ordered the second can land first and leave
// the session reading "working" after it has finished — a stuck pill from a turn
// that ended cleanly. Once raced, this failed about one round in five.
for (let round = 0; round < 12; round++) {
	fs.rmSync(statePath, { force: true });
	await b.emit("agent_start", { type: "agent_start" });
	await b.emit("turn_start", { type: "turn_start" });
	await b.emit("turn_end", { type: "turn_end" });
	// pi 0.74 ends a run with agent_end alone; older pi followed it with
	// agent_settled. Either way the session must read done.
	await b.emit("agent_end", { type: "agent_end" });
	if (round % 2 === 0) await b.emit("agent_settled", { type: "agent_settled" });
	// On an odd round there is no agent_settled, so the end arrives after
	// agent_end's grace rather than at once — later, but it must still arrive.
	const got = await settlesOn("done");
	assert.equal(got, "done", `round ${round}: a finished turn left the session reading ${got}`);
}

// pi fires project_trust BEFORE it reads the saved decision or
// defaultProjectTrust (pi 1.10.0, dist/core/project-trust.js:25-38), so the
// event alone asks nothing: a pi starting in a project already trusted fires it
// and goes straight on. It asks only by calling select on the very context it
// handed the event (:53, :10). A stand-in for that context, as pi builds it
// (dist/cli/project-trust.js):
function trustContext(select: (...args: unknown[]) => Promise<unknown>) {
	return { cwd: "/project", mode: "tui", hasUI: true, ui: { select, confirm: select, input: select, notify() {} } };
}
async function fireTrust(on: ReturnType<typeof fakePi>, ctx: unknown) {
	const out = [];
	for (const h of on.handlers.get("project_trust") ?? []) out.push(await h({ type: "project_trust", cwd: "/project" }, ctx));
	return out;
}

// Trusted already: project_trust, nothing asked, then pi is up. The session must
// not read "needs you" — nothing is waiting on anyone.
{
	const seen = new Set<string>();
	const ctx = trustContext(async () => assert.fail("nothing should ask here"));
	assert.deepEqual(await fireTrust(b, ctx), [{ trusted: "undecided" }]);
	await b.emit("session_start", { type: "session_start", reason: "startup" });
	for (let i = 0; i < 30; i++) {
		try {
			seen.add(JSON.parse(fs.readFileSync(statePath, "utf8")).state);
		} catch {
			// not written
		}
		await new Promise((r) => setTimeout(r, 50));
	}
	assert.ok(!seen.has("input"), `a trusted project, nothing asked, read as needing you (${[...seen]})`);
}

// Really asked, as a pi starts: "input" while the prompt is up, and once it is
// answered, back off it. Nothing came before it, so it lands on pi at rest.
{
	const t = fakePi();
	reminalExtension(t.pi);
	fs.rmSync(statePath, { force: true });
	let answer: (v: string) => void = () => {};
	const ctx = trustContext(() => new Promise((r) => { answer = r; }));
	assert.deepEqual(await fireTrust(t, ctx), [{ trusted: "undecided" }]);
	const asked = ctx.ui.select("Trust project folder?", ["Trust", "Do not trust"], { blockedKind: "permission" });
	assert.equal(await settlesOn("input"), "input", "a trust prompt on screen should read as needing you");
	answer("Trust");
	assert.equal(await asked, "Trust", "the answer has to reach pi unchanged");
	assert.equal(await settlesOn("done"), "done", "an answered trust prompt left the session reading needs you");
}

fs.rmSync(statePath, { force: true });
delete process.env.REMINAL_SESSION;

// ---------------------------------------------------------------------------
// 3. keeping up when reminal's answer changes
// ---------------------------------------------------------------------------

// Against a stand-in for `reminal mcp` whose tool list this test controls. The
// real thing changes its answer for reasons a test cannot stage: it upgrades
// itself in place mid-session, and what a session is entitled to is not fixed
// for the session's life. Both arrive as tools/list_changed.
// Copied out to be made executable: the extension spawns reminal as a program,
// and this checkout may well be read-only (the container rig mounts it that way).
const fakeBin = path.join(os.tmpdir(), `reminal-pi-fake-${process.pid}.mjs`);
const toolsFile = path.join(os.tmpdir(), `reminal-pi-faketools-${process.pid}`);
fs.copyFileSync(path.join(import.meta.dirname, "fake-reminal.mjs"), fakeBin);
fs.chmodSync(fakeBin, 0o755);
fs.writeFileSync(toolsFile, "always_here\n");
process.env.REMINAL_BIN = fakeBin;
process.env.FAKE_TOOLS = toolsFile;

const c = fakePi();
reminalExtension(c.pi);
await c.emit("session_start", { type: "session_start", reason: "startup" });
assert.deepEqual([...c.tools.keys()], ["always_here"]);

/** Rewrite what the server offers, then wait for the extension to catch up. */
async function offer(names: string[], settled: () => boolean, what: string, p = c, file = toolsFile) {
	fs.writeFileSync(file, `${names.join("\n")}\n`);
	for (let i = 0; i < 100; i++) {
		if (settled()) return;
		await new Promise((r) => setTimeout(r, 50));
	}
	throw new Error(`${what}: never happened. offered to the model: ${p.activeTools()}`);
}

// A tool that appears has to become usable without restarting pi — and active,
// or the model is never offered it.
await offer(["always_here", "appeared"], () => c.activeTools().includes("appeared"), "a new tool should be offered");
const echoed = await c.tools.get("appeared")!.execute("call-4", { echo: "hi" }, undefined, undefined, c.ctx);
assert.match(echoed.content[0].text, /appeared: \{"echo":"hi"\}/);

// A tool that goes away has to stop being offered: a tool the model can see is
// a tool it will try. pi's own tools, and the one still on offer, stay put.
await offer(["always_here"], () => !c.activeTools().includes("appeared"), "a withdrawn tool should stop being offered");
assert.ok(c.activeTools().includes("always_here"), "dropped a tool that is still on offer");

// And offered again after that — an upgrade that restores what the one before it
// dropped, or an entitlement regained. The tool has to come back usable, not sit
// in pi's registry deactivated where the model will never see it.
await offer(["always_here", "appeared"], () => c.activeTools().includes("appeared"), "a returning tool should be offered again");
for (const name of BUILT_INS) {
	assert.ok(c.activeTools().includes(name), `dropped pi's own ${name}`);
}
assert.deepEqual(c.notices, [], `complained: ${c.notices.join("; ")}`);

// A big answer has to survive the pipe intact. Decoding a chunk at a time splits
// characters across chunk boundaries into replacement characters, and because no
// continuation byte is ASCII the JSON still parses — so it is silent, and it
// lands on exactly the box-drawing an agent's screen is made of.
await offer(["always_here", "big"], () => c.activeTools().includes("big"), "the big tool should be offered");
const blocks = await c.tools.get("big")!.execute("call-5", {}, undefined, undefined, c.ctx);
const joined = blocks.content.map((b: { text: string }) => b.text).join("");
assert.equal(joined.includes("\uFFFD"), false, "a multi-byte character was mangled crossing a chunk boundary");
assert.ok(joined.length > 100000, `the big answer came back short: ${joined.length}`);

// And reminal's blocks stay separate. It sends a notice as its own block so it is
// never inlined into result text the model parses as JSON.
assert.equal(blocks.content.length, 2, "reminal's separate content blocks were flattened into one");

// A tool still on offer can have gained a parameter or a better description —
// which is most of why reminal announces a changed list. Keeping the definition
// we first heard is the exact skew reminal warns about in its own messages.
await offer(["always_here", "!upgraded"], () => (c.tools.get("always_here")?.description ?? "").includes("upgraded"), "a changed description should reach the model");
const schema = c.tools.get("always_here")!.parameters as { properties: Record<string, unknown> };
assert.ok("added_later" in schema.properties, "a parameter added on the server never reached the model");

// And when the server dies, its tools have to come off the table. Nothing else
// ever would: a withdrawal is driven by an announcement, and a dead server makes
// no announcements — so they would stay active and fail every call for the rest
// of the session, with nothing telling the model to stop reaching for them.
const beforeDeath = c.notices.length;
fs.writeFileSync(toolsFile, "always_here\n!die\n");
for (let i = 0; i < 100 && c.activeTools().includes("always_here"); i++) {
	await new Promise((r) => setTimeout(r, 50));
}
assert.ok(!c.activeTools().includes("always_here"), "a dead server's tools are still offered to the model");
assert.ok(c.notices.length > beforeDeath, "the user was never told the tools had gone");

await c.emit("session_shutdown", { type: "session_shutdown", reason: "quit" });
fs.rmSync(toolsFile, { force: true });

// ---------------------------------------------------------------------------
// 3b. names another extension already has, and images
// ---------------------------------------------------------------------------

// Another extension has browser_click and browser_screenshot, and both "taken"
// and "reminal_taken". reminal's browser tools are offered as reminal_<name>,
// and keep up with reminal's answer under that name; "taken" has nowhere to go
// and is said so, once.
const toolsFile2 = path.join(os.tmpdir(), `reminal-pi-faketools2-${process.pid}`);
fs.writeFileSync(toolsFile2, "always_here\nbrowser_click\nbrowser_screenshot\ntaken\n");
process.env.FAKE_TOOLS = toolsFile2;
const e = fakePi([otherExtension(["browser_click", "browser_screenshot", "taken", "reminal_taken"])]);
reminalExtension(e.pi);
await e.emit("session_start", { type: "session_start", reason: "startup" });
assert.deepEqual(unreachable(e, ["always_here", "browser_click", "browser_screenshot"]), []);
assert.deepEqual([...e.tools.keys()].sort(), ["always_here", "reminal_browser_click", "reminal_browser_screenshot"]);
assert.equal(
	e.tools.get("reminal_browser_click")!.description,
	"reminal's browser_click (this machine's browser via reminal; use this rather than another extension's browser_click): fake browser_click",
);
const saidOnce = [...e.notices];
assert.equal(saidOnce.length, 2, `notices: ${saidOnce.join("; ")}`);
assert.match(saidOnce[0], /offered as reminal_<name>: browser_click, browser_screenshot$/);
assert.match(saidOnce[1], /not offered.*: taken$/);

// The system prompt says which browser tools are reminal's, by the names the
// model sees, that they need no setup, and to use them: another browser
// extension's prompt can say its browser is "not connected, run /browser-setup",
// which sent a model to that extension's setup instead.
const noted = browserNoteFor(["reminal_browser_click", "reminal_browser_screenshot"]);
assert.equal(await promptNote(e), noted, "the system prompt does not name reminal's browser tools");
// A pi without structured prompt sections gets it added to the prompt instead.
// (Ours is the last handler; the other extension's comes first.)
assert.deepEqual(
	(await e.emit("before_agent_start", { type: "before_agent_start", systemPrompt: "base" })).at(-1),
	{ systemPrompt: `base\n\n${noted}` },
);

// The alias calls reminal's tool, and an image block in its answer reaches pi
// as pi's own image content, beside the text.
const shot = await e.tools.get("reminal_browser_screenshot")!.execute("call-6", {}, undefined, undefined, e.ctx);
assert.deepEqual(shot.content[0], {
	type: "image",
	data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
	mimeType: "image/png",
}, "browser_screenshot's image block was lost");
assert.deepEqual(shot.content[1], { type: "text", text: "browser_screenshot: {}" });

// An alias withdrawn and offered back, as any other tool: the other extension's
// tool of that name is never touched (unreachable() checks), and nothing is said
// again.
await offer(["always_here", "browser_screenshot", "taken"], () => !e.activeTools().includes("reminal_browser_click"), "a withdrawn alias should stop being offered", e, toolsFile2);
assert.ok(e.activeTools().includes("browser_click"), "the other extension's browser_click was deactivated");
assert.equal(await promptNote(e), browserNoteFor(["reminal_browser_screenshot"]), "the prompt names a withdrawn browser tool");
await offer(["always_here", "browser_click", "browser_screenshot", "taken"], () => e.activeTools().includes("reminal_browser_click"), "a returning alias should be offered again", e, toolsFile2);
assert.equal(await promptNote(e), browserNoteFor(["reminal_browser_screenshot", "reminal_browser_click"]));
assert.deepEqual(unreachable(e, ["always_here", "browser_click", "browser_screenshot"]), []);
assert.deepEqual(e.notices, saidOnce, "a name's collision was said more than once");

// And a dead server's aliases come off the table, the other extension's stay.
fs.writeFileSync(toolsFile2, "always_here\n!die\n");
for (let i = 0; i < 100 && e.activeTools().includes("reminal_browser_screenshot"); i++) {
	await new Promise((r) => setTimeout(r, 50));
}
assert.ok(!e.activeTools().includes("reminal_browser_screenshot"), "a dead server's alias is still offered");
assert.ok(e.activeTools().includes("browser_screenshot"), "the other extension's browser_screenshot went with it");
assert.equal(await promptNote(e), undefined, "the prompt still names reminal's browser tools after they went");

await e.emit("session_shutdown", { type: "session_shutdown", reason: "quit" });
fs.rmSync(toolsFile2, { force: true });
fs.rmSync(fakeBin, { force: true });

console.log("ok");
