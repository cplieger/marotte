// Whether this page may read routes. A leaf, so api-client.ts and actions/index.ts can ask without
// importing build-check.ts's banner and dialog graph (knip's `cycles` rule).

let gate = new AbortController();

/** True once build-check.ts finds the server runs another build or process. Reads never reopen:
 *  the page reloads. */
export function readsStopped(): boolean {
  return gate.signal.aborted;
}

/** `own` joined with the gate: a read sent under it is aborted when reads stop. */
export function readSignal(own: AbortSignal | undefined): AbortSignal {
  return own === undefined ? gate.signal : AbortSignal.any([own, gate.signal]);
}

/** Call `fn` once reads stop, at once when they already have. */
export function onReadsStopped(fn: () => void): void {
  if (gate.signal.aborted) {
    fn();
    return;
  }
  gate.signal.addEventListener("abort", fn, { once: true });
}

export function stopReads(): void {
  gate.abort();
}

// deadset:ignore DS1102 -- test seam: reopens reads; build-check.ts's reset calls it
export function _resetForTest(): void {
  gate = new AbortController();
}
