// Who holds which subject, and the page's scope that follows from it: the topics of every shown
// hold plus the run content scope's slot. A first hold of a row subject starts its whole read with
// the scope ask and reads once more past the answered version once both settle, since a frame sent
// before the scope covered the topic reached no one. A subject held again reads once past its held
// version after the scope covers its topic. A kind a frame carries (`carriedBy`, define.ts) is
// read by that frame, not by a first hold before it. A run's step content keeps
// run-content-scope.ts's order. steering/marotte/client-runs.md "The run store" gives the why.

import { effect, touch, untracked, type ReadonlySignal } from "@cplieger/reactive";
import { ScopeError } from "@cplieger/sse";

import { registerRunStateDemand, type RunShape } from "../run-store.js";
import { topicOf } from "../wire/topics.gen.js";
import type { SubjectKind } from "../wire/types.gen.js";
import { createSubjectMirror, dropSubjectMirror, firstHoldReads } from "./define.js";
import type { Mirror } from "./mirror.js";

/** Asks the stream to deliver `topics` (null: everything) to this page. Rejects with a
 *  `ScopeError` naming why the ask failed. */
export type TopicsPresenter = (topics: readonly string[] | null) => Promise<void>;

interface Wait {
  readonly topic: string;
  readonly settle: (covered: boolean) => void;
}

/** One holder's call: two holders on one cached signal are two holds, so one release keeps the
 *  other. */
interface Hold {
  readonly holds: ReadonlySignal<boolean>;
}

interface Entry {
  readonly kind: SubjectKind;
  readonly ref: string;
  readonly topic: string;
  readonly holds: Set<Hold>;
  shown: boolean;
  mirror: Mirror<unknown, unknown> | undefined;
  wait: Wait | null;
}

/** A page with no stream receives no frame to miss, so an ask covers at once. */
let present: TopicsPresenter = () => Promise.resolve();
let runSlot: readonly string[] | null = [];
/** Whether the latest ask came to cover its topics; a superseded ask answers as its replacement. */
let latest: Promise<boolean> = Promise.resolve(true);
let asked = 0;
/** The latest ask's topics once it resolved; undefined while it is out or after it failed. */
let delivered: readonly string[] | null | undefined = [];
let lastKey = "[]";
let owed = false;
const waits = new Set<Wait>();
const entries = new Map<string, Entry>();
/** The holds on each run, by workflow id. */
const runHolds = new Map<string, Set<Hold>>();

function entryKey(kind: string, ref: string): string {
  return `${kind}\u0000${ref}`;
}

function covers(topics: readonly string[] | null, topic: string): boolean {
  return topics === null || topics.includes(topic);
}

function union(): readonly string[] | null {
  if (runSlot === null) {
    return null;
  }
  const out = new Set(runSlot);
  for (const e of entries.values()) {
    if (e.shown && e.topic !== "") {
      out.add(e.topic);
    }
  }
  return [...out];
}

function ask(topics: readonly string[] | null): Promise<boolean> {
  const mine = ++asked;
  owed = false;
  delivered = undefined;
  lastKey = JSON.stringify(topics);
  const done = present(topics).then(
    () => {
      if (mine === asked) {
        delivered = topics;
      }
      for (const w of waits) {
        if (covers(topics, w.topic)) {
          waits.delete(w);
          w.settle(true);
        }
      }
      return true;
    },
    (e: unknown): boolean | Promise<boolean> => {
      // A superseded ask is only ever rejected once its replacement is out, which holds every topic
      // still held.
      if (e instanceof ScopeError && e.failure === "superseded" && mine !== asked) {
        return latest;
      }
      if (mine === asked) {
        owed = true;
      }
      return false;
    },
  );
  latest = done;
  return done;
}

function publish(): void {
  const topics = union();
  if (JSON.stringify(topics) !== lastKey) {
    void ask(topics);
  }
}

/** Settles true once an ask covering `topic` resolves; false when the hold hides or leaves first.
 *  A lost ask keeps it waiting until `rescopeOwed` asks again. */
function waitScoped(e: Entry): Promise<boolean> {
  if (delivered !== undefined && covers(delivered, e.topic)) {
    return Promise.resolve(true);
  }
  return new Promise<boolean>((resolve) => {
    const w: Wait = { topic: e.topic, settle: resolve };
    e.wait = w;
    waits.add(w);
  });
}

function cancelWait(e: Entry): void {
  if (e.wait !== null) {
    waits.delete(e.wait);
    e.wait.settle(false);
    e.wait = null;
  }
}

