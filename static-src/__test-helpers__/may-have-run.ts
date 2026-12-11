/** reactive's words on a write that may have run (write-outcome.ts `MAY_HAVE_RUN`), as a failure's message ends. */
export const MAY_HAVE_RUN = "it may already be saved; check before sending it again";

/** `text` with reactive's may-have-run suffix. */
export function mayHaveRun(text: string): string {
  return `${text}: ${MAY_HAVE_RUN}`;
}
