// Who sent a message the reader did not write, in the words every surface shows for it.

import type { Caller } from "./types.js";

/** The caller's label, or "an API caller" when the program gave none. */
export function callerName(caller: Caller): string {
  const label = caller.label?.trim() ?? "";
  return label === "" ? "an API caller" : label;
}

/** "Rule: <name>" for a Bot's rule, "Sent by <label>", or "Sent by an API caller" when the program gave no label;
 *  the server's `Caller.SentBy`. */
export function sentBy(caller: Caller): string {
  return isRule(caller) ? `Rule: ${caller.label ?? ""}` : `Sent by ${callerName(caller)}`;
}

/** Whether a Bot's rule sent the message. */
export function isRule(caller: Caller | undefined): boolean {
  return caller?.kind === "rule";
}

/** The sender field a prompt and a search hit carry: an API caller's. */
interface Sender {
  readonly caller?: Caller | undefined;
}

/** The Sent-by words for a message the reader did not write; undefined for the reader's own. */
export function senderWords(s: Sender | undefined): string | undefined {
  return s?.caller === undefined ? undefined : sentBy(s.caller);
}
