// The Rules block of the Advanced page: rule cards folded and open,
// their staged edits under the page's one Save, Test this rule and Run now, and the server's refusals mapped onto
// the fields they name. Real store, actions, stylesheet and authored markup; the transport, the network seam, the
// router's history writes and the confirm dialog are faked.
import { describe, it, expect, vi, beforeAll, afterAll, beforeEach, afterEach } from "vitest";
import type * as Confirm from "./confirm.js";
import type { Confirmation } from "./confirm.js";
import type * as Router from "./router.js";

vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  ...(await import("./__test-helpers__/toast-mock.js").then((m) => m.toastMock())),
}));
vi.mock("./transport.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  send: vi.fn(),
  newOpID: vi.fn(() => "op-test"),
}));
const mockConfirm = vi.hoisted(() => vi.fn(async (_q: Confirmation) => false));
vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Confirm>()),
  confirm: mockConfirm,
}));
vi.mock("./router.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Router>()),
  pushRoute: vi.fn(),
  replaceRoute: vi.fn(),
}));

import { info as toastInfo, success as toastSuccess } from "./toast.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { _resetBotSetupForTest, closeBotSetup, initBotSetup } from "./bot-setup.js";
import {
  _resetBotAdvancedForTest,
  closeBotAdvanced,
  initBotAdvanced,
  openBotAdvanced,
} from "./bot-advanced.js";
import { ruleSummary } from "./rule-summary.js";
import { setCatalogModels, setCatalogPhase } from "./model-list.js";
import { setPainted, setSessions } from "./store.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { CATALOG } from "./__test-helpers__/rule-phrases.js";
import { _resetForTest as resetAnnounce, mountLiveRegions } from "./legacy-ui/announce.js";
import {
  restoreBrowserLanguages,
  setBrowserLanguages,
} from "./__test-helpers__/browser-languages.js";
import {
  NESTED,
  STARTER,
  checkIn,
  commands,
  deferred,
  every,
  installServer,
  mountChatView,
  resetServer,
  rule,
  saves,
  server,
  session,
  setupOf,
} from "./__test-helpers__/bot-server.js";
import {
  announced,
  blur,
  button,
  buttons,
  chooseMenuItem,
  described,
  field,
  followAdvanced,
  menuItems,
  nameOf,
  openBotPage,
  page,
  pick,
  showDraft,
  type,
  unsaved,
  visible,
} from "./__test-helpers__/bot-page.js";
import type { Rule, RuleSpec, RuleTrigger } from "./wire/types.gen.js";

const HINT =
  "Each rule sends this Bot a prompt when something happens. Rules run only while the Bot is created, open and not paused.";
const PROMPT_HELP =
  "What should the Bot do when this happens? To start a workflow, say so: Start workflow animap-weekly-questions now with the run_id from what happened.";

let style: HTMLStyleElement;
let shell: HTMLElement;
let releaseRegions: () => void = () => undefined;

const cards = (): HTMLElement[] => [...page().querySelectorAll<HTMLElement>(".bot-rule")];
const head = (card: HTMLElement): HTMLButtonElement =>
  card.querySelector(".bot-rule-head") as HTMLButtonElement;
const cardNamed = (name: string): HTMLElement => {
  const card = cards().find((c) => c.getAttribute("aria-label") === name);
  if (card === undefined) {
    throw new Error(`no rule card "${name}"`);
  }
  return card;
};

function open(card: HTMLElement): void {
  if (head(card).getAttribute("aria-expanded") !== "true") {
    head(card).click();
  }
}

function moreOf(card: HTMLElement): HTMLButtonElement {
  return button(`More for ${card.getAttribute("aria-label") ?? ""}`, card);
}

const named = (name: string, spec: RuleSpec = checkIn()): RuleSpec => ({ ...spec, name });

const RULE_ID = /^[a-z2-7]{26}$/;
const TRIGGER_ID = /^[a-z2-7]{13}$/;

const at = (id: string): RuleTrigger => ({
  at: { days: "weekdays", time: "09:00", weekdays: [1, 2, 3, 4, 5] },
  id,
  kind: "at",
});

/** The row that ends a card's top group, outside its members: its Add and Add group. */
function rootEnd(card: HTMLElement): HTMLElement {
  const root = card.querySelector<HTMLElement>("[data-sortable-group]");
  const end = [...(root?.querySelectorAll<HTMLElement>(".rule-flow-end") ?? [])].find(
    (e) => e.closest("[data-sortable-group]") === root,
  );
  if (end === undefined) {
    throw new Error("the card's flow has no end row");
  }
  return end;
}

