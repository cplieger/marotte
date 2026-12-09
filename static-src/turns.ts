// The turn projection: the store's `TurnState` per turn read into the `Turn`s the transcript
// renders. Nothing INFERS a boundary: the store already partitioned entries, an ordinal is
// `turn_open.n`, a verdict `turn_close.outcome`. Pure and DOM-free.

import { callIDOfToolResult } from "./entry-ids.js";
import { askBucket, type AskBucket } from "./interaction.js";
import { defaultFailureReason, severityOf } from "./turn-severity.js";
import { hookRenders, hookStatusShown } from "./hook-fold.js";
import { isWakingRow } from "./waking-rows.js";
import { turnRevision } from "./turn-revision.js";
import type {
  AnyEntry,
  Entry,
  EntryKind,
  EntryPayload,
  EntryPrompt,
  EntrySteer,
  EntryToolCall,
  EntryToolResult,
  EntryTurnClose,
  EntryTurnOpen,
  FileChange,
  KindedEntry,
  OpenEntry,
  ToolKind,
  TurnState,
} from "./types.js";
import type {
  ContextBreakdown,
  EntryTurnWake,
  TurnFirstOutput,
  TurnOutcome,
  WakeSteer,
} from "./wire/types.gen.js";

/** A turn's result, as scannable colour down the transcript. Re-exported from the generated wire
 *  types (the rule exists in both languages). `running` is the member no `turn_close` carries: a
 *  turn with no close IS running, since crash-orphaned turns are closed before the log is served. */
export type { TurnOutcome };

// --- Reading an entry ---

/** Narrow an entry to its kind. The wire types `payload` as `unknown`, because Go's
 *  own field is an `any` chosen by `Kind`; every other module asks by kind and gets a
 *  typed payload. */
export function isEntryKind<K extends EntryKind>(e: Entry, kind: K): e is KindedEntry<K> {
  return e.kind === kind;
}

/** This entry's payload when it is of `kind`, else undefined. */
export function payloadOf<K extends EntryKind>(e: Entry, kind: K): EntryPayload[K] | undefined {
  return isEntryKind(e, kind) ? e.payload : undefined;
}

/** Whether `e` is a sub-agent's `model_fallback`, which never moves the chat's model and is not shown. */
export function isSubagentFallback(e: Entry): boolean {
  return payloadOf(e, "model_fallback")?.subagent === true;
}

/** Whether `e` is a `model_fallback` that moved its turn to a model: a decline (a `reason`) moved nothing. */
export function appliedFallback(e: Entry): boolean {
  const p = payloadOf(e, "model_fallback");
  return p !== undefined && (p.to ?? "") !== "" && (p.reason ?? "") === "";
}

/** The entry as a discriminated union, so a dispatcher's switch is total by type.
 *  The one unchecked kind-to-payload cast in the client's entry path: `decodeEntry`
 *  validates the envelope and leaves `payload` as the server wrote it. */
export function entryUnion(e: Entry): AnyEntry {
  return e as AnyEntry;
}

/** A turn's opening entry. Absent only for a `TurnState` built by a caller that
 *  never saw its `turn_open` — a hole, which the store answers with a range read. */
export function turnOpenOf(t: TurnState): EntryTurnOpen | undefined {
  const first = t.entries[0];
  return first === undefined ? undefined : payloadOf(first, "turn_open");
}

/** Whether the reader typed this prompt: the server's `typed` bit, which the command door sets on a prompt the
 *  message box sent (its `composer` field) with no caller and no display label (QueuedPrompt.Typed). Recall and the
 *  rewind prefill read only this bit. */
export function promptTypedByReader(p: EntryPrompt | undefined): p is EntryPrompt {
  return p?.typed === true;
}

/** Whether the reader typed this steer: the server's `typed` bit, set on a user-origin steer every row of which
 *  the message box sent with no caller (QueuedPrompt.Typed). */
export function steerTypedByReader(s: EntrySteer | undefined): s is EntrySteer {
  return s?.origin === "user" && s.typed === true;
}

/** A turn's close, from the cached index when the store recorded one and a backward
 *  scan otherwise — a `turn_close` is an ordinary entry and is almost always last. */
export function turnCloseOf(t: TurnState): EntryTurnClose | undefined {
  const at = t.closeAt;
  if (at !== undefined) {
    const e = t.entries[at];
    if (e !== undefined) {
      return payloadOf(e, "turn_close");
    }
  }
  return closeOfBody(t.entries);
}

