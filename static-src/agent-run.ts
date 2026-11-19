// KAS treats `agent://<name>` as a one-step recipe, so an agent launched here gets
// its own run tab like any other workflow run.

import { el } from "@cplieger/reactive";
import { launchRun } from "./actions/runs.js";
import { notice } from "./toast.js";
import { anchoredPopover, type AnchoredPopover } from "./anchored-popover.js";
import { iconEl } from "./icon-el.js";
import { ICON_PLAY } from "./icons.js";
import { holdFields, recheckUnsaved } from "./unsaved.js";

const AGENT_NAME = /^[A-Za-z0-9._-]+$/;

/** A Run button for the named agent, or null when KAS could not address it. */
export function agentRunButton(name: string): HTMLButtonElement | null {
  if (!AGENT_NAME.test(name)) {
    return null;
  }
  const btn = el(
    "button",
    {
      type: "button",
      className: "icon-btn docs-agent-run",
      "aria-label": `Run ${name}`,
      "aria-haspopup": "dialog",
      "data-tooltip": "Run",
    },
    iconEl(ICON_PLAY),
  ) as HTMLButtonElement;
  let popup: AnchoredPopover | null = null;
  btn.addEventListener("click", (e: MouseEvent) => {
    e.stopPropagation();
    popup ??= buildPopup(name, btn);
    popup.toggle();
  });
  return btn;
}

function buildPopup(name: string, btn: HTMLButtonElement): AnchoredPopover {
  const panel = promptForm(name, () => {
    popup.hide();
  });
  const popup = anchoredPopover(btn, panel, {
    group: "agent-run",
    haspopup: "dialog",
    initialFocus: panel.querySelector("textarea"),
    // Safari does not focus a clicked button, so capturing the active element at
    // open would restore focus to the page rather than to the trigger.
    returnFocus: btn,
  });
  return popup;
}

/** A blank prompt is refused here because KAS refuses it too, and the refusal
 *  would otherwise cost a round trip. */
function promptForm(name: string, close: () => void): HTMLElement {
  const field = el("textarea", {
    className: "tool-form-input agent-run-prompt",
    rows: "4",
    required: true,
    placeholder: "What should the agent do…",
    "aria-label": `Prompt for ${name}`,
  }) as HTMLTextAreaElement;
  const form = el(
    "form",
    { className: "agent-run-form" },
    field,
    el("button", { type: "submit", className: "btn-small primary" }, "Launch"),
  );
  field.addEventListener("input", () => {
    field.setCustomValidity("");
  });
  holdFields(`a prompt for ${name}`, [field]);
  form.addEventListener("submit", (e: Event) => {
    e.preventDefault();
    const prompt = field.value.trim();
    if (prompt === "") {
      field.setCustomValidity("Write a prompt first.");
      field.reportValidity();
      return;
    }
    field.value = "";
    recheckUnsaved();
    close();
    void launchRun.dispatch(
      { source: `agent://${name}`, inputs: { prompt } },
      {
        onSuccess: (d) => {
          if (d.warnings !== undefined && d.warnings.length > 0) {
            notice(d.warnings.join("\n"), "warning");
          }
          // Lazy: the run view's graph is the run store and the exec page, which the
          // configuration browser that hosts this button has no other use for.
          void import("./run-view.js").then(({ openRunView }) =>
            openRunView(d.workflow_id, d.name),
          );
        },
      },
    );
  });
  return el("div", { className: "sched-popup", role: "dialog", "aria-label": `Run ${name}` }, form);
}
