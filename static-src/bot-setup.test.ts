// The simple setup: a draft's whole view, centred like the empty chat, and a cover a started Bot's
// pill opens over its transcript. Real store, actions, stylesheet and authored markup; the transport, the network
// seam and the confirm dialog are faked, and the fake server checks every save's base_version as the real one does.
import { describe, it, expect, vi, beforeAll, afterAll, beforeEach, afterEach } from "vitest";
import { userEvent } from "vitest/browser";
import type * as Confirm from "./confirm.js";
import type { Confirmation } from "./confirm.js";
import type * as RuleSimple from "./rule-simple.js";
import type { StartingPoint } from "./rule-simple.js";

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
vi.mock("./tabs.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  closeTab: vi.fn(async () => undefined),
  tabIdFor: vi.fn(() => ""),
}));
vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Confirm>()),
  confirm: mockConfirm,
}));
/** Starting points offered beside the shipped ones, so the screen's two-point form can be drawn. */
const offeredToo = vi.hoisted(() => ({ points: [] as StartingPoint[] }));
vi.mock("./rule-simple.js", async (importOriginal) => {
  const real = await importOriginal<typeof RuleSimple>();
  return {
    ...real,
    startingPointsFor: (c: Parameters<typeof real.startingPointsFor>[0]) => [
      ...real.startingPointsFor(c),
      ...offeredToo.points,
    ],
  };
});

import { error as toastError, info as toastInfo, success as toastSuccess } from "./toast.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { createBot } from "./actions/bots.js";
import { initNewBotControl } from "./new-chat-control.js";
import { _resetBotSetupForTest, closeBotSetup, initBotSetup, openBotSetup } from "./bot-setup.js";
import { confirmBusyClose } from "./close-busy.js";
import { CHECK_IN } from "./rule-simple.js";
import { ruleSummary } from "./rule-summary.js";
import { setPainted, setSessions } from "./store.js";
import { closeTab, tabIdFor } from "./tabs.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { CATALOG } from "./__test-helpers__/rule-phrases.js";
import {
  restoreBrowserLanguages,
  setBrowserLanguages,
} from "./__test-helpers__/browser-languages.js";
import { useSteppableClock, waitForOnClock } from "./__test-helpers__/fake-clock.js";
import type { BotSetup, Rule } from "./wire/types.gen.js";
import {
  CHECK_IN_PROMPT,
  NESTED,
  STARTER,
  checkIn,
  commands,
  deferred,
  every,
  installServer,
  mockSend,
  mountChatView,
  movedSession,
  resetServer,
  rule,
  saveKeys,
  saves,
  server,
  session,
  setupOf,
  writeBeside,
} from "./__test-helpers__/bot-server.js";
import { unsavedOwners } from "./unsaved.js";
import { pickWith } from "./__test-helpers__/bot-page.js";

// ---- the page -----------------------------------------------------------------------------------

let style: HTMLStyleElement;
let shell: HTMLElement;

const screen = (): HTMLElement => document.getElementById("bot-setup") as HTMLElement;
const shown = (): boolean => !screen().classList.contains("hidden") && !screen().hidden;
const goal = (): HTMLTextAreaElement => screen().querySelector("textarea") as HTMLTextAreaElement;
const options = (): HTMLElement[] => [...screen().querySelectorAll<HTMLElement>("[role='option']")];
/** The one starting point, drawn as a plain button while it is the only one and no rule is set. */
const startCard = (): HTMLButtonElement | null =>
  screen().querySelector<HTMLButtonElement>("button.bot-setup-start");
const choice = (): HTMLSelectElement | null => screen().querySelector(".bot-setup-choice select");
const summary = (): HTMLElement | null => screen().querySelector("[aria-live='polite']");
const status = (): HTMLElement => screen().querySelector(".bot-setup-status") as HTMLElement;

/** Shown as the stylesheet draws it; an <option> has no box of its own, so its select's stands for it. */
function visible(el: Element | null): el is HTMLElement {
  const box = el instanceof HTMLOptionElement ? el.closest("select") : el;
  return box?.checkVisibility() === true;
}

function buttons(name: string): HTMLButtonElement[] {
  return [...screen().querySelectorAll<HTMLButtonElement>("button")].filter(
    (b) => visible(b) && (b.getAttribute("aria-label") ?? b.textContent.trim()) === name,
  );
}

const button = (name: string): HTMLButtonElement | undefined => buttons(name)[0];

/** The ids `el` names in `attr`, resolved to their elements' text. */
function described(el: Element, attr = "aria-describedby"): string[] {
  return (el.getAttribute(attr) ?? "")
    .split(/\s+/)
    .filter((id) => id !== "")
    .map((id) => document.getElementById(id))
    .filter(visible)
    .map((e) => e.textContent.trim());
}

function typeGoal(text: string): void {
  const box = goal();
  box.value = text;
  box.dispatchEvent(new Event("input", { bubbles: true }));
}

function pickChoice(value: string, select: HTMLSelectElement | null = choice()): void {
  if (select === null) {
    throw new Error("no choice select");
  }
  select.value = value;
  select.dispatchEvent(new Event("change", { bubbles: true }));
}

const norm = (s: string): string => s.replace(/\s+/g, " ").trim();

/** An element whose content is text only, `<bdi>` runs and glyphs included, reads as one string. */
function textOnly(el: Element): boolean {
  return [...el.children].every((c) => c.tagName === "BDI" || c instanceof SVGElement);
}

/** Every name and text the screen draws: text runs, placeholders, accessible names and tooltips, hidden parts
 *  excluded. `skip` drops an element and what it holds. */
function labels(root: Element = screen(), skip: (el: Element) => boolean = () => false): string[] {
  const out = new Set<string>();
  const walk = (el: Element): void => {
    if (!visible(el) || skip(el) || el instanceof SVGElement) {
      return;
    }
    for (const attr of ["aria-label", "placeholder", "data-tooltip", "title"]) {
      const v = el.getAttribute(attr);
      if (v !== null && norm(v) !== "") {
        out.add(norm(v));
      }
    }
    if (textOnly(el)) {
      const t = norm(el.textContent);
      if (t !== "" && !(el instanceof HTMLTextAreaElement)) {
        out.add(t);
      }
      return;
    }
    for (const n of el.childNodes) {
      if (n.nodeType === Node.TEXT_NODE) {
        const t = norm(n.textContent ?? "");
        if (t !== "") {
          out.add(t);
        }
      } else if (n instanceof Element) {
        walk(n);
      }
    }
  };
  walk(root);
  return [...out].sort();
}

/** The screen's own words: everything but the Bot's name and the listed rules' summary and status lines. */
const chrome = (): string[] =>
  labels(screen(), (el) =>
    ["bot-setup-name", "bot-setup-rule-say", "bot-setup-rule-status"].some((c) =>
      el.classList.contains(c),
    ),
  );

const BANNED = /\b(trigger|condition|hold|event|event_id)\b/i;

const RHYTHMS = [
  "Every hour",
  "Every 2 hours",
  "Every 6 hours",
  "Every morning at 09:00",
  "Every Monday at 09:00",
];
const DESC = "Say what it should do and how often it checks in. You can change anything later.";
const PLACEHOLDER = "For example: keep my open pull requests reviewed and tell me what needs me";
const ADVANCED = ["Advanced setup", "More ways to act, limits, memory, model and approvals"];
const IMPORT = ["Import a Bot file…", "Start from a file exported from marotte"];
const OFF = "This is turned off, so it will not run. Turn it on in Advanced setup.";
const NO_RULES = "This Bot acts only when you or its workflows wake it.";
const AGAIN = "Changed on another device again.";
/** The conflict line naming the one simple rule. */
const RULE_CONFLICT = "Also changed on another device: rule “Check in on the goal”.";
const UNREAD = "Could not read this Bot.";
const UNSAVED = "Could not save this Bot.";
/** The chat view's words outside a draft's screen: the composer's box, named and hinted as index.html authors it
 *  (prompt-input.ts, which writes the draft's hint, is not mounted here), and Send. */
const AROUND_DRAFT = ["Message", "Message Kiro…", "Send"];

async function showDraft(rules: Rule[] = [STARTER]): Promise<void> {
  server.setup = setupOf("draft", rules);
  setSessions([session("c-draft", "draft"), session("c-other")]);
  setPainted("c-draft");
  await vi.waitFor(() => {
    expect(choice()).not.toBeNull();
  });
}

async function showBot(rules: Rule[], over: Partial<BotSetup> = {}): Promise<void> {
  server.setup = setupOf("active", rules, over);
  setSessions([session("c-bot", "active"), session("c-other")]);
  setPainted("c-bot");
  openBotSetup("c-bot");
  await vi.waitFor(() => {
    expect(button("Back to chat")).toBeDefined();
    expect(goal().value).toBe(server.setup.bot?.goal);
  });
}

beforeAll(() => {
  style = mountAppCSS();
  shell = mountChatView();
  initBotSetup();
});

afterAll(() => {
  shell.remove();
  style.remove();
});

beforeEach(() => {
  setBrowserLanguages(["en-GB"]);
  resetActionFramework();
  vi.clearAllMocks();
  mockConfirm.mockResolvedValue(false);
  resetServer();
  installServer();
});

