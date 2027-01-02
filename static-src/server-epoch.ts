// The server process this page started with. Every /api answer names its process in
// `Marotte-Epoch` (internal/server apiHeaders), as does each hello and digest. A leaf, so
// api-client.ts, actions/boot.ts and sse-adapter.ts note it without importing build-check.ts's
// banner graph.

import { signal } from "@cplieger/reactive";

export const EPOCH_HEADER = "Marotte-Epoch";

/** This page asked for the restart, so it reloads by itself once marotte is back, also while it is shown. */
export const restartAsked = signal(false);

let pageEpoch: string | null = null;
let changed = false;
let sink: (() => void) | null = null;

/**
 * The first epoch binds the page; the first other one calls the sink, once per page. Epochs have
 * no order, so no later one is the page's again. "" names no process: an answer without the
 * header, such as a proxy's 502 for a dead upstream.
 */
export function noteServerEpoch(epoch: string): void {
  if (epoch === "" || changed) {
    return;
  }
  if (pageEpoch === null) {
    pageEpoch = epoch;
    return;
  }
  if (epoch !== pageEpoch) {
    changed = true;
    sink?.();
  }
}

/** Install what a change of process calls. */
export function setEpochChangeSink(fn: () => void): void {
  sink = fn;
}

/**
 * `fetch`, noting each answer's process. A signal the note itself aborted (a GET joined to the read
 * gate, read-gate.ts) throws here, so that GET settles `cancelled` as every read in flight does when
 * reads stop; a write's signal is its caller's alone, so it settles with the server's answer.
 */
export const epochFetch: typeof fetch = async (input, init) => {
  const res = await fetch(input, init);
  noteServerEpoch(res.headers.get(EPOCH_HEADER) ?? "");
  init?.signal?.throwIfAborted();
  return res;
};

// deadset:ignore DS1102 -- test seam: forgets the page's process; build-check.ts's reset calls it
export function _resetForTest(): void {
  pageEpoch = null;
  changed = false;
  restartAsked.value = false;
}