/** The `turn_close` in a projected body, for a consumer holding a `Turn`. */
export function closeOfBody(body: readonly Entry[]): EntryTurnClose | undefined {
  for (let i = body.length - 1; i >= 0; i--) {
    const e = body[i];
    if (e !== undefined && isEntryKind(e, "turn_close")) {
      return e.payload;
    }
  }
  return undefined;
}

// --- The projection ---

/** The store fields a projection reads, structurally, so this pure module needs
 *  no `Session`. */
export interface TurnSource {
  readonly turns: ReadonlyMap<string, TurnState>;
  readonly turn_order: readonly string[];
  /** The entry the newest compaction summarized through. */
  readonly compaction_watermark?: string;
}

export interface Turn {
  /** Reconcile key: the turn's own id, which every one of its entries names. */
  id: string;
  /** The turn's 1-based SESSION-ABSOLUTE ordinal, read off `turn_open.n`. Assigned
   *  by the appender at open time and stored, so a paginated window and the rail's
   *  index agree by construction rather than by a join. */
  n: number;
  /** The reader's prompt. Absent when the turn was not reader-initiated (a
   *  run-completion wake, a wire bracket), in which case the header renders a typed
   *  trigger line instead of putting words in the reader's mouth. */
  trigger: EntryPrompt | undefined;
  /** Everything the trigger caused: the turn's entries after `turn_open` in `seq`
   *  order, with `turn_close` among them as an ordinary entry. */
  body: readonly Entry[];
  /** Each lane's OPEN entry, verbatim from the store. It never reaches the log (no `seq`, no
   *  position), so it sits beside `body` and renders at its lane's tail. Empty on settled turns. */
  openEntries: ReadonlyMap<string, OpenEntry>;
  /** Turn start — the `turn_open`'s own append stamp. Metadata, never compared. */
  ts: number;
  outcome: TurnOutcome;
  /** The NEXT turn's prompt, which a rewind from this turn's footer addresses: KAS drops the given
   *  message and everything after, so keeping turn N means addressing N+1's prompt. Undefined on the
   *  last turn and when the next turn has no prompt. */
  rewindTo: EntryPrompt | undefined;
  /** This turn's own prompt, which a branch from its footer forks after: KAS keeps the addressed
   *  turn through its end. Undefined when the turn has no prompt, and on a turn at or before the one
   *  holding the compaction watermark, because KAS forks only the messages a compaction left. */
  branchFrom: EntryPrompt | undefined;
  /** What started an agent-initiated turn: its first lane-`""` `turn_wake`, with every run the chat's
   *  `run_named` entries name filled in (`namedWake`). Undefined for a prompt turn. */
  wake?: EntryTurnWake | undefined;
}

/** Each run's name from the held turns' `run_named` entries, newest last. */
function runNamesOf(src: TurnSource): ReadonlyMap<string, string> {
  const names = new Map<string, string>();
  for (const id of src.turn_order) {
    for (const e of src.turns.get(id)?.entries ?? []) {
      const n = payloadOf(e, "run_named");
      if (n !== undefined && n.run !== "" && n.name !== "") {
        names.set(n.run, n.name);
      }
    }
  }
  return names;
}

/** `w` with every run it left unnamed named from `names` (`marotte.NamedWake`); `w` is not changed. */
export function namedWake(w: EntryTurnWake, names: ReadonlyMap<string, string>): EntryTurnWake {
  const name = (run: string | undefined, recorded: string | undefined): string | undefined =>
    recorded !== undefined && recorded !== "" ? recorded : names.get(run ?? "");
  const runName = name(w.run, w.run_name);
  return {
    ...w,
    ...(runName === undefined ? {} : { run_name: runName }),
    ...(w.steers === undefined
      ? {}
      : {
          steers: w.steers.map((s): WakeSteer => {
            const n = name(s.run, s.run_name);
            return n === undefined ? s : { ...s, run_name: n };
          }),
        }),
  };
}

function rawWakeOf(state: TurnState, open: EntryTurnOpen): EntryTurnWake | undefined {
  if (open.prompt !== undefined) {
    return undefined;
  }
  for (const e of state.entries) {
    if (e.kind === "turn_wake" && (e.lane ?? "") === "") {
      return payloadOf(e, "turn_wake");
    }
  }
  return undefined;
}

/** Whether a turn is DRAWN: the one predicate, twinned by the server's rail index. A reader-opened
 *  turn, a body entry rendering AT ITS OWN POSITION (`entryRenders`, block-window.ts; not an ACK; a
 *  row a later wake draws in its header does not), or the CLIENT-ONLY clause: an open lane-`""`
 *  entry, so a headerless turn's streaming first text has a card to mount into. */