const three = (): Rule[] => [
  rule("R1", named("Morning check")),
  rule("R2", named("Weekly fallback", NESTED)),
  rule("R3", named("Evening check")),
];

beforeAll(() => {
  style = mountAppCSS();
  shell = mountChatView();
  initBotSetup();
  initBotAdvanced();
});

afterAll(() => {
  shell.remove();
  style.remove();
});

beforeEach(() => {
  setBrowserLanguages(["en-GB"]);
  releaseRegions = mountLiveRegions(document.body);
  resetActionFramework();
  vi.clearAllMocks();
  mockConfirm.mockResolvedValue(false);
  setCatalogModels([{ model_id: "claude-sonnet-4.5", model_name: "Claude Sonnet 4.5" }]);
  setCatalogPhase("ready");
  resetServer();
  installServer();
});

afterEach(async () => {
  vi.useRealTimers();
  mockConfirm.mockResolvedValue(true);
  await closeBotAdvanced();
  closeBotSetup();
  document.querySelectorAll('[role="menu"]').forEach((m) => {
    m.remove();
  });
  setPainted("");
  setSessions([]);
  _resetBotAdvancedForTest();
  _resetBotSetupForTest();
  setCatalogModels([]);
  releaseRegions();
  resetAnnounce();
  restoreBrowserLanguages();
});

// ---- the block ----------------------------------------------------------------------------------

