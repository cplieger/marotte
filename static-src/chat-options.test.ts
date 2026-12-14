// The chat-options menu: pins each row's dispatch (the card is TS-built, so this is also
// the markup test). The goal row's string is run through KAS's transcribed parser.
import { beforeEach, describe, expect, it, vi } from "vitest";
import { signal } from "@cplieger/reactive";

import { iconEl } from "./icon-el.js";
import { ICON_RENAME_UI } from "./icons.js";
import { uploadLimitHint } from "./upload-policy.js";
import { adoptChatMessaging } from "./chat-messaging.js";
import { compactionEntry, runAt, turnEntry } from "./__test-helpers__/run-order.js";

const {
  openFilePicker,
  openTangentChat,
  mergeTangentChat,
  openRunView,
  setSupervisedDispatch,
  setMessagingDispatch,
  compactDispatch,
  recipesDispatch,
  submitPrompt,
  submitLabelled,
  sendPromptTo,
  transportSend,
  toastError,
  chatNotice,
  collapseAll,
  renameDispatch,
  sessionDispatch,
  copyDispatch,
  downloadChatExport,
} = vi.hoisted(() => ({
  renameDispatch: vi.fn(),
  sessionDispatch: vi.fn(),
  copyDispatch: vi.fn(),
  downloadChatExport: vi.fn(),
  openFilePicker: vi.fn(),
  openTangentChat: vi.fn(),
  openRunView: vi.fn(),
  setSupervisedDispatch: vi.fn(),
  setMessagingDispatch: vi.fn(),
  compactDispatch: vi.fn(),
  recipesDispatch: vi.fn(),
  submitPrompt: vi.fn(),
  submitLabelled: vi.fn(),
  sendPromptTo: vi.fn(),
  transportSend: vi.fn(),
  toastError: vi.fn(),
  chatNotice: vi.fn(),
  collapseAll: vi.fn(),
  mergeTangentChat: vi.fn(),
}));

let activeID = "";
let supervised: boolean | undefined;
let messagingOff: boolean | undefined;
let thinking = false;
/** Bumped to re-run the card's effects after `thinking` changes, as a turn's end does. */
const busyTick = signal(0);
let messageCount = 3;
let tangent = false;
let compacting = false;
/** A compaction the reader pressed waits on the run order for the running turn's end. */
let compactQueued = false;
/** The queued compaction is paused by the reader's stop. */
let compactPaused = false;
/** The active chat's Bot summary; undefined for a regular chat. */
let bot:
  { state: "active"; idle_minutes: 0; rules: 1; rules_version: 1; spec_version: 0 } | undefined;

/** The active chat as the menu sees it; `message_count` unlocks the tangent row. */
function session():
  | {
      id: string;
      name: string;
      supervised_mode: boolean | undefined;
      messaging_off: boolean | undefined;
      message_count: number;
      tangent: boolean;
      compacting: boolean;
      run?: ReturnType<typeof runAt>;
      bot?: typeof bot;
    }
  | undefined {
  return activeID === ""
    ? undefined
    : {
        id: activeID,
        name: "My chat",
        supervised_mode: supervised,
        messaging_off: messagingOff,
        message_count: messageCount,
        tangent,
        compacting,
        ...(compactQueued && {
          run: runAt(
            1,
            [
              turnEntry("t1"),
              compactionEntry(
                "compact-1",
                compactPaused
                  ? { state: "paused", stop_paused: true, wait: { after: "paused" } }
                  : {},
              ),
            ],
            { cancel: "t1" },
          ),
        }),
        ...(bot === undefined ? {} : { bot }),
      };
}

vi.mock("./store.js", () => ({
  activeSession: {
    peek: () => session(),
    get value() {
      return session();
    },
  },
  isBusy: (id: string) => id === activeID && thinking,
  watchBusy: (id: string) => {
    void busyTick.value;
    return id === activeID && thinking;
  },
  isEmptyChat: (s: { message_count: number } | undefined) =>
    s === undefined || s.message_count === 0,
  // Present-but-inert so real-ESM linking succeeds; no case calls them.
  get: vi.fn(() => undefined),
  dropTurnLocally: vi.fn(),
  getActive: vi.fn(() => undefined),
  getSessions: vi.fn(() => []),
  tabStatusFor: vi.fn(() => ""),
}));
vi.mock("./pill-expand.js", () => ({ makeExpandable: vi.fn(), collapseAll }));
vi.mock("./files-picker.js", () => ({ openFilePicker }));
vi.mock("./chat.js", () => ({ openTangentChat }));
vi.mock("./tangent-merge.js", () => ({ mergeTangentChat }));
vi.mock("./run-view.js", () => ({ openRunView }));
vi.mock("./toast.js", () => ({ error: toastError, success: vi.fn(), info: vi.fn() }));
// A refusal about the active chat is named for it through the notice door.
vi.mock("./notice-subject.js", () => ({ chatNotice }));
vi.mock("./actions/chat.js", () => ({
  setSupervised: { dispatch: setSupervisedDispatch },
  setChatMessaging: { dispatch: setMessagingDispatch },
  compactChat: { dispatch: compactDispatch },
  renameChat: { dispatch: renameDispatch },
  downloadKiroSession: { dispatch: sessionDispatch },
  MAX_CHAT_NAME_UNITS: 128,
}));
vi.mock("./actions/messages.js", () => ({ copyClipboard: { dispatch: copyDispatch } }));
vi.mock("./chat-export.js", () => ({ downloadChatExport }));
vi.mock("./actions/runs.js", () => ({
  loadRecipes: { dispatch: recipesDispatch },
}));
// submit.ts alone decides prompt-versus-steer, so the goal row goes through it; the lower
// senders are mocked so a bypass is observable.
vi.mock("./submit.js", () => ({ submitPrompt, submitLabelled }));
vi.mock("./chat-commands.js", () => ({ sendPromptTo }));
vi.mock("./transport.js", () => ({ send: transportSend, newMessageID: () => "m-1" }));
// The pills' own selects, by the id the card names them with; role-picker-select.test.ts and
// profile-pill.test.ts pin what each one lists and sends.
const note = vi.hoisted(() => ({ text: "" }));
vi.mock("./role-picker.js", () => ({
  modeSelect: (id: string) => Object.assign(document.createElement("select"), { id }),
}));
vi.mock("./profile-pill.js", () => ({
  profileSelect: (id: string) => Object.assign(document.createElement("select"), { id }),
  profileNote: () => note.text,
  BUSY_NOTE: "Applies after this turn",
}));