afterEach(() => {
  vi.useRealTimers();
  closeBotSetup();
  setPainted("");
  setSessions([]);
  _resetBotSetupForTest();
  offeredToo.points = [];
  vi.mocked(tabIdFor).mockImplementation(() => "");
  restoreBrowserLanguages();
});

// ---- a draft ------------------------------------------------------------------------------------

describe("a draft's simple setup", () => {
  it("is the draft's view: shown in #messages-wrap's place, with the empty chat's mark off", async () => {
    await showDraft();
    expect(shown()).toBe(true);
    expect(screen().parentElement?.id).toBe("messages-wrap-outer");
    expect(document.getElementById("empty-chat-logo")?.classList.contains("hidden")).toBe(true);
  });

  it("is named by its heading and holds no fieldset, section heading or save bar", async () => {
    await showDraft();
    expect(screen().getAttribute("role")).toBe("region");
    expect(described(screen(), "aria-labelledby")).toEqual(["New Bot"]);
    expect(screen().querySelector("fieldset, h1, h2, h3, h4, h5, h6, [role='heading']")).toBeNull();
    expect(screen().querySelector(".save-bar, .settings-save, [class*='save-bar']")).toBeNull();
  });

  it("reads top to bottom: heading, description, goal box, the one choice, the summary, Create Bot, Advanced setup", async () => {
    await showDraft();
    const order = [
      screen().querySelector(".bot-setup-name"),
      [...screen().querySelectorAll("p")].find((p) => p.textContent.trim() === DESC),
      goal(),
      choice(),
      summary(),
      button("Create Bot"),
      screen().querySelector("a.bot-setup-advanced"),
    ];
    expect(order.every((el) => el !== null && el !== undefined)).toBe(true);
    for (let i = 1; i < order.length; i++) {
      const before = order[i - 1] as Element;
      const after = order[i] as Element;
      expect(before.compareDocumentPosition(after) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
  });

  it("puts focus in the goal box on show", async () => {
    await showDraft();
    expect(document.activeElement).toBe(goal());
    expect(goal().labels?.[0]?.textContent.trim()).toBe("What should this Bot do?");
    expect(goal().placeholder).toBe(PLACEHOLDER);
  });

  it("draws no picker while check-ins are the one way to act: the check-in's choice and its sentence stand alone", async () => {
    await showDraft();
    expect(screen().querySelector("[role='listbox'], [role='option']")).toBeNull();
    expect(startCard()).toBeNull();
    expect(labels()).not.toContain("Pick when it acts:");
    const row = screen().querySelector(".bot-setup-choice") as HTMLElement;
    expect(row.querySelector("label")?.textContent.trim()).toBe("Check in");
    expect(row.nextElementSibling).toBe(summary());
  });

  it("offers the check-in's five rhythms under its label, Every 2 hours chosen, and says what it does", async () => {
    await showDraft();
    const select = choice() as HTMLSelectElement;
    expect(select.labels?.[0]?.textContent.trim()).toMatch(/^Check in/);
    expect([...select.options].map((o) => o.text)).toEqual(RHYTHMS);
    expect(select.selectedOptions[0]?.text).toBe("Every 2 hours");
    expect(summary()?.textContent).toBe("Checks in every 2 hours, after its last reply.");
  });

  it("follows each choice in the summary line", async () => {
    await showDraft();
    pickChoice("monday-0900");
    expect(summary()?.textContent).toBe("Checks in every Monday at 09:00.");
    pickChoice("every-60");
    expect(summary()?.textContent).toBe("Checks in every hour, after its last reply.");
  });

  it("links Advanced setup to the Bot's own page", async () => {
    await showDraft();
    const link = screen().querySelector<HTMLAnchorElement>("a.bot-setup-advanced");
    expect(link?.textContent.trim()).toBe("Advanced setup");
    expect(new URL(link?.href ?? "", location.href).pathname).toBe("/chat/c-draft/bot");
  });

  it("draws no Run now, Back to chat, Cancel, Discard or Delete", async () => {
    await showDraft();
    for (const name of ["Run now", "Back to chat", "Cancel", "Discard", "Delete"]) {
      expect(buttons(name), name).toEqual([]);
    }
  });

  it("keeps Create Bot disabled, with its hint, until the goal holds more than spaces", async () => {
    await showDraft();
    const create = button("Create Bot") as HTMLButtonElement;
    expect(create.disabled).toBe(true);
    expect(described(create)).toContain("Say what it should do");
    typeGoal("   \n ");
    expect(create.disabled).toBe(true);
    typeGoal("Watch the queue");
    expect(create.disabled).toBe(false);
    expect(described(create)).not.toContain("Say what it should do");
    expect(labels()).not.toContain("Say what it should do");
  });

  it("holds a page reload while the draft holds typed text, which lives only on this page", async () => {
    await showDraft();
    expect(unsavedOwners()).not.toContain("a Bot's setup");
    typeGoal("Watch the queue");
    expect(unsavedOwners()).toContain("a Bot's setup");
    typeGoal("  ");
    expect(unsavedOwners()).not.toContain("a Bot's setup");
  });

  it("keeps what was typed when the user leaves the draft and comes back", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    pickChoice("every-360");
    setPainted("c-other");
    expect(shown()).toBe(false);
    setPainted("c-draft");
    await vi.waitFor(() => {
      expect(goal().value).toBe("Watch the queue");
    });
    expect(choice()?.value).toBe("every-360");
  });

  it("names no trigger, condition, hold or event anywhere in its own words", async () => {
    await showDraft();
    expect(chrome().filter((w) => BANNED.test(w))).toEqual([]);
    typeGoal("Watch the queue");
    expect(chrome().filter((w) => BANNED.test(w))).toEqual([]);
  });

  it("asks to pick when it acts, in a frame, once a second starting point is offered", async () => {
    offeredToo.points = [
      { ...CHECK_IN, id: "second", name: "Second way", help: "Acts another way" },
    ];
    await showDraft();
    expect(labels()).toContain(
      "Say what it should do. Pick when it acts. You can change anything later.",
    );
    expect(labels()).not.toContain(DESC);
    expect(labels()).toContain("Pick when it acts:");
    expect(options().map((o) => o.querySelector(".bot-setup-start-name")?.textContent)).toEqual([
      "Check in regularly",
      "Second way",
    ]);
  });

  it("says exactly the words a draft's setup lists", async () => {
    await showDraft();
    expect(labels()).toEqual(
      [
        "New Bot",
        DESC,
        "What should this Bot do?",
        PLACEHOLDER,
        "Check in",
        ...RHYTHMS,
        "Checks in every 2 hours, after its last reply.",
        "Create Bot",
        "Say what it should do",
        ...ADVANCED,
        ...IMPORT,
      ].sort(),
    );
  });
});

describe("the chat view around a draft", () => {
  /** What the chat view shows outside the setup screen, as the stylesheet draws it. */
  const around = (): string[] =>
    labels(
      document.getElementById("chat-view") as HTMLElement,
      (el) => el.id === "bot-setup" || !el.checkVisibility(),
    );

  it("leaves the composer only its box and Send: no model, approval, context or Chat options control", async () => {
    await showDraft();
    expect(around()).toEqual(AROUND_DRAFT);
    for (const id of [
      "context-indicator",
      "switch-model-btn",
      "profile-pill",
      "chat-options-btn",
    ]) {
      expect(document.getElementById(id)?.checkVisibility(), id).toBe(false);
    }
  });

  it("gives the composer its controls back in a started Bot's chat", async () => {
    await showDraft();
    server.setup = setupOf("active", [rule("R1", checkIn())]);
    setSessions([session("c-bot", "active"), session("c-other")]);
    setPainted("c-bot");
    await vi.waitFor(() => {
      expect(shown()).toBe(false);
    });
    for (const id of ["context-indicator", "switch-model-btn", "chat-options-btn"]) {
      expect(document.getElementById(id)?.checkVisibility(), id).toBe(true);
    }
  });

  it("takes the version a write beside it moved, so Create Bot is not refused", async () => {
    await showDraft();
    const reads = server.setupReads;
    const version = writeBeside({ model: "claude-haiku-4.5" });
    setSessions([movedSession("c-draft", "draft", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    await new Promise((r) => setTimeout(r, 50));
    typeGoal("Watch the queue");
    await vi.waitFor(() => {
      expect((button("Create Bot") as HTMLButtonElement).disabled).toBe(false);
    });
    (button("Create Bot") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]).toMatchObject({ base_version: version, model: "claude-haiku-4.5" });
    expect(await mockSend.mock.results.at(-1)?.value).toMatchObject({ ok: true });
  });
});

describe("Create Bot", () => {
  it("sends one bot_save that starts the Bot with the starter rule, memory on and the draft's model", async () => {
    await showDraft();
    typeGoal("Keep my open pull requests reviewed and tell me what needs me");
    (button("Create Bot") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(commands("bot_save")[0]?.chat_id).toBe("c-draft");
    expect(saves()[0]).toEqual({
      name: "Keep my open pull requests reviewed",
      goal: "Keep my open pull requests reviewed and tell me what needs me",
      steering: "",
      memory: true,
      model: "claude-sonnet-4.5",
      effort: "high",
      rules: [
        {
          rule_id: STARTER.id,
          spec: {
            name: "Check in on the goal",
            prompt: CHECK_IN_PROMPT,
            triggers: [
              {
                every: { anchor: "idle", minutes: 120 },
                id: STARTER.spec.triggers[0]?.id,
                kind: "every",
              },
            ],
            enabled: true,
          },
        },
      ],
      base_version: 3,
      start: true,
    });
  });

  it("writes the calendar rhythm it was given as an at rule", async () => {
    await showDraft();
    typeGoal("Morning digest");
    pickChoice("daily-0900");
    (button("Create Bot") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]?.rules?.[0]?.spec.triggers).toEqual([
      { at: { days: "daily", time: "09:00" }, id: STARTER.spec.triggers[0]?.id, kind: "at" },
    ]);
  });

  it.each([
    ["the goal's first line", "Watch the queue\nand nothing else", "Watch the queue", null],
    ["after leading blank lines", "\n\n  Watch the queue  \nmore", "Watch the queue", null],
    [
      "cut on a word at 40 characters, and a joining word left at the cut dropped",
      "Keep my open pull requests reviewed and tell me what needs me",
      "Keep my open pull requests reviewed",
      null,
    ],
    [
      "cut on a word at 40 characters",
      "Answer animap's weekly questions about mapping",
      "Answer animap's weekly questions about",
      null,
    ],
    ["a word longer than 40 characters cut at 40", "x".repeat(50), "x".repeat(40), null],
    [
      "the name its tab was given, over the goal",
      "Watch the queue",
      "Queue watcher",
      "Queue watcher",
    ],
  ])("names the Bot from %s", async (_case, typed, name, renamed) => {
    await showDraft();
    if (renamed !== null) {
      const reads = server.setupReads;
      const version = writeBeside({ name: renamed });
      setSessions([movedSession("c-draft", "draft", version), session("c-other")]);
      await vi.waitFor(() => {
        expect(server.setupReads).toBe(reads + 1);
      });
      await new Promise((r) => setTimeout(r, 50));
    }
    typeGoal(typed);
    (button("Create Bot") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]?.name).toBe(name);
    expect(saves()[0]?.goal).toBe(typed);
  });

  it("creates once for a press the browser replays", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    server.holdNext = deferred();
    const create = button("Create Bot") as HTMLButtonElement;
    create.click();
    create.click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(create.disabled).toBe(true);
    server.holdNext?.resolve();
  });

  it("shows a refused field's sentence beside the choice, and creates nothing", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    server.refusals.push({
      ok: false,
      status: 400,
      reason: "bot_invalid",
      error: "this Bot's setup has errors",
      body: {
        error: "this Bot's setup has errors",
        reason: "bot_invalid",
        fields: [
          {
            field: "rules[0].triggers[0].every.minutes",
            error: "Pick an interval of 5 minutes or more",
          },
        ],
      },
    });
    (button("Create Bot") as HTMLButtonElement).click();
    const select = choice() as HTMLSelectElement;
    await vi.waitFor(() => {
      expect(described(select)).toContain("Pick an interval of 5 minutes or more");
    });
    expect(select.getAttribute("aria-invalid")).toBe("true");
    expect(server.setup.bot?.started_at).toBeUndefined();
    expect(shown()).toBe(true);
    expect((button("Create Bot") as HTMLButtonElement).disabled).toBe(false);
  });

  it("shows a refused goal's sentence beside the goal box", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    server.refusals.push({
      ok: false,
      status: 400,
      reason: "bot_invalid",
      error: "this Bot's setup has errors",
      body: { fields: [{ field: "goal", error: "Shorten the goal to 8 KiB" }] },
    });
    (button("Create Bot") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(described(goal())).toContain("Shorten the goal to 8 KiB");
    });
    expect(goal().getAttribute("aria-invalid")).toBe("true");
  });

  it("shows a 503's line above Create Bot, with the goal kept", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    const line =
      "Could not reach GitHub to check cplieger/marotte. Nothing was created. Try again.";
    server.refusals.push({ ok: false, status: 503, error: line });
    const create = button("Create Bot") as HTMLButtonElement;
    create.click();
    await vi.waitFor(() => {
      expect(screen().querySelector(".bot-setup-notice")?.textContent.trim()).toBe(line);
    });
    const notice = screen().querySelector(".bot-setup-notice") as Element;
    expect(notice.compareDocumentPosition(create) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(goal().value).toBe("Watch the queue");
    expect(create.disabled).toBe(false);
  });

  it("leaves the screen once the server says the Bot runs", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    (button("Create Bot") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    setSessions([session("c-draft", "active"), session("c-other")]);
    await vi.waitFor(() => {
      expect(shown()).toBe(false);
    });
  });

  /** Create Bot from a draft, then open the started Bot's cover over its transcript, which the save's answer drew. */
  async function createThenOpen(): Promise<void> {
    await showDraft();
    typeGoal("Watch the queue");
    (button("Create Bot") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    await vi.waitFor(() => {
      expect(unsavedOwners()).toEqual([]);
    });
    const created = server.setup.bot?.spec_version ?? 0;
    setSessions([movedSession("c-draft", "active", created), session("c-other")]);
    await vi.waitFor(() => {
      expect(shown()).toBe(false);
    });
    const reads = server.setupReads;
    openBotSetup("c-draft");
    await vi.waitFor(() => {
      expect(goal().value).toBe("Watch the queue");
      expect(choice()).not.toBeNull();
    });
    expect(server.setupReads).toBe(reads);
  }

  it.each([
    ["a model pick in the composer", { model: "claude-haiku-4.5" }],
    ["Supervised switched on in the composer", { supervised: true }],
    ["a tab rename", { name: "Queue watcher" }],
  ])(
    "reads the Bot it created again after %s, so the next save is not refused",
    async (_case, over) => {
      await createThenOpen();
      const reads = server.setupReads;
      const version = writeBeside(over);
      setSessions([movedSession("c-draft", "active", version), session("c-other")]);
      await vi.waitFor(() => {
        expect(server.setupReads).toBe(reads + 1);
      });
      await new Promise((r) => setTimeout(r, 50));
      pickChoice("every-60");
      await vi.waitFor(() => {
        expect(status().textContent).toBe("Saved");
      });
      const { supervised: _supervised, ...sent } = over as Partial<BotSetup>;
      expect(saves()[1]).toMatchObject({ ...sent, base_version: version });
      expect(saves()).toHaveLength(2);
    },
  );

  it("keeps a goal typed during a read after Create Bot that another device's goal crosses, and asks which to keep", async () => {
    await createThenOpen();
    const read = deferred();
    server.holdSetup = read;
    const reads = server.setupReads;
    const version = writeBeside({
      bot: { goal: "Triage my inbox twice a day." } as BotSetup["bot"],
    });
    setSessions([movedSession("c-draft", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    goal().focus();
    typeGoal("Triage the inbox.");
    read.resolve();
    await new Promise((r) => setTimeout(r, 50));
    expect(goal().value).toBe("Triage the inbox.");
    goal().blur();
    await vi.waitFor(() => {
      expect(labels()).toContain("Also changed on another device: Goal.");
    });
    expect(goal().value).toBe("Triage the inbox.");
    expect(goal().getAttribute("aria-invalid")).toBe("true");
    await new Promise((r) => setTimeout(r, 50));
    expect(saves()).toHaveLength(1);
    (button("Keep mine") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()[1]).toMatchObject({ goal: "Triage the inbox.", base_version: version });
    expect(labels()).not.toContain("Also changed on another device: Goal.");
  });

  it("saves a goal typed while Create Bot was out to the Bot it started", async () => {
    await showDraft([STARTER]);
    typeGoal("Watch the queue");
    const reply = deferred();
    server.holdReply = reply;
    (button("Create Bot") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(server.setup.bot?.started_at).toBe(1);
    });
    goal().focus();
    typeGoal("Watch the queue and the inbox");
    goal().blur();
    reply.resolve();
    const created = server.setup.bot?.spec_version ?? 0;
    setSessions([movedSession("c-draft", "active", created), session("c-other")]);
    await vi.waitFor(
      () => {
        expect(server.setup.bot?.goal).toBe("Watch the queue and the inbox");
        expect(unsavedOwners()).toEqual([]);
      },
      { timeout: 3_000 },
    );
    expect(saves()[0]).toMatchObject({ goal: "Watch the queue", start: true });
  });

  it("closes a draft's tab when Create Bot finds the draft deleted", async () => {
    vi.mocked(tabIdFor).mockImplementation((kind, ref) =>
      kind === "chat" && ref === "c-draft" ? "t-draft" : "",
    );
    await showDraft();
    server.refusals.push({
      ok: false,
      status: 409,
      reason: "bot_not_found",
      error: "this Bot no longer exists",
    });
    typeGoal("Triage the inbox.");
    button("Create Bot")?.click();
    await vi.waitFor(() => {
      expect(vi.mocked(closeTab)).toHaveBeenCalledWith("t-draft");
    });
    expect(vi.mocked(toastError)).toHaveBeenCalledWith("This Bot was deleted");
    expect(saves()).toHaveLength(1);
  });
});

describe("the default path, counted", () => {
  it("runs a Bot from New Bot with one click and one field", async () => {
    server.setup = setupOf("draft", [STARTER]);
    setSessions([session("c-other")]);
    const nav = document.createElement("nav");
    const newBot = document.createElement("button");
    newBot.type = "button";
    newBot.id = "new-bot-probe";
    nav.appendChild(newBot);
    document.body.appendChild(nav);
    initNewBotControl(newBot, nav, async () => {
      const created = await createBot.dispatch({ opID: "op-1" });
      if (created !== null) {
        setSessions([session(created.chat.id, "draft"), session("c-other")]);
        setPainted(created.chat.id);
      }
    });
    try {
      await userEvent.click(newBot);
      await vi.waitFor(() => {
        expect(document.activeElement).toBe(goal());
      });
      let clicks = 0;
      const count = (): void => {
        clicks++;
      };
      document.addEventListener("click", count, { capture: true });
      try {
        await userEvent.keyboard("Keep my open pull requests reviewed");
        await userEvent.click(button("Create Bot") as HTMLButtonElement);
        await vi.waitFor(() => {
          expect(saves()).toHaveLength(1);
        });
      } finally {
        document.removeEventListener("click", count, { capture: true });
      }
      expect(clicks).toBe(1);
      expect(mockSend.mock.calls.map(([c]) => (c as { type: string }).type)).toEqual([
        "create_chat",
        "bot_save",
      ]);
      expect(commands("create_chat")[0]?.payload).toEqual({ op_id: "op-1", bot: true });
      expect(saves()[0]).toMatchObject({
        goal: "Keep my open pull requests reviewed",
        start: true,
      });
      await vi.waitFor(() => {
        expect(server.setup.bot?.started_at).toBeGreaterThan(0);
      });
      expect(server.setup.bot?.goal).toBe("Keep my open pull requests reviewed");
      expect(server.setup.bot?.rules?.map((r) => [r.id, r.spec])).toEqual([
        [STARTER.id, STARTER.spec],
      ]);
    } finally {
      nav.remove();
    }
  });
});

// ---- leaving a draft ----------------------------------------------------------------------------

describe("the tab's × on a draft", () => {
  const close = (): ReturnType<typeof confirmBusyClose> =>
    confirmBusyClose("New Bot", "c-draft", [{ ref: "c-draft", name: "New Bot" }]);

  it("closes an empty draft at once, with no dialog", async () => {
    await showDraft();
    expect(close().verdict).toBe(true);
    expect(mockConfirm).not.toHaveBeenCalled();
  });

  it("closes a draft holding only spaces at once", async () => {
    await showDraft();
    typeGoal("  \n");
    expect(close().verdict).toBe(true);
  });

  it("asks before it drops what was typed, and Keep editing leaves the draft open", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    const verdict = close().verdict;
    expect(mockConfirm).toHaveBeenCalledWith({
      title: "Discard this Bot?",
      body: "What you typed is lost.",
      confirmLabel: "Discard",
      cancelLabel: "Keep editing",
      variant: "destructive",
    });
    await expect(verdict).resolves.toBe(false);
    expect(shown()).toBe(true);
    expect(goal().value).toBe("Watch the queue");
  });

  it("lets the close go ahead on Discard", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    mockConfirm.mockResolvedValueOnce(true);
    await expect(close().verdict).resolves.toBe(true);
  });

  it("starts nothing on a Create Bot pressed after Discard, while the tab is still closing", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    mockConfirm.mockResolvedValueOnce(true);
    await expect(close().verdict).resolves.toBe(true);
    (button("Create Bot") as HTMLButtonElement).click();
    await new Promise((r) => setTimeout(r, 50));
    expect(saves()).toEqual([]);
  });

  it("asks nothing before closing a started Bot's idle tab", async () => {
    await showBot([rule("R1", checkIn())]);
    expect(
      confirmBusyClose("Inbox triage", "c-bot", [{ ref: "c-bot", name: "Inbox triage" }]).verdict,
    ).toBe(true);
    expect(mockConfirm).not.toHaveBeenCalled();
  });
});

