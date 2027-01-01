// The one agent engine's status (GET /api/engine and the engine_status event), its banner, the confirmed restart,
// and the restart hints on the engine-wide Settings rows.

import { signal, type ReadonlySignal } from "@cplieger/reactive";
import { apiGetTyped } from "./api-client.js";
import { GLOBAL_BANNER, clearBannerCodes, showBanner } from "./banner-stack.js";
import { confirm } from "./confirm.js";
import { restartEngine } from "./actions/settings.js";
import { decodeEngineStatus } from "./wire/decoders.gen.js";
import type { EngineBusy, EngineExit, EngineStatus } from "./wire/types.gen.js";
import { maybeEl } from "./dom.js";
import { BUS_ENGINE_READY, emitBus } from "./bus.js";

/** The last status the server reported; null until the first answer. */
const engineStatus = signal<EngineStatus | null>(null);

/** The engine status shown, for a surface that repaints on it. */
export const shownEngineStatus: ReadonlySignal<EngineStatus | null> = engineStatus;

/** The reasons that name no Settings row (internal/marotte EngineReason*). */
const REASON_KIRO_CLI_VERSION = "kiro_cli_version";
const REASON_ACCOUNT_SWITCH = "account_switch";
const REASON_SIGN_OUT = "sign_out";
const REASON_API_KEY = "api_key";
const REASON_IDENTITY_PROVIDER = "identity_provider";
const REASON_SECRET_STORE = "secret_store";
const NO_ROW: ReadonlySet<string> = new Set([
  REASON_KIRO_CLI_VERSION,
  REASON_ACCOUNT_SWITCH,
  REASON_SIGN_OUT,
  REASON_API_KEY,
  REASON_IDENTITY_PROVIDER,
  REASON_SECRET_STORE,
]);

interface EngineRow {
  readonly label: string;
  readonly controlID: string;
}

/** Each engine-wide Settings row, keyed by the setting key the server names as a restart reason. */
const ENGINE_ROWS: ReadonlyMap<string, EngineRow> = new Map([
  ["knowledge_enabled", { label: "Knowledge base search", controlID: "flag-knowledge" }],
  ["knowledge_index_type", { label: "Knowledge index type", controlID: "knowledge-index-type" }],
  [
    "knowledge_include_patterns",
    { label: "Knowledge files to include", controlID: "knowledge-include-patterns" },
  ],
  [
    "knowledge_exclude_patterns",
    { label: "Knowledge files to skip", controlID: "knowledge-exclude-patterns" },
  ],
  ["knowledge_max_files", { label: "Knowledge file limit", controlID: "knowledge-max-files" }],
  ["knowledge_chunking", { label: "Knowledge passage size", controlID: "knowledge-chunk-size" }],
  ["model_fallback_enabled", { label: "Model fallback", controlID: "flag-model-fallback" }],
  [
    "steering_reminders_enabled",
    { label: "Steering reminders", controlID: "flag-steering-reminders" },
  ],
  ["code_analysis_enabled", { label: "Kiro Code Analysis", controlID: "flag-code-analysis" }],
  [
    "code_intelligence_enabled",
    { label: "Code intelligence", controlID: "flag-code-intelligence" },
  ],
  ["code_review_enabled", { label: "Kiro reviewer", controlID: "flag-code-review" }],
  ["auto_routing", { label: "Auto model routing", controlID: "auto-routing" }],
  ["auto_delegation", { label: "Smart helper models", controlID: "auto-delegation" }],
  [
    "cloudformation_safety_check",
    { label: "AWS CloudFormation safety check", controlID: "cloudformation-safety" },
  ],
  [
    "chat_message_delivery_limit",
    { label: "Messages per exchange", controlID: "chat-message-delivery-limit" },
  ],
  ["telemetry.enabled", { label: "kiro-cli telemetry", controlID: "flag-telemetry" }],
  ["engine_heap_mib", { label: "Agent engine memory limit", controlID: "engine-heap-mib" }],
  [
    "agent_command_memory_mib",
    { label: "Agent command memory limit", controlID: "agent-command-memory-mib" },
  ],
  ["debug_logs", { label: "Debug logs", controlID: "flag-debug-logs" }],
  [
    "high_throughput_optimizations",
    { label: "High throughput optimizations", controlID: "flag-high-throughput" },
  ],
  ["workspace_trust", { label: "Workspace trust", controlID: "workspace-trust" }],
  ["bridge_env", { label: "Variables that pass through", controlID: "bridge-env" }],
  ["acp_args", { label: "Flags for kiro-cli", controlID: "acp-args" }],
]);

