// reminal's pi extension.
//
// Two jobs, both about the same thing — knowing what your machines are doing
// while you are not looking at them:
//
//  1. It tells reminal what this pi is up to, so the session shows "working",
//     "needs you", or "done" on your phone without you opening it. pi has exact
//     lifecycle events, so reminal no longer has to guess from what's on screen.
//
//  2. It hands pi reminal's own tools — the session list, a transcript from
//     another machine, notes on a window — discovered from the reminal on this
//     machine, so pi gets whatever that install offers and nothing it doesn't.
//
// Neither job requires reminal to be running: outside a reminal session the
// reporting is skipped, and if reminal is missing altogether the extension
// quietly does less instead of failing pi's startup.

import { spawn, spawnSync } from "node:child_process";
import * as fs from "node:fs";
import * as path from "node:path";
import { fileURLToPath } from "node:url";
import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { McpClient } from "./mcp.ts";
import { startInbox } from "./inbox.ts";

/**
 * Attention states reminal understands. "input" is the loud one — it is what
 * turns a session amber on the list and asks the user to come back.
 */
type Attn = "working" | "input" | "done" | "ready";

/**
 * Rewrite an unchanged state after this long. reminal expires an agent's
 * reported state so a crashed agent cannot pin a session to "working" forever,
 * so a genuinely long run has to keep saying so.
 */
const REFRESH_MS = 5 * 60 * 1000;