// ---- a started Bot ------------------------------------------------------------------------------

describe("a started Bot's simple setup", () => {
  it("covers the transcript when opened, and Back to chat closes it", async () => {
    await showBot([rule("R1", checkIn())]);
    const wrap = document.getElementById("messages-wrap") as HTMLElement;
    expect(shown()).toBe(true);
    expect(wrap.inert).toBe(true);
    expect(screen().querySelector(".bot-setup-name")?.textContent.trim()).toBe("Inbox triage");
    (button("Back to chat") as HTMLButtonElement).click();
    expect(shown()).toBe(false);
    expect(wrap.inert).toBe(false);
  });

  it("closes on Escape", async () => {
    await showBot([rule("R1", checkIn())]);
    goal().focus();
    await userEvent.keyboard("{Escape}");
    expect(shown()).toBe(false);
  });

  it("stays closed over a started Bot until the pill opens it", () => {
    server.setup = setupOf("active", [rule("R1", checkIn())]);
    setSessions([session("c-bot", "active")]);
    setPainted("c-bot");
    expect(shown()).toBe(false);
  });

  it("draws no Create Bot, Cancel, Discard or Delete", async () => {
    await showBot([rule("R1", checkIn())]);
    for (const name of ["Create Bot", "Cancel", "Discard", "Delete"]) {
      expect(buttons(name), name).toEqual([]);
    }
  });

  it("shows one simple rule as its option and choice, with Run now under the summary line", async () => {
    await showBot([rule("R1", checkIn({}, every(360)))]);
    expect(options()).toEqual([]);
    expect(choice()?.value).toBe("every-360");
    expect(summary()?.textContent).toBe("Checks in every 6 hours, after its last reply.");
    const run = button("Run now") as HTMLButtonElement;
    expect(
      (summary()?.compareDocumentPosition(run) ?? 0) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("saves a choice at once with the whole rule list and base_version, keeping the rule's ids", async () => {
    await showBot([rule("R1", checkIn())]);
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]).toEqual({
      name: "Inbox triage",
      goal: "Triage my inbox chats each morning and tell me what needs me.",
      steering: "Answer in French.",
      memory: true,
      model: "claude-sonnet-4.5",
      effort: "high",
      rules: [{ rule_id: "R1", spec: checkIn({}, every(60)) }],
      base_version: 3,
    });
    await vi.waitFor(() => {
      expect(status().textContent.trim()).toBe("Saved");
    });
  });

  it("writes a renamed or switched-off rule's name and enabled back as read", async () => {
    await showBot([rule("R1", checkIn({ name: "Morning nudge", enabled: false }))]);
    pickChoice("monday-0900");
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]?.rules).toEqual([
      {
        rule_id: "R1",
        spec: checkIn(
          { name: "Morning nudge", enabled: false },
          { at: { days: "weekdays", time: "09:00", weekdays: [1] }, id: "T1", kind: "at" },
        ),
      },
    ]);
  });

  it("says a switched-off rule will not run, in the summary's place, and keeps Run now", async () => {
    await showBot([rule("R1", checkIn({ enabled: false }))]);
    expect(summary()?.textContent).toBe(OFF);
    expect(choice()?.value).toBe("every-120");
    (button("Run now") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(commands("bot_rule_run_now")).toHaveLength(1);
    });
  });

  it.each([
    [{ outcome: "fired", reason: undefined }, "Sent to the Bot"],
    [{ outcome: "queued", reason: undefined }, "Waiting: the Bot is working"],
    [{ outcome: "skipped", reason: "this Bot is not working" }, "Skipped: this Bot is not working"],
  ])("runs the rule now and toasts its answer (%o)", async (answer, toast) => {
    await showBot([rule("R1", checkIn())]);
    server.runNow = answer;
    (button("Run now") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      const told = [...vi.mocked(toastInfo).mock.calls, ...vi.mocked(toastSuccess).mock.calls].map(
        (c) => c[0],
      );
      expect(told).toContain(toast);
    });
    expect(commands("bot_rule_run_now")[0]).toMatchObject({
      chat_id: "c-bot",
      payload: { rule_id: "R1", op_id: "op-test" },
    });
  });

  it("saves the goal 1 second after the last keystroke", async () => {
    await showBot([rule("R1", checkIn())]);
    useSteppableClock();
    typeGoal("Triage my inbox");
    await vi.advanceTimersByTimeAsync(500);
    typeGoal("Triage my inbox chats");
    await vi.advanceTimersByTimeAsync(800);
    expect(saves()).toEqual([]);
    await waitForOnClock(() => {
      expect(saves()).toHaveLength(1);
    }, 1_000);
    expect(saves()[0]).toEqual({
      name: "Inbox triage",
      goal: "Triage my inbox chats",
      steering: "Answer in French.",
      memory: true,
      model: "claude-sonnet-4.5",
      effort: "high",
      base_version: 3,
    });
    await waitForOnClock(() => {
      expect(status().textContent.trim()).toBe("Saved");
    }, 1_000);
  });

  it("holds a page reload from the first keystroke until the goal's save lands", async () => {
    await showBot([rule("R1", checkIn())]);
    expect(unsavedOwners()).not.toContain("a Bot's setup");
    typeGoal("Triage my inbox chats");
    expect(unsavedOwners()).toContain("a Bot's setup");
    goal().blur();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
      expect(unsavedOwners()).not.toContain("a Bot's setup");
    });
  });

  it("saves the goal on blur without waiting", async () => {
    await showBot([rule("R1", checkIn())]);
    useSteppableClock();
    goal().focus();
    typeGoal("Triage my inbox chats");
    goal().blur();
    await waitForOnClock(() => {
      expect(saves()).toHaveLength(1);
    }, 200);
    await vi.advanceTimersByTimeAsync(1_500);
    expect(saves()).toHaveLength(1);
  });

  it("sends one save after another, each on the version the last answered, and earns no 409", async () => {
    await showBot([rule("R1", checkIn())]);
    useSteppableClock();
    const first = deferred();
    server.holdNext = first;
    typeGoal("First goal");
    await waitForOnClock(() => {
      expect(saves()).toHaveLength(1);
    }, 1_500);
    typeGoal("Second goal");
    await vi.advanceTimersByTimeAsync(1_500);
    expect(saves(), "the second waits for the first's answer").toHaveLength(1);
    first.resolve();
    await waitForOnClock(() => {
      expect(saves()).toHaveLength(2);
    }, 1_000);
    expect(saves().map((s) => [s.goal, s.base_version])).toEqual([
      ["First goal", 3],
      ["Second goal", 4],
    ]);
    await waitForOnClock(() => {
      expect(status().textContent.trim()).toBe("Saved");
    }, 1_000);
    expect(screen().textContent).not.toContain("changed on another device");
  });

  it("folds edits made while a save is in flight into the next one", async () => {
    await showBot([rule("R1", checkIn())]);
    const first = deferred();
    server.holdNext = first;
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    pickChoice("every-360");
    pickChoice("monday-0900");
    first.resolve();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(2);
    });
    expect(saves()[1]?.rules?.[0]?.spec.triggers[0]).toEqual({
      at: { days: "weekdays", time: "09:00", weekdays: [1] },
      id: "T1",
      kind: "at",
    });
    expect(saves()[1]?.base_version).toBe(4);
  });

  it("sends the second pick made while the first one's save lost its answer", async () => {
    await showBot([rule("R1", checkIn())]);
    server.dropReplies = 99;
    pickChoice("every-60");
    pickChoice("every-360");
    await vi.waitFor(
      () => {
        expect(server.setup.bot?.rules?.[0]?.spec).toEqual(checkIn({}, every(360)));
        expect(unsavedOwners()).toEqual([]);
      },
      { timeout: 5_000 },
    );
    expect(choice()?.value).toBe("every-360");
  });

  it("takes another device's change after a 409 and sends its own pick once more on it", async () => {
    await showBot([rule("R1", checkIn())]);
    const version = writeBeside({ bot: { goal: "Read again" } as BotSetup["bot"] });
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(2);
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()[1]).toMatchObject({ goal: "Read again", base_version: version });
    expect(saveKeys()[1]).not.toBe(saveKeys()[0]);
    expect(goal().value).toBe("Read again");
    expect(choice()?.value).toBe("every-60");
    expect(server.setup.bot?.rules?.[0]?.spec).toEqual(checkIn({}, every(60)));
    expect(button("Use theirs")).toBeUndefined();
  });

  it("asks which to keep when another device changed the same rule, and Use theirs shows theirs", async () => {
    await showBot([rule("R1", checkIn())]);
    writeBeside({ bot: { rules: [rule("R1", checkIn({}, every(360)))] } as BotSetup["bot"] });
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(labels()).toContain(RULE_CONFLICT);
    });
    expect(choice()?.value).toBe("every-60");
    expect(choice()?.getAttribute("aria-invalid")).toBe("true");
    await new Promise((r) => setTimeout(r, 50));
    expect(saves(), "nothing is sent over a conflict").toHaveLength(1);
    (button("Use theirs") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(choice()?.value).toBe("every-360");
    });
    expect(labels()).not.toContain(RULE_CONFLICT);
    expect(choice()?.hasAttribute("aria-invalid")).toBe(false);
    await new Promise((r) => setTimeout(r, 50));
    expect(saves()).toHaveLength(1);
    expect(unsavedOwners()).toEqual([]);
  });

  it("saves its own pick over another device's on Keep mine", async () => {
    await showBot([rule("R1", checkIn())]);
    const version = writeBeside({
      bot: { rules: [rule("R1", checkIn({}, every(360)))] } as BotSetup["bot"],
    });
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(labels()).toContain(RULE_CONFLICT);
    });
    (button("Keep mine") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()[1]).toMatchObject({ base_version: version });
    expect(server.setup.bot?.rules?.[0]?.spec).toEqual(checkIn({}, every(60)));
    expect(unsavedOwners()).toEqual([]);
  });

  it("says the Bot changed on another device again after a second 409, and Retry sends its pick", async () => {
    await showBot([rule("R1", checkIn())]);
    const changed: Parameters<typeof server.refusals.push>[0] = {
      ok: false,
      status: 409,
      reason: "bot_changed",
      error: "this Bot was changed elsewhere",
    };
    server.refusals.push(changed, changed);
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(labels()).toContain(AGAIN);
    });
    expect(saves()).toHaveLength(2);
    expect(choice()?.value).toBe("every-60");
    (button("Retry") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()).toHaveLength(3);
    expect(labels()).not.toContain(AGAIN);
    expect(server.setup.bot?.rules?.[0]?.spec).toEqual(checkIn({}, every(60)));
  });

  it("offers the one starting point as a button when the Bot has no rule, and its press adds one", async () => {
    await showBot([]);
    const none = [...screen().querySelectorAll("p")].find((p) => p.textContent.trim() === NO_RULES);
    expect(none).toBeDefined();
    expect(
      (none as Element).compareDocumentPosition(startCard() as Element) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(described(startCard() as Element, "aria-labelledby")).toEqual(["Add a check-in"]);
    expect(described(startCard() as Element)).toEqual(["Picks up where it left off, on a rhythm"]);
    expect(options()).toEqual([]);
    expect(startCard()?.getAttribute("aria-selected")).toBeNull();
    expect(choice()).toBeNull();
    expect(buttons("Run now")).toEqual([]);
    (startCard() as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]?.rules).toEqual([
      {
        rule_id: expect.stringMatching(/^[a-z2-7]{26}$/),
        spec: {
          name: "Check in on the goal",
          prompt: CHECK_IN_PROMPT,
          triggers: [
            {
              every: { anchor: "idle", minutes: 120 },
              id: expect.stringMatching(/^[a-z2-7]{13}$/),
              kind: "every",
            },
          ],
          enabled: true,
        },
      },
    ]);
    expect(saves()[0]).not.toHaveProperty("op_id");
    await vi.waitFor(() => {
      expect(button("Run now")).toBeDefined();
    });
  });

  it("reads the Bot again when a write beside it, such as a model pick in the composer, moves its version", async () => {
    await showBot([rule("R1", checkIn())]);
    const reads = server.setupReads;
    const version = writeBeside({
      model: "claude-haiku-4.5",
      bot: { goal: "Triage my inbox twice a day." } as BotSetup["bot"],
    });
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(goal().value).toBe("Triage my inbox twice a day.");
    });
    expect(server.setupReads).toBe(reads + 1);
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()).toHaveLength(1);
    expect(saves()[0]).toMatchObject({ base_version: version, model: "claude-haiku-4.5" });
  });

  it("reads a moved version under a goal still waiting to save, and saves the goal on it", async () => {
    await showBot([rule("R1", checkIn())]);
    const reads = server.setupReads;
    typeGoal("Triage the inbox.");
    const version = writeBeside();
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    expect(goal().value).toBe("Triage the inbox.");
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()).toHaveLength(1);
    expect(saves()[0]).toMatchObject({ goal: "Triage the inbox.", base_version: version });
  });

  it("reads the Bot again for a version that moved while a save was in flight", async () => {
    await showBot([rule("R1", checkIn())]);
    const held = deferred();
    server.holdNext = held;
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    const reads = server.setupReads;
    setSessions([movedSession("c-bot", "active", 5), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    held.resolve();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()).toHaveLength(1);
    expect(choice()?.value).toBe("every-60");
  });

  it("keeps a goal typed while a read is out that brings another device's goal, and asks which to keep", async () => {
    await showBot([rule("R1", checkIn())]);
    const read = deferred();
    server.holdSetup = read;
    const reads = server.setupReads;
    const version = writeBeside({
      bot: { goal: "Triage my inbox twice a day." } as BotSetup["bot"],
    });
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    goal().focus();
    typeGoal("Triage the inbox.");
    read.resolve();
    await vi.waitFor(() => {
      expect(labels()).toContain("Also changed on another device: Goal.");
    });
    expect(goal().value).toBe("Triage the inbox.");
    goal().blur();
    await new Promise((r) => setTimeout(r, 50));
    expect(saves()).toEqual([]);
    (button("Use theirs") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(goal().value).toBe("Triage my inbox twice a day.");
    });
    expect(unsavedOwners()).toEqual([]);
  });

  it("draws no choice and takes no edit until the Bot's setup is read", async () => {
    server.setup = setupOf("active", [rule("R1", checkIn())]);
    const read = deferred();
    server.holdSetup = read;
    setSessions([session("c-bot", "active"), session("c-other")]);
    setPainted("c-bot");
    openBotSetup("c-bot");
    await vi.waitFor(() => {
      expect(shown()).toBe(true);
      expect(server.setupReads).toBe(1);
    });
    expect(options()).toEqual([]);
    expect(labels()).not.toContain(NO_RULES);
    expect(goal().readOnly).toBe(true);
    read.resolve();
    await vi.waitFor(() => {
      expect(choice()).not.toBeNull();
    });
    expect(goal().readOnly).toBe(false);
    expect(choice()?.value).toBe("every-120");
    expect(saves()).toEqual([]);
    expect(unsavedOwners()).not.toContain("a Bot's setup");
  });

  it("asks which to keep when a failed save's read shows another device changed the same rule", async () => {
    await showBot([rule("R1", checkIn())]);
    server.refusals.push({ ok: false, status: 503, error: "Could not reach marotte." });
    writeBeside({ bot: { rules: [rule("R1", checkIn({}, every(360)))] } as BotSetup["bot"] });
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Could not reach marotte.");
      expect(labels()).toContain(RULE_CONFLICT);
    });
    expect(choice()?.value).toBe("every-60");
    (button("Use theirs") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(choice()?.value).toBe("every-360");
    });
    expect(button("Retry")).toBeUndefined();
    expect(unsavedOwners()).toEqual([]);
    expect(saves()).toHaveLength(1);
  });

  it("keeps a choice the server refused when a read sent before it lands after, and takes the read's goal", async () => {
    await showBot([rule("R1", checkIn())]);
    const read = deferred();
    server.holdSetup = read;
    const reads = server.setupReads;
    const version = writeBeside({
      bot: { goal: "Triage my inbox twice a day." } as BotSetup["bot"],
    });
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    server.refusals.push({
      ok: false,
      status: 400,
      reason: "bot_invalid",
      error: "this Bot's setup has errors",
      body: {
        fields: [{ field: "rules[0].triggers[0].every.minutes", error: "Pick a longer interval" }],
      },
    });
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(described(choice() as HTMLSelectElement)).toContain("Pick a longer interval");
    });
    read.resolve();
    await vi.waitFor(() => {
      expect(goal().value).toBe("Triage my inbox twice a day.");
    });
    expect(choice()?.value).toBe("every-60");
    expect(described(choice() as HTMLSelectElement)).toContain("Pick a longer interval");
    expect(unsavedOwners()).toContain("a Bot's setup");
  });

  it("keeps the goal it typed after a save that failed while nobody else wrote", async () => {
    await showBot([rule("R1", checkIn())]);
    server.refusals.push({ ok: false, status: 503, error: "Could not reach marotte." });
    const reads = server.setupReads;
    goal().focus();
    typeGoal("Triage the inbox.");
    goal().blur();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Could not reach marotte.");
      expect(server.setupReads).toBe(reads + 1);
    });
    await new Promise((r) => setTimeout(r, 50));
    expect(goal().value).toBe("Triage the inbox.");
    expect(unsavedOwners()).toContain("a Bot's setup");
  });

  it("keeps a choice whose save failed unsaved, and sends it with the next edit", async () => {
    await showBot([rule("R1", checkIn())]);
    server.refusals.push({ ok: false, status: 503, error: "Could not reach marotte." });
    const reads = server.setupReads;
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Could not reach marotte.");
      expect(server.setupReads).toBe(reads + 1);
    });
    await new Promise((r) => setTimeout(r, 50));
    expect(choice()?.value).toBe("every-60");
    expect(saves()).toHaveLength(1);
    expect(unsavedOwners()).toContain("a Bot's setup");
    goal().focus();
    typeGoal("Triage the inbox.");
    goal().blur();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()[1]?.rules).toEqual(saves()[0]?.rules);
    expect(server.setup.bot?.rules?.[0]?.spec).toEqual(checkIn({}, every(60)));
    expect(unsavedOwners()).not.toContain("a Bot's setup");
  });

  it("sends a choice whose save failed again when Retry is pressed", async () => {
    await showBot([rule("R1", checkIn())]);
    expect(button("Retry")).toBeUndefined();
    server.refusals.push({ ok: false, status: 503, error: "Could not reach marotte." });
    const reads = server.setupReads;
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
      expect(button("Retry")).toBeDefined();
    });
    const base = saves()[0]?.base_version;
    (button("Retry") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()).toHaveLength(2);
    expect(saves()[1]?.base_version).toBe(base);
    expect(saves()[1]?.rules).toEqual(saves()[0]?.rules);
    expect(server.setup.bot?.rules?.[0]?.spec).toEqual(checkIn({}, every(60)));
    expect(unsavedOwners()).not.toContain("a Bot's setup");
    expect(button("Retry")).toBeUndefined();
  });

  it("keeps a rename and steering another device saved while its own save failed, and Retry keeps both", async () => {
    await showBot([rule("R1", checkIn())]);
    server.refusals.push({ ok: false, status: 503, error: "Could not reach marotte." });
    writeBeside({
      name: "Queue watcher",
      bot: { steering: "Answer in English." } as BotSetup["bot"],
    });
    const reads = server.setupReads;
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    await vi.waitFor(() => {
      expect(screen().querySelector(".bot-setup-name")?.textContent.trim()).toBe("Queue watcher");
    });
    expect(choice()?.value).toBe("every-60");
    await vi.waitFor(() => {
      expect(labels()).toContain(UNSAVED);
      expect(button("Retry")).toBeDefined();
    });
    (button("Retry") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(server.setup.name).toBe("Queue watcher");
    expect(server.setup.bot?.steering).toBe("Answer in English.");
    expect(server.setup.bot?.rules?.map((r) => [r.id, r.spec])).toEqual([
      ["R1", checkIn({}, every(60))],
    ]);
    expect(unsavedOwners()).toEqual([]);
  });

  it("keeps a choice the server refused unsaved, and sends it again with the next edit", async () => {
    await showBot([rule("R1", checkIn())]);
    server.refusals.push({
      ok: false,
      status: 400,
      reason: "bot_invalid",
      error: "this Bot's setup has errors",
      body: {
        fields: [{ field: "rules[0].triggers[0].every.minutes", error: "Pick a longer interval" }],
      },
    });
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(described(choice() as HTMLSelectElement)).toContain("Pick a longer interval");
    });
    expect(unsavedOwners()).toContain("a Bot's setup");
    expect(button("Retry")).toBeUndefined();
    goal().focus();
    typeGoal("Triage the inbox.");
    goal().blur();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()[1]?.rules).toEqual(saves()[0]?.rules);
  });

  it("reads a moved version over a choice whose save failed, and saves the choice with the next edit", async () => {
    await showBot([rule("R1", checkIn())]);
    server.refusals.push({ ok: false, status: 503, error: "Could not reach marotte." });
    const reads = server.setupReads;
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
      expect(button("Retry")).toBeDefined();
    });
    const version = writeBeside({ name: "Queue watcher" });
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 2);
    });
    expect(choice()?.value).toBe("every-60");
    goal().focus();
    typeGoal("Triage the inbox.");
    goal().blur();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    expect(saves().at(-1)).toMatchObject({
      name: "Queue watcher",
      goal: "Triage the inbox.",
      base_version: version,
    });
    expect(server.setup.bot?.rules?.[0]?.spec).toEqual(checkIn({}, every(60)));
  });

  it("closes with a toast when a save finds the Bot deleted, reading nothing more", async () => {
    await showBot([rule("R1", checkIn())]);
    const reads = server.setupReads;
    server.refusals.push({
      ok: false,
      status: 409,
      reason: "bot_not_found",
      error: "this Bot no longer exists",
    });
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(shown()).toBe(false);
    });
    expect(vi.mocked(toastError)).toHaveBeenCalledWith("This Bot was deleted");
    await new Promise((r) => setTimeout(r, 50));
    expect(server.setupReads).toBe(reads);
    expect(saves()).toHaveLength(1);
  });

  it("reads the Bot a second time when its first read fails, and shows it", async () => {
    server.failSetup = 1;
    await showBot([rule("R1", checkIn())]);
    expect(server.setupReads).toBe(2);
    expect(button("Retry")).toBeUndefined();
    expect(vi.mocked(toastError)).not.toHaveBeenCalled();
  });

  it("says it could not read the Bot after a second failed read, and Retry reads it again", async () => {
    server.setup = setupOf("active", [rule("R1", checkIn())]);
    server.failSetup = 2;
    setSessions([session("c-bot", "active"), session("c-other")]);
    setPainted("c-bot");
    openBotSetup("c-bot");
    await vi.waitFor(() => {
      expect(button("Retry")).toBeDefined();
    });
    expect(server.setupReads).toBe(2);
    expect(labels()).toContain(UNREAD);
    expect(goal().readOnly).toBe(true);
    expect(vi.mocked(toastError)).not.toHaveBeenCalled();
    (button("Retry") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(goal().value).toBe(server.setup.bot?.goal);
    });
    expect(server.setupReads).toBe(3);
    expect(button("Retry")).toBeUndefined();
    expect(labels()).not.toContain(UNREAD);
  });

  it("drops a read older than the version a later save answered", async () => {
    await showBot([rule("R1", checkIn())]);
    const stale = deferred();
    server.holdSetup = stale;
    const reads = server.setupReads;
    setSessions([movedSession("c-bot", "active", 4), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(status().textContent).toBe("Saved");
    });
    stale.resolve();
    await new Promise((r) => setTimeout(r, 50));
    expect(choice()?.value).toBe("every-60");
    pickChoice("monday-0900");
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(2);
      expect(status().textContent).toBe("Saved");
    });
    expect(saves()[1]?.base_version).toBe(4);
  });

  it("names a new rule by the ids it was given when added, in its next save too", async () => {
    await showBot([]);
    (startCard() as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(status().textContent.trim()).toBe("Saved");
    });
    pickChoice("every-60");
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(2);
    });
    const first = saves()[0]?.rules?.[0];
    expect(saves()[1]?.rules).toEqual([
      {
        rule_id: first?.rule_id,
        spec: checkIn({}, { ...every(60), id: first?.spec.triggers[0]?.id ?? "" }),
      },
    ]);
  });

  describe("with rules the simple choices cannot express", () => {
    const rules = (): Rule[] => [rule("R1", checkIn()), rule("R2", NESTED)];

    it("repaints a rule's status line from a moved rules_version while a goal edit waits to save", async () => {
      await showBot(rules());
      typeGoal("Triage the inbox before noon.");
      const at = new Date().setHours(14, 2, 0, 0);
      const bot = server.setup.bot as NonNullable<BotSetup["bot"]>;
      server.setup = {
        ...server.setup,
        bot: {
          ...bot,
          rules: (bot.rules ?? []).map((r) =>
            r.id === "R2"
              ? {
                  ...r,
                  status: {
                    last_skip: {
                      trigger: "T1",
                      event_id: "e1",
                      summary: "",
                      reason: "this Bot is working",
                      at,
                    },
                  },
                }
              : r,
          ),
        },
      };
      const moved = session("c-bot", "active");
      setSessions([
        {
          ...moved,
          bot: { state: "active", idle_minutes: 0, rules: 2, rules_version: 2, spec_version: 0 },
        },
        session("c-other"),
      ]);
      await vi.waitFor(() => {
        const lines = [...screen().querySelectorAll(".bot-setup-rule-status")].map((r) =>
          norm(r.textContent),
        );
        expect(lines).toEqual(["Never fired", "Skipped 14:02: this Bot is working"]);
      });
      expect(goal().value).toBe("Triage the inbox before noon.");
      await vi.waitFor(() => {
        expect(saves().at(-1)?.goal).toBe("Triage the inbox before noon.");
      });
      expect(server.setup.bot?.goal).toBe("Triage the inbox before noon.");
    });

    it("lists each rule as its sentence and status with Run now, and no options", async () => {
      await showBot(rules());
      expect(options()).toEqual([]);
      const rows = [...screen().querySelectorAll(".bot-setup-rule")];
      expect(
        rows.map((r) => norm(r.querySelector(".bot-setup-rule-say")?.textContent ?? "")),
      ).toEqual([
        "Checks in every 2 hours, after its last reply.",
        norm(ruleSummary(NESTED, CATALOG)),
      ]);
      expect(
        rows.map((r) => norm(r.querySelector(".bot-setup-rule-status")?.textContent ?? "")),
      ).toEqual(["Never fired", "Never fired"]);
      expect(rows.map((r) => r.querySelectorAll("button").length)).toEqual([1, 1]);
      expect(screen().textContent).toContain("Change these on the Advanced page.");
      expect(screen().textContent).toContain(
        "Say what it should do. You can change anything later.",
      );
      expect(screen().textContent).not.toContain(DESC);
    });

    it("keeps the simple rule's choice inline, and only that one", async () => {
      await showBot(rules());
      const rows = [...screen().querySelectorAll(".bot-setup-rule")];
      const select = rows[0]?.querySelector("select") ?? null;
      expect(select?.value).toBe("every-120");
      expect(select?.getAttribute("aria-label")).toBe("Check in");
      expect(rows[1]?.querySelector("select")).toBeNull();
      expect(screen().querySelectorAll("textarea:not(#bot-setup-goal), input")).toHaveLength(0);
    });

    it("saves an inline choice with every other rule written back byte for byte", async () => {
      await showBot(rules());
      const read = JSON.stringify(NESTED);
      const select = screen().querySelector(".bot-setup-rule select") as HTMLSelectElement;
      pickChoice("every-60", select);
      await vi.waitFor(() => {
        expect(saves()).toHaveLength(1);
      });
      const sent = saves()[0]?.rules ?? [];
      expect(sent.map((r) => r.rule_id)).toEqual(["R1", "R2"]);
      expect(sent[0]?.spec).toEqual(checkIn({}, every(60)));
      expect(sent[1]?.spec).toEqual(JSON.parse(read));
    });

    it("runs each listed rule on its own Run now", async () => {
      await showBot(rules());
      const second = screen().querySelectorAll(".bot-setup-rule")[1]?.querySelector("button");
      second?.click();
      await vi.waitFor(() => {
        expect(commands("bot_rule_run_now")[0]?.payload).toMatchObject({ rule_id: "R2" });
      });
    });

    it("names no trigger, condition, hold or event in its own words", async () => {
      await showBot(rules(), { name: "Event watcher" });
      expect(chrome().filter((w) => BANNED.test(w))).toEqual([]);
    });
  });

  describe("says exactly the words a created Bot's setup lists", () => {
    const head = ["Back to chat", "Inbox triage", DESC, "What should this Bot do?", PLACEHOLDER];
    const card = ["Add a check-in", "Picks up where it left off, on a rhythm"];

    it("with one simple rule", async () => {
      await showBot([rule("R1", checkIn())]);
      expect(labels()).toEqual(
        [
          ...head,
          "Check in",
          ...RHYTHMS,
          "Checks in every 2 hours, after its last reply.",
          "Run now",
          ...ADVANCED,
        ].sort(),
      );
      expect(chrome().filter((w) => BANNED.test(w))).toEqual([]);
    });

    it("after a save", async () => {
      await showBot([rule("R1", checkIn())]);
      pickChoice("every-60");
      await vi.waitFor(() => {
        expect(status().textContent.trim()).toBe("Saved");
      });
      expect(labels()).toContain("Saved");
    });

    it("with that rule switched off", async () => {
      await showBot([rule("R1", checkIn({ enabled: false }))]);
      expect(labels()).toEqual(
        [...head, "Check in", ...RHYTHMS, OFF, "Run now", ...ADVANCED].sort(),
      );
    });

    it("with no rule", async () => {
      await showBot([]);
      expect(labels()).toEqual([...head, NO_RULES, ...card, ...ADVANCED].sort());
    });

    it("with several rules", async () => {
      await showBot([rule("R1", checkIn()), rule("R2", NESTED)]);
      expect(labels()).toEqual(
        [
          ...head.map((l) =>
            l === DESC ? "Say what it should do. You can change anything later." : l,
          ),
          "Checks in every 2 hours, after its last reply.",
          norm(ruleSummary(NESTED, CATALOG)),
          "Never fired",
          "Check in",
          ...RHYTHMS,
          "Run now",
          "Change these on the Advanced page.",
          ...ADVANCED,
        ].sort(),
      );
    });

    it("once another device changed the same rule", async () => {
      await showBot([rule("R1", checkIn())]);
      writeBeside({ bot: { rules: [rule("R1", checkIn({}, every(360)))] } as BotSetup["bot"] });
      pickChoice("every-60");
      await vi.waitFor(() => {
        expect(labels()).toContain(RULE_CONFLICT);
      });
      expect(labels()).toEqual(expect.arrayContaining([RULE_CONFLICT, "Use theirs", "Keep mine"]));
    });
  });
});