const { movedPills } = await import("./pill-row-fit.js");

import type * as ChatOptionsModule from "./chat-options.js";

/**
 * Cache-buster for the re-imports below: `vi.resetModules()` does not re-evaluate in
 * Browser Mode (URL-keyed map), so busting the specifier mints a fresh instance (`.ts` for
 * coverage attribution). Only the module under test is busted, so `vi.mock` still applies.
 */
let bootSeq = 0;

/**
 * KAS's `parseGoalCommand`, transcribed verbatim from the 2.18.1 bundle
 * (`@kiro/agent/dist/server/acp-server.js`). The tests RUN it, so our reading of the regex
 * is not what is pinned. A null return sends the text to the MODEL as prose, so null is
 * never acceptable for anything the row sends.
 */
function parseGoalCommand(userText: string): { description: string; maxIterations: number } | null {
  const trimmed = userText.trim();
  if (!trimmed.startsWith("/goal ") && trimmed !== "/goal") {
    return null;
  }
  const body = trimmed.slice(6).trim();
  if (body === "") {
    return null;
  }
  const maxMatch = /\s+--max\s+(\d+)$/.exec(body);
  let maxIterations = 5;
  let description = body;
  if (maxMatch?.[1] !== undefined) {
    maxIterations = Math.min(Math.max(parseInt(maxMatch[1], 10), 1), 200);
    description = body.slice(0, maxMatch.index).trim();
  }
  if (description === "") {
    return null;
  }
  return { description, maxIterations };
}

/**
 * The minimum composer DOM initChatOptions touches, plus fresh module state. Returns the
 * initialised INSTANCE: the latch is module-level.
 */
async function mountMenu(): Promise<{ card: HTMLElement; mod: typeof ChatOptionsModule }> {
  document.body.innerHTML = `
    <span class="pill-slot">
      <button id="chat-options-btn" class="pill pill-expandable" type="button"></button>
      <span id="chat-options-card" class="pill-expand-content chat-options-card hidden"></span>
    </span>
  `;
  vi.resetModules();
  bootSeq++;
  const mod = (await import(
    /* @vite-ignore */ `./chat-options.ts?boot=${bootSeq}`
  )) as typeof ChatOptionsModule;
  mod.initChatOptions();
  return { card: document.getElementById("chat-options-card") as HTMLElement, mod };
}

function clickRow(card: HTMLElement, name: string): void {
  rowButton(card, name).click();
}

function rowButton(card: HTMLElement, name: string): HTMLButtonElement {
  for (const btn of Array.from(card.querySelectorAll<HTMLButtonElement>(".chat-opt-btn"))) {
    if (btn.querySelector(".chat-opt-name")?.textContent === name) {
      return btn;
    }
  }
  throw new Error(`no row named ${name}`);
}

beforeEach(() => {
  vi.clearAllMocks();
  submitLabelled.mockResolvedValue("sent");
  activeID = "c-active";
  supervised = false;
  messagingOff = undefined;
  adoptChatMessaging({ chat_messaging_enabled: true });
  thinking = false;
  compacting = false;
  compactQueued = false;
  compactPaused = false;
  messageCount = 3;
  tangent = false;
  bot = undefined;
  // Left armed: a regression reaching the recipe list proceeds to the explicit negative.
  recipesDispatch.mockResolvedValue({
    recipes: [
      { name: "publish", source: "bundled://publish" },
      { name: "goal", source: "bundled://goal", inputs: { goal: "string" } },
    ],
  });
});