/** The Settings row a restart reason names, or null for a reason with no row (a kiro-cli version, an account, a
 *  sign-out). */
export function reasonRow(reason: string): EngineRow | null {
  return ENGINE_ROWS.get(reason) ?? null;
}

const LIST = new Intl.ListFormat("en-US", { type: "conjunction" });

/** The pending banner's sentence for `reasons`. */
export function restartPendingText(reasons: readonly string[]): string {
  const version = reasons.includes(REASON_KIRO_CLI_VERSION);
  const account = reasons.includes(REASON_ACCOUNT_SWITCH);
  const signOut = reasons.includes(REASON_SIGN_OUT);
  const provider = reasons.includes(REASON_IDENTITY_PROVIDER);
  const settings = reasons.filter((r) => !NO_ROW.has(r));
  const sentences: string[] = [];
  if (settings.length > 0 || reasons.length === 0) {
    const labels = settings.map((r) => reasonRow(r)?.label);
    sentences.push(
      labels.length > 0 && labels.every((l) => l !== undefined)
        ? `Some settings apply after the agent engine restarts: ${LIST.format(labels)}.`
        : "Some settings apply after the agent engine restarts.",
    );
  }
  if (version) {
    sentences.push("A new kiro-cli version applies after the agent engine restarts.");
  }
  if (account) {
    sentences.push("The new Kiro account applies after the agent engine restarts.");
  }
  if (signOut) {
    sentences.push(
      "The sign-out applies after the agent engine restarts: until then a reply that is running can still use the account.",
    );
  }
  if (reasons.includes(REASON_API_KEY)) {
    sentences.push("The change of the API key applies after the agent engine restarts.");
  }
  if (provider) {
    sentences.push("The organization sign-in change applies after the agent engine restarts.");
  }
  if (reasons.includes(REASON_SECRET_STORE)) {
    sentences.push(
      "marotte keeps the sign-ins of MCP servers again after the agent engine restarts.",
    );
  }
  sentences.push("It restarts by itself when nothing is running.");
  return sentences.join(" ");
}

function count(n: number, one: string, many: string): string {
  return `${String(n)} ${n === 1 ? one : many}`;
}

/** How many groups a confirmation list names before it counts the rest. */
const LISTED = 3;

/** `groups` as one list naming the first LISTED, each with its count past one, then "and N more". */
function listed(groups: readonly { text: string; n: number }[]): string {
  const shown = groups
    .slice(0, LISTED)
    .map((g) => (g.n > 1 ? `${g.text} ×${String(g.n)}` : g.text));
  const rest = groups.slice(LISTED).reduce((sum, g) => sum + g.n, 0);
  return LIST.format(rest > 0 ? [...shown, `${String(rest)} more`] : shown);
}

/** A run the server names with nothing yet. */
const UNNAMED_RUN = "a workflow";

/** Busy runs grouped by what the confirmation calls them, named runs first. */
function runGroups(runs: EngineBusy["runs"]): { text: string; n: number }[] {
  const groups = new Map<string, { text: string; n: number; named: boolean }>();
  for (const r of runs) {
    const name = r.name === "" ? UNNAMED_RUN : r.name;
    const chat = r.chat_name ?? "";
    const text = chat === "" ? name : `${name} (${chat})`;
    const g = groups.get(text);
    if (g === undefined) {
      groups.set(text, { text, n: 1, named: r.name !== "" });
    } else {
      g.n += 1;
    }
  }
  const all = [...groups.values()];
  return [...all.filter((g) => g.named), ...all.filter((g) => !g.named)];
}

/** Whether a restart now interrupts anything. */
export function interrupts(busy: EngineBusy): boolean {
  return busy.turns.length > 0 || busy.runs.length > 0 || busy.jobs.length > 0;
}