export function turnIsDrawn(t: TurnState): boolean {
  const open = turnOpenOf(t);
  if (open === undefined) {
    return false;
  }
  if (open.source === "prompt" || open.source === "empty_retry") {
    return true;
  }
  if (t.openEntries.has("")) {
    return true;
  }
  // The plan clause cannot flip the verdict, because the FIRST plan reached is the
  // turn's first and returns true. It is written literally so the predicate reads
  // as its own statement rather than as a simplification of it.
  let plans = 0;
  for (let i = 1; i < t.entries.length; i++) {
    const e = t.entries[i];
    if (e === undefined || (e.lane ?? "") !== "") {
      continue;
    }
    if (
      e.kind === "turn_bind" ||
      e.kind === "turn_wake" ||
      e.kind === "run_named" ||
      e.kind === "tool_result" ||
      e.kind === "tool_ran" ||
      e.kind === "turn_close" ||
      e.kind === "step_graded" ||
      e.kind === "reconciled" ||
      e.kind === "steer_delivered" ||
      e.kind === "steer_cleared" ||
      (e.kind === "steer" && isWakingRow(e)) ||
      isSubagentFallback(e)
    ) {
      continue;
    }
    if (e.kind === "plan") {
      plans++;
      if (plans > 1) {
        continue;
      }
    }
    return true;
  }
  return false;
}

const bodies = new WeakMap<TurnState, { rev: number; len: number; body: readonly Entry[] }>();

/**
 * `state`'s entries after `turn_open`, as ONE array for as long as they hold: the same count and no `touchTurn`
 * between two reads. A `bodyMemo` value is then current exactly while its array is the one projected.
 */
export function bodyOf(state: TurnState): readonly Entry[] {
  const rev = turnRevision(state);
  const len = state.entries.length;
  const held = bodies.get(state);
  if (held?.rev === rev && held.len === len) {
    return held.body;
  }
  const body = state.entries.slice(1);
  bodies.set(state, { rev, len, body });
  return body;
}

/** The `Turn` one source turn projects to. `rewindTo` and `summarized` are the CALLER's, because
 *  the two projections resolve them from different things: the whole pass reads the list it is
 *  building, a keyed read walks the source from the turn's own index. */
function turnOf(
  id: string,
  state: TurnState,
  open: EntryTurnOpen,
  rewindTo: EntryPrompt | undefined,
  summarized: boolean,
  names: () => ReadonlyMap<string, string>,
): Turn {
  const body = bodyOf(state);
  const wake = rawWakeOf(state, open);
  return {
    wake: wake === undefined ? undefined : namedWake(wake, names()),
    id,
    n: open.n,
    trigger: open.prompt,
    body,
    openEntries: state.openEntries,
    ts: state.entries[0]?.ts ?? 0,
    outcome: closeOfBody(body)?.outcome ?? "running",
    rewindTo,
    branchFrom: summarized ? undefined : open.prompt,
  };
}

/** Read the resident entry log into the turns the transcript renders, in file order,
 *  dropping the turns `turnIsDrawn` refuses. */
export function projectTurns(src: TurnSource): Turn[] {
  const turns: Turn[] = [];
  const names = lazyRunNames(src);
  const summarizedThrough = watermarkTurnAt(src, 0);
  for (const [i, id] of src.turn_order.entries()) {
    const state = src.turns.get(id);
    if (state === undefined) {
      continue;
    }
    const open = turnOpenOf(state);
    if (open === undefined || !turnIsDrawn(state)) {
      continue;
    }
    turns.push(turnOf(id, state, open, undefined, i <= summarizedThrough, names));
  }
  for (let i = 0; i < turns.length; i++) {
    const t = turns[i];
    if (t !== undefined) {
      t.rewindTo = turns[i + 1]?.trigger;
    }
  }
  return turns;
}

/** ONE turn of the source, or undefined when absent or not drawn. For a keyed pass that knows which
 *  turn moved, so a per-frame tool update builds no whole projection; `rewindTo` is resolved too.
 *  `state` stands in for the source's own copy of that turn (a graded close), leaving the rest. */
export function projectTurn(
  src: TurnSource,
  turnID: string,
  state: TurnState | undefined = src.turns.get(turnID),
): Turn | undefined {
  const at = src.turn_order.indexOf(turnID);
  if (at < 0) {
    return undefined;
  }
  if (state === undefined) {
    return undefined;
  }
  const open = turnOpenOf(state);
  if (open === undefined || !turnIsDrawn(state)) {
    return undefined;
  }
  const summarized = watermarkTurnAt(src, at) >= 0;
  return turnOf(turnID, state, open, nextTrigger(src, at), summarized, lazyRunNames(src));
}