function onShown(e: Entry): void {
  const kept = e.mirror;
  if (kept === undefined) {
    const mirror = createSubjectMirror(e.kind, e.ref);
    if (mirror === undefined) {
      return;
    }
    e.mirror = mirror;
    if (!firstHoldReads(e.kind)) {
      return;
    }
    const read = mirror.refetch();
    if (e.topic === "") {
      return;
    }
    // A change minted between the read's snapshot and the scope's offset reaches no frame.
    const scoped = waitScoped(e);
    void Promise.all([read, scoped]).then(([, covered]) => {
      if (covered) {
        void mirror.readSince();
      }
    });
    return;
  }
  // A kept broadcast subject is current from its frames; a kept topic subject missed every change
  // while its topic was out of scope.
  if (e.topic !== "") {
    void waitScoped(e).then((covered) => {
      if (covered) {
        void kept.readSince();
      }
    });
  }
}

function update(e: Entry): void {
  const shown = [...e.holds].some((h) => h.holds.peek());
  if (shown === e.shown) {
    return;
  }
  e.shown = shown;
  if (!shown) {
    cancelWait(e);
    publish();
    return;
  }
  // The topic is asked for before the read starts, so the read and the scope overlap.
  publish();
  onShown(e);
}

/** Hold a subject while `holds` is true; the returned release ends the hold. A run is held in
 *  `shape` through the run store's demand, and its step content keeps run-content-scope.ts's
 *  order. */
export function holdSubject(
  kind: "run",
  ref: string,
  holds: ReadonlySignal<boolean>,
  shape: RunShape,
): () => void;
export function holdSubject(
  kind: SubjectKind,
  ref: string,
  holds: ReadonlySignal<boolean>,
): () => void;
export function holdSubject(
  kind: SubjectKind | "run",
  ref: string,
  holds: ReadonlySignal<boolean>,
  shape?: RunShape,
): () => void {
  if (kind === "run") {
    return holdRun(ref, holds, shape ?? "header");
  }
  const key = entryKey(kind, ref);
  let e = entries.get(key);
  if (e === undefined) {
    e = {
      kind,
      ref,
      topic: topicOf(kind, ref),
      holds: new Set(),
      shown: false,
      mirror: undefined,
      wait: null,
    };
    entries.set(key, e);
  }
  const entry = e;
  const mine: Hold = { holds };
  entry.holds.add(mine);
  // Only `holds` is tracked: the reads a show starts must not re-run this effect.
  const stop = effect(() => {
    touch(holds);
    untracked(() => {
      update(entry);
    });
  });
  return () => {
    stop();
    entry.holds.delete(mine);
    update(entry);
    if (entry.holds.size === 0) {
      if (entry.mirror !== undefined) {
        dropSubjectMirror(entry.kind, ref);
      }
      entries.delete(key);
    }
  };
}

function holdRun(ref: string, holds: ReadonlySignal<boolean>, shape: RunShape): () => void {
  let held = runHolds.get(ref);
  if (held === undefined) {
    held = new Set();
    runHolds.set(ref, held);
  }
  const set = held;
  const mine: Hold = { holds };
  set.add(mine);
  const release = registerRunStateDemand((id) => id === ref && holds.peek(), shape);
  return () => {
    release();
    set.delete(mine);
    if (set.size === 0) {
      runHolds.delete(ref);
    }
  };
}

/** Whether a shown hold holds the subject. A run turn (`<workflowID>/<turn>`) is held by its run's
 *  hold, whose content slot scopes the run's step content; a live turn by its chat's hold,
 *  so `ref` names the chat for `live_turn`, since a turn id names no chat. */
export function heldShown(kind: string, ref: string): boolean {
  if (kind === "run" || kind === "run_turn") {
    const [workflowID = ""] = ref.split("/", 1);
    return [...(runHolds.get(workflowID) ?? [])].some((h) => h.holds.peek());
  }
  if (kind === "live_turn") {
    return entries.get(entryKey("chat", ref))?.shown === true;
  }
  return entries.get(entryKey(kind, ref))?.shown === true;
}

/** The SSE adapter's ask of the stream. */
export function setTopicsPresenter(p: TopicsPresenter): void {
  present = p;
}

/** Point the run content scope's topics (null: everything) and ask for the page's whole scope.
 *  Resolves once an ask covering them resolves; rejects when the ask is lost. */
export function presentRunScope(topics: readonly string[] | null): Promise<void> {
  runSlot = topics;
  return ask(union()).then((covered) => {
    if (!covered) {
      throw new ScopeError("link");
    }
  });
}

/** Ask again when the last ask was lost. The adapter calls it each time the stream opens. */
export function rescopeOwed(): void {
  if (owed) {
    void ask(union());
  }
}
