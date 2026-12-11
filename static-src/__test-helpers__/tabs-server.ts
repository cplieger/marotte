// A fake tab server: holds the collection, mints opaque ids, bumps the version and emits the
// `tabs_changed` frames, so suites exercise the REAL `tabs.ts`, `tabs-sync.ts` and
// `actions/tabs.ts`. Shared so every suite agrees on the INTERLEAVING, which `mode` sets:
//   - "event-first" (default): the frame lands BEFORE the response resolves.
//   - "response-first": the response resolves first, the frame a macrotask later (the
//     common production order).
//   - "manual": nothing is emitted until `flushFrames()`, for cases about the gap itself.

import { vi } from "vitest";

import type { TabKind, TabSubject, TabsChangedPayload } from "../types.js";
import type { RecentClose, TabList } from "../wire/types.gen.js";

/** Handed in, not imported: the `api-client.js` mock's factory imports THIS module, so a static
 *  `../tabs-sync.js` import deadlocks the mocker silently and the run never starts. */
interface SyncSeam {
  ingest: (frame: TabsChangedPayload) => void;
  /** `unknown`, so the real `listTabs` (which reports whether it adopted) is accepted. */
  list: () => Promise<unknown>;
}

let sync: SyncSeam | null = null;

/** Wire the harness to the real sync layer. Called once per suite, at module
 *  scope, after the mocks are declared. */
export function bindTabsSync(seam: SyncSeam): void {
  sync = seam;
}

function ingest(frame: TabsChangedPayload): void {
  if (sync === null) {
    throw new Error("tabs-server: bindTabsSync was never called");
  }
  sync.ingest(frame);
}

type Interleaving = "event-first" | "response-first" | "manual";

interface Sent {
  type: string;
  payload: Record<string, unknown>;
}

interface State {
  subjects: TabSubject[];
  version: number;
  nextID: number;
  mode: Interleaving;
  /** Frames the harness has committed but not yet handed to the sync layer. */
  pending: TabsChangedPayload[];
  sent: Sent[];
  /** Command types the next dispatch of which fails, with the status to use. */
  failures: { type: string; status: number; error: string; reason?: string; body?: unknown }[];
  /** Command types the next dispatch of which COMMITS, then answers with this result instead. */
  lateAnswers: { type: string; result: SendResultLike }[];
  /** Command types the next dispatch of which COMMITS, then answers this result after `afterMs`. */
  delayedAnswers: { type: string; afterMs: number; result: SendResultLike }[];
  /** Answers `GET /api/tabs` gives, queued. Falls through to the live set. */
  listAnswers: (TabList | null)[];
  listCalls: number;
  /** Releasers for responses being HELD, or null when responses resolve at once. */
  held: (() => void)[] | null;
  /** The read bound `ack_tab` clamps to, per tab id; an id absent here is unbounded. */
  readBounds: Map<string, number>;
  /** The chat that launched each run, as the server's run owner answers it. */
  runLaunchers: Map<string, string>;
  /** The list of recent closes, newest first, or null when the case did not ask for it
   *  (`trackRecent`): then no frame carries `recent` and a read answers `[]`. */
  recent: RecentClose[] | null;
  /** The name a closed chat's entry is stamped with, per ref; "" when absent. */
  chatNames: Map<string, string>;
  /** The chats whose records are Bots (`markBots`). */
  bots: Set<string>;
  /** The record identity a closed chat's entry carries, per ref (`setRecord`); `r-<ref>` when absent. */
  records: Map<string, string>;
}

const state: State = {
  subjects: [],
  version: 0,
  nextID: 0,
  mode: "event-first",
  pending: [],
  sent: [],
  failures: [],
  lateAnswers: [],
  delayedAnswers: [],
  listAnswers: [],
  listCalls: 0,
  held: null,
  readBounds: new Map(),
  runLaunchers: new Map(),
  recent: null,
  chatNames: new Map(),
  bots: new Set(),
  records: new Map(),
};