describe("the chat-options menu", () => {
  // The two pills the prompt row can move here, six actions, then the switches: an addition or loss shows here. What
  // Send does mid-turn is Settings, General.
  it("holds exactly ten entries, the moved pills first and the switches last", async () => {
    const { card } = await mountMenu();
    const names = Array.from(card.querySelectorAll(".chat-opt-name")).map((n) => n.textContent);
    expect(names).toEqual([
      "Mode",
      "Security profile",
      "Attach a file",
      "Set a goal",
      "Start a tangent",
      "Merge into parent chat",
      "Compact the context",
      "Rename chat",
      "Supervised mode",
      "Messages between chats",
    ]);
  });

  // Chat options gains nothing for a Bot: Pause Bot and Resume Bot are the title bar's.
  it("holds the same entries in a Bot's chat, none of them pausing or resuming it", async () => {
    const { card: regular } = await mountMenu();
    const want = Array.from(regular.querySelectorAll(".chat-opt-name")).map((n) => n.textContent);
    bot = { state: "active", idle_minutes: 0, rules: 1, rules_version: 1, spec_version: 0 };
    const { card } = await mountMenu();
    const names = Array.from(card.querySelectorAll(".chat-opt-name")).map((n) => n.textContent);
    expect(names).toEqual(want);
    expect(card.textContent).not.toMatch(/\b(Pause|Resume)\b|Bot settings/);
  });

  // The switches are labels with a checkbox; the rest are buttons.
  it("renders the switches as labels with a checkbox and the rest as buttons", async () => {
    const { card } = await mountMenu();
    expect(card.querySelectorAll(".chat-opt-btn")).toHaveLength(6);
    for (const id of ["chat-opt-supervised", "chat-opt-messaging"]) {
      const row = card.querySelector<HTMLLabelElement>(`label.chat-opt-row[for="${id}"]`);
      expect(row?.querySelector<HTMLInputElement>("input")?.type, id).toBe("checkbox");
    }
  });

  // One stroke weight down the card: a glyph with its own width and stroke-width scales with the 1rem column.
  it("draws every leading glyph at the ui tier", async () => {
    const { card } = await mountMenu();
    const glyphs = Array.from(
      card.querySelectorAll(".chat-opt-icon > svg, .chat-opt-strip-icon > svg"),
    );
    expect(glyphs).toHaveLength(10);
    for (const glyph of glyphs) {
      expect(glyph.getAttribute("class")).toBe("ic-ui");
      expect(glyph.hasAttribute("stroke-width")).toBe(false);
    }
  });

  // A card of buttons inside its trigger <button> is invalid HTML (as in pill-expand.test.ts).
  it("keeps every row out of the trigger button", async () => {
    const { card } = await mountMenu();
    for (const btn of Array.from(card.querySelectorAll(".chat-opt-btn"))) {
      expect(btn.closest("#chat-options-btn")).toBeNull();
    }
  });

  // No em dashes in any hint, in either tangent state.
  it("carries no em dash in any hint, in either tangent state", async () => {
    for (const count of [0, 3]) {
      messageCount = count;
      const { card } = await mountMenu();
      for (const hint of Array.from(card.querySelectorAll(".chat-opt-hint"))) {
        expect(hint.textContent).not.toContain("\u2014");
      }
    }
  });
});

describe("the chat strip", () => {
  function strip(card: HTMLElement): HTMLButtonElement[] {
    return Array.from(card.querySelectorAll<HTMLButtonElement>(".chat-opt-strip-btn"));
  }

  it("leads the card with four captioned buttons, each with a full name", async () => {
    const { card } = await mountMenu();
    expect(card.firstElementChild?.classList.contains("chat-opt-strip")).toBe(true);
    expect(strip(card).map((b) => b.querySelector(".chat-opt-strip-caption")?.textContent)).toEqual(
      ["Link", "Markdown", "JSON", "Session"],
    );
    expect(strip(card).map((b) => b.getAttribute("aria-label"))).toEqual([
      "Copy link to this chat",
      "Export chat as Markdown",
      "Export chat as JSON",
      "Download Kiro session",
    ]);
  });

  it("copies the chat's full URL and flashes Copied", async () => {
    copyDispatch.mockImplementation((_t: string, o?: { onSuccess?: () => void }) => {
      o?.onSuccess?.();
      return Promise.resolve();
    });
    const { card } = await mountMenu();
    const link = strip(card)[0]!;
    link.click();
    expect(copyDispatch).toHaveBeenCalledWith(
      `${location.origin}/chat/c-active`,
      expect.objectContaining({ silent: true }),
    );
    expect(link.querySelector(".chat-opt-strip-caption")?.textContent).toBe("Copied");
  });

  it("routes the three downloads to their exports", async () => {
    const { card } = await mountMenu();
    const [, md, json, session] = strip(card);
    md!.click();
    json!.click();
    session!.click();
    expect(downloadChatExport).toHaveBeenNthCalledWith(1, "c-active", "My chat", "md");
    expect(downloadChatExport).toHaveBeenNthCalledWith(2, "c-active", "My chat", "json");
    expect(sessionDispatch).toHaveBeenCalledWith({ chatID: "c-active", name: "My chat" });
  });

  it("is unavailable with no chat", async () => {
    activeID = "";
    const { card } = await mountMenu();
    expect(strip(card).every((b) => b.disabled)).toBe(true);
  });
});

describe("rename chat", () => {
  it("leads its row with the app's one Rename icon", async () => {
    const { card } = await mountMenu();
    const glyph = rowButton(card, "Rename chat").querySelector(".chat-opt-icon svg");
    expect(glyph?.innerHTML).toBe(iconEl(ICON_RENAME_UI).innerHTML);
  });

  it("opens a bounded field holding the current name and sends the new one", async () => {
    const { card } = await mountMenu();
    clickRow(card, "Rename chat");
    const input = card.querySelector<HTMLInputElement>('input[aria-label="Chat name"]')!;
    expect(input.value).toBe("My chat");
    expect(input.maxLength).toBe(128);
    input.value = "  Release notes ";
    input.form!.requestSubmit();
    expect(renameDispatch).toHaveBeenCalledWith({ chatID: "c-active", name: "Release notes" });
  });

  it("sends nothing for an unchanged name", async () => {
    const { card } = await mountMenu();
    clickRow(card, "Rename chat");
    card.querySelector<HTMLInputElement>('input[aria-label="Chat name"]')!.form!.requestSubmit();
    expect(renameDispatch).not.toHaveBeenCalled();
  });

  it("names the chat when it refuses an empty name", async () => {
    const { card } = await mountMenu();
    clickRow(card, "Rename chat");
    const input = card.querySelector<HTMLInputElement>('input[aria-label="Chat name"]')!;
    input.value = "   ";
    input.form!.requestSubmit();
    expect(renameDispatch).not.toHaveBeenCalled();
    expect(chatNotice).toHaveBeenCalledWith("c-active", "Type a name first", "error");
  });
});

