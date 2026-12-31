// Confirm dialog over `./legacy-ui/ask.js`'s `ask`: a short question as the heading, what it does as the body.
// The destructive variant uses role="alertdialog" and focuses Cancel. Skin: `.uip-ask` in css/04-uip-skin.css.

import { ask, asksClosed } from "./legacy-ui/ask.js";
import { focusOptions } from "./legacy-ui/scripted-focus.js";

const CONTROL = "button, summary, a[href], [role='button'], [role='menuitem']";

/** The control the click being dispatched landed on, cleared once that dispatch's task ends. */
let activated: HTMLElement | null = null;

// WebKit focuses no button on a click (MDN `<button>` "Clicking and focus"), so a dialog opened from one restores
// focus at close to whatever held it before, such as the transcript scroller.
(globalThis as { readonly document?: Document }).document?.addEventListener(
  "click",
  (e) => {
    activated = e.target instanceof Element ? e.target.closest<HTMLElement>(CONTROL) : null;
    setTimeout(() => {
      activated = null;
    }, 0);
  },
  { capture: true },
);

/** One confirmation. The title is the question and names the dialog; the body says what follows and describes it. */
export interface Confirmation {
  /** The question, short: "Delete notes.md?". */
  readonly title: string;
  /** What confirming does and what it costs. Omit it when the title says everything. */
  readonly body?: string;
  /** The confirm button's text. Default "Confirm". */
  readonly confirmLabel?: string;
  /** The cancel button's text. Default "Cancel". */
  readonly cancelLabel?: string;
  readonly variant?: "destructive" | "normal";
  /** Facts under the body, as a list of labels and values. */
  readonly details?: readonly { label: string; value: string }[];
}

/** Show a confirmation dialog. Resolves true if the user confirms and false on cancel / Escape / backdrop click,
 *  once the dialog has closed: a focus the caller moves then lands. Preemption by a later confirm() resolves false
 *  at once, while that dialog is still open. Focus returns to the control whose click opened it. */
export async function confirm(q: Confirmation): Promise<boolean> {
  focusOpener();
  const yes = await ask(q.body ?? "", {
    title: q.title,
    confirmLabel: q.confirmLabel ?? "Confirm",
    ...(q.cancelLabel === undefined ? {} : { cancelLabel: q.cancelLabel }),
    variant: q.variant ?? "normal",
    ...(q.details === undefined ? {} : { details: q.details }),
  });
  await asksClosed();
  return yes;
}

/** The optional note a confirmWithReason collects. */
interface ReasonField {
  /** The most UTF-16 code units the note may hold (the native `maxlength`). */
  readonly maxLength: number;
  readonly placeholder?: string;
}

/** confirm() with an optional note: the body labels a text field. Resolves the note trimmed, "" when left empty, or
 *  null on cancel / Escape / backdrop click / preemption, once the dialog has closed. Focus returns as confirm's does. */
export async function confirmWithReason(
  q: Confirmation,
  field: ReasonField,
): Promise<string | null> {
  focusOpener();
  const note = await ask(q.body ?? "", {
    title: q.title,
    confirmLabel: q.confirmLabel ?? "Confirm",
    variant: q.variant ?? "normal",
    input: {
      maxLength: field.maxLength,
      ...(field.placeholder === undefined ? {} : { placeholder: field.placeholder }),
    },
  });
  await asksClosed();
  return note?.trim() ?? null;
}

function focusOpener(): void {
  if (activated?.isConnected === true && document.activeElement !== activated) {
    // Before `showModal`, which records the focused element as the one its close restores.
    activated.focus({ preventScroll: true, ...focusOptions(activated) });
  }
}
