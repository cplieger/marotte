import type { ActionErrorLike, ActionOutcome, ErrorNotice } from "@cplieger/reactive/actions";

/** marotte's words for a write whose effect is unknown, chosen from the failure's `mayHaveRun` flag. */
const IN_DOUBT = "it may have gone through, so check before you try again";

type Failure = Pick<ActionErrorLike, "message" | "status" | "mayHaveRun">;

const IN_DOUBT_SENTENCE = `${IN_DOUBT.charAt(0).toUpperCase()}${IN_DOUBT.slice(1)}.`;

/** `text`, ending in marotte's in-doubt words when the write may have run: as a sentence of their own after a `text`
 *  that ends in a period, else after a colon. */
export function inDoubt(err: Pick<ActionErrorLike, "mayHaveRun">, text: string): string {
  if (err.mayHaveRun !== true) {
    return text;
  }
  return text.endsWith(".") ? `${text} ${IN_DOUBT_SENTENCE}` : `${text}: ${IN_DOUBT}`;
}

/** `text` for a dispatch that settled with no answer, ending in marotte's in-doubt words when it was cancelled after
 *  it may have run. */
export function unanswered(
  o: Exclude<ActionOutcome<unknown>, { status: "success" } | { status: "error" }>,
  text: string,
): string {
  return o.status === "cancelled" ? inDoubt(o, text) : text;
}

/** `prefix: ` and the failure's own sentence, or marotte's in-doubt words when the write may have run: reactive's
 *  message then carries its own developer text, which no screen shows. */
export function failureText(err: Failure, prefix: string): string {
  return err.mayHaveRun === true ? inDoubt(err, prefix) : `${prefix}: ${err.message}`;
}

/** The failure's own sentence, or marotte's in-doubt words as a sentence when the write may have run. */
export function ownSentence(err: Failure): string {
  return err.mayHaveRun === true ? IN_DOUBT_SENTENCE : err.message;
}

/** The failure's own sentence, or `fallback` ending in marotte's in-doubt words when the write may have run. */
export function saidOr(err: Failure, fallback: string): string {
  return err.mayHaveRun === true ? inDoubt(err, fallback) : err.message;
}

/** An action's `error` for a fixed lead, worded by {@link failureText}. */
export function failedTo(prefix: string): (args: unknown, err: ActionErrorLike) => string {
  return (_args, err) => failureText(err, prefix);
}

/** "chat.delete" -> "Delete failed": the lead of a definition that gives no words of its own. */
function leadOf(action: string): string {
  const tail = (action.split(".").pop() ?? action).replace(/[_-]/g, " ");
  return `${tail.charAt(0).toUpperCase()}${tail.slice(1)} failed`;
}

/** A failure notice's words: the definition's own, else its name's lead worded by {@link failureText}. */
export function noticeWords(n: ErrorNotice): string {
  return n.words ?? failureText(n.error, leadOf(n.action));
}

/** A failure's words: the server's sentence after `lead`, else `fallback`, which ends in marotte's in-doubt words
 *  when the write may have run. `@cplieger/reactive/fetch` falls back to the literal `HTTP <status>` for an empty
 *  body, and a transport failure (`status === 0`) carries a browser sentence, so neither counts as the server's. */
export function serverSentence(err: Failure, fallback: string, lead = ""): string {
  if (err.mayHaveRun === true) {
    return inDoubt(err, fallback);
  }
  const { message } = err;
  const status = err.status ?? 0;
  return status < 400 || message === "" || message === `HTTP ${String(status)}`
    ? fallback
    : lead + message;
}
