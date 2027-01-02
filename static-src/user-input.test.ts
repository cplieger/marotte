// user-input.ts's structured-question CARD (kiro-cli v3 _kiro/userInput): options, the TUI's
// "Title [Sub1, Sub2]" sub-option answer, typed answers, Skip. A plain subtree, so no dialog mocks;
// supersede and settle-once are decision-dock.test.ts's.

import { vi, describe, it, expect, beforeEach } from "vitest";

import { buildUserInputCard } from "./user-input.js";
import type { UserInputNeededPayload } from "./types.js";

function payload(over: Partial<UserInputNeededPayload> = {}): UserInputNeededPayload {
  return { request_id: 1, question: "Which approach?", ...over };
}

/** Mount a card so click handlers and queries run against a real tree. */
function mount(p: UserInputNeededPayload, onSubmit: (a: string, b?: string) => void): HTMLElement {
  const card = buildUserInputCard(p, onSubmit as never);
  document.body.replaceChildren(card);
  return card;
}

beforeEach(() => {
  document.body.replaceChildren();
});

describe("buildUserInputCard", () => {
  it("renders the question, option cards with description + Recommended badge", () => {
    const card = mount(
      payload({
        options: [
          { title: "Fast", description: "Quick pass", recommended: true },
          { title: "Thorough" },
        ],
      }),
      () => undefined,
    );
    expect(card.querySelector(".dock-ask-body")?.textContent).toContain("Which approach?");
    const cards = card.querySelectorAll(".user-input-option");
    expect(cards.length).toBe(2);
    expect(cards[0]?.textContent).toContain("Quick pass");
    expect(cards[0]?.querySelector(".user-input-recommended")).not.toBeNull();
    expect(cards[1]?.querySelector(".user-input-recommended")).toBeNull();
  });

  it("says under the badge why an option is recommended, and nothing for one that is not", () => {
    const card = mount(
      payload({
        options: [
          {
            title: "Fast",
            description: "Quick pass",
            recommended: true,
            recommendation_reason: "It fits the deadline.",
          },
          { title: "Thorough", recommendation_reason: "stray" },
        ],
      }),
      () => undefined,
    );
    const [fast, thorough] = card.querySelectorAll(".user-input-option");
    expect([...(fast?.children ?? [])].map((c) => c.textContent)).toEqual([
      "FastRecommended",
      "It fits the deadline.",
      "Quick pass",
    ]);
    expect(thorough?.textContent).toBe("Thorough");
  });

  it("a plain option answers with its title on click", () => {
    const onSubmit = vi.fn();
    const card = mount(payload({ options: [{ title: "Fast" }] }), onSubmit);
    (card.querySelector(".user-input-option") as HTMLButtonElement).click();
    expect(onSubmit).toHaveBeenCalledWith("answered", "Fast");
  });

  it("sub-options run the pre-checked multi-select and fold into the answer", () => {
    const onSubmit = vi.fn();
    const card = mount(
      payload({
        options: [
          {
            title: "Thorough",
            sub_options_label: "Include:",
            sub_options: [{ title: "Tests" }, { title: "Docs" }, { title: "Bench" }],
          },
        ],
      }),
      onSubmit,
    );
    (card.querySelector(".user-input-option") as HTMLButtonElement).click();
    const boxes = card.querySelectorAll<HTMLInputElement>(".user-input-sub-option input");
    expect(boxes.length).toBe(3);
    expect([...boxes].every((b) => b.checked)).toBe(true); // TUI parity: pre-checked
    if (boxes[1] !== undefined) {
      boxes[1].checked = false; // drop "Docs"
    }
    const confirm = [...card.querySelectorAll<HTMLButtonElement>(".dock-ask-actions button")].find(
      (b) => b.textContent === "Confirm",
    );
    confirm?.click();
    expect(onSubmit).toHaveBeenCalledWith("answered", "Thorough [Tests, Bench]");
  });

  const box = (card: HTMLElement): HTMLTextAreaElement =>
    card.querySelector("textarea") as HTMLTextAreaElement;
  const press = (card: HTMLElement, name: string): void => {
    [...card.querySelectorAll("button")].find((b) => b.textContent === name)?.click();
  };

  it("sends what the box holds as a note to the choice that is clicked", () => {
    const onSubmit = vi.fn();
    const card = mount(payload({ options: [{ title: "Fast" }] }), onSubmit);
    box(card).value = "  only the parser ";
    card.querySelector<HTMLButtonElement>(".user-input-option")?.click();
    expect(onSubmit.mock.calls).toEqual([["answered", "Fast", "only the parser"]]);
  });

  it("keeps the box while an option's details are looked at, and Enter there confirms them with the note", () => {
    const onSubmit = vi.fn();
    const card = mount(
      payload({ options: [{ title: "Thorough", sub_options: [{ title: "Tests" }] }] }),
      onSubmit,
    );
    const typed = box(card);
    typed.value = "only the parser";
    card.querySelector<HTMLButtonElement>(".user-input-option")?.click();
    expect(box(card)).toBe(typed);
    expect(typed.checkVisibility()).toBe(true);
    expect([typed.ariaLabel, typed.placeholder]).toEqual([
      "A note to your choice",
      "A note to your choice\u2026",
    ]);
    expect(document.activeElement).toBe(card.querySelector("input[type=checkbox]"));
    press(card, "Back");
    expect(box(card).value).toBe("only the parser");
    expect(typed.ariaLabel).toBe("Your own answer, or a note to your choice");
    expect(document.activeElement).toBe(card.querySelector(".user-input-option"));
    card.querySelector<HTMLButtonElement>(".user-input-option")?.click();
    const enter = (isComposing: boolean): void => {
      typed.dispatchEvent(
        new KeyboardEvent("keydown", { key: "Enter", bubbles: true, isComposing }),
      );
    };
    enter(true);
    expect(onSubmit).not.toHaveBeenCalled();
    enter(false);
    expect(onSubmit.mock.calls).toEqual([["answered", "Thorough [Tests]", "only the parser"]]);
  });

  it("takes a note of 4,000 characters, and sends nothing for a longer one but as an answer of its own", () => {
    const onSubmit = vi.fn();
    const card = mount(payload({ options: [{ title: "Fast" }] }), onSubmit);
    const choose = (): void => card.querySelector<HTMLButtonElement>(".user-input-option")?.click();
    box(card).value = "x".repeat(4001);
    choose();
    expect(onSubmit).not.toHaveBeenCalled();
    expect(box(card).validationMessage).toContain("at most 4,000 characters");
    box(card).value = "x".repeat(4000);
    box(card).dispatchEvent(new Event("input", { bubbles: true }));
    expect(box(card).validationMessage).toBe("");
    choose();
    box(card).value = "x".repeat(4001);
    press(card, "Send");
    expect(onSubmit.mock.calls).toEqual([
      ["answered", "Fast", "x".repeat(4000)],
      ["answered", "x".repeat(4001)],
    ]);
  });

  it("Back returns from the sub-select to the option cards", () => {
    const card = mount(
      payload({ options: [{ title: "Thorough", sub_options: [{ title: "Tests" }] }] }),
      () => undefined,
    );
    (card.querySelector(".user-input-option") as HTMLButtonElement).click();
    const back = [...card.querySelectorAll<HTMLButtonElement>(".dock-ask-actions button")].find(
      (b) => b.textContent === "Back",
    );
    back?.click();
    expect(card.querySelectorAll(".user-input-option").length).toBe(1);
  });

  it("a free-form question renders a textarea and answers with typed text", () => {
    const onSubmit = vi.fn();
    const card = mount(payload({ options: [] }), onSubmit);
    expect(card.querySelectorAll(".user-input-option").length).toBe(0);
    const input = card.querySelector(".dock-ask-text") as HTMLTextAreaElement;
    input.value = "  do both  ";
    const send = [...card.querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.textContent === "Send",
    );
    send?.click();
    expect(onSubmit).toHaveBeenCalledWith("answered", "do both");
  });

  it("a typed answer is available alongside options and empty text never submits", () => {
    const onSubmit = vi.fn();
    const card = mount(payload({ options: [{ title: "Fast" }] }), onSubmit);
    const input = card.querySelector(".dock-ask-text") as HTMLTextAreaElement;
    const send = [...card.querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.textContent === "Send",
    );
    send?.click();
    expect(onSubmit).not.toHaveBeenCalled();
    input.value = "something custom";
    send?.click();
    expect(onSubmit).toHaveBeenCalledWith("answered", "something custom");
  });

  it("Skip dismisses", () => {
    const onSubmit = vi.fn();
    const card = mount(payload({ options: [{ title: "A" }] }), onSubmit);
    const skip = [...card.querySelectorAll<HTMLButtonElement>(".dock-ask-actions button")].find(
      (b) => b.textContent === "Skip",
    );
    skip?.click();
    expect(onSubmit).toHaveBeenCalledWith("dismissed", undefined);
  });

  it("a sub-agent's question names the sub-agent", () => {
    const asked = mount(payload({ subagent: { name: "reviewer", depth: 1 } }), () => undefined);
    expect(asked.querySelector(".approval-subagent")?.textContent).toBe(
      "Asked by sub-agent reviewer",
    );

    const own = mount(payload(), () => undefined);
    expect(own.querySelector(".approval-subagent")).toBeNull();
  });

  it("is a plain subtree: no dialog, and nothing that would trap focus", () => {
    const card = mount(payload({ options: [{ title: "A" }] }), () => undefined);
    expect(card.tagName).toBe("DIV");
    expect(card.querySelector("dialog")).toBeNull();
    expect(card.classList.contains("dock-card")).toBe(true);
  });
});
