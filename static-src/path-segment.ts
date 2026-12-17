import { ActionError } from "@cplieger/reactive/actions";

/** The `code` of the ActionError `seg` throws. */
export const INVALID_PATH_SEGMENT = "invalid_path_segment";

/** Whether `seg` accepts `value`. A read outside an action checks it before building its URL, so a
 *  refused id takes the read's own no-answer path instead of a throw nothing catches. */
export function isSegment(value: string): boolean {
  return (
    value !== "" && value !== "." && value !== ".." && !value.includes("/") && !value.includes("\\")
  );
}

/** Whether `e` is the error `seg` throws. */
export function isSegmentRefusal(e: unknown): boolean {
  return e instanceof ActionError && e.code === INVALID_PATH_SEGMENT;
}

/** `value` percent-encoded as one URL path segment. Throws an ActionError coded
 *  INVALID_PATH_SEGMENT, before any request, for "", "." and "..", which encodeURIComponent keeps
 *  and which address another route (an empty segment by itself, a dot segment once the URL parser
 *  resolves it), and for a value holding "/" or "\", whose encoding the server's canonical-path
 *  gate refuses inside a segment: such a value rides in the query. */
export function seg(value: string): string {
  if (!isSegment(value)) {
    throw new ActionError("invalid path segment", { code: INVALID_PATH_SEGMENT });
  }
  return encodeURIComponent(value);
}
