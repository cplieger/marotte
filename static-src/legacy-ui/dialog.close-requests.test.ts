// A dialog built with closeOnEscape false stays open through every close request. Chromium closes
// a modal dialog on a close request the page has no user activation left for, whether or not its
// `cancel` is prevented, so each case presses Escape more often than one activation covers.

import { describe, it, expect, afterEach } from "vitest";
import { userEvent } from "vitest/browser";
import { createDialog } from "./dialog.js";
import { createModal, _resetForTest } from "./modal.js";

const disposals: (() => void)[] = [];

afterEach(() => {
  for (const dispose of disposals.splice(0)) {
    dispose();
  }
  _resetForTest();
  document.body.innerHTML = "";
});

async function closeRequests(): Promise<void> {
  for (let i = 0; i < 4; i++) {
    await userEvent.keyboard("{Escape}");
  }
}

function content(): HTMLElement {
  const box = document.createElement("div");
  box.append(Object.assign(document.createElement("button"), { textContent: "Inside" }));
  return box;
}

describe("a modal with closeOnEscape false", () => {
  it("stays open through repeated Escape", async () => {
    const modal = createModal(content(), { closeOnEscape: false });
    disposals.push(modal.dispose);
    modal.open();

    await closeRequests();
    expect(modal.el.open).toBe(true);
    expect(modal.isOpen).toBe(true);
  });

  it("closes on Escape by default", async () => {
    const modal = createModal(content());
    disposals.push(modal.dispose);
    modal.open();

    await userEvent.keyboard("{Escape}");
    expect(modal.isOpen).toBe(false);
  });
});

describe("a wrapped dialog with closeOnEscape false", () => {
  it("stays open through repeated Escape", async () => {
    const dialog = document.createElement("dialog");
    dialog.append(content());
    document.body.append(dialog);
    const ctl = createDialog(dialog, { closeOnEscape: false });
    disposals.push(ctl.dispose);
    ctl.open();

    await closeRequests();
    expect(dialog.open).toBe(true);
  });

  it("gives the dialog back with the closedby it had once disposed", () => {
    const dialog = document.createElement("dialog");
    dialog.setAttribute("closedby", "any");
    document.body.append(dialog);
    const ctl = createDialog(dialog, { closeOnEscape: false });
    ctl.open();
    expect(dialog.getAttribute("closedby")).toBe("none");

    ctl.dispose();
    expect(dialog.getAttribute("closedby")).toBe("any");
  });
});
