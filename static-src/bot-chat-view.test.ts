// A Bot's chat view: the Bot pill in the mode pill's slot, Pause and Resume
// in the title bar, and what a Bot's chat leaves out. Real store, actions, stylesheet and authored markup; the transport
// and the API seam are bot-server.ts's fake marotte.
import { describe, it, expect, vi, beforeAll, afterAll, beforeEach, afterEach } from "vitest";
import { page as browser, userEvent } from "vitest/browser";

vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  ...(await import("./__test-helpers__/toast-mock.js").then((m) => m.toastMock())),
}));
// The real chat.js the spread below loads reads these app-shell elements at module load; beforeAll removes them
// before it mounts index.html's own.
const shellStubs = vi.hoisted(() =>
  ["messages", "messages-wrap", "messages-wrap-outer", "chat-view", "scroll-bottom"].map((id) => {
    const el = document.createElement("div");
    el.id = id;
    document.body.append(el);
    return el;
  }),
);

// The mode pill's module creates a chat through chat.js; no case here creates one.
vi.mock("./chat.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  createSession: vi.fn(async () => ""),
}));
vi.mock("./transport.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  send: vi.fn(),
  newOpID: vi.fn(() => "op-test"),
}));

import indexHtml from "../static/index.html?raw";
import { error as toastError } from "./toast.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { initBotPill } from "./bot-pill.js";
import { initBotPauseButton, pauseAnnouncement } from "./bot-pause.js";
import { botPillText } from "./bot-pill-text.js";
import { _resetBotSetupForTest, closeBotSetup, initBotSetup } from "./bot-setup.js";
import { initRolePicker } from "./role-picker.js";
import { setCatalogModes } from "./roles.js";
import { movedPills, watchPillRow } from "./pill-row-fit.js";
import { NO_CONVERSATION_TANGENT, tangentRefusal } from "./tangent-refusal.js";
import {
  defaultUsage,
  get,
  setPainted,
  setSessions,
  stateTurnIdle,
  stateTurnOpened,
  upsertHeader,
} from "./store.js";
import { ICON_MODEL_UI, ICON_PAUSE, ICON_RESUME } from "./icons.js";
import { IDLE_RUN } from "./run-order.js";
import { glyphMarkup, registryMarkup } from "./__test-helpers__/glyph.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { _resetForTest as resetAnnounce, mountLiveRegions } from "./legacy-ui/announce.js";
import { announced, nameOf, simpleShown, visible } from "./__test-helpers__/bot-page.js";
import {
  restoreBrowserLanguages,
  setBrowserLanguages,
} from "./__test-helpers__/browser-languages.js";
import {
  checkIn,
  commands,
  installServer,
  resetServer,
  rule,
  server,
  session,
  setupOf,
} from "./__test-helpers__/bot-server.js";
import type { Session } from "./types.js";
import type { BotState, BotSummary, ChatHeader, LiveRev } from "./wire/types.gen.js";

const MIN = 60_000;
const mockToastError = vi.mocked(toastError);

let style: HTMLStyleElement;
let box: HTMLElement;
let releaseRegions: () => void;
let viewport: [number, number];

const pill = (): HTMLButtonElement => document.getElementById("bot-pill") as HTMLButtonElement;
const rolePill = (): HTMLButtonElement => document.getElementById("role-pill") as HTMLButtonElement;
const pauseBtn = (): HTMLButtonElement =>
  document.getElementById("bot-pause-btn") as HTMLButtonElement;
const norm = (s: string): string => s.replace(/\s+/g, " ").trim();
/** What a person reads on a control: its rendered text, parts hidden by the stylesheet left out. */
const shownText = (el: HTMLElement): string => norm(el.innerText);

const summary = (over: Partial<BotSummary> = {}): BotSummary => ({
  state: "active",
  idle_minutes: 0,
  rules: 1,
  rules_version: 1,
  spec_version: 0,
  ...over,
});

function botHeader(id: string, bot: BotSummary): ChatHeader {
  return {
    id,
    name: "Inbox triage",
    model: "claude-sonnet-4.5",
    usage: defaultUsage(),
    created_at: 0,
    updated_at: 0,
    turn_count: 0,
    run: IDLE_RUN,
    bot,
  };
}