describe("the Rules block", () => {
  it("heads its cards with Rules and the hint, in the user's order, then Add rule", async () => {
    await openBotPage(three());
    const block = page().querySelector(".bot-rules") as HTMLElement;
    expect(block.querySelector("h2")?.textContent.trim()).toBe("Rules");
    expect(block.textContent).toContain(HINT);
    expect(cards().map((c) => c.getAttribute("aria-label"))).toEqual([
      "Morning check",
      "Weekly fallback",
      "Evening check",
    ]);
    const add = button("Add rule");
    expect(
      (cards()[2] as HTMLElement).compareDocumentPosition(add) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("shows only the hint and Add rule with no rule", async () => {
    await openBotPage([]);
    expect(cards()).toEqual([]);
    expect(page().querySelector(".bot-rules")?.textContent).toContain(HINT);
    expect(button("Add rule").disabled).toBe(false);
  });

  it("disables Add rule at 20 rules, saying why", async () => {
    await openBotPage(
      Array.from({ length: 20 }, (_, i) => rule(`R${String(i)}`, named(`Rule ${String(i)}`))),
    );
    const add = button("Add rule");
    expect(add.disabled).toBe(true);
    expect(add.dataset["tooltip"]).toBe("A Bot has at most 20 rules");
  });
});

// ---- a card -------------------------------------------------------------------------------------

describe("a rule card, folded", () => {
  it("is a region named by its rule, folded, its header naming the rule and describing its summary and status", async () => {
    await openBotPage([rule("R1", NESTED)]);
    const [card] = cards();
    expect(card?.getAttribute("role")).toBe("region");
    const h = head(card as HTMLElement);
    expect(h.getAttribute("aria-expanded")).toBe("false");
    expect(nameOf(h)).toBe("Release notes");
    expect(described(h)).toEqual([ruleSummary(NESTED, CATALOG), "Never fired"]);
    const say = (card as HTMLElement).querySelector(".bot-rule-say") as HTMLElement;
    expect(say.dataset["tooltip"]).toBe(ruleSummary(NESTED, CATALOG));
    expect(() => field("Prompt", card as HTMLElement)).toThrow();
  });

  it("keeps Enabled and its menu outside the header button", async () => {
    await openBotPage([rule("R1", NESTED)]);
    const card = cards()[0] as HTMLElement;
    const enabled = field("Enabled", card);
    expect(enabled.checked).toBe(true);
    expect(head(card).contains(enabled)).toBe(false);
    expect(head(card).contains(moreOf(card))).toBe(false);
  });

  it("opens on its header to Name, the Prompt card, the flow, the actions and the status, in that order", async () => {
    await openBotPage([rule("R1", NESTED)]);
    const card = cards()[0] as HTMLElement;
    open(card);
    expect(head(card).getAttribute("aria-expanded")).toBe("true");
    const order = [
      field("Name", card),
      field("Prompt", card),
      card.querySelector(".rule-flow"),
      button("Test this rule", card),
      button("Run now", card),
      card.querySelector(".bot-rule-status-block"),
    ];
    expect(order.every((e) => e !== null && visible(e))).toBe(true);
    for (let i = 1; i < order.length; i++) {
      const before = order[i - 1] as Element;
      const after = order[i] as Element;
      expect(before.compareDocumentPosition(after) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
    expect(field<HTMLTextAreaElement>("Prompt", card).value).toBe(NESTED.prompt);
    expect(described(field("Prompt", card))).toContain(PROMPT_HELP);
  });

  it("draws none of an open card's error lines while they are hidden", async () => {
    await openBotPage([rule("R1", NESTED)]);
    const card = cards()[0] as HTMLElement;
    open(card);
    const lines = [...card.querySelectorAll<HTMLElement>(".field-error")];
    expect(lines.length).toBeGreaterThan(0);
    expect(lines.every((l) => l.hidden)).toBe(true);
    expect(lines.filter((l) => l.checkVisibility())).toEqual([]);
  });

  it("opens the Prompt box at its own floor, over the page's shared textarea one", async () => {
    await openBotPage([rule("R1", NESTED)]);
    const card = cards()[0] as HTMLElement;
    open(card);
    const rem = parseFloat(getComputedStyle(document.documentElement).fontSize);
    expect(getComputedStyle(field("Prompt", card)).minHeight).toBe(`${String(4.75 * rem)}px`);
  });

  it("keeps several cards open at once", async () => {
    await openBotPage(three());
    open(cards()[0] as HTMLElement);
    open(cards()[1] as HTMLElement);
    expect(cards().map((c) => head(c).getAttribute("aria-expanded"))).toEqual([
      "true",
      "true",
      "false",
    ]);
  });

  it("names no Only if, no NOT and no preview of what the Bot receives", async () => {
    await openBotPage(three());
    cards().forEach(open);
    const text = page().textContent;
    for (const word of ["Only if", "What the Bot receives", "NOT"]) {
      expect(text.includes(word), word).toBe(false);
    }
  });
});

describe("staged edits on a card", () => {
  it.each([
    ["off", true],
    ["on again", false],
  ])("counts Enabled switched %s as an unsaved change and saves that alone", async (_, enabled) => {
    await openBotPage([rule("R1", checkIn({ enabled }))]);
    field("Enabled", cards()[0]).click();
    expect(unsaved()).toBe("1 unsaved change");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]?.rules).toEqual([{ rule_id: "R1", spec: checkIn({ enabled: !enabled }) }]);
  });

  it("moves a card down from its menu, keeping focus on its header and saying where it went", async () => {
    await openBotPage(three());
    const card = cardNamed("Weekly fallback");
    moreOf(card).click();
    expect(menuItems().map((i) => i.label)).toEqual(["Move up", "Move down", "Delete rule"]);
    chooseMenuItem("Move down");
    expect(cards().map((c) => c.getAttribute("aria-label"))).toEqual([
      "Morning check",
      "Evening check",
      "Weekly fallback",
    ]);
    expect(document.activeElement).toBe(head(cardNamed("Weekly fallback")));
    await vi.waitFor(() => {
      expect(announced()).toBe("Weekly fallback moved to position 3 of 3");
    });
    expect(unsaved()).toBe("1 unsaved change");
  });

  it("disables Move up on the first card and Move down on the last", async () => {
    await openBotPage(three());
    moreOf(cardNamed("Morning check")).click();
    expect(menuItems().find((i) => i.label === "Move up")?.disabled).toBe(true);
    document.querySelectorAll('[role="menu"]').forEach((m) => {
      m.remove();
    });
    moreOf(cardNamed("Evening check")).click();
    expect(menuItems().find((i) => i.label === "Move down")?.disabled).toBe(true);
  });

  it("deletes a card into an Undo row until Save, and Undo puts it back", async () => {
    await openBotPage(three());
    moreOf(cardNamed("Weekly fallback")).click();
    chooseMenuItem("Delete rule");
    expect(cards().map((c) => c.getAttribute("aria-label"))).toEqual([
      "Morning check",
      "Evening check",
    ]);
    const row = page().querySelector(".bot-rule-deleted") as HTMLElement;
    expect(row.textContent).toContain("Rule deleted.");
    expect(unsaved()).toBe("1 unsaved change");
    button("Undo", row).click();
    expect(cards().map((c) => c.getAttribute("aria-label"))).toEqual([
      "Morning check",
      "Weekly fallback",
      "Evening check",
    ]);
    expect(unsaved()).toBe("");
  });

  it.each([
    ["an enabled", true],
    ["a disabled", false],
  ])("saves without %s rule that was deleted", async (_, enabled) => {
    await openBotPage(
      three().map((r) => (r.id === "R2" ? { ...r, spec: { ...r.spec, enabled } } : r)),
    );
    moreOf(cardNamed("Weekly fallback")).click();
    chooseMenuItem("Delete rule");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]?.rules?.map((r) => r.rule_id)).toEqual(["R1", "R3"]);
  });

  it("adds a rule open, its Name focused, its prompt empty and one thing that happens", async () => {
    await openBotPage([rule("R1", checkIn())]);
    button("Add rule").click();
    const added = cards()[1] as HTMLElement;
    expect(head(added).getAttribute("aria-expanded")).toBe("true");
    expect(document.activeElement).toBe(field("Name", added));
    expect(field<HTMLTextAreaElement>("Prompt", added).value).toBe("");
    expect(added.querySelectorAll(".rule-flow-event")).toHaveLength(1);
    expect(added.querySelectorAll(".rule-flow-state")).toHaveLength(0);
    expect(unsaved()).toBe("1 unsaved change");
  });

  it("saves a new rule under the ids it was given when added, and is clean once saved", async () => {
    await openBotPage([]);
    button("Add rule").click();
    const added = cards()[0] as HTMLElement;
    type(field("Name", added), "Nightly digest");
    type(field<HTMLTextAreaElement>("Prompt", added), "Write the digest.");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    const [sent] = saves()[0]?.rules ?? [];
    expect(sent?.rule_id).toMatch(RULE_ID);
    expect(sent?.spec).toMatchObject({
      name: "Nightly digest",
      prompt: "Write the digest.",
      enabled: true,
    });
    expect(sent?.spec.triggers).toHaveLength(1);
    expect(sent?.spec.triggers[0]?.id).toMatch(TRIGGER_ID);
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
    expect(unsaved()).toBe("");
    expect(server.setup.bot?.rules?.map((r) => r.id)).toEqual([sent?.rule_id]);
  });

  it("saves a trigger added to a rule under the id it was given, is clean, and sends that id again", async () => {
    await openBotPage([rule("R1", checkIn({ triggers: [every(120), at("T2")] }))]);
    const card = cards()[0] as HTMLElement;
    open(card);
    button("Add", rootEnd(card)).click();
    chooseMenuItem("Something happens");
    expect(unsaved()).toBe("1 unsaved change");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    const ids = saves()[0]?.rules?.[0]?.spec.triggers.map((t) => t.id) ?? [];
    expect(ids.slice(0, 2)).toEqual(["T1", "T2"]);
    expect(ids).toHaveLength(3);
    expect(ids[2]).toMatch(TRIGGER_ID);
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
    expect(unsaved()).toBe("");
    type(field<HTMLTextAreaElement>("Prompt", cards()[0] as HTMLElement), "Look again.");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(2);
    });
    expect(saves()[1]?.rules?.[0]?.spec.triggers.map((t) => t.id)).toEqual(ids);
    expect(server.setup.bot?.rules?.[0]?.spec.triggers.map((t) => t.id)).toEqual(ids);
  });
});

