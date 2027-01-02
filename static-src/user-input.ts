// User-input card: the agent's structured mid-turn question (kiro-cli v3 `_kiro/userInput`), in the
// interaction dock, which owns the queue and settle-once. Answers are plain strings (the wire
// contract): an option's title, the TUI's "Title [Sub1, Sub2]", or typed text; Skip advances the
// agent. The one text box holds an answer of the reader's own or a note to the choice they click.
// A non-modal region, not a <dialog>: it must not cover the transcript or trap focus.

import { el } from "@cplieger/reactive";
import { askActions, askedBySubagent, askEditor, askHead } from "./dock-ask.js";
import type { UserInputNeededPayload, UserInputOption } from "./types.js";

type UserInputAction = "answered" | "dismissed";
type SubmitFn = (action: UserInputAction, answer?: string, note?: string) => void;

interface AnswerEditor {
  readonly send: HTMLButtonElement;
  /** Answers with a choice, and with what the box holds as its note. */
  readonly pick: (answer: string) => void;
  /** Says what the box takes: beside a choice's details a note alone, since Send is not there. */
  readonly noteOnly: (on: boolean) => void;
}

/** KAS cuts a longer note. */
const NOTE_MAX = 4000;

/** Build the dock card for one agent question. The reporter is threaded through every stage, NOT
 *  module state: the answered card stays on screen through its advance animation beside the
 *  incoming one, and a shared reporter would report against the INCOMING decision, which `settle`'s
 *  guard cannot catch. */
export function buildUserInputCard(
  payload: UserInputNeededPayload,
  onSubmit: SubmitFn,
): HTMLElement {
  const { body } = askHead(payload.question !== "" ? payload.question : "The agent has a question");
  const asker = askedBySubagent(payload.subagent);
  if (asker !== undefined) {
    body.appendChild(asker);
  }

  // All three regions always exist, so a stage switch replaces children in place; an EMPTY one
  // collapses in CSS (`:empty`).
  const optionsEl = el("div", { className: "user-input-options" });
  const editorEl = el("div", { className: "dock-ask-editor" });
  const actions = askActions();
  const options = payload.options ?? [];
  const editor = answerEditor(editorEl, actions, options.length > 0, onSubmit);

  renderOptionsStage(optionsEl, actions, options, editor, onSubmit);

  return el("div", { className: "dock-card dock-user-input" }, body, optionsEl, editorEl, actions);
}

/** Stage 1: the choice cards (none for a free-form question). */
function renderOptionsStage(
  optionsEl: HTMLElement,
  actions: HTMLElement,
  options: readonly UserInputOption[],
  editor: AnswerEditor,
  submit: SubmitFn,
): void {
  optionsEl.replaceChildren();
  editor.noteOnly(false);

  for (const opt of options) {
    optionsEl.appendChild(
      optionCard(opt, () => {
        if ((opt.sub_options ?? []).length > 0) {
          renderSubOptionsStage(optionsEl, actions, opt, options, editor, submit);
          optionsEl.querySelector("input")?.focus();
        } else {
          editor.pick(opt.title);
        }
      }),
    );
  }

  actions.replaceChildren(editor.send, dismissButton(submit));
}

/** One selectable answer card: title + badge, the line why it is recommended, and the description. */
function optionCard(opt: UserInputOption, onPick: () => void): HTMLElement {
  const title = el("span", { className: "user-input-option-title" }, opt.title);
  const head = el("span", { className: "user-input-option-head" }, title);
  if (opt.recommended === true) {
    head.appendChild(el("span", { className: "user-input-recommended" }, "Recommended"));
  }
  const card = el(
    "button",
    { type: "button", className: "user-input-option" },
    head,
  ) as HTMLButtonElement;
  const reason = opt.recommended === true ? (opt.recommendation_reason ?? "") : "";
  if (reason !== "") {
    card.appendChild(
      el("span", { className: "user-input-option-desc user-input-option-reason" }, reason),
    );
  }
  if (opt.description !== undefined && opt.description !== "") {
    card.appendChild(el("span", { className: "user-input-option-desc" }, opt.description));
  }
  if ((opt.sub_options ?? []).length > 0) {
    card.appendChild(
      el(
        "span",
        { className: "user-input-option-more" },
        opt.sub_options_label ?? "Choose details\u2026",
      ),
    );
  }
  card.addEventListener("click", onPick);
  return card;
}