/** The sessions a test's chat view holds: a Bot in `state`, a regular chat and a tangent off the Bot. */
function sessions(state: BotState, bot: Partial<BotSummary> = {}): Session[] {
  const b = session("c-bot", state);
  return [
    { ...b, bot: summary({ state, ...bot }) },
    { ...session("c-other"), current_mode_id: "vibe" },
    { ...session("c-tangent"), current_mode_id: "vibe", tangent: true },
  ];
}

function show(id: string, state: BotState = "active", bot: Partial<BotSummary> = {}): void {
  setSessions(sessions(state, bot));
  setPainted(id);
}

const EPOCH = "e1";
const rev = (n: number): LiveRev => ({ epoch: EPOCH, n });

beforeAll(() => {
  for (const stub of shellStubs) {
    stub.remove();
  }
  viewport = [window.innerWidth, window.innerHeight];
  style = mountAppCSS();
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  const area = doc.getElementById("chat-area");
  if (area === null) {
    throw new Error("index.html has no #chat-area");
  }
  box = document.createElement("div");
  box.style.cssText =
    "position:fixed;inset:0 auto auto 0;inline-size:1100px;block-size:900px;display:flex;";
  const imported = document.importNode(area, true) as HTMLElement;
  imported.style.cssText = "flex:1;display:flex;flex-direction:column;min-inline-size:0;";
  box.appendChild(imported);
  document.body.appendChild(box);
  setCatalogModes([{ id: "vibe", name: "Default", source: "bundled" }]);
  initRolePicker(() => undefined);
  initBotPill();
  initBotPauseButton();
  initBotSetup();
});

afterAll(() => {
  box.remove();
  style.remove();
});

beforeEach(() => {
  setBrowserLanguages(["en-GB"]);
  resetActionFramework();
  vi.clearAllMocks();
  resetServer();
  installServer();
  server.setup = setupOf("active", [rule("R1", checkIn())]);
  releaseRegions = mountLiveRegions(document.body);
});

afterEach(async () => {
  vi.useRealTimers();
  closeBotSetup();
  setPainted("");
  setSessions([]);
  _resetBotSetupForTest();
  releaseRegions();
  resetAnnounce();
  restoreBrowserLanguages();
  await browser.viewport(viewport[0], viewport[1]);
});

// ---- the Bot pill ---------------------------------------------------------------------------------