describe("a control that holds no value", () => {
  it("holds Save changes while a cleared time is on screen, saying why under it", async () => {
    await openBotPage([rule("R1", checkIn({}, at("T1")))]);
    const card = cards()[0] as HTMLElement;
    open(card);
    const time = field("Time", card);
    time.value = "";
    time.dispatchEvent(new Event("change", { bubbles: true }));
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox before noon.");
    expect(described(field("Time", card))).toContain("Enter a time");
    expect(button("Save changes").disabled).toBe(true);
    button("Save changes").click();
    await new Promise((r) => setTimeout(r, 50));
    expect(saves()).toEqual([]);
    const filled = field("Time", card);
    filled.value = "10:30";
    filled.dispatchEvent(new Event("change", { bubbles: true }));
    expect(button("Save changes").disabled).toBe(false);
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]?.rules?.[0]?.spec.triggers[0]?.at?.time).toBe("10:30");
    expect(saves()[0]?.goal).toBe("Triage the inbox before noon.");
  });

  it("holds Create Bot while an interval is blank, saying why under it", async () => {
    await showDraft([STARTER]);
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Keep my open pull requests reviewed");
    const card = cards()[0] as HTMLElement;
    open(card);
    type(field("Every", card), "");
    expect(described(field("Every", card))).toContain("Enter 5 minutes or more");
    expect(button("Create Bot").disabled).toBe(true);
    button("Create Bot").click();
    await new Promise((r) => setTimeout(r, 50));
    expect(saves()).toEqual([]);
  });
});