export const tabServer = {
  /** Call FIRST in a beforeEach, before `_resetForTest()` re-registers the projection. */
  reset(mode: Interleaving = "event-first"): void {
    state.subjects = [];
    state.version = 0;
    state.nextID = 0;
    state.mode = mode;
    state.pending = [];
    state.sent = [];
    state.failures = [];
    state.lateAnswers = [];
    state.delayedAnswers = [];
    state.listAnswers = [];
    state.listCalls = 0;
    state.held = null;
    state.readBounds = new Map();
    state.runLaunchers = new Map();
    state.recent = null;
    state.chatNames = new Map();
    state.bots = new Set();
    state.records = new Map();
  },

  /** The record identity `ref`'s chat holds, which its close lists as `RecentClose.record`. */
  setRecord(ref: string, record: string): void {
    state.records.set(ref, record);
  },

  /** Make `refs` Bot chats, as their records say: a tab opened on one carries `bot: true` on its
   *  subject, and its close lists it with `bot: true` (the server's `RecentClose.Bot`). */
  markBots(...refs: readonly string[]): void {
    for (const ref of refs) {
      state.bots.add(ref);
    }
  },

  /** Keep the server's list of recent closes from here on: a close of a chat's tab lists it under
   *  the name `names` gives (the record's name at the close), an open takes it out, and each frame
   *  that changed the list carries it whole as `recent`, as the server's frames do. */
  trackRecent(names: Readonly<Record<string, string>> = {}): void {
    state.recent = [];
    state.chatNames = new Map(Object.entries(names));
  },

  /** Replace the list of recent closes with `entries` and emit a frame carrying the list alone, at
   *  the next version, the shape of the server's expiry frame. */
  emitRecent(entries: readonly RecentClose[]): void {
    state.recent = [...entries];
    state.version++;
    ingest({ recent: { items: [...entries] }, version: state.version });
  },

  /** The server's list of recent closes; `[]` when not tracked. */
  recent(): readonly RecentClose[] {
    return state.recent ?? [];
  },

  /** Record the chat that launched a run, so an `open_tab` for it naming no open parent nests
   *  under that chat's tab (the server's `Membership.runTabParent`). */
  setRunLauncher(workflowID: string, chatID: string): void {
    state.runLaunchers.set(workflowID, chatID);
  },

  /** The read position the server's state names for a tab: `ack_tab` clamps to it. */
  setReadBound(id: string, bound: number): void {
    state.readBounds.set(id, bound);
  },

  /** Acknowledge a tab the way ANOTHER device does: the server's rule, then a frame with no
   *  `op_id`. */
  ackRemotely(id: string, seen: number): void {
    const frame = commitAck(id, seen);
    if (frame !== null) {
      state.pending.pop();
      ingest(frame);
    }
  },

  setMode(mode: Interleaving): void {
    state.mode = mode;
  },

  flushFrames(): void {
    const frames = state.pending;
    state.pending = [];
    for (const frame of frames) {
      ingest(frame);
    }
  },

  /** Committed frames not yet handed to the sync layer. Zero after an event-first open means the
   *  row landed BEFORE the response resolved. */
  pendingCount(): number {
    return state.pending.length;
  },

  /** Hold every response until `releaseResponses`, so two dispatches are IN FLIGHT at once: the
   *  only window the framework's `dedupe` covers (it evicts its slot in the result's `finally`). */
  holdResponses(): void {
    state.held = [];
  },

  releaseResponses(): void {
    const held = state.held ?? [];
    state.held = null;
    for (const release of held) {
      release();
    }
  },

  /** Feed ONE frame the harness never committed: another device's mutation, a
   *  frame at a version the collection never reached, an order that omits a tab.
   *  Carries no `op_id`, so the projection reads it as remote. */
  emitRaw(frame: TabsChangedPayload): void {
    ingest(frame);
  },

  subjects(): readonly TabSubject[] {
    return state.subjects;
  },

  version(): number {
    return state.version;
  },

  /** The id the server minted for a subject, or "" — the harness's own view,
   *  independent of what the projection believes. */
  idFor(kind: TabKind, ref = ""): string {
    return state.subjects.find((s) => s.kind === kind && s.ref === ref)?.id ?? "";
  },

  sent(): readonly Sent[] {
    return state.sent;
  },

  sentOfType(type: string): readonly Sent[] {
    return state.sent.filter((c) => c.type === type);
  },

  /** Make the next dispatch of `type` fail, with the error envelope's machine `reason` and its parsed `body` when
   *  given. Consumed by that dispatch. */
  failNext(type: string, status = 500, error = "nope", reason?: string, body?: unknown): void {
    state.failures.push({
      type,
      status,
      error,
      ...(reason === undefined ? {} : { reason }),
      ...(body === undefined ? {} : { body }),
    });
  },

  /** Make the next dispatch of `type` commit (its frame goes out per the mode) and answer `result`: a server that
   *  committed but whose answer the client gave up on, or one that answered an error after its frame. */
  commitThenAnswerNext(type: string, result: SendResultLike): void {
    state.lateAnswers.push({ type, result });
  },

  /** Make the next dispatch of `type` commit now and answer `result` after `afterMs` of timer time. The send's
   *  signal ending first answers `transport.send`'s timeout answer, and drops the late answer. */
  answerAfterNext(type: string, afterMs: number, result: SendResultLike): void {
    state.delayedAnswers.push({ type, afterMs, result });
  },

  /** Queue an answer for the next `GET /api/tabs`. `null` is the unreachable
   *  case. Unqueued reads answer with the live collection. */
  queueList(answer: TabList | null): void {
    state.listAnswers.push(answer);
  },

  listCalls(): number {
    return state.listCalls;
  },

  /** Put a subject in the collection WITHOUT a mutation, then adopt the whole
   *  set through a real `GET /api/tabs`. The boot read, and the shortest way to
   *  arrange a strip a case wants to start from. */
  async seed(...specs: readonly SeedSpec[]): Promise<void> {
    for (const spec of specs) {
      commitOpen(spec);
    }
    state.pending = [];
    if (sync === null) {
      throw new Error("tabs-server: bindTabsSync was never called");
    }
    await sync.list();
  },

  /** Open a tab the way ANOTHER DEVICE does and withhold its frame, so a `reorder` sees a moved
   *  set and answers 409. `flushFrames` lets the projection catch up instead. */
  openElsewhere(spec: SeedSpec): TabSubject {
    return commitOpen(spec);
  },

  /** Close a tab the way ANOTHER device does and withhold its frame, so the next command still
   *  names it; `flushFrames` delivers the frame afterwards. */
  closeElsewhere(id: string): void {
    commitClose(descendants(id));
  },

  /** Move a tab to another ref the way the server's rename follow does, and withhold its frame, so only a re-list
   *  carries the move. */
  retargetElsewhere(id: string, ref: string): TabSubject | null {
    const at = state.subjects.findIndex((s) => s.id === id);
    const was = state.subjects[at];
    if (was === undefined) {
      return null;
    }
    const moved = { ...was, ref };
    state.subjects[at] = moved;
    state.version++;
    return moved;
  },

  /** Move a tab to another ref the way the server's rename follow does: one frame carrying the subject, no `op_id`. */
  retargetRemotely(id: string, ref: string): void {
    const moved = tabServer.retargetElsewhere(id, ref);
    if (moved !== null) {
      ingest({ changed: moved, version: state.version });
    }
  },

  /** Close a tab the way ANOTHER device does: commit it and emit a frame with no
   *  `op_id`, so the projection runs its local cleanup and dispatches nothing. */
  closeRemotely(id: string): void {
    const removed = descendants(id);
    if (removed.length === 0) {
      return;
    }
    commitClose(removed);
    const frame = state.pending.pop();
    if (frame !== undefined) {
      ingest(frame);
    }
  },
};