/** The confirmation's text: what a restart now interrupts, or that marotte could not read it (`busy` null). */
export function restartConfirmText(busy: EngineBusy | null): string {
  if (busy === null) {
    return "marotte could not read what is running: any running reply and background job stops, and running workflows pause and resume by themselves.";
  }
  const chats = busy.turns.map((t) => ({ text: t.name === "" ? "Untitled chat" : t.name, n: 1 }));
  const runs = busy.runs.length;
  if (!interrupts(busy)) {
    return "Nothing is running, so nothing is interrupted.";
  }
  const parts: string[] = [];
  if (chats.length > 0) {
    parts.push(`stops the reply in ${count(chats.length, "chat", "chats")}: ${listed(chats)}`);
  }
  if (runs > 0) {
    parts.push(
      `pauses ${count(runs, "workflow run", "workflow runs")}: ${listed(runGroups(busy.runs))}, which ${runs === 1 ? "resumes by itself" : "resume by themselves"}`,
    );
  }
  if (busy.jobs.length > 0) {
    const jobs = busy.jobs.map((j) => ({ text: `${j.description} (${j.chat_name})`, n: 1 }));
    parts.push(`ends ${count(jobs.length, "background job", "background jobs")}: ${listed(jobs)}`);
  }
  return `Restarting ${parts.join(", and ")}.`;
}

const PENDING_CODE = "engine_restart_pending";
const RESTARTING_CODE = "engine_restarting";
const DOWN_CODE = "engine_down";
const RESTARTING_TEXT = "The agent engine is restarting.";
const UNAVAILABLE_TEXT =
  "kiro-cli is not installed or could not be found, so the agent engine cannot start. /healthz says why.";

/** The sentence for each cause internal/marotte EngineExit.Cause names that the user can remedy. */
const CAUSE_TEXT: ReadonlyMap<string, string> = new Map([
  [
    "no_space",
    "A disk the agent engine writes to is full (no space left on device). Free space, then choose Restart now in Settings.",
  ],
  [
    "task_limit",
    "The container refused the agent engine a new process or thread, usually a pids limit. Raise or remove the limit, then choose Restart now in Settings.",
  ],
  [
    "js_heap_oom",
    "The agent engine ran out of JavaScript memory. Raise Agent engine memory limit in Settings.",
  ],
  [
    "workspace_trust_unsupported",
    "Workspace trust set to Untrusted needs kiro-cli 3.9.0 or later. Choose Trusted in Settings, or install a newer kiro-cli.",
  ],
  [
    "workspace_trust_unknown",
    "marotte cannot tell which Workspace trust you chose: what is saved is neither Trusted nor Untrusted. Choose Workspace trust in Settings again.",
  ],
]);

const THROUGHPUT_OFF_CODE = "engine_high_throughput_off";
const THROUGHPUT_OFF_LEAD = "The agent engine runs without the high throughput optimizations.";

/** The sentence for each reason internal/marotte EngineStatus.HighThroughputOff names. */
const THROUGHPUT_OFF_TEXT: ReadonlyMap<string, string> = new Map([
  [
    "node_path_set",
    "KIRO_KAS_NODE_PATH is set in marotte's environment, so kiro-cli runs that Node.js.",
  ],
  [
    "server_path_set",
    "KIRO_KAS_SERVER_PATH is set in marotte's environment, so marotte cannot find kiro-cli's own Node.js.",
  ],
  ["cli_unreadable", "marotte cannot read which Node.js this kiro-cli bundles."],
  ["launcher_unknown", "marotte cannot find its own program file, which starts Node.js."],
  ["node_unverified", "The Node.js kiro-cli unpacked cannot be read or is not the one it bundles."],
  [
    "node_version",
    "This kiro-cli bundles a Node.js version the optimizations were not tested on, or its Node.js cannot report its version.",
  ],
]);

/** The banner's sentence for why the engine runs without the optimizations; a reason this client does not know still
 *  shows the lead. */
function throughputOffText(reason: string): string {
  const why = THROUGHPUT_OFF_TEXT.get(reason);
  return why === undefined ? THROUGHPUT_OFF_LEAD : `${THROUGHPUT_OFF_LEAD} ${why}`;
}

