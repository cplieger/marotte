// Whether this page may read routes. A leaf, so api-client.ts and actions/index.ts can ask without
// importing build-check.ts's banner and dialog graph (knip's `cycles` rule).

let gate = new AbortController();

/** True while build-check.ts holds that the server runs another build. */
export function readsStopped(): boolean {
  return gate.signal.aborted;
}

/** `own` joined with the gate: a read sent under it is aborted when reads stop. */
export function readSignal(own: AbortSignal | undefined): AbortSignal {
  return own === undefined ? gate.signal : AbortSignal.any([own, gate.signal]);
}

export function stopReads(): void {
  gate.abort();
}

export function reopenReads(): void {
  if (gate.signal.aborted) {
    gate = new AbortController();
  }
}
