// Whether this page may read routes. A leaf, so api-client.ts and sse-adapter.ts can ask without
// importing build-check.ts's banner and dialog graph (knip's `cycles` rule).

let stopped = false;

/** True once build-check.ts learned the server runs another build; it stays true for the
 *  document's life, since only a reload brings the page's contract current. */
export function readsStopped(): boolean {
  return stopped;
}

export function stopReads(): void {
  stopped = true;
}

// deadset:ignore DS1001 -- test seam: build-check.ts's test reset reopens reads
export function _resetReadGateForTest(): void {
  stopped = false;
}