describe("the Bot pill", () => {
  it("is authored in the mode pill's slot as a plain button, hidden until a Bot's chat shows it", () => {
    const doc = new DOMParser().parseFromString(indexHtml, "text/html");
    const authored = doc.getElementById("bot-pill");
    expect(authored?.tagName).toBe("BUTTON");
    expect(authored?.getAttribute("type")).toBe("button");
    expect(authored?.parentElement?.classList.contains("pill-slot-mode")).toBe(true);
    expect(authored?.parentElement).toBe(doc.getElementById("role-pill")?.parentElement);
    expect(authored?.classList.contains("pill")).toBe(true);
    // A press opens the setup over the transcript, not a card beside the pill.
    expect(authored?.classList.contains("pill-expandable")).toBe(false);
    expect(authored?.hasAttribute("aria-haspopup")).toBe(false);
    expect(authored?.classList.contains("hidden")).toBe(true);
  });

  it("takes the mode pill's place in a Bot's chat, with the Bot glyph", () => {
    show("c-bot");
    expect(visible(pill())).toBe(true);
    expect(visible(rolePill())).toBe(false);
    expect(glyphMarkup(pill().querySelector("svg"))).toBe(registryMarkup(ICON_MODEL_UI));
  });

  it("leaves a regular chat's mode pill as it is, and is not drawn there", () => {
    show("c-other");
    expect(visible(rolePill())).toBe(true);
    expect(rolePill().getAttribute("aria-label")).toBe("Switch mode, currently Default");
    expect(visible(pill())).toBe(false);
  });

  it("draws neither pill on a draft, whose setup is the view", () => {
    show("c-bot", "draft");
    expect(visible(pill())).toBe(false);
    expect(visible(rolePill())).toBe(false);
  });

  it("gives a tangent from a Bot the regular mode pill on Default", () => {
    show("c-tangent");
    expect(visible(rolePill())).toBe(true);
    expect(norm(document.getElementById("role-pill-label")?.textContent ?? "")).toBe("Default");
    expect(visible(pill())).toBe(false);
    setPainted("c-bot");
    expect(visible(pill())).toBe(true);
    expect(visible(rolePill())).toBe(false);
  });

  it("reads the next rule and its countdown, its name and tooltip saying what a press opens", () => {
    show("c-bot", "active", { next_at: Date.now() + 120 * MIN, next_rule: "Weekly fallback" });
    expect(shownText(pill())).toBe("Weekly fallback in 2 h");
    expect(pill().getAttribute("aria-label")).toBe("Bot setup. Next: Weekly fallback, in 2 hours");
    expect(pill().getAttribute("data-tooltip")).toBe("Next: Weekly fallback, in 2 hours");
  });

  it("follows the header through each state the pill draws", () => {
    show("c-bot");
    const cases: Partial<BotSummary>[] = [
      { state: "paused", next_at: Date.now() + 30 * MIN, next_rule: "R" },
      { attention: "rule_failed", next_at: Date.now() + 30 * MIN, next_rule: "R" },
      { next_at: Date.now() - MIN, next_rule: "R" },
      { rules: 3 },
      { rules: 0 },
    ];
    for (const over of cases) {
      const b = summary(over);
      upsertHeader(botHeader("c-bot", b));
      const want = botPillText(b, false, Date.now());
      expect(want).not.toBeNull();
      expect(shownText(pill()), JSON.stringify(over)).toBe(norm(want?.text ?? ""));
      expect(pill().getAttribute("aria-label")).toBe(want?.name);
      expect(pill().getAttribute("aria-label")?.startsWith("Bot setup. ")).toBe(true);
      expect(pill().getAttribute("data-tooltip")).toBe(want?.tooltip);
    }
    expect(shownText(pill())).toBe("No rules");
  });

  it("draws Rule failed in amber, the other states in the pill's own ink", () => {
    show("c-bot", "active", { rules: 2 });
    const calm = getComputedStyle(pill()).color;
    upsertHeader(botHeader("c-bot", summary({ attention: "rule_failed" })));
    expect(shownText(pill())).toBe("Rule failed");
    expect(getComputedStyle(pill()).color).not.toBe(calm);
    upsertHeader(botHeader("c-bot", summary({ state: "paused", attention: "rule_failed" })));
    expect(getComputedStyle(pill()).color).toBe(calm);
  });

  it("drops the rule's name below 48rem", async () => {
    show("c-bot", "active", { next_at: Date.now() + 120 * MIN, next_rule: "Weekly fallback" });
    await browser.viewport(390, 844);
    await vi.waitFor(() => {
      expect(shownText(pill())).toBe("in 2 h");
    });
    expect(pill().getAttribute("aria-label")).toBe("Bot setup. Next: Weekly fallback, in 2 hours");
  });

  it("repaints on the minute tick and never between ticks", async () => {
    vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout"], shouldAdvanceTime: true });
    // Monday 16 November 2026, 14:00:30.
    vi.setSystemTime(new Date(2026, 10, 16, 14, 0, 30));
    show("c-bot", "active", {
      next_at: new Date(2026, 10, 16, 14, 4, 45).getTime(),
      next_rule: "Weekly fallback",
    });
    expect(shownText(pill())).toBe("Weekly fallback in 5 min");
    // 14:00:46 is 3 min 59 s before it: no repaint until the minute.
    await vi.advanceTimersByTimeAsync(16_000);
    expect(shownText(pill())).toBe("Weekly fallback in 5 min");
    await vi.advanceTimersByTimeAsync(14_000);
    expect(shownText(pill())).toBe("Weekly fallback in 4 min");
    expect(pill().getAttribute("aria-label")).toBe(
      "Bot setup. Next: Weekly fallback, in 4 minutes",
    );
  });

  it("reads After this turn while the Bot's own turn runs, and Due once it has ended", () => {
    show("c-bot", "active", {
      next_at: Date.now() - 10 * MIN,
      idle_minutes: 120,
      idle_rule: "Check in on the goal",
    });
    stateTurnOpened("c-bot", rev(1));
    expect(shownText(pill())).toBe("After this turn");
    expect(pill().getAttribute("aria-label")).toBe(
      "Bot setup. Next: Check in on the goal, counted from the end of this turn",
    );
    stateTurnIdle("c-bot", rev(2));
    expect(shownText(pill())).toBe("Due");
  });

  it("is no live region, so a repaint is never announced", () => {
    show("c-bot");
    expect(pill().hasAttribute("aria-live")).toBe(false);
    expect(pill().closest("[aria-live], [role='status'], [role='log']")).toBeNull();
  });

  it("opens the simple setup over the transcript on a press, and closes it on a second", async () => {
    show("c-bot");
    expect(pill().getAttribute("aria-expanded")).toBe("false");
    pill().click();
    await vi.waitFor(() => {
      expect(simpleShown()).toBe(true);
    });
    expect(pill().getAttribute("aria-expanded")).toBe("true");
    expect(pill().getAttribute("aria-controls")).toBe("bot-setup");
    pill().click();
    expect(simpleShown()).toBe(false);
    expect(pill().getAttribute("aria-expanded")).toBe("false");
  });

  it("reads closed again when Escape closes the setup it opened", async () => {
    show("c-bot");
    pill().click();
    await vi.waitFor(() => {
      expect(simpleShown()).toBe(true);
    });
    (document.getElementById("bot-setup")?.querySelector("textarea") as HTMLElement).focus();
    await userEvent.keyboard("{Escape}");
    expect(simpleShown()).toBe(false);
    expect(pill().getAttribute("aria-expanded")).toBe("false");
  });

  it("keeps its place when the row runs out of room, where a regular chat's mode pill moves out", async () => {
    const release = watchPillRow(document.querySelector<HTMLElement>(".prompt-pills")!);
    try {
      show("c-other");
      let width = 900;
      while (!movedPills.value.includes("mode")) {
        width -= 20;
        expect(width, "a width at which the mode pill moves").toBeGreaterThan(200);
        box.style.inlineSize = `${String(width)}px`;
        await new Promise<void>((r) => {
          requestAnimationFrame(() => {
            r();
          });
        });
      }
      show("c-bot");
      await vi.waitFor(() => {
        expect(movedPills.value).not.toContain("mode");
      });
      expect(pill().getClientRects().length).toBeGreaterThan(0);
    } finally {
      release();
      box.style.inlineSize = "1100px";
    }
  });
});