function lazyRunNames(src: TurnSource): () => ReadonlyMap<string, string> {
  let names: ReadonlyMap<string, string> | undefined;
  return () => (names ??= runNamesOf(src));
}

/** The `turn_order` index, at or after `from`, of the turn holding the compaction watermark, or -1.
 *  A watermark in no resident turn is older than all of them, because the window is a contiguous
 *  tail, so -1 leaves every resident turn branchable. */
function watermarkTurnAt(src: TurnSource, from: number): number {
  const watermark = src.compaction_watermark ?? "";
  if (watermark === "") {
    return -1;
  }
  for (let i = from; i < src.turn_order.length; i++) {
    const id = src.turn_order[i];
    const state = id === undefined ? undefined : src.turns.get(id);
    if (state?.entries.some((e) => e.id === watermark) === true) {
      return i;
    }
  }
  return -1;
}

/** The trigger of the first DRAWN turn after `at` in file order — a rewind from turn N's
 *  footer addresses turn N+1's prompt, and an undrawn turn between them is not a turn
 *  the reader can see or revert to. */
function nextTrigger(src: TurnSource, at: number): EntryPrompt | undefined {
  for (let i = at + 1; i < src.turn_order.length; i++) {
    const id = src.turn_order[i];
    const state = id === undefined ? undefined : src.turns.get(id);
    if (state === undefined || !turnIsDrawn(state)) {
      continue;
    }
    return turnOpenOf(state)?.prompt;
  }
  return undefined;
}

// --- The ledger ---

/** Per-turn ledger inputs: what `turn_close` carries plus the turn's tool totals. `changedFiles` is
 *  the close's cumulative map verbatim; one turn has one close, so nothing merges. */
interface TurnLedger {
  credits: number;
  elapsedMs: number;
  changedFiles: Record<string, FileChange>;
  /** The model(s) that answered, distinct and in emission order: the turn's
   *  `model_switched` entries closed with `turn_close.model`, which records only the
   *  model that finished. Empty renders nothing rather than "unknown". */
  models: string[];
  /** Time INSIDE tool calls: Σ settled `tool_result.duration_ms`. ZERO MEANS NOBODY STAMPED ONE. Calls
   *  overlap, so it is not bounded by `elapsedMs` and a derived model time can go negative. */
  toolMs: number;
  /** How many calls of each kind the turn made. PARTIAL over `ToolKind`: a kind with
   *  no calls has NO ENTRY, which is not an entry reading zero. */
  kindCounts: Partial<Record<ToolKind, number>>;
  /** Delegates the turn dispatched, and Σ their settled durations. Counted off the
   *  invocation's `agent_subtask_id`, so it counts the calls that OPEN a delegate
   *  and not the nested calls the delegate then made. */
  delegateCount: number;
  delegateMs: number;
  /** When the turn began and when its last entry landed, 0 for a turn that sealed
   *  nothing. NOT `startedAt + elapsedMs`: these are append stamps while `elapsed_ms`
   *  is the agent's own duration, and nothing on the wire carries a turn end. */
  startedAt: number;
  endedAt: number;
  /** The wire's stop reason verbatim, and whether the model stopped at a bound. "" and
   *  `false` mean NOTHING STAMPED THEM. A `string`, because the upstream vocabulary is
   *  OPEN: a reader renders it, and `outcome` and `truncated` are what it decides on. */
  stopReasonRaw: string;
  truncated: boolean;
  /** How the turn's asks were answered, off each `tool_result.interaction`. Partial
   *  like `kindCounts`: no entry is not an entry reading zero. */
  asks: Partial<Record<AskBucket, number>>;
  /** The rest are `turn_close`'s verbatim; empty or undefined means KAS sent none. */
  requestIds: string[];
  recoveries: string[];
  steering: string[];
  engineErrorClass: string;
  engineErrorSource: string;
  contextBreakdown: ContextBreakdown | undefined;
  firstOutput: TurnFirstOutput | undefined;
}

/** Tool kinds that mean "a command ran". `execute` and `shell` are the two KAS
 *  actually emits for a shell invocation; `command` is in the wire enum and is
 *  counted for completeness rather than because it has been observed. */
export const COMMAND_KINDS: ReadonlySet<ToolKind> = new Set<ToolKind>([
  "execute",
  "shell",
  "command",
]);