describe("moving to another Bot's page", () => {
  /** Show Bot c-bot2's page over c-bot's open one, its first read held by `read`, or failing when null. */
  async function toOtherBot(read: ReturnType<typeof deferred> | null): Promise<void> {
    server.setup = setupOf("active", [rule("R9", named("Evening check"))], {
      name: "Release watch",
    });
    if (read === null) {
      server.failSetup = 2;
    } else {
      server.holdSetup = read;
    }
    const reads = server.setupReads;
    setSessions([session("c-bot", "active"), session("c-bot2", "active"), session("c-other")]);
    openBotAdvanced("c-bot2");
    setPainted("c-bot2");
    await vi.waitFor(() => {
      expect(server.setupReads).toBeGreaterThan(reads);
      expect(page().getAttribute("aria-busy")).toBe("true");
    });
  }

  it("clears the last Bot's cards and disables its form until the next Bot's first read lands", async () => {
    await openBotPage([rule("R1", named("Morning check"))]);
    open(cardNamed("Morning check"));
    const read = deferred();
    await toOtherBot(read);
    expect(cards()).toEqual([]);
    expect(buttons(page(), "Run now")).toEqual([]);
    const goal = field<HTMLTextAreaElement>("Goal");
    expect(goal.value).toBe("");
    expect(goal.disabled).toBe(true);
    read.resolve();
    await vi.waitFor(() => {
      expect(cards().map((c) => c.getAttribute("aria-label"))).toEqual(["Evening check"]);
      expect(page().getAttribute("aria-busy")).toBe("false");
    });
    expect(field<HTMLTextAreaElement>("Goal").disabled).toBe(false);
  });

  it("runs nothing for a Run now pressed on the last Bot's card once the next Bot's read failed", async () => {
    await openBotPage([rule("R1", named("Morning check"))]);
    const card = cardNamed("Morning check");
    open(card);
    const stale = button("Run now", card);
    await toOtherBot(null);
    await vi.waitFor(() => {
      expect(buttons(page(), "Retry")).toHaveLength(1);
    });
    expect(cards()).toEqual([]);
    stale.click();
    await new Promise((r) => setTimeout(r, 50));
    expect(commands("bot_rule_run_now")).toEqual([]);
  });
});

// ---- the prompt card ----------------------------------------------------------------------------

describe("the Prompt card", () => {
  it("counts bytes from 7 KiB of the 8 KiB cap", async () => {
    await openBotPage([rule("R1", checkIn())]);
    const card = cards()[0] as HTMLElement;
    open(card);
    const prompt = field<HTMLTextAreaElement>("Prompt", card);
    type(prompt, "a".repeat(7167));
    expect(visible(card.querySelector(".bot-rule-bytes"))).toBe(false);
    type(prompt, `${"a".repeat(7166)}é`);
    expect(card.querySelector(".bot-rule-bytes")?.textContent.trim()).toBe("7,168 of 8,192 bytes");
  });

  it("refuses a context mention beside the field on blur", async () => {
    await openBotPage([rule("R1", checkIn())]);
    const card = cards()[0] as HTMLElement;
    open(card);
    const prompt = field<HTMLTextAreaElement>("Prompt", card);
    type(prompt, "Read #[[file:README.md]] and act");
    expect(prompt.getAttribute("aria-invalid")).not.toBe("true");
    blur(prompt);
    expect(described(prompt)).toContain(
      "Context mentions are not supported in rule prompts; name the file in words",
    );
    expect(prompt.getAttribute("aria-invalid")).toBe("true");
  });

  it("asks for a prompt and a name on blur and on Save, sending nothing", async () => {
    await openBotPage([rule("R1", checkIn())]);
    const card = cards()[0] as HTMLElement;
    open(card);
    type(field<HTMLTextAreaElement>("Prompt", card), "");
    blur(field("Prompt", card));
    expect(described(field("Prompt", card))).toContain("Write what the Bot should do");
    type(field("Name", card), " ");
    button("Save changes").click();
    expect(described(field("Name", card))).toContain("Give the rule a name");
    expect(saves()).toEqual([]);
  });

  it("asks for an interval of 7 days or less on Save, sending nothing", async () => {
    await openBotPage([rule("R1", checkIn())]);
    const card = cards()[0] as HTMLElement;
    open(card);
    pick(field<HTMLSelectElement>("Unit", card), "days");
    type(field("Every", card), "8");
    button("Save changes").click();
    expect(described(field("Every", card))).toContain("Enter 7 days or less");
    expect(saves()).toEqual([]);
  });
});

