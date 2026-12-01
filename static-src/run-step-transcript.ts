import { batch, signal } from "@cplieger/reactive";
import { join } from "@cplieger/keyenc";
import { apiGetTypedOrError } from "./api-client.js";
import { decodeRunStepCapture, decodeRunStepTranscript } from "./wire/decoders.gen.js";
import { runStepCaptureURL, runStepURL } from "./actions/runs.js";
import { isSegment, isSegmentRefusal } from "./path-segment.js";
import {
  mergeRunOpenEntries,
  appendRunEntry,
  clearRunHole,
  openRunEntry,
  openRunTurn,
} from "./run-store.js";
import type { Entry, OpenEntry, RunStepTranscriptState } from "./types.js";
import type { RunStepTranscript } from "./wire/types.gen.js";

type StepReadState = "loading" | "unaddressable" | RunStepTranscriptState;

/** One cache entry: the verdict, and nothing else. */
interface StepRead {
  readonly state: StepReadState;
}

/** ONE signal for every step read, bumped when a fetch RESOLVES. */
export const stepTranscriptVersion = signal(0);

const reads = new Map<string, StepRead>();

/** In-flight keys, so a repaint during a fetch cannot start a second one. Separate from the
 *  cache rather than a `loading` entry in it, because the two answer different questions: the
 *  cache answers "what do we know", this answers "is a request outstanding". */
const inFlight = new Set<string>();

function readKey(workflowID: string, nodePath: string): string {
  return join(workflowID, nodePath);
}

/** What this client knows about one step's read, or undefined for a step nobody has asked about.
 *  A step whose content arrived on the STREAM is that case: nothing has been read, and nothing
 *  needs to be. */
export function stepRead(workflowID: string, nodePath: string): StepRead | undefined {
  return reads.get(readKey(workflowID, nodePath));
}

/** Drop every read. Called from the page's own mount, which is this cache's whole bound: a run
 *  tab retargeting or closing is when the entries stop being wanted, and there is no other
 *  moment a step's answer becomes wrong. It clears the VERDICTS and never the run store's turns:
 *  those are the run's record, held under the run's own eviction rules, and a page retarget says
 *  nothing about them. */
export function clearStepTranscripts(): void {
  reads.clear();
  addresses.clear();
  inFlight.clear();
  captures.clear();
}

/** Steps' whole captured outputs by read key: null for a step that captured nothing or whose read
 *  is in flight, absent for one not read. A failed read leaves it absent, so the next showing of
 *  the step asks again. */
const captures = new Map<string, string | null>();

/** A step's whole captured output once its capture read answered, else undefined. */
export function stepCapture(workflowID: string, nodePath: string): string | undefined {
  return captures.get(readKey(workflowID, nodePath)) ?? undefined;
}

/** Ask once for a step's whole captured output. The answer bumps `stepTranscriptVersion`. */
export function requestStepCapture(workflowID: string, nodePath: string): void {
  const key = readKey(workflowID, nodePath);
  if (!isSegment(workflowID) || !isSegment(nodePath) || captures.has(key)) {
    return;
  }
  captures.set(key, null);
  void apiGetTypedOrError(runStepCaptureURL(workflowID, nodePath), decodeRunStepCapture)
    .then((r) => {
      if (!captures.has(key)) {
        return;
      }
      if (!r.ok || r.data === null) {
        captures.delete(key);
        return;
      }
      captures.set(key, r.data.captured_output ?? null);
      stepTranscriptVersion.value = stepTranscriptVersion.peek() + 1;
    })
    .catch(() => {
      captures.delete(key);
    });
}

/** Each read's run and step, by its key, so a transient miss can be asked again. */
const addresses = new Map<string, { readonly workflowID: string; readonly nodePath: string }>();

/** Ask again for every step whose newest read missed transiently (`unavailable`). */
export function rereadUnavailableSteps(): void {
  for (const [key, at] of addresses) {
    if (reads.get(key)?.state === "unavailable") {
      requestStepTranscript(at.workflowID, at.nodePath);
    }
  }
}

/** Whether an answer is settled — never worth asking again. */
function settled(state: StepReadState): boolean {
  return state === "ready" || state === "gone" || state === "unaddressable";
}

