/** reactive's words on a write that may have run (write-outcome.ts `MAY_HAVE_RUN`, which its exports omit). */
const MAY_HAVE_RUN = "it may already be saved; check before sending it again";
const MAY_HAVE_RUN_TAIL = `: ${MAY_HAVE_RUN}`;

/** `message` without reactive's may-have-run words, for a server sentence that already says the write is in doubt. */
export function withoutMayHaveRun(message: string): string {
  if (message === MAY_HAVE_RUN) {
    return "";
  }
  return message.endsWith(MAY_HAVE_RUN_TAIL)
    ? message.slice(0, -MAY_HAVE_RUN_TAIL.length)
    : message;
}

/** A failure's words: the server's sentence after `lead`, else `fallback`, ending in reactive's may-have-run words
 *  when the error carries them. `@cplieger/reactive/fetch` falls back to the literal `HTTP <status>` for an empty
 *  body, and a transport failure (`status === 0`) carries a browser sentence, so neither counts as the server's. */
export function serverSentence(
  err: { readonly message: string; readonly status?: number },
  fallback: string,
  lead = "",
): string {
  const { message } = err;
  const said = withoutMayHaveRun(message);
  const status = err.status ?? 0;
  const text =
    status < 400 || said === "" || said === `HTTP ${String(status)}` ? fallback : lead + said;
  return withMayHaveRun(err, text);
}

/** `text`, ending in reactive's may-have-run words when `err`'s message carries them. */
export function withMayHaveRun(err: { readonly message: string }, text: string): string {
  return withoutMayHaveRun(err.message) === err.message ? text : text + MAY_HAVE_RUN_TAIL;
}