export default function reminalExtension(pi: ExtensionAPI): void {
	const bin = resolveBin();

	// ---- 0. messages for this session, to an extension that asks (inbox.ts) --

	startInbox(pi, bin);

	// ---- 1. report what this session is doing -------------------------------

	// Outside a reminal session there is nothing to report to. `reminal hook` is
	// a silent no-op there anyway; skipping spares us a process per turn.
	const reporting = (process.env.REMINAL_SESSION ?? "") !== "";
	let last: { state: Attn; conv: string; at: number } | undefined;

	// The conversation this pi is in, as pi names it (its session's id), sent
	// with every report as Claude Code's hooks send theirs: reminal resumes it
	// by that id after a restart, and a sleeping session wakes on it. "" while
	// it is not saved (--no-session): nothing to resume.
	let conv = "";
	const noteConv = (ctx?: ExtensionContext): void => {
		try {
			const sm = ctx?.sessionManager;
			if (!sm) return;
			const id = sm.isPersisted() ? sm.getSessionId() : "";
			conv = typeof id === "string" ? id : "";
		} catch {
			// a context from a session already torn down: keep what we had
		}
	};
	const payload = (): string => (conv ? JSON.stringify({ session_id: conv }) : "");

	// One `reminal hook` at a time, and only ever the newest state.
	//
	// Each report is a separate process racing to write the same file, and the
	// last writer wins. Two fired back to back — which is exactly what a fast
	// turn does, agent_start then agent_settled — land in whatever order the OS
	// schedules them. When they land backwards the session is left reading
	// "working" after it has finished, and stays that way until the state
	// expires: the stuck pill, from a turn that ended cleanly.
	//
	// So a write in flight parks the next one instead of racing it. Only the
	// newest parked state is kept, since an older one it superseded has nothing
	// left to say.
	let writing: Attn | undefined;
	let parked: Attn | undefined;
	let child: ReturnType<typeof spawn> | undefined;

	const write = (state: Attn): void => {
		writing = state;
		const done = () => {
			writing = undefined;
			child = undefined;
			const next = parked;
			parked = undefined;
			if (next) write(next);
		};
		try {
			const p = spawn(bin, ["hook", state], { stdio: ["pipe", "ignore", "ignore"], detached: true });
			child = p;
			p.stdin?.on("error", () => {}); // a hook that exits without reading
			p.stdin?.end(payload());
			// A hook that fails is not worth interrupting anyone over, but it must
			// still release the queue behind it.
			p.on("error", done);
			p.on("exit", done);
			p.unref();
		} catch {
			// no reminal on PATH — the rest of the extension still works
			done();
		}
	};

	/**
	 * How long agent_end's proposal waits to be overtaken.
	 *
	 * Long enough for a retry or a queued continuation to announce itself — those
	 * follow within a tick — and short enough that a version which never sends
	 * agent_settled still lands a report nobody notices was late.
	 */
	const AGENT_END_GRACE_MS = 1500;

	let pendingDone: ReturnType<typeof setTimeout> | undefined;

	const dropPendingDone = (): void => {
		if (pendingDone === undefined) return;
		clearTimeout(pendingDone);
		pendingDone = undefined;
	};

	/** Report the end of a run unless something newer happens first. */
	const proposeDone = (): void => {
		if (!reporting) return;
		dropPendingDone();
		pendingDone = setTimeout(() => {
			pendingDone = undefined;
			report("done");
		}, AGENT_END_GRACE_MS);
		// Never a reason to keep pi alive: if it is leaving, session_shutdown has
		// already had the last word.
		pendingDone.unref?.();
	};

	const report = (state: Attn, ctx?: ExtensionContext): void => {
		if (!reporting) return;
		noteConv(ctx);
		// Anything reported now is newer than a proposal waiting to be made.
		dropPendingDone();
		if (last && last.state === state && last.conv === conv && Date.now() - last.at < REFRESH_MS) return;
		last = { state, conv, at: Date.now() };
		// Never block a lifecycle handler: the write happens on its own.
		if (writing !== undefined) {
			parked = state;
			return;
		}
		write(state);
	};

	// Up and reading its input: pi started (or a new, resumed or forked
	// session in it), before its first message. Not a turn's state: reminal
	// keeps it apart ("ready"), and voice then knows pi is at its prompt.
	pi.on("session_start", (_e, ctx) => report("ready", ctx));

	// A run is under way. agent_start covers the whole loop; turn_start and
	// turn_end keep a long one from aging out mid-work.
	pi.on("agent_start", (_e, ctx) => report("working", ctx));
	pi.on("turn_start", (_e, ctx) => report("working", ctx));
	pi.on("turn_end", (_e, ctx) => report("working", ctx));

	// The run is over: "your turn". Which event says so depends on the pi.
	//
	// agent_settled is the one that means it — it fires once nothing is left to
	// come, retry, compaction and queued follow-up included. pi 0.74 does not
	// have it at all, so a session there read "working" for good after its first
	// turn, and nothing queued for that session was ever delivered.
	//
	// agent_end is in every version, but on one that has both it fires EARLIER —
	// before a retry, a compaction, or a queued continuation. Reporting done
	// there would say "your turn" while the turn is still going, and something
	// acts on that: a session reading done gets its queued mail typed in, so mail
	// would arrive mid-run. Deduplicating the second report does not help; the
	// problem is the first one being early, not repeated.
	//
	// So agent_end only PROPOSES the end, a moment ahead. agent_settled reports
	// it at once and cancels the proposal, as does anything else that has
	// something newer to say. On a pi with both, that is exactly the behaviour
	// of the version before this one. On 0.74 the report lands a second late,
	// which nobody can perceive.
	pi.on("agent_end", () => proposeDone());
	pi.on("agent_settled", (_e, ctx) => report("done", ctx));

	// pi asking whether you trust this directory sits there until you answer:
	// the one moment pi genuinely needs you. But project_trust is not that
	// moment. pi fires it BEFORE it reads a saved decision or
	// defaultProjectTrust, so a pi starting in a project already trusted fires
	// it and asks nothing — and reporting "input" there left the session
	// reading "needs you" until its first turn. pi asks, when it does, through
	// the ui of the very context it hands this event, so that is where to
	// watch: "input" while a question through it is up, and the state before
	// it once it is answered. (pi's ui_prompt_start/end do not cover it: they
	// come only from an extension's own ctx.ui.) A pi whose context has no ui
	// to watch: "input" here, as before, since it may still ask.
	//
	// Stay out of the decision itself: "undecided" lets pi decide or ask, as
	// it would anyway.
	pi.on("project_trust", (_e, ctx) => {
		if (!watchAsks((ctx as { ui?: Record<string, unknown> } | undefined)?.ui)) report("input", ctx);
		return { trusted: "undecided" as const };
	});

	/** Wrap ui's questions so each reports "input" for as long as it is up. */
	const watchAsks = (ui: Record<string, unknown> | undefined): boolean => {
		if (!ui || typeof ui.select !== "function") return false;
		for (const name of ["select", "confirm", "input"]) {
			const ask = ui[name];
			if (typeof ask !== "function") continue;
			try {
				ui[name] = (...args: unknown[]) => whileAsking(() => ask.apply(ui, args));
			} catch {
				return false; // a frozen ui: watch nothing
			}
		}
		return true;
	};

	const whileAsking = async <T>(ask: () => Promise<T>): Promise<T> => {
		// "ready" is no turn's state (the hook keeps it apart), so after a
		// question asked as pi starts, the state to go back to is pi at rest.
		const before = last?.state === undefined || last.state === "ready" ? "done" : last.state;
		report("input");
		try {
			return await ask();
		} finally {
			// Unless something newer was said meanwhile, which stands.
			if (last?.state === "input") report(before);
		}
	};

	// ---- 2. offer reminal's tools to the model ------------------------------

	// Not in the factory: the tool registry isn't readable yet during extension
	// load, and offering a tool whose name pi already uses would silently shadow
	// a built-in. session_start is the first point where we can look before we
	// leap — and it still lands before the first turn, so the model sees the
	// tools from its very first message.
	let mcp: McpClient | undefined;
	let started = false;

	/**
	 * Say something to the user, or say nothing.
	 *
	 * pi's ui is a getter that THROWS once the extension runtime is torn down,
	 * and a reload invalidates it immediately after session_shutdown — so any
	 * continuation of ours that runs afterwards touches a live grenade. Thrown
	 * from a promise nobody is awaiting, that becomes an unhandled rejection,
	 * which pi routes to its uncaughtException handler, which exits pi and names
	 * this extension as the cause. A warning is never worth that.
	 */
	const say = (ctx: ExtensionContext, message: string): void => {
		try {
			ctx.ui.notify(message, "warning");
		} catch {
			// the session it belonged to is gone; there is nobody to tell
		}
	};

	// What we have put in front of the model (pi's name for it -> reminal's),
	// every name we have ever handed pi, and what pi had before we did.
	const ours = new Map<string, string>();
	const everRegistered = new Set<string>();
	const collisionSaid = new Set<string>();
	let theirs = new Set<string>();

	/**
	 * Bring pi's tools into line with what reminal offers this session right now.
	 *
	 * Called at startup and again whenever reminal says its answer changed — it
	 * can, while pi is running: reminal upgrades itself in place and comes back
	 * with a different set, and what a session is entitled to is not fixed for
	 * the session's life either. Both directions matter. A tool that appeared
	 * should be usable without restarting pi, and a tool that went away has to
	 * stop being offered, because a tool the model can see is a tool it will try.
	 */
	async function syncTools(client: McpClient, ui: (message: string) => void): Promise<void> {
		const offered = await client.list();
		const names = new Set(offered.map((t) => t.name));
		// The pi names offered on this pass: reminal's name, or its alias.
		const live = new Set<string>();
		const aliased: string[] = [];
		const skipped: string[] = [];

		// Tools coming back after being withdrawn need saying so explicitly: pi
		// activates a tool when it first enters its registry and never removes the
		// definition, so registering it a second time is silent — it would sit
		// there deactivated, and the model would never see it again.
		const returning: string[] = [];

		for (const tool of offered) {
			// A name pi already has from another extension (pi-browser-harness has
			// browser_click, browser_screenshot, ...) is not ours to take: its
			// tools stay exactly as they are. Leaving reminal's out instead would
			// leave the model without reminal's browser at all, so it is offered
			// under a name of its own, which says whose it is.
			let as = tool.name;
			let description = tool.description ?? `reminal: ${tool.name}`;
			if (theirs.has(tool.name)) {
				as = aliasOf(tool.name);
				// Said once per name, not once per sync.
				const first = !collisionSaid.has(tool.name);
				collisionSaid.add(tool.name);
				if (theirs.has(as) || names.has(as)) {
					if (first) skipped.push(tool.name);
					continue;
				}
				if (first) aliased.push(tool.name);
				description = preferOurs(tool.name) + description;
			}
			live.add(as);
			// Registered every time, not only when the name is new: a tool that is
			// still on offer can have gained a parameter or a better description,
			// and that is the whole reason reminal announces a changed list. pi
			// overwrites by name, so this is how the new definition reaches the
			// model instead of it going on from the one we first heard.
			const wasOffered = ours.has(as);
			ours.set(as, tool.name);
			if (!wasOffered && everRegistered.has(as)) returning.push(as);
			everRegistered.add(as);
			pi.registerTool({
				name: as,
				label: label(as),
				description,
				// reminal's own schema, passed through untouched: it is already JSON
				// Schema, and rewriting it here could only lose detail.
				parameters: asSchema(tool.inputSchema),
				async execute(_toolCallId, params, signal) {
					// One block in, one block out: reminal keeps a notice separate from
					// an answer the model parses, and flattening them here would undo
					// that. Images (a screenshot) go through as images.
					const content = await client.call(tool.name, params, signal);
					return { content, details: {} };
				},
			});
		}

		// pi has no way to unregister a tool, but it does not have to be active.
		// What the model is offered is the active set, which is the part that
		// matters. One pass over it, so a withdrawal and a return settle together
		// and everything else stays exactly as the user left it.
		const withdrawn = [...ours.keys()].filter((name) => !live.has(name));
		for (const name of withdrawn) ours.delete(name);
		if (withdrawn.length > 0 || returning.length > 0) {
			const gone = new Set(withdrawn);
			const next = pi.getActiveTools().filter((name) => !gone.has(name));
			for (const name of returning) {
				if (!next.includes(name)) next.push(name);
			}
			pi.setActiveTools(next);
		}

		if (aliased.length > 0) {
			ui(`pi already has these tools from another extension, so reminal's are offered as reminal_<name>: ${aliased.join(", ")}`);
		}
		if (skipped.length > 0) {
			ui(`reminal tools not offered, pi already has both <name> and reminal_<name>: ${skipped.join(", ")}`);
		}
	}

	pi.on("session_start", async (_event, ctx: ExtensionContext) => {
		if (started) return; // one server per runtime, however many sessions it sees
		started = true;

		const client = new McpClient(bin);
		try {
			await client.start();
		} catch (e) {
			client.stop();
			// Missing or unhappy reminal: say so once, quietly, and carry on. pi is
			// useful without these tools, and throwing here would take pi with us.
			say(ctx, `reminal tools unavailable: ${(e as Error).message}`);
			return;
		}
		mcp = client;
		theirs = new Set(pi.getAllTools().map((t) => t.name));

		// One at a time, and never on top of a sync already running: the
		// announcements are not ours to pace, and two passes at once would race
		// over the same registry.
		let queue: Promise<void> = Promise.resolve();
		const sync = () => {
			queue = queue
				.then(() => syncTools(client, (m) => say(ctx, m)))
				.catch((e: Error) => say(ctx, `reminal tools: ${e.message}`));
			return queue;
		};
		client.onToolsChanged = sync;

		// A server that has died cannot announce a tool list any more, so nothing
		// else would ever take its tools off the table. Left there they stay active
		// and fail every call for the rest of the session, and the model has no way
		// to learn that it should stop reaching for them.
		client.onClosed = (reason) => {
			const lost = [...ours.keys()];
			ours.clear();
			if (lost.length > 0) {
				const gone = new Set(lost);
				try {
					pi.setActiveTools(pi.getActiveTools().filter((name) => !gone.has(name)));
				} catch {
					// the session is already gone; there is nothing to take them off
				}
			}
			say(ctx, `reminal's tools are no longer available: ${reason}`);
		};

		await sync();
	});

	// Another browser extension's own prompt can tell the model its browser is
	// "not connected, run /browser-setup" — and the model, reading that, reaches
	// for that extension's setup instead of reminal's browser, which needs none.
	// So while reminal's browser tools are offered, the system prompt says so,
	// naming them as the model sees them (reminal_browser_* where aliased). Set
	// or cleared on every run: the set can change between runs.
	pi.on("before_agent_start", (event) => {
		const note = browserNote();
		const options = (event as { systemPromptOptions?: { sections?: Record<string, string>; forceSystemPrompt?: string } })
			?.systemPromptOptions;
		const sections = options?.sections;
		// Once an earlier handler has returned a whole prompt (pi-browser-harness
		// does), pi forces that text for the run and renders no sections at all:
		// a note left only in a section would never reach the model.
		const forced = options?.forceSystemPrompt !== undefined;
		if (sections && typeof sections === "object") {
			// pi's structured prompt: a section of our own, patched only when it
			// changes. Kept in step even when forced, for the runs that are not.
			if (note) sections[BROWSER_SECTION] = note;
			else delete sections[BROWSER_SECTION];
			if (!forced) return undefined;
		}
		// A forced prompt, or a pi without structured sections: add it to the
		// prompt as it stands, unless it is in there already (the prompt was
		// forced from text that had our section rendered into it).
		const prompt = (event as { systemPrompt?: unknown })?.systemPrompt;
		if (note && typeof prompt === "string" && !prompt.includes(note)) return { systemPrompt: `${prompt}\n\n${note}` };
		return undefined;
	});

	/** The prompt's note on reminal's browser tools, or "" while none is offered. */
	function browserNote(): string {
		const names = [...ours].filter(([, theirName]) => theirName.startsWith("browser_")).map(([asName]) => asName);
		if (names.length === 0) return "";
		return (
			`reminal's browser tools (${names.join(", ")}) drive this machine's browser through reminal. ` +
			"They are already connected: they need no browser_setup and no /browser-setup. " +
			"Use these, not another extension's browser tools, for browser work."
		);
	}

	pi.on("session_shutdown", () => {
		// Quitting mid-run would otherwise leave "working" behind until it expired,
		// and this is the last moment anything of ours runs — a parked write would
		// never get its turn, and a spawn started here would outlive the event loop
		// that was going to deliver its exit. So this one is synchronous, and it
		// ignores the dedup: what was last *reported* is not necessarily what was
		// last *written*, and only the file matters now.
		// Unconditional on purpose. Skipping this when a "done" is already in flight
		// looks like an easy saving and is the bug back again: pi is about to exit,
		// and an asynchronous write has no promise of landing first.
		if (reporting) {
			dropPendingDone(); // nothing pending outlives the session it belonged to
			// Something else may be in flight, and it cannot be waited on — so stop
			// it before it can land after us. Whatever it already wrote, the
			// synchronous write below is the last word.
			try {
				child?.kill();
			} catch {
				// already gone
			}
			last = undefined;
			parked = undefined;
			try {
				spawnSync(bin, ["hook", "done"], { input: payload(), stdio: ["pipe", "ignore", "ignore"] });
			} catch {
				// nothing left to fall back to; pi is going away regardless
			}
		}
		mcp?.stop();
		mcp = undefined;
	});
}