/** Ask for one step's transcript, unless the answer is already settled or a request is
 *  outstanding. Fire-and-forget: the answer arrives through the run store plus one version bump,
 *  so a caller inside a reactive effect never awaits it. */
export function requestStepTranscript(workflowID: string, nodePath: string): void {
  if (workflowID === "" || nodePath === "") {
    return;
  }
  const key = readKey(workflowID, nodePath);
  if (inFlight.has(key)) {
    return;
  }
  const known = reads.get(key);
  if (known !== undefined && settled(known.state)) {
    return;
  }
  inFlight.add(key);
  reads.set(key, { state: "loading" });
  addresses.set(key, { workflowID, nodePath });
  void fetchStep(key, workflowID, nodePath);
}

/** Re-ask for a step whose turn the store holds INCOMPLETE. */
export function rereadStepTranscript(workflowID: string, nodePath: string): void {
  const key = readKey(workflowID, nodePath);
  if (inFlight.has(key)) {
    return;
  }
  reads.delete(key);
  requestStepTranscript(workflowID, nodePath);
}

/** `apiGetTypedOrError` rather than `apiGetTyped`, because the STATUS is what separates a settled
 *  refusal from a transient one and the collapsing helper hands back one null for both. */
async function fetchStep(key: string, workflowID: string, nodePath: string): Promise<void> {
  let data: RunStepTranscript | null = null;
  let verdict: StepRead;
  try {
    const r = await apiGetTypedOrError(runStepURL(workflowID, nodePath), decodeRunStepTranscript);
    data = r.ok ? r.data : null;
    verdict = data === null ? failedRead(r.status) : { state: data.state };
  } catch (e) {
    // seg's refusal settles like the server's 400 for that path; any other THROW never reached
    // the server, so it takes the transient verdict via status 0.
    verdict = isSegmentRefusal(e) ? { state: "unaddressable" } : failedRead(0);
  }
  // One batch for the answer's entries and the version bump, so a reader of the log repaints once
  // per answer: a write per entry repaints the run page once per entry.
  batch(() => {
    try {
      if (data !== null) {
        adopt(workflowID, data);
      }
      reads.set(key, verdict);
    } catch {
      reads.set(key, failedRead(0));
    } finally {
      // In the `finally`, so neither answer path can leave a key in flight and stop that step ever
      // being asked about again.
      inFlight.delete(key);
      stepTranscriptVersion.value = stepTranscriptVersion.peek() + 1;
    }
  });
}

/** `clearRunHole` per turn the answer named, because the store's hole marker is what makes the pane
 *  re-ask and this answer is the repair it was waiting for. */
function adopt(workflowID: string, answer: { entries: Entry[]; open_entries: OpenEntry[] }): void {
  const turns = new Set<string>();
  for (const entry of answer.entries) {
    turns.add(entry.turn);
    if (entry.kind === "turn_open") {
      openRunTurn(workflowID, entry);
    } else {
      appendRunEntry(workflowID, entry);
    }
  }
  const tails = new Map<string, OpenEntry[]>();
  for (const open of answer.open_entries) {
    const held = tails.get(open.turn);
    if (held === undefined) {
      tails.set(open.turn, [open]);
    } else {
      held.push(open);
    }
  }
  for (const turnID of turns) {
    mergeRunOpenEntries(workflowID, turnID, tails.get(turnID) ?? []);
    tails.delete(turnID);
    clearRunHole(workflowID, turnID);
  }
  // A tail naming a turn this answer carried no entries for: the whole-turn answer should have held
  // its `turn_open`, so it goes through the operation that marks the hole saying so.
  for (const rest of tails.values()) {
    for (const open of rest) {
      openRunEntry(workflowID, open);
    }
  }
}

/** The verdict for a read that produced no content, keyed on the HTTP status. A 4xx on this
 *  route is SETTLED: its only 4xx answers are 404 (no such route, or `errStepUnknown`, a key this
 *  run does not name), a 400 for a non-canonical path, and a 405 for a method this client never
 *  sends, and asking again cannot change any of them. */
function failedRead(status: number): StepRead {
  const settledRefusal = status >= 400 && status < 500;
  return { state: settledRefusal ? "unaddressable" : "unavailable" };
}
