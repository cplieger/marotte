import {
  withAsyncFeedback as feedback,
  type AsyncFeedbackOptions,
} from "@cplieger/reactive/actions";

import { announce } from "./legacy-ui/announce.js";
import { spinnerEl } from "./spinner.js";

const ANNOUNCE = { success: "Action completed", error: "Action failed" } as const;

const SVG_NS = "http://www.w3.org/2000/svg";

/** The outcome mark: a check or cross on the 24-unit grid, built with the DOM API. */
function glyph(
  svgAttrs: readonly (readonly [string, string])[],
  shape: string,
  shapeAttrs: readonly (readonly [string, string])[],
): Element {
  const svg = document.createElementNS(SVG_NS, "svg");
  for (const [name, value] of [
    ["class", "btn-async-glyph"],
    ["width", "14"],
    ["height", "14"],
    ["viewBox", "0 0 24 24"],
    ["fill", "none"],
    ["stroke", "currentColor"],
    ["stroke-width", "3"],
    ["stroke-linecap", "round"],
    ...svgAttrs,
    ["aria-hidden", "true"],
  ] as const) {
    svg.setAttribute(name, value);
  }
  const child = document.createElementNS(SVG_NS, shape);
  for (const [name, value] of shapeAttrs) {
    child.setAttribute(name, value);
  }
  svg.append(child);
  return svg;
}

type Renderers = "renderPending" | "renderSuccess" | "renderError";

/** {@link withAsyncFeedback}'s options: reactive's, `renderPending` optional, and `announce: false` for a caller whose
 *  own text says the outcome. The outcome renderers are the wrapper's own, since they carry the announcement. */
export type FeedbackOptions = Omit<AsyncFeedbackOptions, Renderers> &
  Partial<Pick<AsyncFeedbackOptions, "renderPending">> & { readonly announce?: false };

/** `@cplieger/reactive`'s `withAsyncFeedback` drawn as marotte's: the small `.spinner` ring while pending, a check or
 *  a cross for the outcome, and the outcome said in {@link ANNOUNCE}'s words through the page's polite live region. */
export function withAsyncFeedback(
  btn: HTMLButtonElement,
  fn: () => Promise<unknown>,
  opts: FeedbackOptions = {},
): Promise<void> {
  const { announce: say, ...rest } = opts;
  const outcome = (words: string, mark: () => Element) => (): Node => {
    if (say !== false) {
      announce(words);
    }
    return mark();
  };
  return feedback(btn, fn, {
    renderPending: () => spinnerEl("spinner-sm btn-async-spinner"),
    renderSuccess: outcome(ANNOUNCE.success, () =>
      glyph([["stroke-linejoin", "round"]], "polyline", [["points", "20 6 9 17 4 12"]]),
    ),
    renderError: outcome(ANNOUNCE.error, () => glyph([], "path", [["d", "M18 6L6 18M6 6l12 12"]])),
    ...rest,
  });
}