describe("attach a file", () => {
  // No await between the menu click and the picker open: a file input cannot regain the
  // gesture's activation window. Asserted SYNCHRONOUSLY for that reason.
  it("opens the picker synchronously on the click", async () => {
    const { card } = await mountMenu();
    clickRow(card, "Attach a file");
    expect(openFilePicker).toHaveBeenCalledTimes(1);
  });

  // The picker opens a modal over the composer; an expanded card left behind it
  // sits under the modal still carrying pointer-events.
  it("collapses the card before opening the modal", async () => {
    const { card } = await mountMenu();
    clickRow(card, "Attach a file");
    expect(collapseAll).toHaveBeenCalledTimes(1);
    expect(collapseAll.mock.invocationCallOrder[0]).toBeLessThan(
      openFilePicker.mock.invocationCallOrder[0] as number,
    );
  });

  // Against uploadLimitHint, not a copied numeral that could disagree with the pre-flight.
  it("states the upload cap on the row", async () => {
    const { card } = await mountMenu();
    const hint =
      rowButton(card, "Attach a file").querySelector(".chat-opt-hint")?.textContent ?? "";
    expect(hint).toContain(uploadLimitHint().toLowerCase());
    expect(hint).not.toContain("\u2014");
  });
});

describe("merge into parent chat", () => {
  function mergeRowOf(card: HTMLElement): HTMLElement | null {
    return rowButton(card, "Merge into parent chat").closest(".chat-opt-entry");
  }

  it("is offered on a tangent only", async () => {
    const plain = await mountMenu();
    expect(mergeRowOf(plain.card)?.classList.contains("hidden")).toBe(true);
    tangent = true;
    const forked = await mountMenu();
    expect(mergeRowOf(forked.card)?.classList.contains("hidden")).toBe(false);
  });

  it("merges the active tangent", async () => {
    tangent = true;
    const { card } = await mountMenu();
    clickRow(card, "Merge into parent chat");
    expect(mergeTangentChat).toHaveBeenCalledWith("c-active");
  });

  it("is unavailable mid-turn and says what unlocks it", async () => {
    tangent = true;
    thinking = true;
    const { card } = await mountMenu();
    const btn = rowButton(card, "Merge into parent chat");
    expect(btn.disabled).toBe(true);
    expect(btn.querySelector(".chat-opt-hint")?.textContent).toBe(
      "Wait for this turn to finish, then merge",
    );
  });
});

describe("start a tangent", () => {
  it("opens a tangent off the active chat", async () => {
    const { card } = await mountMenu();
    clickRow(card, "Start a tangent");
    expect(openTangentChat).toHaveBeenCalledWith("c-active");
    expect(collapseAll).toHaveBeenCalled();
  });

  // Unavailable, not error-toasting, with no conversation.
  it.each([
    ["a brand-new chat with no messages", "c-active", 0],
    ["no active chat at all", "", 3],
  ])("disables the row on %s", async (_desc, id, count) => {
    activeID = id;
    messageCount = count;
    const { card } = await mountMenu();
    expect(rowButton(card, "Start a tangent").disabled).toBe(true);
  });

  it("enables the row once the chat holds a conversation", async () => {
    const { card } = await mountMenu();
    expect(rowButton(card, "Start a tangent").disabled).toBe(false);
  });

  // The hint names what unlocks the row.
  it("swaps the hint for one naming what unlocks the row", async () => {
    messageCount = 0;
    const { card } = await mountMenu();
    const hint = rowButton(card, "Start a tangent").querySelector(".chat-opt-hint")?.textContent;
    expect(hint).toContain("Send a message first");
  });

  // The disabled attribute is the refusal, so a press says nothing.
  it("dispatches nothing and says nothing when pressed with no conversation", async () => {
    messageCount = 0;
    const { card } = await mountMenu();
    clickRow(card, "Start a tangent");
    expect(openTangentChat).not.toHaveBeenCalled();
    expect(toastError).not.toHaveBeenCalled();
    expect(chatNotice).not.toHaveBeenCalled();
  });

  it("refuses in the handler as well, so a stale enabled row cannot fork nothing", async () => {
    const { card } = await mountMenu();
    messageCount = 0;
    const btn = rowButton(card, "Start a tangent");
    btn.disabled = false;
    btn.click();
    expect(openTangentChat).not.toHaveBeenCalled();
    expect(chatNotice).toHaveBeenCalledTimes(1);
    expect(chatNotice).toHaveBeenCalledWith("c-active", expect.any(String), "error");
  });
});