interface SeedSpec {
  kind: TabKind;
  ref?: string;
  parent?: string;
  owns?: boolean;
  pinned?: boolean;
}

function mint(): string {
  state.nextID++;
  // Opaque: a case reads an id back through `tabIdFor`.
  return `tb_${String(state.nextID).padStart(3, "0")}`;
}

function subjectFor(kind: TabKind, ref: string): TabSubject | undefined {
  return state.subjects.find((s) => s.kind === kind && s.ref === ref);
}

/** The tab a run's launching chat holds, reopened when it was closed (the server's
 *  `Membership.launcherTab`); "" for any other kind or an unrecorded run. */
function runLauncherTab(kind: TabKind, ref: string): string {
  const chatID = kind === "run" ? (state.runLaunchers.get(ref) ?? "") : "";
  if (chatID === "") {
    return "";
  }
  return (subjectFor("chat", chatID) ?? commitOpen({ kind: "chat", ref: chatID, owns: true })).id;
}

/** Append a subject at its canonical position: a child after its parent's
 *  existing children, a top-level tab at the end. Mirrors the store's Open. */
function commitOpen(spec: SeedSpec): TabSubject {
  const ref = spec.ref ?? "";
  const parent = spec.parent ?? "";
  const listed = spec.kind === "chat" ? state.recent?.find((e) => e.ref === ref) : undefined;
  const subject: TabSubject = {
    id: mint(),
    kind: spec.kind,
    ref,
    // A parent that is not open promotes the tab to top level (the server's rule).
    parent: parent !== "" && state.subjects.some((s) => s.id === parent) ? parent : "",
    pinned: spec.pinned ?? false,
    owns: spec.owns ?? true,
    ...(spec.kind === "chat" && state.bots.has(ref) ? { bot: true } : {}),
  };
  if (subject.parent === "" && listed?.pinned === true) {
    subject.pinned = true;
  }
  if (subject.parent === "") {
    state.subjects.push(subject);
  } else {
    let at = state.subjects.findIndex((s) => s.id === subject.parent) + 1;
    while (at < state.subjects.length && state.subjects[at]?.parent === subject.parent) {
      at++;
    }
    state.subjects.splice(at, 0, subject);
  }
  state.version++;
  const frame: TabsChangedPayload = { changed: subject, version: state.version };
  if (listed !== undefined && state.recent !== null) {
    state.recent = state.recent.filter((e) => e !== listed);
    frame.recent = { items: [...state.recent] };
  }
  state.pending.push(frame);
  return subject;
}