// ---- Run now and Test this rule -----------------------------------------------------------------

describe("Run now on a card", () => {
  it("runs the saved rule and toasts its answer", async () => {
    await openBotPage([rule("R1", checkIn())]);
    const card = cards()[0] as HTMLElement;
    open(card);
    server.runNow = { outcome: "skipped", reason: "this Bot is not working" };
    button("Run now", card).click();
    await vi.waitFor(() => {
      const told = [...vi.mocked(toastInfo).mock.calls, ...vi.mocked(toastSuccess).mock.calls].map(
        (c) => c[0],
      );
      expect(told).toContain("Skipped: this Bot is not working");
    });
    expect(commands("bot_rule_run_now")[0]?.payload).toMatchObject({ rule_id: "R1" });
    expect(unsaved()).toBe("");
  });

  it("is disabled on a card with unsaved changes, saying why", async () => {
    await openBotPage([rule("R1", checkIn())]);
    const card = cards()[0] as HTMLElement;
    open(card);
    type(field<HTMLTextAreaElement>("Prompt", card), "Something else.");
    const run = button("Run now", card);
    expect(run.disabled).toBe(true);
    expect(run.dataset["tooltip"]).toBe("Save changes first: Run now runs the saved rule");
  });

  it("is disabled on a draft, saying why", async () => {
    await showDraft();
    await followAdvanced();
    const card = cards()[0] as HTMLElement;
    open(card);
    const run = button("Run now", card);
    expect(run.disabled).toBe(true);
    expect(run.dataset["tooltip"]).toBe("Start the Bot first");
  });
});