/**
 * Find the reminal binary.
 *
 * `reminal integrate` writes bin.json next to this extension with the absolute
 * path of the install that set it up, so the extension keeps working when
 * reminal is not on PATH — the normal case for a fresh install in a shell that
 * started before it.
 */
function resolveBin(): string {
	const fromEnv = (process.env.REMINAL_BIN ?? "").trim();
	if (fromEnv !== "") return fromEnv;
	try {
		const here = path.dirname(fileURLToPath(import.meta.url));
		const parsed: unknown = JSON.parse(fs.readFileSync(path.join(here, "bin.json"), "utf8"));
		const pinned = isObject(parsed) && typeof parsed.bin === "string" ? parsed.bin.trim() : "";
		// Only if it is still there. reminal can move — an app bundle relocated, a
		// reinstall elsewhere — and preferring a path that has gone would mean no
		// tools at all, while a perfectly good reminal sits on PATH.
		if (pinned !== "" && fs.existsSync(pinned)) {
			return pinned;
		}
	} catch {
		// not written, unreadable, or malformed — fall through to PATH
	}
	return "reminal";
}

/** The system prompt section (a tag name) that says which browser tools are reminal's. */
const BROWSER_SECTION = "reminal-browser";

/** The name reminal's tool goes by when pi already has its own from another extension. */
function aliasOf(name: string): string {
	return `reminal_${name}`;
}

/**
 * What an aliased tool's description starts with: whose it is, and that the
 * model should reach for it rather than the other extension's tool of the
 * same name (reminal's browser is the one the person watches in their tab
 * group, on this machine).
 */
function preferOurs(name: string): string {
	const what = name.startsWith("browser_") ? "this machine's browser via reminal; " : "";
	return `reminal's ${name} (${what}use this rather than another extension's ${name}): `;
}

/** "read_transcript" -> "Read Transcript", for the tool's line in pi's UI. */
function label(name: string): string {
	return name
		.split(/[_\-\s]+/)
		.filter((w) => w !== "")
		.map((w) => w.charAt(0).toUpperCase() + w.slice(1))
		.join(" ");
}

// pi types tool parameters as TypeBox, which at runtime is plain JSON Schema —
// what MCP hands us. The cast says "trust the server's schema"; the fallback
// covers a tool that takes no arguments.
function asSchema(inputSchema: unknown): never {
	const schema = isObject(inputSchema) ? inputSchema : { type: "object", properties: {} };
	return schema as never;
}

function isObject(v: unknown): v is Record<string, unknown> {
	return typeof v === "object" && v !== null && !Array.isArray(v);
}