export function turnLedger(t: Turn): TurnLedger {
  const close = closeOfBody(t.body);
  const led: TurnLedger = {
    credits: close?.credits ?? 0,
    elapsedMs: close?.elapsed_ms ?? 0,
    changedFiles: close?.changed_files ?? {},
    models: [],
    toolMs: 0,
    kindCounts: {},
    delegateCount: 0,
    delegateMs: 0,
    startedAt: t.ts,
    endedAt: t.body[t.body.length - 1]?.ts ?? 0,
    stopReasonRaw: close?.stop_reason_raw ?? "",
    truncated: close?.truncated ?? false,
    asks: {},
    requestIds: close?.request_ids ?? [],
    recoveries: close?.recoveries ?? [],
    steering: close?.steering ?? [],
    engineErrorClass: close?.engine_error_class ?? "",
    engineErrorSource: close?.engine_error_source ?? "",
    contextBreakdown: close?.context_breakdown,
    firstOutput: close?.first_output,
  };
  const delegateCalls = new Set<string>();
  const noteModel = (m: string): void => {
    if (m !== "" && !led.models.includes(m)) {
      led.models.push(m);
    }
  };
  for (const e of t.body) {
    const call = payloadOf(e, "tool_call");
    if (call !== undefined) {
      countCall(led, call);
      if ((call.agent_subtask_id ?? "") !== "") {
        delegateCalls.add(call.id);
      }
      continue;
    }
    const result = payloadOf(e, "tool_result");
    if (result !== undefined) {
      countResult(led, e.id, result, delegateCalls);
      continue;
    }
    const switched = payloadOf(e, "model_switched");
    if (switched !== undefined) {
      noteModel(switched.from);
      noteModel(switched.to);
    }
  }
  noteModel(close?.model ?? "");
  return led;
}

function countCall(led: TurnLedger, call: EntryToolCall): void {
  // A steering box is KAS loading documents, not a tool the agent called; the close's list counts it.
  if (call.kind === "steering" || (call.kind === "hook" && !hookRenders(call, hookStatusShown()))) {
    return;
  }
  led.kindCounts[call.kind] = (led.kindCounts[call.kind] ?? 0) + 1;
  if ((call.agent_subtask_id ?? "") !== "") {
    led.delegateCount++;
  }
}

function countResult(
  led: TurnLedger,
  entryID: string,
  result: EntryToolResult,
  delegateCalls: ReadonlySet<string>,
): void {
  const ms = result.duration_ms ?? 0;
  led.toolMs += ms;
  if (result.interaction !== undefined) {
    const bucket = askBucket(result.interaction);
    led.asks[bucket] = (led.asks[bucket] ?? 0) + 1;
  }
  const callID = callIDOfToolResult(entryID);
  if (callID !== null && delegateCalls.has(callID)) {
    led.delegateMs += ms;
  }
}

// --- Per-turn reads the renderer and the rail share ---

/** The stable DOM id a turn anchor targets, computed by more than one surface. A SESSION anchor,
 *  matching the rail's `TurnSummary.n` and the permalink fragment (`route-path.ts` parses
 *  `#turn-<n>`, `route-apply.ts` lands it through the rail's jump). */
export function turnAnchorID(n: number): string {
  return `turn-${String(n)}`;
}

/** What a turn that did not end cleanly SAYS; "" for clean or running. A CANCELLED turn says
 *  nothing (its footer reads "Cancelled"); tested on the OUTCOME, since `unknown` shares its severity
 *  and must keep speaking. `failure_reason` first, then the outcome's default sentence. This notice
 *  owns the prose, present in both fold states. */
export function turnFailureText(t: Turn): string {
  const severity = severityOf(t.outcome);
  if (severity === "clean" || severity === "running") {
    return "";
  }
  if (t.outcome === "cancelled") {
    return "";
  }
  const close = closeOfBody(t.body);
  const reason = (close?.failure_reason ?? "").trim();
  return reason !== "" ? reason : defaultFailureReason(t.outcome);
}

const BOUND_TEXT = new Map<string, string>([
  ["max_tokens", "The answer was cut off at the output limit."],
]);

/** What a turn the model stopped at a bound SAYS beside its clean grade; "" for any other turn.
 *  `truncated` decides and the raw stop reason only names the bound, so a reason outside the
 *  known bound still speaks. */
export function turnBoundText(t: Turn): string {
  const close = closeOfBody(t.body);
  if (close?.truncated !== true) {
    return "";
  }
  return BOUND_TEXT.get(close.stop_reason_raw ?? "") ?? "The turn stopped at a limit.";
}