// ---- Pause and Resume -----------------------------------------------------------------------------

describe("Pause Bot and Resume Bot", () => {
  it("is authored in the title bar after the heading and before the view buttons, hidden", () => {
    const doc = new DOMParser().parseFromString(indexHtml, "text/html");
    const btn = doc.getElementById("bot-pause-btn");
    expect(btn?.tagName).toBe("BUTTON");
    expect(btn?.getAttribute("type")).toBe("button");
    expect(btn?.classList.contains("icon-btn")).toBe(true);
    expect(btn?.previousElementSibling?.id).toBe("titlebar-heading");
    expect(btn?.nextElementSibling?.id).toBe("find-btn");
    expect(btn?.classList.contains("hidden")).toBe(true);
  });

  it("shows in a created Bot's chat only", () => {
    show("c-other");
    expect(visible(pauseBtn())).toBe(false);
    show("c-bot", "draft");
    expect(visible(pauseBtn())).toBe(false);
    show("c-tangent");
    expect(visible(pauseBtn())).toBe(false);
    show("c-bot");
    expect(visible(pauseBtn())).toBe(true);
    show("c-bot", "paused");
    expect(visible(pauseBtn())).toBe(true);
  });

  it("reads Pause Bot with the pause glyph while the rules run, a toggle with no selected state", () => {
    show("c-bot");
    expect(pauseBtn().getAttribute("aria-label")).toBe("Pause Bot");
    expect(pauseBtn().getAttribute("data-tooltip")).toBe("Pause Bot");
    expect(glyphMarkup(pauseBtn().querySelector("svg"))).toBe(registryMarkup(ICON_PAUSE));
    expect(pauseBtn().hasAttribute("aria-pressed")).toBe(false);
  });

  it("pauses the Bot, says so, and reads Resume Bot with the play glyph once the header says paused", async () => {
    show("c-bot", "active", { next_at: Date.now() + 30 * MIN, next_rule: "R" });
    pauseBtn().click();
    await vi.waitFor(() => {
      expect(commands("bot_set_paused")).toHaveLength(1);
    });
    expect(commands("bot_set_paused")[0]).toMatchObject({
      chat_id: "c-bot",
      payload: { paused: true },
    });
    await vi.waitFor(() => {
      expect(announced()).toBe(
        "Bot paused. Its rules and other senders' messages wait until you resume it.",
      );
    });
    upsertHeader(botHeader("c-bot", summary({ state: "paused" })));
    expect(pauseBtn().getAttribute("aria-label")).toBe("Resume Bot");
    expect(pauseBtn().getAttribute("data-tooltip")).toBe("Resume Bot");
    expect(glyphMarkup(pauseBtn().querySelector("svg"))).toBe(registryMarkup(ICON_RESUME));
    expect(shownText(pill())).toBe("Paused");

    pauseBtn().click();
    await vi.waitFor(() => {
      expect(commands("bot_set_paused")).toHaveLength(2);
    });
    expect(commands("bot_set_paused")[1]?.payload).toEqual({ paused: false });
    await vi.waitFor(() => {
      expect(announced()).toBe("Bot resumed.");
    });
  });

  it("keeps its state and says why when the server refuses", async () => {
    show("c-bot");
    server.pauseAnswer = {
      ok: false,
      status: 409,
      reason: "bot_closed",
      error: "this Bot is closed",
    };
    pauseBtn().click();
    await vi.waitFor(() => {
      expect(mockToastError).toHaveBeenCalledOnce();
    });
    expect(mockToastError.mock.calls[0]?.[0]).toBe("Could not pause the Bot: this Bot is closed");
    expect(pauseBtn().getAttribute("aria-label")).toBe("Pause Bot");
    expect(announced()).toBe("");
  });

  it("names the turn and the runs a pause stopped", async () => {
    show("c-bot");
    server.pauseAnswer = {
      ok: true,
      status: 200,
      body: { ok: true, turn_stopped: true, runs_stopped: 2 },
    };
    pauseBtn().click();
    await vi.waitFor(() => {
      expect(announced()).toBe(
        "Bot paused. Its rules and other senders' messages wait until you resume it. Its turn and 2 runs stopped.",
      );
    });
  });

  it("says which runs a resume could not resume, and a carry-on that was not sent", async () => {
    show("c-bot", "paused");
    server.pauseAnswer = {
      ok: true,
      status: 200,
      body: {
        ok: true,
        runs_resumed: 1,
        runs_not_resumed: 2,
        continue_error: "the chat is closing",
      },
    };
    pauseBtn().click();
    await vi.waitFor(() => {
      expect(announced()).toBe(
        "Bot resumed. 1 run resumed. 2 runs could not be resumed; resume them from their tabs. " +
          "Its resume message was not sent (the chat is closing); send it a message to carry on.",
      );
    });
  });

  it("counts one run and many in their own words", () => {
    const none = {
      turnStopped: false,
      runsStopped: 0,
      runsResumed: 0,
      runsNotResumed: 0,
      continueError: "",
    };
    const head = "Bot paused. Its rules and other senders' messages wait until you resume it.";
    expect(pauseAnnouncement(true, none)).toBe(head);
    expect(pauseAnnouncement(true, { ...none, turnStopped: true })).toBe(
      `${head} Its turn stopped.`,
    );
    expect(pauseAnnouncement(true, { ...none, runsStopped: 1 })).toBe(`${head} 1 run stopped.`);
    expect(pauseAnnouncement(true, { ...none, turnStopped: true, runsStopped: 1 })).toBe(
      `${head} Its turn and 1 run stopped.`,
    );
    expect(pauseAnnouncement(false, none)).toBe("Bot resumed.");
    expect(pauseAnnouncement(false, { ...none, runsResumed: 3, runsNotResumed: 1 })).toBe(
      "Bot resumed. 3 runs resumed. 1 run could not be resumed; resume it from its tab.",
    );
  });

  it("is the one place pause lives: no other control in the chat view pauses, resumes or opens Bot settings", () => {
    show("c-bot");
    const area = document.getElementById("chat-area") as HTMLElement;
    const named = [...area.querySelectorAll<HTMLElement>("button, [role='menuitem'], a")]
      .filter((b) => /\b(pause|resume)\b|bot settings/i.test(nameOf(b)))
      .map((b) => b.id);
    expect(named).toEqual(["bot-pause-btn"]);
  });
});

// ---- a draft --------------------------------------------------------------------------------------

describe("a draft's chat", () => {
  it("refuses a tangent through the existing refusal", () => {
    show("c-bot", "draft");
    expect(tangentRefusal(get("c-bot"))).toBe(NO_CONVERSATION_TANGENT);
  });
});