/** Remove `removed` (a close's ids, deepest first) and queue its frame. With the list tracked,
 *  each closed chat goes to its head, an older entry for it dropped, the list cut to 10. */
function commitClose(removed: readonly string[]): void {
  const closedChats = state.subjects.filter((s) => removed.includes(s.id) && s.kind === "chat");
  state.subjects = state.subjects.filter((s) => !removed.includes(s.id));
  state.version++;
  const frame: TabsChangedPayload = { removed_ids: [...removed], version: state.version };
  if (state.recent !== null && closedChats.length > 0) {
    const now = Date.now();
    const entries = closedChats.map((s) => ({
      ref: s.ref,
      name: state.chatNames.get(s.ref) ?? "",
      record: state.records.get(s.ref) ?? `r-${s.ref}`,
      closed_at: now,
      ...(s.pinned ? { pinned: true } : {}),
      ...(s.bot === true ? { bot: true } : {}),
    }));
    const refs = new Set(entries.map((e) => e.ref));
    state.recent = [...entries, ...state.recent.filter((e) => !refs.has(e.ref))].slice(0, 10);
    frame.recent = { items: [...state.recent] };
  }
  state.pending.push(frame);
}

/** The server's ack rule: clamp to the bound, store only a value past the stored one. Answers the
 *  frame it queued, or null when nothing moved. */
function commitAck(id: string, seen: number): TabsChangedPayload | null {
  const at = state.subjects.findIndex((s) => s.id === id);
  if (at < 0) {
    return null;
  }
  // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- guarded by the index check
  const before = state.subjects[at]!;
  const clamped = Math.min(seen, state.readBounds.get(id) ?? Number.POSITIVE_INFINITY);
  if (clamped <= (before.seen ?? 0)) {
    return null;
  }
  const after: TabSubject = { ...before, seen: clamped };
  state.subjects[at] = after;
  state.version++;
  const frame: TabsChangedPayload = { changed: after, version: state.version };
  state.pending.push(frame);
  return frame;
}