function paintThroughputBanner(s: EngineStatus | null): void {
  const reason = s?.state === "ready" ? (s.high_throughput_off ?? "") : "";
  if (reason === "") {
    clearBannerCodes(GLOBAL_BANNER, [THROUGHPUT_OFF_CODE]);
    return;
  }
  showBanner(GLOBAL_BANNER, THROUGHPUT_OFF_CODE, throughputOffText(reason), "warning", false);
}

/** `exit_code=N` or `signal=NAME` as the banner words it, or null for a status it does not know. */
function exitWords(exit: string | undefined): string | null {
  const [kind, value] = (exit ?? "").split("=", 2);
  if (value === undefined || value === "") {
    return null;
  }
  if (kind === "exit_code") {
    return `exit code ${value}`;
  }
  return kind === "signal" ? `signal ${value}` : null;
}

/** The down banner's sentence for the engine's last end, worded from its cause and exit status alone. A failed
 *  start names its exit status, then the known cause's remedy. */
function downText(lastExit: EngineExit | undefined): string {
  const cause = CAUSE_TEXT.get(lastExit?.cause ?? "");
  if (lastExit?.reason !== "initialize_failed") {
    return cause ?? RESTARTING_TEXT;
  }
  const exit = exitWords(lastExit.exit);
  const status = exit === null ? "" : ` (${exit})`;
  const stalled =
    lastExit.cause === "relay_write_timeout" ? " kiro-cli timed out writing to it." : "";
  const remedy = cause === undefined ? "" : ` ${cause}`;
  return `The agent engine could not start${status}.${stalled}${remedy}`;
}

/** What a restart now interrupts, as a confirmation's body and variant. The fresh read matters: busy is broadcast
 *  only while a restart is pending, so the last event may be stale. */
export async function restartImpact(): Promise<{
  body: string;
  variant: "destructive" | "normal";
}> {
  const fresh = await readEngineStatus();
  const busy = fresh?.busy ?? null;
  return {
    body: restartConfirmText(busy),
    variant: busy === null || interrupts(busy) ? "destructive" : "normal",
  };
}

/** Ask what a restart interrupts, confirm it, then request it. */
export async function requestRestart(): Promise<void> {
  const impact = await restartImpact();
  const ok = await confirm({
    title: "Restart the agent engine?",
    body: impact.body,
    confirmLabel: "Restart now",
    variant: impact.variant,
  });
  if (ok) {
    await restartEngine.dispatch(undefined);
  }
}

function paintBanner(s: EngineStatus | null): void {
  if (s === null) {
    clearBannerCodes(GLOBAL_BANNER, [PENDING_CODE, RESTARTING_CODE, DOWN_CODE]);
    return;
  }
  if (s.state === "restarting" || s.state === "down") {
    const code = s.state === "down" ? DOWN_CODE : RESTARTING_CODE;
    clearBannerCodes(GLOBAL_BANNER, [
      PENDING_CODE,
      code === DOWN_CODE ? RESTARTING_CODE : DOWN_CODE,
    ]);
    let text = RESTARTING_TEXT;
    if (code === DOWN_CODE) {
      text = s.unavailable ? UNAVAILABLE_TEXT : downText(s.last_exit);
    }
    showBanner(GLOBAL_BANNER, code, text, code === DOWN_CODE ? "warning" : "info", false);
    return;
  }
  // A start after a failure is still the restart the banner names: clearing it here blinks it on
  // every retry of an engine that keeps failing. At boot no engine banner is up.
  if (s.state !== "starting") {
    clearBannerCodes(GLOBAL_BANNER, [RESTARTING_CODE, DOWN_CODE]);
  }
  if (!s.restart.pending) {
    clearBannerCodes(GLOBAL_BANNER, [PENDING_CODE]);
    return;
  }
  showBanner(GLOBAL_BANNER, PENDING_CODE, restartPendingText(s.restart.reasons), "info", false, {
    label: "Restart now",
    onClick: () => {
      void requestRestart();
    },
  });
}

const HINT_CLASS = "engine-restart-hint";