// ---- geometry -----------------------------------------------------------------------------------

describe("centred like the empty chat", () => {
  it("centres one column of at most 36rem in #messages-wrap's box, on both axes", async () => {
    await showDraft();
    const wrap = (document.getElementById("messages-wrap") as HTMLElement).getBoundingClientRect();
    const col = screen().querySelector(".bot-setup-col") as HTMLElement;
    const box = col.getBoundingClientRect();
    const rem = parseFloat(getComputedStyle(document.documentElement).fontSize);
    expect(box.width).toBeCloseTo(36 * rem, 0);
    expect(box.left - wrap.left).toBeCloseTo(wrap.right - box.right, 0);
    expect(box.height).toBeLessThan(wrap.height);
    expect(box.top - wrap.top).toBeCloseTo(wrap.bottom - box.bottom, 0);
    const own = screen().getBoundingClientRect();
    expect([own.left, own.top, own.width, own.height]).toEqual([
      wrap.left,
      wrap.top,
      wrap.width,
      wrap.height,
    ]);
  });

  it("lines every part of a draft's column up on the column's centre", async () => {
    await showDraft();
    const col = (screen().querySelector(".bot-setup-col") as HTMLElement).getBoundingClientRect();
    const axis = col.left + col.width / 2;
    /** The centre of what `el` draws, its text and controls, not of the box the column stretches. */
    const inkCentre = (el: Element): number => {
      const range = document.createRange();
      range.selectNodeContents(el);
      const box =
        el instanceof HTMLTextAreaElement
          ? el.getBoundingClientRect()
          : range.getBoundingClientRect();
      return box.left + box.width / 2;
    };
    const parts: [string, Element | null | undefined][] = [
      ["heading", screen().querySelector(".bot-setup-name")],
      ["description", screen().querySelector(".bot-setup-desc")],
      ["goal label", goal().labels?.[0]],
      ["goal box", goal()],
      ["choice", screen().querySelector(".bot-setup-choice")],
      ["summary", summary()],
      ["Create Bot", button("Create Bot")],
      ["its hint", screen().querySelector(".bot-setup-hint")],
      ["Advanced setup", screen().querySelector("a.bot-setup-advanced")?.parentElement],
      ["Import a Bot file…", screen().querySelector(".bot-setup-import")?.parentElement],
    ];
    for (const [name, el] of parts) {
      expect(el, name).toBeTruthy();
      expect(Math.abs(inkCentre(el as Element) - axis), name).toBeLessThan(1);
    }
    for (const line of screen().querySelectorAll(".bot-setup-col p, .bot-setup-col span, label")) {
      if (visible(line) && getComputedStyle(line).display === "block") {
        expect(getComputedStyle(line).textAlign, line.className).toBe("center");
      }
    }
  });

  it("scrolls inside its own box when the column is taller than the pane", async () => {
    await showDraft();
    expect(getComputedStyle(screen()).overflowY).toBe("auto");
  });
  it("draws the goal box and the choice at one text size", async () => {
    await showDraft();
    expect(getComputedStyle(goal()).fontSize).toBe(
      getComputedStyle(choice() as HTMLElement).fontSize,
    );
  });

  it("draws Back to chat as a borderless accent link with its chevron, at the hit floor", async () => {
    await showBot([rule("R1", checkIn())]);
    const back = button("Back to chat") as HTMLButtonElement;
    const face = getComputedStyle(back);
    expect(face.borderTopWidth).toBe("0px");
    expect(face.backgroundColor).toBe("rgba(0, 0, 0, 0)");
    expect(face.color).toBe(
      getComputedStyle(screen().querySelector("a.bot-setup-advanced") as HTMLElement).color,
    );
    expect(back.querySelector("svg")).not.toBeNull();
    expect(back.getBoundingClientRect().height).toBeGreaterThanOrEqual(hitFloorPx());
  });

  it("gives Advanced setup, a link on its own line, the hit floor", async () => {
    await showDraft();
    const link = screen().querySelector("a.bot-setup-advanced") as HTMLElement;
    expect(link.getBoundingClientRect().height).toBeGreaterThanOrEqual(hitFloorPx());
  });
});