/** Stage 2 for an option with sub-options: a pre-checked multi-select.
 *  Confirm answers with the TUI's "Title [Sub1, Sub2]" format; Back
 *  returns to the options stage. */
function renderSubOptionsStage(
  optionsEl: HTMLElement,
  actions: HTMLElement,
  opt: UserInputOption,
  all: readonly UserInputOption[],
  editor: AnswerEditor,
  submit: SubmitFn,
): void {
  optionsEl.replaceChildren();
  editor.noteOnly(true);

  optionsEl.appendChild(
    el("div", { className: "user-input-sub-label" }, opt.sub_options_label ?? opt.title),
  );

  const boxes: { box: HTMLInputElement; title: string }[] = [];
  for (const sub of opt.sub_options ?? []) {
    const box = el("input", { type: "checkbox" }) as HTMLInputElement;
    box.checked = true; // TUI parity: all pre-selected, untick to exclude
    boxes.push({ box, title: sub.title });
    const label = el(
      "label",
      { className: "user-input-sub-option" },
      box,
      el("span", { className: "user-input-option-title" }, sub.title),
    );
    if (sub.description !== undefined && sub.description !== "") {
      label.appendChild(el("span", { className: "user-input-option-desc" }, sub.description));
    }
    optionsEl.appendChild(label);
  }

  const confirm = el(
    "button",
    { type: "button", className: "btn-small confirm-allow" },
    "Confirm",
  ) as HTMLButtonElement;
  confirm.addEventListener("click", () => {
    const picked = boxes.filter((b) => b.box.checked).map((b) => b.title);
    editor.pick(`${opt.title} [${picked.join(", ")}]`);
  });
  const back = el(
    "button",
    { type: "button", className: "btn-small" },
    "Back",
  ) as HTMLButtonElement;
  back.addEventListener("click", () => {
    renderOptionsStage(optionsEl, actions, all, editor, submit);
    optionsEl.querySelectorAll("button")[all.indexOf(opt)]?.focus();
  });
  actions.replaceChildren(confirm, back, dismissButton(submit));
}

/** The text box: primary for a free-form question, compact under option cards. It goes in `editorEl`; the Send
 *  returned goes in the shared ask card's one wrapping button row, and Enter presses that row's first button. */
function answerEditor(
  editorEl: HTMLElement,
  actions: HTMLElement,
  hasOptions: boolean,
  submit: SubmitFn,
): AnswerEditor {
  const input = askEditor({
    rows: hasOptions ? "1" : "3",
    placeholder: "Type your answer\u2026",
    label: "Your answer",
  });
  const noteOnly = (on: boolean): void => {
    if (hasOptions) {
      input.placeholder = on ? "A note to your choice\u2026" : "Your answer, or a note\u2026";
      input.ariaLabel = on ? "A note to your choice" : "Your own answer, or a note to your choice";
    }
  };
  const send = el(
    "button",
    { type: "button", className: "btn-small confirm-allow" },
    "Send",
  ) as HTMLButtonElement;
  send.addEventListener("click", () => {
    const text = input.value.trim();
    if (text !== "") {
      submit("answered", text);
    } else {
      input.focus();
    }
  });
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      actions.querySelector("button")?.click();
    }
  });
  input.addEventListener("input", () => {
    input.setCustomValidity("");
  });
  editorEl.appendChild(input);
  const pick = (answer: string): void => {
    const note = input.value.trim();
    if (note === "") {
      submit("answered", answer);
    } else if (note.length > NOTE_MAX) {
      input.setCustomValidity("A note to a choice can have at most 4,000 characters.");
      input.reportValidity();
    } else {
      submit("answered", answer, note);
    }
  };
  return { send, pick, noteOnly };
}

function dismissButton(submit: SubmitFn): HTMLButtonElement {
  const btn = el(
    "button",
    { type: "button", className: "btn-small btn-danger" },
    "Skip",
  ) as HTMLButtonElement;
  btn.addEventListener("click", () => {
    // Explicit `undefined` rather than a one-argument call: the wire contract is
    // an action with no answer, and the arity is what `user-input.test.ts`
    // asserts.
    submit("dismissed", undefined);
  });
  return btn;
}