/** An id and every tab beneath it, deepest first, which is the order a close
 *  commits them in. */
function descendants(id: string): string[] {
  if (!state.subjects.some((s) => s.id === id)) {
    return [];
  }
  const out: string[] = [];
  const walk = (parent: string): void => {
    for (const child of state.subjects.filter((s) => s.parent === parent)) {
      walk(child.id);
    }
    out.push(parent);
  };
  walk(id);
  return out;
}

interface SendResultLike {
  ok: boolean;
  status: number;
  error?: string;
  code?: string;
  reason?: string;
  body?: unknown;
}

function handle(type: string, payload: Record<string, unknown>, chatID: string): SendResultLike {
  const failAt = state.failures.findIndex((f) => f.type === type);
  if (failAt >= 0) {
    // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- guarded by the index check
    const failure = state.failures[failAt]!;
    state.failures.splice(failAt, 1);
    return {
      ok: false,
      status: failure.status,
      error: failure.error,
      ...(failure.reason === undefined ? {} : { reason: failure.reason }),
      ...(failure.body === undefined ? {} : { body: failure.body }),
    };
  }
  switch (type) {
    case "open_tab": {
      const kind = payload["kind"] as TabKind;
      const ref = (payload["ref"] as string | undefined) ?? "";
      const existing = subjectFor(kind, ref);
      if (existing !== undefined) {
        // Commits nothing, so it emits NOTHING: `created: false` is the caller's only signal.
        return {
          ok: true,
          status: 200,
          body: { subject: existing, created: false, version: state.version },
        };
      }
      const asked = (payload["parent"] as string | undefined) ?? "";
      const held = asked !== "" && state.subjects.some((s) => s.id === asked);
      const subject = commitOpen({
        kind,
        ref,
        parent: held ? asked : runLauncherTab(kind, ref),
        owns: payload["owns"] === true,
      });
      stamp(payload);
      return {
        ok: true,
        status: 200,
        body: { subject, created: true, version: state.version },
      };
    }
    case "close_tab": {
      const removed = descendants(payload["id"] as string);
      if (removed.length === 0) {
        // Two devices can close one tab: the EMPTY list is the client's confirmation of absence.
        return { ok: true, status: 200, body: { closed: [], version: state.version } };
      }
      commitClose(removed);
      stamp(payload);
      return { ok: true, status: 200, body: { closed: removed, version: state.version } };
    }
    case "pin_tab": {
      const id = payload["id"] as string;
      const pinned = payload["pinned"] === true;
      const at = state.subjects.findIndex((s) => s.id === id);
      if (at < 0) {
        // A pin is a statement ABOUT a tab, so an unknown id is a mistake, not a race.
        return { ok: false, status: 404, error: "no such tab" };
      }
      const order = payload["order"] as string[] | undefined;
      const held = state.subjects.map((s) => s.id);
      if (
        order !== undefined &&
        (order.length !== held.length ||
          new Set(order).size !== order.length ||
          !order.every((o) => held.includes(o)))
      ) {
        // The order carries reorder_tabs' exact-set precondition, and a refusal pins nothing.
        return { ok: false, status: 409, error: "set moved" };
      }
      // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- guarded by the index check
      const before = state.subjects[at]!;
      const moved = order !== undefined && order.some((o, i) => o !== held[i]);
      if (before.pinned === pinned && !moved) {
        return { ok: true, status: 200, body: { version: state.version } };
      }
      const after: TabSubject = { ...before, pinned };
      state.subjects[at] = after;
      if (order !== undefined) {
        state.subjects = order.map(
          // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- exactness checked above
          (o) => state.subjects.find((s) => s.id === o)!,
        );
      }
      state.version++;
      state.pending.push({
        changed: after,
        ...(moved && order !== undefined ? { order: [...order] } : {}),
        version: state.version,
      });
      stamp(payload);
      return { ok: true, status: 200, body: { version: state.version } };
    }
    case "reparent_tab": {
      const id = payload["id"] as string;
      const parent = payload["parent"] as string;
      const at = state.subjects.findIndex((s) => s.id === id);
      if (at < 0) {
        // Same as a pin: an unknown id is a mistake, not a race.
        return { ok: false, status: 404, error: "no such tab" };
      }
      // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- guarded by the index check
      const before = state.subjects[at]!;
      if (before.parent === parent) {
        // Commits nothing and emits no frame, so the response carries the subject.
        return { ok: true, status: 200, body: { subject: before, version: state.version } };
      }
      const host = state.subjects.find((s) => s.id === parent);
      if (host === undefined || host.kind !== "chat") {
        return { ok: false, status: 409, error: "the parent must be an open chat tab" };
      }
      if (descendants(id).includes(parent)) {
        return { ok: false, status: 409, error: "that would make a cycle" };
      }
      const after: TabSubject = { ...before, parent };
      // The row MOVES to the child-insert position (the store's rule), hence the frame's `order`.
      state.subjects.splice(at, 1);
      let to = state.subjects.findIndex((s) => s.id === parent) + 1;
      while (to < state.subjects.length && state.subjects[to]?.parent === parent) {
        to++;
      }
      state.subjects.splice(to, 0, after);
      state.version++;
      state.pending.push({
        changed: after,
        order: state.subjects.map((s) => s.id),
        version: state.version,
      });
      stamp(payload);
      return { ok: true, status: 200, body: { subject: after, version: state.version } };
    }
    case "ack_tab": {
      const id = payload["id"] as string;
      if (commitAck(id, payload["seen"] as number) !== null) {
        stamp(payload);
      }
      const seen = state.subjects.find((s) => s.id === id)?.seen ?? 0;
      return { ok: true, status: 200, body: { version: state.version, seen } };
    }
    case "reorder_tabs": {
      const order = payload["order"] as string[];
      const held = state.subjects.map((s) => s.id);
      const exact =
        order.length === held.length &&
        new Set(order).size === order.length &&
        order.every((id) => held.includes(id));
      if (!exact) {
        // The exact-set check is the whole precondition: 409 means re-list, never re-send.
        return { ok: false, status: 409, error: "set moved" };
      }
      state.subjects = order.map(
        // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- exactness checked above
        (id) => state.subjects.find((s) => s.id === id)!,
      );
      state.version++;
      state.pending.push({ order: [...order], version: state.version });
      stamp(payload);
      return { ok: true, status: 200, body: { version: state.version } };
    }
    // The server forgets a deleted chat's entry and announces the list (`Membership.forgetRecent`).
    case "delete_chat": {
      if (state.recent?.some((e) => e.ref === chatID) === true) {
        state.recent = state.recent.filter((e) => e.ref !== chatID);
        state.version++;
        state.pending.push({ recent: { items: [...state.recent] }, version: state.version });
      }
      return { ok: true, status: 200, body: { ok: true } };
    }
    default:
      return { ok: true, status: 200, body: { ok: true } };
  }
}