function hitFloorPx(): number {
  const root = getComputedStyle(document.documentElement);
  return Number.parseFloat(root.getPropertyValue("--hit-floor")) * Number.parseFloat(root.fontSize);
}

// ---- importing a Bot file -------------------------------------------------------------------------

describe("Import a Bot file…", () => {
  const link = (): HTMLButtonElement | undefined => button("Import a Bot file…");
  const notice = (): string =>
    screen().querySelector(".bot-setup-notice")?.textContent.trim() ?? "";
  const FILE_TEXT = '{"format":"marotte-bot","version":"1.0"}\n';
  const refusal = (
    fields: { field: string; error: string }[],
    error = "this file was refused",
  ) => ({
    status: 400,
    body: { error, fields },
  });

  async function importing(
    file: File = new File([FILE_TEXT], "ci.marotte-bot.json"),
  ): Promise<void> {
    pickWith(file);
    link()?.click();
    await vi.waitFor(() => {
      expect(server.imports.length + mockConfirm.mock.calls.length).toBeGreaterThan(0);
    });
  }

  it("sits under Advanced setup on a draft, with its help, accepting one .json file", async () => {
    await showDraft();
    const b = link();
    expect(b).toBeDefined();
    expect(described(b as HTMLElement)).toEqual(["Start from a file exported from marotte"]);
    const advanced = screen().querySelector("a.bot-setup-advanced") as HTMLElement;
    expect(
      advanced.compareDocumentPosition(b as HTMLElement) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    const opened = pickWith(new File([FILE_TEXT], "a.json"));
    b?.click();
    expect(opened).toHaveLength(1);
    expect(opened[0]?.accept).toBe(".json");
    expect(opened[0]?.multiple).toBe(false);
  });

  it("is absent from a started Bot's setup", async () => {
    await showBot([rule("R1", checkIn())]);
    expect(link()).toBeUndefined();
    expect(labels().filter((w) => IMPORT.includes(w))).toEqual([]);
  });

  it("sends the file's text as is, as JSON, to the draft's import, asking nothing of an untouched draft", async () => {
    await showDraft();
    server.importAnswer = refusal([{ field: "", error: "This is not a Bot file." }]);
    await importing();
    expect(mockConfirm).not.toHaveBeenCalled();
    expect(server.imports).toEqual([
      {
        path: "/api/bots/c-draft/import",
        contentType: "application/json",
        body: FILE_TEXT,
        bytes: [...new TextEncoder().encode(FILE_TEXT)],
      },
    ]);
    expect(saves()).toEqual([]);
  });

  it("sends a file's invalid UTF-8 byte undecoded and shows the server's refusal", async () => {
    await showDraft();
    const said = "This is not a Bot file. Export one from a Bot's Advanced page.";
    server.importAnswer = refusal([{ field: "", error: said }]);
    const raw = [
      ...new TextEncoder().encode('{"name":"a'),
      0xff,
      ...new TextEncoder().encode('"}'),
    ];
    await importing(new File([new Uint8Array(raw)], "bad.json"));
    await vi.waitFor(() => {
      expect(notice()).toBe(`Couldn't import this file: ${said}`);
    });
    expect(server.imports.map((i) => i.bytes)).toEqual([raw]);
  });

  it("asks before replacing a draft holding edits, and Keep editing keeps it, sending nothing", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    await importing();
    expect(mockConfirm).toHaveBeenCalledWith({
      title: "Replace this draft with the file?",
      body: "What you set up here is lost.",
      confirmLabel: "Replace",
      cancelLabel: "Keep editing",
      variant: "destructive",
    });
    await new Promise((r) => setTimeout(r, 20));
    expect(server.imports).toEqual([]);
    expect(goal().value).toBe("Watch the queue");
  });

  it("sends the file on Replace", async () => {
    await showDraft();
    typeGoal("Watch the queue");
    mockConfirm.mockResolvedValue(true);
    server.importAnswer = refusal([{ field: "", error: "This is not a Bot file." }]);
    await importing();
    await vi.waitFor(() => {
      expect(server.imports).toHaveLength(1);
    });
  });

  it("refuses a file over 4 MB before reading it, sending nothing", async () => {
    await showDraft();
    const read = vi.spyOn(Blob.prototype, "arrayBuffer");
    pickWith(new File([new Uint8Array(4 * 1024 * 1024 + 1).fill(0x61)], "big.json"));
    link()?.click();
    await vi.waitFor(() => {
      expect(notice()).toBe("This file is over 4 MB, more than this marotte imports.");
    });
    expect(read).not.toHaveBeenCalled();
    expect(server.imports).toEqual([]);
  });

  it("sends a file of exactly 4 MB", async () => {
    await showDraft();
    server.importAnswer = refusal([{ field: "", error: "This is not a Bot file." }]);
    pickWith(new File([new Uint8Array(4 * 1024 * 1024).fill(0x61)], "big.json"));
    link()?.click();
    await vi.waitFor(() => {
      expect(server.imports).toHaveLength(1);
    });
  });

  it("shows a refusal's first error with its place and the count of the others, the draft unchanged", async () => {
    await showDraft();
    server.importAnswer = refusal([
      { field: "rules[2].triggers[0]", error: "Field 3 of this object is not part of a rule" },
      { field: "goal", error: "Use at most 8 KiB" },
      { field: "rules[0].name", error: "Name the rule" },
    ]);
    await importing();
    await vi.waitFor(() => {
      expect(notice()).toBe(
        "Couldn't import this file: rule 3, trigger 1: Field 3 of this object is not part of a rule (and 2 more)",
      );
    });
    expect(goal().value).toBe("");
    expect(options()).toEqual([]);
    expect(choice()?.value).toBe("every-120");
    expect(saves()).toEqual([]);
  });

  it.each([
    [
      [{ field: "", error: "This is not a Bot file. Export one from a Bot's Advanced page." }],
      "This is not a Bot file. Export one from a Bot's Advanced page.",
    ],
    [[{ field: "goal", error: "Use at most 8 KiB" }], "Goal: Use at most 8 KiB"],
    [
      [
        { field: "rules[0].prompt", error: "Say what the rule asks" },
        { field: "name", error: "x" },
      ],
      "rule 1: Say what the rule asks (and 1 more)",
    ],
    [
      [{ field: "rules[1].triggers[3].every.minutes", error: "Use at least 5 minutes" }],
      "rule 2, trigger 4: Use at least 5 minutes",
    ],
  ])("places %j as %j", async (fields, said) => {
    await showDraft();
    server.importAnswer = refusal(fields);
    await importing();
    await vi.waitFor(() => {
      expect(notice()).toBe(`Couldn't import this file: ${said}`);
    });
  });

  it("shows a refusal that names no field in the server's own words", async () => {
    await showDraft();
    server.importAnswer = {
      status: 503,
      body: { error: "The agent engine is starting. Try again in a moment.", reason: "no_models" },
    };
    await importing();
    await vi.waitFor(() => {
      expect(notice()).toBe(
        "Couldn't import this file: The agent engine is starting. Try again in a moment.",
      );
    });
  });

  it("names no trigger, condition, hold or event in its own words", async () => {
    await showDraft();
    expect(chrome().filter((w) => BANNED.test(w))).toEqual([]);
  });
});