describe("set a goal", () => {
  function openForm(card: HTMLElement): HTMLFormElement {
    clickRow(card, "Set a goal");
    const form = card.querySelector<HTMLFormElement>(".chat-opt-form");
    if (form === null) {
      throw new Error("the goal row opened no form");
    }
    return form;
  }

  function field(form: HTMLFormElement, label: string): HTMLInputElement {
    const input = form.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`);
    if (input === null) {
      throw new Error(`the goal form has no ${label} field`);
    }
    return input;
  }

  /** Fill the form and submit it. Returns the text the row sent, or undefined
   *  when it sent nothing at all. */
  function setGoal(card: HTMLElement, objective: string, cap = ""): string | undefined {
    const form = openForm(card);
    field(form, "Goal").value = objective;
    field(form, "Max iterations").value = cap;
    form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    const call = submitLabelled.mock.calls[0] as [string, string] | undefined;
    return call?.[1];
  }

  // The exact string and its parse: a null parse reaches the model as prose, a wrong one sets
  // a different goal.
  it("sends the objective alone when no cap is given", async () => {
    const { card } = await mountMenu();
    const sent = setGoal(card, "make the test suite pass");
    expect(sent).toBe("/goal make the test suite pass");
    expect(submitLabelled).toHaveBeenCalledWith(
      "c-active",
      "/goal make the test suite pass",
      "/goal make the test suite pass",
    );
    // No suffix, so KAS's own default applies rather than a number marotte
    // restates. 5 here is the parser's value, read back out of the parser.
    expect(parseGoalCommand(sent as string)).toEqual({
      description: "make the test suite pass",
      maxIterations: 5,
    });
  });

  it("appends the cap as the last thing in the command", async () => {
    const { card } = await mountMenu();
    const sent = setGoal(card, "make the test suite pass", "5");
    expect(sent).toBe("/goal make the test suite pass --max 5");
    // The regex is anchored at the end (`/\s+--max\s+(\d+)$/`), so a suffix that
    // is not last is not a cap at all — it becomes part of the objective.
    expect(sent as string).toMatch(/ --max 5$/);
    expect(parseGoalCommand(sent as string)).toEqual({
      description: "make the test suite pass",
      maxIterations: 5,
    });
  });

  // Clamped by marotte with KAS's arithmetic, so the suffix is always kept; `\d+` cannot
  // match `-3`, which would otherwise join the objective.
  it.each([
    ["0", 1],
    ["-3", 1],
    ["1", 1],
    ["7", 7],
    ["200", 200],
    ["201", 200],
    ["9000", 200],
  ])("clamps a cap of %s to %i", async (typed, want) => {
    const { card } = await mountMenu();
    const sent = setGoal(card, "ship it", typed);
    expect(sent).toBe(`/goal ship it --max ${want}`);
    expect(parseGoalCommand(sent as string)?.maxIterations).toBe(want);
  });

  // A non-integer cap is DROPPED: `--max soon` would become part of the objective.
  it.each([
    ["a word", "soon"],
    ["a fraction", "5.5"],
    ["whitespace", "   "],
    ["a numeral with units", "5 iterations"],
  ])("ignores %s as a cap", async (_desc, typed) => {
    const { card } = await mountMenu();
    const sent = setGoal(card, "ship it", typed);
    expect(sent).toBe("/goal ship it");
    expect(parseGoalCommand(sent as string)?.description).toBe("ship it");
  });

  // No recipe route: a launch by source ran to 200 iterations whatever was asked.
  it("fetches no recipe and opens no run", async () => {
    const { card } = await mountMenu();
    setGoal(card, "ship it", "5");
    expect(recipesDispatch).not.toHaveBeenCalled();
    expect(openRunView).not.toHaveBeenCalled();
  });

  // Labelled, so composer history and rewind treat it as generated; the label is the command, so
  // the transcript shows what was sent. Typing the same command is still the reader's.
  it("sends a labelled prompt, never one typed in the composer", async () => {
    const { card } = await mountMenu();
    setGoal(card, "ship it");
    expect(submitLabelled).toHaveBeenCalledTimes(1);
    expect(submitPrompt).not.toHaveBeenCalled();
    expect(sendPromptTo).not.toHaveBeenCalled();
    expect(transportSend).not.toHaveBeenCalled();
  });

  // A bare `/goal` parses to null and would reach the model; refused here instead.
  it.each([
    ["empty", ""],
    ["whitespace only", "   "],
  ])("refuses a %s objective rather than sending an unparseable command", async (_d, objective) => {
    const { card } = await mountMenu();
    expect(setGoal(card, objective)).toBeUndefined();
    expect(submitLabelled).not.toHaveBeenCalled();
    expect(chatNotice).toHaveBeenCalledWith("c-active", expect.any(String), "error");
  });

  // Mid-turn Send means STEER, and parseGoalCommand only runs on `session/prompt`.
  it("refuses while a turn is running", async () => {
    thinking = true;
    const { card } = await mountMenu();
    expect(setGoal(card, "ship it")).toBeUndefined();
    expect(submitLabelled).not.toHaveBeenCalled();
    expect(chatNotice).toHaveBeenCalledWith("c-active", expect.any(String), "error");
  });

  it("refuses when no chat is active", async () => {
    activeID = "";
    const { card } = await mountMenu();
    expect(setGoal(card, "ship it")).toBeUndefined();
    expect(submitLabelled).not.toHaveBeenCalled();
    expect(toastError).toHaveBeenCalledTimes(1);
  });

  // No clear verb: `/goal clear` would be a goal named "clear". Stopping is cancelling the run.
  it("offers no clear verb and composes none", async () => {
    const { card } = await mountMenu();
    const form = openForm(card);
    expect(Array.from(form.querySelectorAll("button")).map((b) => b.textContent)).toEqual([
      "Set goal",
    ]);
    expect((card.textContent ?? "").toLowerCase()).not.toContain("clear");
    for (const btn of Array.from(card.querySelectorAll<HTMLButtonElement>(".chat-opt-btn"))) {
      btn.click();
    }
    for (const call of submitLabelled.mock.calls as [string, string][]) {
      expect(parseGoalCommand(call[1])?.description).not.toBe("clear");
    }
  });

  // Inline, not a modal — the Workflows tab's idiom. A second click closes the
  // form, so the row is a toggle rather than a form-stacker.
  it("toggles the inline form rather than stacking one per click", async () => {
    const { card } = await mountMenu();
    clickRow(card, "Set a goal");
    expect(card.querySelectorAll(".chat-opt-form")).toHaveLength(1);
    clickRow(card, "Set a goal");
    expect(card.querySelectorAll(".chat-opt-form")).toHaveLength(0);
  });

  // The card outlives every chat switch (it is built once at init), so the chat id
  // has to be read when the form is submitted rather than when it was built.
  it("sends to the chat that is active at submit time", async () => {
    const { card } = await mountMenu();
    const form = openForm(card);
    field(form, "Goal").value = "ship it";
    activeID = "c-other";
    form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    expect(submitLabelled).toHaveBeenCalledWith("c-other", "/goal ship it", "/goal ship it");
  });
});

describe("a refused goal", () => {
  // The form leaves before the POST settles; a refusal puts it back with what the reader typed.
  it("brings the form back holding the objective and the cap", async () => {
    submitLabelled.mockResolvedValueOnce("failed");
    const { card } = await mountMenu();
    clickRow(card, "Set a goal");
    const form = card.querySelector<HTMLFormElement>(".chat-opt-form");
    if (form === null) {
      throw new Error("the goal row opened no form");
    }
    (form.querySelector('input[aria-label="Goal"]') as HTMLInputElement).value = "ship it";
    (form.querySelector('input[aria-label="Max iterations"]') as HTMLInputElement).value = "5";
    form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    await vi.waitFor(() => {
      expect(card.querySelector(".chat-opt-form")).not.toBeNull();
    });
    const back = card.querySelector<HTMLFormElement>(".chat-opt-form");
    expect((back?.querySelector('input[aria-label="Goal"]') as HTMLInputElement).value).toBe(
      "ship it",
    );
    expect(
      (back?.querySelector('input[aria-label="Max iterations"]') as HTMLInputElement).value,
    ).toBe("5");
  });
});

// The card is shared by every chat, so a refusal that lands after a switch must not bring one chat's goal into
// another's form; it waits for its own chat's next open, and a form already open keeps what it holds.
describe("a goal refused after a chat switch", () => {
  async function submitThenSwitch(
    openInB: boolean,
  ): Promise<{ card: HTMLElement; refuse: () => void }> {
    let refuse: () => void = () => undefined;
    submitLabelled.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          refuse = () => {
            resolve("failed");
          };
        }),
    );
    const { card } = await mountMenu();
    clickRow(card, "Set a goal");
    const form = card.querySelector<HTMLFormElement>(".chat-opt-form");
    if (form === null) {
      throw new Error("the goal row opened no form");
    }
    (form.querySelector('input[aria-label="Goal"]') as HTMLInputElement).value = "ship it";
    form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    activeID = "c-other";
    if (openInB) {
      clickRow(card, "Set a goal");
      (card.querySelector('input[aria-label="Goal"]') as HTMLInputElement).value = "B's goal";
    }
    return { card, refuse };
  }

  it.each([
    ["closed", false],
    ["open", true],
  ])(
    "keeps A's objective out of B's form when B's form is %s, and gives it back in A",
    async (_d, openInB) => {
      const { card, refuse } = await submitThenSwitch(openInB);
      refuse();
      await new Promise((r) => setTimeout(r, 0));
      const goals = [...card.querySelectorAll<HTMLInputElement>('input[aria-label="Goal"]')].map(
        (i) => i.value,
      );
      expect(goals).toEqual(openInB ? ["B's goal"] : []);

      card.querySelector(".chat-opt-form")?.remove();
      activeID = "c-active";
      clickRow(card, "Set a goal");
      expect((card.querySelector('input[aria-label="Goal"]') as HTMLInputElement).value).toBe(
        "ship it",
      );
    },
  );
});

// A refusal is kept per submission and a restored form belongs to the chat it was restored for.
describe("refused goals kept per submission", () => {
  function fill(card: HTMLElement, goal: string): void {
    const form = card.querySelector<HTMLFormElement>(".chat-opt-form");
    if (form === null) {
      throw new Error("no goal form open");
    }
    (form.querySelector('input[aria-label="Goal"]') as HTMLInputElement).value = goal;
    form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  }

  it("keeps two refusals from one chat, each for its own next open", async () => {
    const resolvers: (() => void)[] = [];
    submitLabelled.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolvers.push(() => {
            resolve("failed");
          });
        }),
    );
    try {
      const { card } = await mountMenu();
      clickRow(card, "Set a goal");
      fill(card, "first");
      clickRow(card, "Set a goal");
      fill(card, "second");
      activeID = "c-other";
      for (const r of resolvers) {
        r();
      }
      await new Promise((r) => setTimeout(r, 0));
      activeID = "c-active";
      const opened: string[] = [];
      for (let i = 0; i < 2; i++) {
        clickRow(card, "Set a goal");
        opened.push((card.querySelector('input[aria-label="Goal"]') as HTMLInputElement).value);
        card.querySelector(".chat-opt-form")?.remove();
      }
      expect(opened).toEqual(["first", "second"]);
    } finally {
      submitLabelled.mockReset();
    }
  });

  // A refusal that can be shown at once still waits its turn: G1 refused while another chat was active comes back
  // before G2, refused after the return.
  it("shows the older refusal first when a newer one lands in view", async () => {
    const resolvers: (() => void)[] = [];
    submitLabelled.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolvers.push(() => {
            resolve("failed");
          });
        }),
    );
    try {
      const { card } = await mountMenu();
      clickRow(card, "Set a goal");
      fill(card, "first");
      clickRow(card, "Set a goal");
      fill(card, "second");
      activeID = "c-other";
      resolvers[0]?.();
      await new Promise((r) => setTimeout(r, 0));
      activeID = "c-active";
      resolvers[1]?.();
      await new Promise((r) => setTimeout(r, 0));
      const goal = (): string =>
        (card.querySelector('input[aria-label="Goal"]') as HTMLInputElement | null)?.value ?? "";
      expect(goal()).toBe("first");
      card.querySelector(".chat-opt-form")?.remove();
      clickRow(card, "Set a goal");
      expect(goal()).toBe("second");
    } finally {
      submitLabelled.mockReset();
    }
  });

  it("sends a form restored in one chat to that chat after a switch", async () => {
    submitLabelled.mockResolvedValueOnce("failed");
    const { card } = await mountMenu();
    clickRow(card, "Set a goal");
    fill(card, "ship it");
    await vi.waitFor(() => {
      expect(card.querySelector(".chat-opt-form")).not.toBeNull();
    });
    activeID = "c-other";
    submitLabelled.mockResolvedValueOnce("sent");
    fill(card, "ship it");
    expect(submitLabelled).toHaveBeenLastCalledWith("c-active", "/goal ship it", "/goal ship it");
  });
});

describe("compact the context", () => {
  // The row is the second door onto the action `/compact` already dispatches, so
  // what matters is that it reaches THAT action once with the active chat's id.
  it("dispatches the shared compact action for the active chat", async () => {
    const { card } = await mountMenu();
    clickRow(card, "Compact the context");
    expect(compactDispatch).toHaveBeenCalledTimes(1);
    expect(compactDispatch).toHaveBeenCalledWith({ chatID: "c-active" });
    expect(collapseAll).toHaveBeenCalled();
  });

  // The one refusal the client sees before sending; disabled like the tangent row.
  it.each([
    ["a brand-new chat with no messages", "c-active", 0, false],
    ["no active chat at all", "", 3, false],
  ])("disables the row on %s", async (_desc, id, count, busy) => {
    activeID = id;
    messageCount = count;
    thinking = busy;
    const { card } = await mountMenu();
    expect(rowButton(card, "Compact the context").disabled).toBe(true);
  });

  it("enables the row on an idle chat that holds a conversation", async () => {
    const { card } = await mountMenu();
    expect(rowButton(card, "Compact the context").disabled).toBe(false);
  });

  // A press while one compaction runs at rest or waits would only summarize a summary.
  it.each([
    ["a compaction running at rest", false, true, false],
    ["a compaction already queued", true, false, true],
  ])("disables the row during %s", async (_desc, busy, running, queued) => {
    thinking = busy;
    compacting = running;
    compactQueued = queued;
    const { card } = await mountMenu();
    expect(rowButton(card, "Compact the context").disabled).toBe(true);
  });

  // Mid-turn the press goes on the run order, which runs it when the turn ends, kiro-cli's own summary inside that
  // turn included.
  it.each([
    ["mid-turn", false],
    ["during kiro-cli's summary inside the turn", true],
  ])("keeps the row enabled %s and dispatches the compact action", async (_desc, running) => {
    thinking = true;
    compacting = running;
    const { card } = await mountMenu();
    expect(rowButton(card, "Compact the context").disabled).toBe(false);
    clickRow(card, "Compact the context");
    expect(compactDispatch).toHaveBeenCalledExactlyOnceWith({ chatID: "c-active" });
    expect(chatNotice).not.toHaveBeenCalled();
  });

  // Each hint says what a press does now, or when the row comes back.
  it.each([
    ["Send a message first", 0, false, false, false, false],
    ["Runs when this turn ends", 3, true, false, false, false],
    ["Runs when this turn ends", 3, true, true, false, false],
    ["Compacting the context now", 3, false, true, false, false],
    ["Queued to run when this turn ends", 3, true, false, true, false],
    ["Paused by Stop", 3, false, false, true, true],
  ])("swaps the hint to name %s", async (fragment, count, busy, running, queued, paused) => {
    messageCount = count;
    thinking = busy;
    compacting = running;
    compactQueued = queued;
    compactPaused = paused;
    const { card } = await mountMenu();
    const hint = rowButton(card, "Compact the context").querySelector(".chat-opt-hint");
    expect(hint?.textContent).toContain(fragment);
  });

  // The disabled attribute IS the refusal, so pressing it says nothing at all.
  it("dispatches nothing and says nothing when pressed with no conversation", async () => {
    messageCount = 0;
    const { card } = await mountMenu();
    clickRow(card, "Compact the context");
    expect(compactDispatch).not.toHaveBeenCalled();
    expect(toastError).not.toHaveBeenCalled();
    expect(chatNotice).not.toHaveBeenCalled();
  });

  it.each([
    ["with no conversation", 0, false, false],
    ["while the chat's compaction runs", 3, true, false],
    ["while a compaction is queued", 3, false, true],
  ])(
    "refuses in the handler as well when a stale row is enabled %s",
    async (_d, count, running, queued) => {
      const { card } = await mountMenu();
      messageCount = count;
      thinking = queued;
      compacting = running;
      compactQueued = queued;
      const btn = rowButton(card, "Compact the context");
      btn.disabled = false;
      btn.click();
      expect(compactDispatch).not.toHaveBeenCalled();
      expect(chatNotice).toHaveBeenCalledTimes(1);
      expect(chatNotice).toHaveBeenCalledWith("c-active", expect.any(String), "error");
    },
  );

  // The card is built once at init and outlives every chat switch.
  it("compacts the chat that is active at click time", async () => {
    const { card } = await mountMenu();
    activeID = "c-other";
    clickRow(card, "Compact the context");
    expect(compactDispatch).toHaveBeenCalledWith({ chatID: "c-other" });
  });

  // No second action, and no other verb: this row is a door onto chat.compact.
  it("adds no second send path", async () => {
    const { card } = await mountMenu();
    clickRow(card, "Compact the context");
    expect(submitPrompt).not.toHaveBeenCalled();
    expect(sendPromptTo).not.toHaveBeenCalled();
    expect(transportSend).not.toHaveBeenCalled();
  });
});

describe("supervised mode", () => {
  it("dispatches the toggle for the active chat", async () => {
    const { card } = await mountMenu();
    const box = card.querySelector<HTMLInputElement>("#chat-opt-supervised");
    box!.checked = true;
    box!.dispatchEvent(new Event("change"));
    expect(setSupervisedDispatch).toHaveBeenCalledWith({ chatID: "c-active", enabled: true });
  });

  // No chat: the visual resets and nothing persists; the new-chat default lives in Settings.
  it("resets the visual and persists nothing with no active chat", async () => {
    activeID = "";
    const { card } = await mountMenu();
    const box = card.querySelector<HTMLInputElement>("#chat-opt-supervised");
    box!.checked = true;
    box!.dispatchEvent(new Event("change"));
    expect(setSupervisedDispatch).not.toHaveBeenCalled();
    expect(box!.checked).toBe(false);
  });
});

describe("messages between chats", () => {
  function messagingRow(card: HTMLElement): HTMLLabelElement {
    const row = card.querySelector<HTMLLabelElement>(
      'label.chat-opt-row[for="chat-opt-messaging"]',
    );
    if (row === null) {
      throw new Error("no messaging row");
    }
    return row;
  }
  const box = (card: HTMLElement): HTMLInputElement =>
    messagingRow(card).querySelector<HTMLInputElement>("#chat-opt-messaging")!;
  const hint = (card: HTMLElement): string =>
    messagingRow(card).querySelector(".chat-opt-hint")?.textContent ?? "";

  it("shows Messages between chats only while the Settings switch is on", async () => {
    adoptChatMessaging({ chat_messaging_enabled: false });
    const { card } = await mountMenu();
    expect(messagingRow(card).classList.contains("hidden")).toBe(true);
    adoptChatMessaging({ chat_messaging_enabled: true });
    expect(messagingRow(card).classList.contains("hidden")).toBe(false);
    adoptChatMessaging({ chat_messaging_enabled: false });
    expect(messagingRow(card).classList.contains("hidden")).toBe(true);
  });

  it("dispatches the messaging toggle for the active chat, checked by default", async () => {
    const { card } = await mountMenu();
    expect(box(card).checked).toBe(true);
    box(card).checked = false;
    box(card).dispatchEvent(new Event("change"));
    expect(setMessagingDispatch).toHaveBeenCalledWith({ chatID: "c-active", enabled: false });
  });

  it("is unchecked for a chat that turned it off", async () => {
    messagingOff = true;
    const { card } = await mountMenu();
    expect(box(card).checked).toBe(false);
  });

  it("says the messaging change applies after this turn while busy", async () => {
    thinking = true;
    const { card } = await mountMenu();
    expect(hint(card)).toBe("Applies after this turn");
    thinking = false;
    busyTick.value++;
    expect(hint(card)).toBe("Let other chats message this one, and let its agent message them");
  });

  // No chat: the visual resets and nothing persists.
  it("resets the visual and persists nothing with no active chat", async () => {
    activeID = "";
    const { card } = await mountMenu();
    box(card).checked = true;
    box(card).dispatchEvent(new Event("change"));
    expect(setMessagingDispatch).not.toHaveBeenCalled();
    expect(box(card).checked).toBe(false);
  });
});

// initChatOptions is called once from app.ts, but the latch is what makes a
// second call safe — without it a re-init would append a second set of rows.
describe("a pill the prompt row moved here", () => {
  function selectRow(card: HTMLElement, id: string): HTMLElement {
    const select = card.querySelector<HTMLSelectElement>(`select#${id}`);
    if (select === null) {
      throw new Error(`no select #${id}`);
    }
    return select.closest(".chat-opt-select-row") as HTMLElement;
  }
  const shownRows = (card: HTMLElement): string[] =>
    ["chat-opt-mode", "chat-opt-profile"].filter(
      (id) => !selectRow(card, id).classList.contains("hidden"),
    );

  it("shows Mode, then Security profile, only while the row has moved them, named by the pill's name", async () => {
    movedPills.value = [];
    const { card } = await mountMenu();
    expect(shownRows(card)).toEqual([]);
    movedPills.value = ["mode"];
    expect(shownRows(card)).toEqual(["chat-opt-mode"]);
    movedPills.value = ["mode", "profile"];
    expect(shownRows(card)).toEqual(["chat-opt-mode", "chat-opt-profile"]);
    const mode = card.querySelector<HTMLSelectElement>("select#chat-opt-mode")!;
    const profile = card.querySelector<HTMLSelectElement>("select#chat-opt-profile")!;
    expect([...mode.labels].map((l) => l.textContent)).toEqual(["Mode"]);
    expect([...profile.labels].map((l) => l.textContent)).toEqual(["Security profile"]);
    movedPills.value = [];
    expect(shownRows(card), "both back on the row").toEqual([]);
  });

  it("says under the profile select that a pick waits for the running turn", async () => {
    note.text = "Applies after this turn";
    movedPills.value = ["mode", "profile"];
    const { card } = await mountMenu();
    const profile = card.querySelector<HTMLSelectElement>("select#chat-opt-profile")!;
    const described = document.getElementById(profile.getAttribute("aria-describedby") ?? "");
    expect(described?.textContent).toBe("Applies after this turn");
    expect(described?.classList.contains("hidden")).toBe(false);
    note.text = "";
    movedPills.value = [];
  });
});

describe("initChatOptions", () => {
  it("is idempotent", async () => {
    const { card, mod } = await mountMenu();
    mod.initChatOptions();
    expect(card.querySelectorAll(".chat-opt-name")).toHaveLength(10);
  });
});