/** Put the dispatching device's `op_id` on the frame this command committed, so
 *  the projection can tell its own echo from another device's. */
function stamp(payload: Record<string, unknown>): void {
  const opID = payload["op_id"];
  const frame = state.pending[state.pending.length - 1];
  if (frame !== undefined && typeof opID === "string") {
    frame.op_id = opID;
  }
}

/** The `transport.js` mock: `send` answers tab commands off the collection, `newOpID` mints the
 *  correlation id. Other commands answer a bare success, since none is the subject. */
export function tabTransportMock(): {
  send: (
    cmd: { type: string; chat_id?: string; payload?: unknown },
    opts?: { signal?: AbortSignal },
  ) => Promise<SendResultLike>;
  newOpID: () => string;
  newMessageID: () => string;
  newRequestID: () => string;
  markHydrated: () => void;
  init: () => void;
} {
  let ops = 0;
  return {
    send: vi.fn(
      (
        cmd: { type: string; chat_id?: string; payload?: unknown },
        opts?: { signal?: AbortSignal },
      ) => {
        const payload = (cmd.payload ?? {}) as Record<string, unknown>;
        state.sent.push({ type: cmd.type, payload });
        const before = state.pending.length;
        const committedResult = handle(cmd.type, payload, cmd.chat_id ?? "");
        const lateAt = state.lateAnswers.findIndex((a) => a.type === cmd.type);
        const result =
          lateAt < 0
            ? committedResult
            : (state.lateAnswers.splice(lateAt, 1)[0]?.result ?? committedResult);
        const committed = state.pending.slice(before);
        const deliver = (): void => {
          state.pending = state.pending.filter((f) => !committed.includes(f));
          for (const frame of committed) {
            ingest(frame);
          }
        };
        if (committed.length > 0 && state.mode === "event-first") {
          deliver();
        } else if (committed.length > 0 && state.mode === "response-first") {
          setTimeout(deliver, 0);
        }
        const delayedAt = state.delayedAnswers.findIndex((a) => a.type === cmd.type);
        const delayed = delayedAt < 0 ? undefined : state.delayedAnswers.splice(delayedAt, 1)[0];
        if (delayed !== undefined) {
          return answerAfter(delayed.afterMs, delayed.result, opts?.signal);
        }
        return answerWith(result, opts?.signal);
      },
    ),
    newOpID: vi.fn(() => {
      ops++;
      return `op-${String(ops)}`;
    }),
    newMessageID: vi.fn(() => "m-test"),
    newRequestID: vi.fn(() => "r-test"),
    markHydrated: vi.fn(),
    init: vi.fn(),
  };
}

