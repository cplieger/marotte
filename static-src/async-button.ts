import {
  withAsyncFeedback as feedback,
  type AsyncFeedbackOptions,
} from "@cplieger/reactive/actions";

import { spinnerEl } from "./spinner.js";

const ANNOUNCE = { success: "Action completed", error: "Action failed" } as const;

/** `@cplieger/reactive`'s `withAsyncFeedback`, its pending face the small `.spinner` ring and its live-region words
 *  {@link ANNOUNCE} unless `opts` names others. */
export function withAsyncFeedback(
  btn: HTMLButtonElement,
  fn: () => Promise<unknown>,
  opts: Omit<AsyncFeedbackOptions, "announce"> & {
    readonly announce?: AsyncFeedbackOptions["announce"];
  } = {},
): Promise<void> {
  return feedback(btn, fn, {
    renderPending: () => spinnerEl("spinner-sm btn-async-spinner"),
    announce: ANNOUNCE,
    ...opts,
  });
}