describe("Test this rule", () => {
  async function openTest(rules: Rule[] = [rule("R1", NESTED)]): Promise<HTMLElement> {
    await openBotPage(rules);
    const card = cards()[0] as HTMLElement;
    open(card);
    button("Test this rule", card).click();
    const panel = card.querySelector(".bot-rule-test") as HTMLElement;
    expect(visible(panel)).toBe(true);
    return panel;
  }

  it("offers a sample event, and the rule's things that happen to pick from", async () => {
    const panel = await openTest();
    const radios = [...panel.querySelectorAll<HTMLInputElement>("input[type='radio']")];
    expect(radios.map((r) => r.labels?.[0]?.textContent.trim())).toEqual(["A sample event"]);
    expect(radios[0]?.checked).toBe(true);
    const which = field<HTMLSelectElement>("What happened", panel);
    expect([...which.options].map((o) => o.value)).toEqual(["T1", "T2"]);
  });

  it("offers the last real event when the saved rule has one", async () => {
    const withLast: Rule = {
      ...rule("R1", NESTED),
      status: { triggers: { T1: { armed_at: 1, last_event: { at: 1 }, last_at: Date.now() } } },
    };
    const panel = await openTest([withLast]);
    const labels = [...panel.querySelectorAll<HTMLInputElement>("input[type='radio']")].map((r) =>
      r.labels?.[0]?.textContent.trim(),
    );
    expect(labels[0]).toMatch(/^The last real event/);
    expect(labels[1]).toBe("A sample event");
  });

  it("dry-runs the card as it is on screen, with the catalogue's sample", async () => {
    const panel = await openTest();
    const card = cards()[0] as HTMLElement;
    type(field<HTMLTextAreaElement>("Prompt", card), "Draft them now.");
    server.testAnswer = {
      outcome: "fire",
      text: "A rule fired.\n\nDraft them now.",
      leaves: [],
      wait: {},
    };
    button("Run test", panel).click();
    await vi.waitFor(() => {
      expect(server.tests).toHaveLength(1);
    });
    const [sent] = server.tests;
    expect(sent?.spec).toEqual({ ...NESTED, prompt: "Draft them now." });
    expect(sent?.trigger_id).toBe("T1");
    expect(sent?.sample).toEqual(CATALOG.kinds.find((k) => k.kind === "at")?.sample);
    expect(sent?.use_last).toBeUndefined();
    expect(saves()).toEqual([]);
    expect(unsaved()).toBe("1 unsaved change");
  });

  it("draws a fire as the outcome, each state's value in words, and the exact text in the well", async () => {
    const panel = await openTest();
    server.testAnswer = {
      outcome: "fire",
      text: "A rule fired.\n\nDraft release notes.",
      leaves: [
        { path: "condition.children[0].children[1].children[0]", value: "true" },
        { path: "condition.children[0].children[1].children[1]", value: "unknown" },
      ],
      wait: { reason: "bot_busy" },
    };
    button("Run test", panel).click();
    await vi.waitFor(() => {
      expect(panel.querySelector(".bot-rule-test-outcome")?.textContent.trim()).toBe(
        "Would send the prompt",
      );
    });
    const results = [...panel.querySelectorAll(".bot-rule-test-leaf")].map((r) =>
      r.textContent.replace(/\s+/g, " ").trim(),
    );
    expect(results).toEqual([
      "This Bot is not working: true",
      "This Bot is waiting on you: unknown",
    ]);
    expect(panel.textContent).toContain(
      "The Bot is working now; the prompt would wait until its turn ends",
    );
    expect(panel.querySelector("pre.bot-rule-test-text")?.textContent).toBe(
      "A rule fired.\n\nDraft release notes.",
    );
    await vi.waitFor(() => {
      expect(announced()).toContain("Would send the prompt");
    });
  });

  it("draws a skip with its reason", async () => {
    const panel = await openTest();
    server.testAnswer = {
      outcome: "skip",
      reason: "this Bot is working",
      text: "",
      leaves: [],
      wait: {},
    };
    button("Run test", panel).click();
    await vi.waitFor(() => {
      expect(panel.querySelector(".bot-rule-test-outcome")?.textContent.trim()).toBe(
        "Would skip: this Bot is working",
      );
    });
  });

  it("says when to try again past the rate", async () => {
    const panel = await openTest();
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date(2026, 10, 15, 14, 5, 10));
    server.testAnswer = {
      status: 429,
      body: { error: "Too many tests in a minute.", retry_after_ms: 50_000 },
    };
    button("Run test", panel).click();
    await vi.waitFor(() => {
      expect(panel.textContent).toContain("Too many tests in a minute. Try again at 14:06.");
    });
  });

  it("dry-runs a new rule under the rule and trigger ids its save then sends", async () => {
    await openBotPage([]);
    button("Add rule").click();
    const card = cards()[0] as HTMLElement;
    type(field("Name", card), "Nightly digest");
    type(field<HTMLTextAreaElement>("Prompt", card), "Write the digest.");
    button("Add", rootEnd(card)).click();
    chooseMenuItem("Something is true");
    button("Test this rule", card).click();
    button("Run test", card.querySelector(".bot-rule-test") as HTMLElement).click();
    await vi.waitFor(() => {
      expect(server.tests).toHaveLength(1);
    });
    const [tested] = server.tests;
    expect(tested?.rule_id).toMatch(RULE_ID);
    const ids = tested?.spec.triggers.map((t) => t.id) ?? [];
    expect(ids).toHaveLength(1);
    expect(ids[0]).toMatch(TRIGGER_ID);
    expect(tested?.trigger_id).toBe(ids[0]);
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    const [sent] = saves()[0]?.rules ?? [];
    expect(sent?.rule_id).toBe(tested?.rule_id);
    expect(sent?.spec.triggers.map((t) => t.id)).toEqual(ids);
  });

  it("hides a result once the rule it ran on is edited, and shows it again when the edit is undone", async () => {
    const panel = await openTest();
    const card = cards()[0] as HTMLElement;
    button("Run test", panel).click();
    const outcome = (): string =>
      visible(panel.querySelector(".bot-rule-test-outcome"))
        ? (panel.querySelector(".bot-rule-test-outcome")?.textContent.trim() ?? "")
        : "";
    await vi.waitFor(() => {
      expect(outcome()).toBe("Would send the prompt");
    });
    const op = (): HTMLSelectElement =>
      [...card.querySelectorAll<HTMLSelectElement>(".rule-flow-state select")].find(
        (sel) => sel.labels?.[0]?.textContent.trim() === "Operator",
      ) as HTMLSelectElement;
    const was = op().value;
    pick(op(), was === "not" ? "is" : "not");
    expect(outcome()).toBe("");
    pick(op(), was);
    expect(outcome()).toBe("Would send the prompt");
  });

  it("drops a reply for a rule edited while its test was out", async () => {
    const panel = await openTest();
    const card = cards()[0] as HTMLElement;
    const held = deferred();
    server.holdTest = held;
    button("Run test", panel).click();
    await vi.waitFor(() => {
      expect(server.tests).toHaveLength(1);
    });
    type(field<HTMLTextAreaElement>("Prompt", card), "Draft them now.");
    held.resolve();
    await new Promise((r) => setTimeout(r, 50));
    expect(panel.querySelector(".bot-rule-test-outcome")).toBeNull();
    expect(announced()).not.toContain("Would send the prompt");
  });
});