/** Give each engine-wide row its restart hint once, and its inline Restart now while the row's key is pending. */
export function paintEngineRows(s: EngineStatus | null): void {
  const pending = s?.restart.pending === true && s.state === "ready" ? s.restart.reasons : [];
  for (const [key, row] of ENGINE_ROWS) {
    const hintID = `${row.controlID}-engine-hint`;
    let hint = maybeEl(hintID);
    const control = maybeEl(row.controlID);
    if (hint === null && control !== null) {
      const option = control.closest(".section-option");
      const anchor = [...(option?.querySelectorAll(".section-hint") ?? [])].at(-1);
      if (option === null || anchor === undefined) {
        continue;
      }
      hint = document.createElement("p");
      hint.id = hintID;
      hint.className = `section-hint ${HINT_CLASS}`;
      const text = document.createElement("span");
      text.textContent = "Applies after the agent engine restarts.";
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "btn-small engine-restart-now hidden";
      btn.textContent = "Restart now";
      btn.addEventListener("click", () => {
        void requestRestart();
      });
      hint.append(text, btn);
      anchor.after(hint);
      // Every box of the row, as the passage size row saves one setting from two.
      for (const box of option.querySelectorAll("input, select")) {
        const described = box.getAttribute("aria-describedby");
        box.setAttribute(
          "aria-describedby",
          described === null ? hintID : `${described} ${hintID}`,
        );
      }
    }
    hint?.querySelector(".engine-restart-now")?.classList.toggle("hidden", !pending.includes(key));
  }
}

/** The Settings section's Restart now is offered in every state but a restart already under way: in `down` it wakes
 *  the server's respawn backoff at once. */
function paintSettingsControl(s: EngineStatus | null): void {
  const btn = maybeEl<HTMLButtonElement>("engine-restart");
  if (btn !== null) {
    btn.disabled = s?.state === "restarting";
  }
}

/** Whether `next` is newer than `held` in `EngineStatusVersion`'s order. Across processes that order is the wall
 *  clock's, which can step back, so `reconcileEngineStatus` owns a replaced process. */
export function isNewerStatus(next: EngineStatus, held: EngineStatus | null): boolean {
  if (held === null) {
    return true;
  }
  if (next.version.boot_ms !== held.version.boot_ms) {
    return next.version.boot_ms > held.version.boot_ms;
  }
  return next.version.seq > held.version.seq;
}

function paint(s: EngineStatus | null): void {
  paintBanner(s);
  paintThroughputBanner(s);
  paintEngineRows(s);
  paintSettingsControl(s);
}

/** Paint `s` unless the status shown is newer: the GET and the event arrive in any order. One that brings the engine
 *  to ready from another state, or from none shown, emits BUS_ENGINE_READY. */
export function adoptEngineStatus(s: EngineStatus): void {
  const held = engineStatus.peek();
  if (!isNewerStatus(s, held)) {
    return;
  }
  engineStatus.value = s;
  paint(s);
  if (s.state === "ready" && held?.state !== "ready") {
    emitBus(BUS_ENGINE_READY);
  }
}

/** Counts the reconciles so far; a GET answer is adopted only in the count it was asked in. */
let connection = 0;

/** The newest status of the current connection once the read lands (null if it has none), or null when the read
 *  failed with no reconcile since: never an answer from a replaced process. A failed read keeps what is shown. */
export async function readEngineStatus(signal?: AbortSignal): Promise<EngineStatus | null> {
  const askedIn = connection;
  const s = await apiGetTyped("/api/engine", decodeEngineStatus, signal);
  if (askedIn === connection) {
    if (s === null) {
      return null;
    }
    adoptEngineStatus(s);
  }
  return engineStatus.peek();
}

/** Re-read after the stream lost its claims. A replaced marotte process reaches every signed-in tab here, as a new
 *  hub epoch, so the held status and every answer still in flight are forgotten first: boot order then only has to
 *  hold inside one connection, and a clock that stepped back across the restart strands nothing. With no status
 *  read or received since, the paint is cleared: what is shown may be the replaced process's. */
export async function reconcileEngineStatus(signal: AbortSignal): Promise<void> {
  connection += 1;
  engineStatus.value = null;
  await readEngineStatus(signal);
  if (engineStatus.peek() === null) {
    paint(null);
  }
}

/** Paint the rows' hints, wire the Settings control and read the status. Once, after sign-in. */
export function initEngineStatus(): void {
  paintEngineRows(engineStatus.peek());
  maybeEl("engine-restart")?.addEventListener("click", () => {
    void requestRestart();
  });
  void readEngineStatus();
}