/** The `api-client.js` mock's `apiGetTyped`: `GET /api/tabs` answers a queued
 *  list when a case arranged one (a stale snapshot, an unreachable endpoint),
 *  otherwise the live collection at its current version. */
export function tabListRead(): (path: string) => Promise<TabList | null> {
  return vi.fn((path: string) => {
    if (path !== "/api/tabs") {
      return Promise.resolve(null);
    }
    state.listCalls++;
    const queued = state.listAnswers.shift();
    if (queued !== undefined) {
      return Promise.resolve(queued);
    }
    return Promise.resolve({
      tabs: state.subjects.map((s) => ({ ...s })),
      recent: [...(state.recent ?? [])],
      version: state.version,
    });
  });
}

/** Resolve a response now, or park it until `releaseResponses` when a case is
 *  arranging two concurrent dispatches. A parked response whose `signal` ends first answers
 *  `transport.send`'s cancelled answer, as the real fetch's abort does. */
function answerWith(
  result: SendResultLike,
  signal: AbortSignal | undefined,
): Promise<SendResultLike> {
  const held = state.held;
  if (held === null) {
    return Promise.resolve(result);
  }
  return new Promise<SendResultLike>((resolve) => {
    const onAbort = (): void => {
      resolve({ ok: false, status: 0, error: "Request cancelled", code: "cancelled" });
    };
    if (signal?.aborted === true) {
      onAbort();
      return;
    }
    signal?.addEventListener("abort", onAbort, { once: true });
    held.push(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve(result);
    });
  });
}

/** Answer after `afterMs`, unless `signal` ends first: then answer `timeoutAnswer()`. */
function answerAfter(
  afterMs: number,
  result: SendResultLike,
  signal: AbortSignal | undefined,
): Promise<SendResultLike> {
  return new Promise<SendResultLike>((resolve) => {
    const onAbort = (): void => {
      clearTimeout(timer);
      resolve(timeoutAnswer());
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve(result);
    }, afterMs);
    if (signal?.aborted === true) {
      onAbort();
      return;
    }
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}

/** `transport.send`'s answer for a fetch its deadline ended. */
function timeoutAnswer(): SendResultLike {
  return { ok: false, status: 0, error: "Request timed out", code: "timeout" };
}

export function fakeSubject(id: string, over: Partial<TabSubject> = {}): TabSubject {
  return { id, kind: "chat", ref: id, parent: "", pinned: false, owns: true, ...over };
}

export function settleTabs(): Promise<void> {
  return new Promise<void>((resolve) => {
    setTimeout(resolve, 0);
  });
}