// ---- the server's refusals ----------------------------------------------------------------------

describe("a refused save", () => {
  const refuse = (fields: { field: string; error: string }[]) => {
    server.refusals.push({
      ok: false,
      status: 400,
      reason: "bot_invalid",
      error: "this Bot's setup has errors",
      body: { error: "this Bot's setup has errors", reason: "bot_invalid", fields },
    });
  };

  it("puts one error under its field, opening its card and focusing the field", async () => {
    await openBotPage(three());
    type(field<HTMLTextAreaElement>("Goal"), "Changed.");
    refuse([{ field: "rules[1].prompt", error: "Use at most 8 KiB" }]);
    button("Save changes").click();
    const card = cardNamed("Weekly fallback");
    await vi.waitFor(() => {
      expect(head(card).getAttribute("aria-expanded")).toBe("true");
      expect(described(field("Prompt", card))).toContain("Use at most 8 KiB");
    });
    expect(field("Prompt", card).getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(field("Prompt", card));
    expect(unsaved()).toBe("1 unsaved change");
  });

  it("lists two or more errors in a focused summary at the top of the page, each linking its field", async () => {
    await openBotPage(three());
    type(field<HTMLTextAreaElement>("Goal"), "Changed.");
    refuse([
      { field: "rules[0].name", error: "Use at most 80 characters" },
      { field: "rules[2].triggers[0].every.minutes", error: "Use 5 min to 31 days" },
    ]);
    button("Save changes").click();
    const summary = (): HTMLElement | null => page().querySelector(".bot-adv-errors");
    await vi.waitFor(() => {
      expect(summary()?.textContent).toContain("2 settings need a fix before they save");
    });
    expect(document.activeElement).toBe(summary());
    const links = [...(summary() as HTMLElement).querySelectorAll("a")];
    expect(links.map((a) => a.textContent.trim())).toEqual([
      "Use at most 80 characters",
      "Use 5 min to 31 days",
    ]);
    expect(described(field("Name", cardNamed("Morning check")))).toContain(
      "Use at most 80 characters",
    );
    const evening = cardNamed("Evening check");
    expect(described(field("Every", evening))).toContain("Use 5 min to 31 days");
    (links[1] as HTMLAnchorElement).click();
    expect(document.activeElement).toBe(field("Every", evening));
  });
});

// ---- a refetch ----------------------------------------------------------------------------------

describe("while the page is open", () => {
  it("repaints each status line from the refetch a moved rules_version brings", async () => {
    await openBotPage([rule("R1", checkIn())]);
    const at = new Date().setHours(14, 2, 0, 0);
    server.setup = {
      ...server.setup,
      bot: {
        ...(server.setup.bot as NonNullable<typeof server.setup.bot>),
        rules: [
          {
            ...rule("R1", checkIn()),
            status: {
              last_skip: {
                trigger: "T1",
                event_id: "e1",
                summary: "",
                reason: "this Bot is working",
                at,
              },
            },
          },
        ],
      },
    };
    const moved = session("c-bot", "active");
    setSessions([
      {
        ...moved,
        bot: { state: "active", idle_minutes: 0, rules: 1, rules_version: 2, spec_version: 0 },
      },
      session("c-other"),
    ]);
    await vi.waitFor(() => {
      expect(cards()[0]?.querySelector(".bot-rule-status")?.textContent).toContain(
        "Skipped 14:02: this Bot is working",
      );
    });
    expect(unsaved()).toBe("");
    expect(buttons(page(), "Reload")).toEqual([]);
  });
});
