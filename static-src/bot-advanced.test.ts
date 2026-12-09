// The Advanced page (design.md §9.3 "The Advanced page"): the Bot's whole setup at /chat/{id}/bot, one form with one
// Save, reached from the simple setup's Advanced setup link and left through Simple setup, Back, Escape or the ×.
// Real store, actions, stylesheet and authored markup; the transport, the network seam, the router's history writes
// and the confirm dialog are faked.
import { describe, it, expect, vi, beforeAll, afterAll, beforeEach, afterEach } from "vitest";
import { userEvent } from "vitest/browser";
import type * as Confirm from "./confirm.js";
import type { Confirmation } from "./confirm.js";
import type * as Router from "./router.js";
import type * as SettingsHighlight from "./settings-highlight.js";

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
vi.mock("./settings-highlight.js", async (importOriginal) => ({
  ...(await importOriginal<typeof SettingsHighlight>()),
  openSetting: vi.fn(),
}));

import { pushRoute, replaceRoute } from "./router.js";
import { openSetting } from "./settings-highlight.js";
import { error as toastError } from "./toast.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { _resetBotSetupForTest, closeBotSetup, initBotSetup } from "./bot-setup.js";
import {
  _resetBotAdvancedForTest,
  closeBotAdvanced,
  initBotAdvanced,
  openBotAdvanced,
} from "./bot-advanced.js";
import { confirmBusyClose } from "./close-busy.js";
import { RETRY_LABEL, setCatalogModels, setCatalogPhase } from "./model-list.js";
import { shownSettingsSignal } from "./persist.js";
import { setPainted, setSessions } from "./store.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { _resetForTest as resetAnnounce, mountLiveRegions } from "./legacy-ui/announce.js";
import {
  restoreBrowserLanguages,
  setBrowserLanguages,
} from "./__test-helpers__/browser-languages.js";
import {
  checkIn,
  commands,
  every,
  installServer,
  mockSend,
  mountChatView,
  movedSession,
  resetServer,
  deferred,
  rule,
  saves,
  server,
  session,
  setupOf,
  writeBeside,
} from "./__test-helpers__/bot-server.js";
import {
  announced,
  button,
  buttons,
  described,
  field,
  followAdvanced,
  openBotPage,
  page,
  pageShown,
  showDraft,
  simple,
  simpleShown,
  type,
  unsaved,
  visible,
} from "./__test-helpers__/bot-page.js";
import type { BotSetup } from "./wire/types.gen.js";
import { unsavedOwners } from "./unsaved.js";

const LEAVE: Confirmation = {
  title: "Leave without saving?",
  body: "Your changes on this page are lost.",
  confirmLabel: "Leave",
  cancelLabel: "Stay",
};

const MODELS = [
  {
    model_id: "claude-sonnet-4.5",
    model_name: "Claude Sonnet 4.5",
    effort_tiers: ["low", "medium", "high"],
  },
  { model_id: "claude-haiku-4.5", model_name: "Claude Haiku 4.5" },
];

let style: HTMLStyleElement;
let shell: HTMLElement;
let releaseRegions: () => void = () => undefined;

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
  setCatalogModels(MODELS);
  setCatalogPhase("ready");
  shownSettingsSignal.value = settingsPayload();
  resetServer();
  installServer();
});

afterEach(async () => {
  vi.useRealTimers();
  mockConfirm.mockResolvedValue(true);
  await closeBotAdvanced();
  closeBotSetup();
  setPainted("");
  setSessions([]);
  _resetBotAdvancedForTest();
  _resetBotSetupForTest();
  setCatalogModels([]);
  shownSettingsSignal.value = null;
  releaseRegions();
  resetAnnounce();
  restoreBrowserLanguages();
});

// ---- reaching the page --------------------------------------------------------------------------

describe("Advanced setup", () => {
  it("is a link to the Bot's page, and following it pushes that page and shows it", async () => {
    await showDraft();
    const link = simple().querySelector("a.bot-setup-advanced") as HTMLAnchorElement;
    expect(new URL(link.href).pathname).toBe("/chat/c-draft/bot");
    await followAdvanced();
    expect(pushRoute).toHaveBeenCalledWith({ kind: "chat", id: "c-draft", bot: true });
    expect(simpleShown()).toBe(false);
  });

  it("opens on its own for a reload or a link to the page", async () => {
    server.setup = setupOf("active", [rule("R1", checkIn())]);
    setSessions([session("c-bot", "active")]);
    setPainted("c-bot");
    openBotAdvanced("c-bot");
    await vi.waitFor(() => {
      expect(pageShown()).toBe(true);
      expect(field<HTMLTextAreaElement>("Goal").value).toBe(server.setup.bot?.goal);
    });
  });

  it("reads the Bot a second time when its first read fails, and shows it", async () => {
    server.setup = setupOf("active", [rule("R1", checkIn())]);
    server.failSetup = 1;
    setSessions([session("c-bot", "active")]);
    setPainted("c-bot");
    openBotAdvanced("c-bot");
    await vi.waitFor(() => {
      expect(page().getAttribute("aria-busy")).toBe("false");
    });
    expect(field<HTMLTextAreaElement>("Goal").value).toBe(server.setup.bot?.goal);
    expect(server.setupReads).toBe(2);
    expect(buttons(page(), "Retry")).toEqual([]);
    expect(vi.mocked(toastError)).not.toHaveBeenCalled();
  });

  it("says it could not read the Bot after a second failed read, and Retry reads it again", async () => {
    server.setup = setupOf("active", [rule("R1", checkIn())]);
    server.failSetup = 2;
    setSessions([session("c-bot", "active")]);
    setPainted("c-bot");
    openBotAdvanced("c-bot");
    await vi.waitFor(() => {
      expect(buttons(page(), "Retry")).toHaveLength(1);
    });
    expect(server.setupReads).toBe(2);
    expect(page().textContent).toContain("Could not read this Bot.");
    expect(page().getAttribute("aria-busy")).toBe("true");
    expect(vi.mocked(toastError)).not.toHaveBeenCalled();
    button("Retry").click();
    await vi.waitFor(() => {
      expect(page().getAttribute("aria-busy")).toBe("false");
    });
    expect(field<HTMLTextAreaElement>("Goal").value).toBe(server.setup.bot?.goal);
    expect(server.setupReads).toBe(3);
    expect(buttons(page(), "Retry")).toEqual([]);
    expect(page().textContent).not.toContain("Could not read this Bot.");
  });

  it("fills the chat area with one centred column of at most 56rem, the transcript hidden", async () => {
    await openBotPage();
    const wrap = (document.getElementById("messages-wrap") as HTMLElement).getBoundingClientRect();
    const own = page().getBoundingClientRect();
    expect([own.left, own.top, own.width]).toEqual([wrap.left, wrap.top, wrap.width]);
    const col = (page().querySelector(".bot-adv-col") as HTMLElement).getBoundingClientRect();
    const rem = parseFloat(getComputedStyle(document.documentElement).fontSize);
    expect(col.width).toBeCloseTo(Math.min(56 * rem, wrap.width), 0);
    expect(col.left - wrap.left).toBeCloseTo(wrap.right - col.right, 0);
    expect((document.getElementById("messages-wrap") as HTMLElement).inert).toBe(true);
    expect(getComputedStyle(page()).overflowY).toBe("auto");
  });
});

// ---- what the page holds ------------------------------------------------------------------------

describe("the page", () => {
  it("reads top to bottom: the bar, Goal, Rules, This Bot", async () => {
    await openBotPage();
    const order = [
      page().querySelector("a.bot-adv-back"),
      page().querySelector(".bot-adv-name"),
      button("Save changes"),
      field("Goal"),
      [...page().querySelectorAll("h2")].find((h) => h.textContent.trim() === "Rules"),
      button("Add rule"),
      [...page().querySelectorAll("h2")].find((h) => h.textContent.trim() === "This Bot"),
    ];
    expect(order.every((e) => e !== null && e !== undefined)).toBe(true);
    for (let i = 1; i < order.length; i++) {
      const before = order[i - 1] as Element;
      const after = order[i] as Element;
      expect(before.compareDocumentPosition(after) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
  });

  it("names the Bot in an editable title and labels its back link Simple setup", async () => {
    await openBotPage();
    const name = page().querySelector(".bot-adv-name") as HTMLInputElement;
    expect(name.value).toBe("Inbox triage");
    expect(name.getAttribute("aria-label")).toBe("Name");
    const back = page().querySelector("a.bot-adv-back") as HTMLAnchorElement;
    expect(back.textContent.trim()).toBe("Simple setup");
    expect(new URL(back.href).pathname).toBe("/chat/c-bot");
  });

  it("draws the bar's link, title and button at one height", async () => {
    await openBotPage();
    const height = (e: Element | null | undefined): number => e!.getBoundingClientRect().height;
    const save = height(button("Save changes"));
    expect(height(page().querySelector("a.bot-adv-back"))).toBeCloseTo(save, 0);
    expect(height(page().querySelector(".bot-adv-name"))).toBeCloseTo(save, 0);
  });

  it("offers Create bot on a draft and Save changes on a started Bot, one each", async () => {
    await showDraft();
    await followAdvanced();
    expect(buttons(page(), "Create bot")).toHaveLength(1);
    expect(buttons(page(), "Save changes")).toEqual([]);
    mockConfirm.mockResolvedValue(true);
    await closeBotAdvanced();
    await openBotPage();
    expect(buttons(page(), "Save changes")).toHaveLength(1);
    expect(buttons(page(), "Create bot")).toEqual([]);
  });

  it("draws no Cancel, Discard or Delete", async () => {
    await openBotPage();
    for (const name of ["Cancel", "Discard", "Delete", "Delete Bot"]) {
      expect(buttons(page(), name), name).toEqual([]);
    }
  });

  it("holds the Bot's memory switch, on, with the file's size, View and Clear memory", async () => {
    await openBotPage([rule("R1", checkIn())], { memory_file: { bytes: 4096, updated_at: 1 } });
    const memory = field("Keep a memory file");
    expect(memory.getAttribute("role")).toBe("switch");
    expect(memory.checked).toBe(true);
    expect(page().querySelector(".bot-adv-memory-size")?.textContent.trim()).toBe("4.0 KB");
    expect(buttons(page(), "View")).toHaveLength(1);
    expect(buttons(page(), "Clear memory")).toHaveLength(1);
  });

  it("offers no View or Clear memory before the file exists", async () => {
    await openBotPage([rule("R1", checkIn())]);
    expect(field("Keep a memory file").checked).toBe(true);
    expect(buttons(page(), "View")).toEqual([]);
    expect(buttons(page(), "Clear memory")).toEqual([]);
  });

  it("shows the memory file's notes on View", async () => {
    await openBotPage([rule("R1", checkIn())], { memory_file: { bytes: 4096, updated_at: 1 } });
    button("View").click();
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-memory-text")?.textContent).toBe(server.memory.text);
    });
  });

  it("clears the memory file after asking, and shows its new size", async () => {
    await openBotPage([rule("R1", checkIn())], { memory_file: { bytes: 4096, updated_at: 1 } });
    mockConfirm.mockResolvedValueOnce(true);
    button("Clear memory").click();
    await vi.waitFor(() => {
      expect(commands("bot_clear_memory")).toHaveLength(1);
    });
    expect(mockConfirm.mock.calls[0]?.[0]).toMatchObject({
      confirmLabel: "Clear memory",
      variant: "destructive",
    });
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-memory-size")?.textContent.trim()).toBe("10 B");
    });
    expect(unsaved()).toBe("");
  });

  it("clears nothing when the ask is declined", async () => {
    await openBotPage([rule("R1", checkIn())], { memory_file: { bytes: 4096, updated_at: 1 } });
    button("Clear memory").click();
    await vi.waitFor(() => {
      expect(mockConfirm).toHaveBeenCalledOnce();
    });
    expect(commands("bot_clear_memory")).toEqual([]);
  });

  it("holds Custom steering with its help line", async () => {
    await openBotPage();
    const steering = field<HTMLTextAreaElement>("Custom steering");
    expect(steering.value).toBe("Answer in French.");
    expect(described(steering)).toContain(
      "Rules this Bot follows on top of your workspace steering",
    );
  });

  it("picks the model from the catalog, then its effort from that model's tiers", async () => {
    await openBotPage();
    const model = field<HTMLSelectElement>("Model");
    expect([...model.options].map((o) => o.text)).toEqual([
      "Claude Sonnet 4.5",
      "Claude Haiku 4.5",
    ]);
    expect(model.value).toBe("claude-sonnet-4.5");
    const effort = field<HTMLSelectElement>("Effort");
    expect([...effort.options].map((o) => o.value)).toEqual(["low", "medium", "high"]);
    expect(effort.value).toBe("high");
    model.value = "claude-haiku-4.5";
    model.dispatchEvent(new Event("change", { bubbles: true }));
    expect(() => field("Effort")).toThrow();
  });

  it.each([
    ["unknown", "Loading models…", false],
    ["ready", "No models available yet.", true],
    ["unavailable", "Could not load the model list.", true],
  ] as const)(
    "says the catalog's %s state where the model list would be",
    async (phase, text, retry) => {
      setCatalogModels([]);
      setCatalogPhase(phase);
      await openBotPage();
      expect(page().querySelector(".bot-adv-model-notice")?.textContent).toContain(text);
      expect(buttons(page(), RETRY_LABEL)).toHaveLength(retry ? 1 : 0);
    },
  );

  it("holds the Supervised switch, off as the Bot's chat has it", async () => {
    await openBotPage();
    const supervised = field("Supervised");
    expect(supervised.getAttribute("role")).toBe("switch");
    expect(supervised.checked).toBe(false);
  });

  it("names what Unattended Bot turns decides, with a way there", async () => {
    await openBotPage();
    expect(page().textContent).toContain(
      "Settings → Permissions → Unattended Bot turns decides what an automatic turn may approve.",
    );
    button("Open Settings").click();
    expect(openSetting).toHaveBeenCalledWith("permissions", "bot-auto-approve-checkbox");
  });

  it("says a Bot cannot hand work to workflows while the Workflows setting is off, and links it", async () => {
    shownSettingsSignal.value = settingsPayload({ workflows_enabled: false });
    await openBotPage();
    const notice = page().querySelector(".bot-adv-workflows-off") as HTMLElement;
    expect(visible(notice)).toBe(true);
    expect(notice.textContent).toContain(
      "Workflows are off in Settings, so this Bot can't hand work to a workflow.",
    );
    button("Open Settings", notice).click();
    expect(openSetting).toHaveBeenCalledWith("general", "flag-workflows");
  });

  it("shows no Workflows notice while the setting is on", async () => {
    await openBotPage();
    expect(visible(page().querySelector(".bot-adv-workflows-off"))).toBe(false);
  });
});

// ---- one form, one Save -------------------------------------------------------------------------

describe("Save changes", () => {
  it("stages every edit, counts it beside the button, and sends nothing until pressed", async () => {
    await openBotPage();
    expect(unsaved()).toBe("");
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    expect(unsaved()).toBe("1 unsaved change");
    const memory = field("Keep a memory file");
    memory.click();
    expect(unsaved()).toBe("2 unsaved changes");
    expect(saves()).toEqual([]);
  });

  it("holds a page reload while an edit is unsaved, and lets it go once the save lands", async () => {
    await openBotPage();
    expect(unsavedOwners()).not.toContain("a Bot's Advanced page");
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    expect(unsavedOwners()).toContain("a Bot's Advanced page");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
      expect(unsavedOwners()).not.toContain("a Bot's Advanced page");
    });
  });

  it("counts an edit undone by hand as no change", async () => {
    await openBotPage();
    const goal = field<HTMLTextAreaElement>("Goal");
    const read = goal.value;
    type(goal, "Triage the inbox.");
    type(goal, read);
    expect(unsaved()).toBe("");
  });

  it("sends one bot_save with every field, every rule and base_version, then clears the count", async () => {
    await openBotPage([rule("R1", checkIn())]);
    type(page().querySelector(".bot-adv-name") as HTMLInputElement, "Morning triage");
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    type(field<HTMLTextAreaElement>("Custom steering"), "");
    field("Supervised").click();
    const model = field<HTMLSelectElement>("Model");
    model.value = "claude-haiku-4.5";
    model.dispatchEvent(new Event("change", { bubbles: true }));
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]).toEqual({
      name: "Morning triage",
      goal: "Triage the inbox.",
      steering: "",
      memory: true,
      model: "claude-haiku-4.5",
      effort: "",
      supervised: true,
      op_id: "op-test",
      rules: [{ rule_id: "R1", spec: checkIn() }],
      base_version: 3,
    });
    await vi.waitFor(() => {
      expect(unsaved()).toBe("");
      expect(announced()).toContain("Saved");
    });
  });

  it("shows a 409 bot_changed's notice with Reload, and Reload reads the Bot again", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    server.refuseNext = { ok: false, status: 409, reason: "bot_changed", error: "changed" };
    button("Save changes").click();
    const line =
      "This Bot was changed on another device. Reload to see the changes; your unsaved edits on this page will be replaced.";
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-changed")?.textContent).toContain(line);
    });
    const reads = server.setupReads;
    button("Reload").click();
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
      expect(field<HTMLTextAreaElement>("Goal").value).toBe(server.setup.bot?.goal);
    });
    expect(unsaved()).toBe("");
  });

  it("shows a 503's line above the bar's action, with every field left as typed", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const line =
      "Could not reach GitHub to check cplieger/animap-source just now. Nothing was saved. Try again.";
    server.refuseNext = { ok: false, status: 503, error: line };
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-notice")?.textContent.trim()).toBe(line);
    });
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
    expect(unsaved()).toBe("1 unsaved change");
    expect(unsavedOwners()).toContain("a Bot's Advanced page");
  });

  it("closes the page with a toast when the Bot was deleted meanwhile", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    server.refuseNext = { ok: false, status: 404, reason: "bot_not_found", error: "no such Bot" };
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(pageShown()).toBe(false);
    });
    expect(vi.mocked(toastError)).toHaveBeenCalledWith("This Bot was deleted");
  });

  it("repaints from a refetch when the Bot's rules move elsewhere, keeping the user's edits", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const reads = server.setupReads;
    const moved = session("c-bot", "active");
    setSessions([
      {
        ...moved,
        bot: { state: "active", idle_minutes: 0, rules: 1, rules_version: 2, spec_version: 0 },
      },
      session("c-other"),
    ]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
    expect(page().querySelector(".bot-adv-changed")?.textContent).toBe("");
  });

  it("says the Bot changed on another device when the refetch's version moved", async () => {
    await openBotPage();
    server.setup = {
      ...server.setup,
      bot: { ...(server.setup.bot as NonNullable<BotSetup["bot"]>), spec_version: 4 },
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
      expect(page().querySelector(".bot-adv-changed")?.textContent).toContain(
        "This Bot was changed on another device.",
      );
    });
    expect(buttons(page(), "Reload")).toHaveLength(1);
  });
});

describe("reads and saves that cross", () => {
  it("takes its own save's version from a refetch sent before it and answered after", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const stale = deferred();
    server.holdSetup = stale;
    const reads = server.setupReads;
    const moved = session("c-bot", "active");
    setSessions([
      {
        ...moved,
        bot: { state: "active", idle_minutes: 0, rules: 1, rules_version: 2, spec_version: 0 },
      },
      session("c-other"),
    ]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(unsaved()).toBe("");
      expect(announced()).toContain("Saved");
    });
    stale.resolve();
    await new Promise((r) => setTimeout(r, 50));
    expect(page().querySelector(".bot-adv-changed")?.textContent).toBe("");
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox twice.");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(2);
    });
    expect(saves()[1]?.base_version).toBe(4);
  });

  it("keeps a model, effort and Supervised changed elsewhere when a retry follows a failed save", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    server.refuseNext = { ok: false, status: 503, error: "Could not reach marotte." };
    writeBeside({ model: "claude-haiku-4.5", effort: "", supervised: true });
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-notice")?.textContent.trim()).toBe(
        "Could not reach marotte.",
      );
      expect(field<HTMLSelectElement>("Model").value).toBe("claude-haiku-4.5");
    });
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(2);
    });
    expect(saves()[1]).toMatchObject({
      goal: "Triage the inbox.",
      model: "claude-haiku-4.5",
      effort: "",
      supervised: true,
      base_version: 4,
    });
  });

  it("reads the Bot again after a rename beside it, so Save changes is not refused", async () => {
    await openBotPage();
    const reads = server.setupReads;
    const version = writeBeside({ name: "Queue watcher" });
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    await new Promise((r) => setTimeout(r, 50));
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
    expect(saves()[0]).toMatchObject({ name: "Queue watcher", base_version: version });
  });

  it("keeps its edits over a rename beside it, and Save changes says another device changed the Bot", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const reads = server.setupReads;
    const version = writeBeside({ name: "Queue watcher" });
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await new Promise((r) => setTimeout(r, 50));
    expect(server.setupReads).toBe(reads);
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-changed")?.textContent).toContain(
        "This Bot was changed on another device.",
      );
    });
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
  });

  it("drops the read a failed save sent once a retry's answer moved the version past it", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    server.refuseNext = { ok: false, status: 503, error: "Could not reach marotte." };
    const stale = deferred();
    server.holdSetup = stale;
    const reads = server.setupReads;
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
    stale.resolve();
    await new Promise((r) => setTimeout(r, 50));
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox twice.");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(3);
    });
    expect(saves()[2]?.base_version).toBe(4);
  });
});

describe("the composer beside the page", () => {
  const shownByCSS = (id: string): boolean | undefined =>
    document.getElementById(id)?.checkVisibility();

  it("steps aside while the page shows, and comes back with the simple setup", async () => {
    await openBotPage();
    expect(shownByCSS("prompt-box")).toBe(false);
    expect(shownByCSS("prompt-form")).toBe(false);
    (page().querySelector("a.bot-adv-back") as HTMLAnchorElement).click();
    await vi.waitFor(() => {
      expect(pageShown()).toBe(false);
    });
    expect(shownByCSS("prompt-box")).toBe(true);
  });

  it("keeps a waiting question's card in view while the page shows", async () => {
    await openBotPage();
    const dock = document.getElementById("decision-dock") as HTMLElement;
    dock.append(document.createElement("div"));
    dock.classList.remove("hidden");
    try {
      expect(dock.checkVisibility()).toBe(true);
      expect(shownByCSS("prompt-box")).toBe(false);
    } finally {
      dock.classList.add("hidden");
      dock.replaceChildren();
    }
  });
});

// ---- a draft on the page ------------------------------------------------------------------------

describe("a draft on the Advanced page", () => {
  it("carries what the simple setup held, and Create bot sends the one start", async () => {
    await showDraft();
    const goal = simple().querySelector("textarea") as HTMLTextAreaElement;
    type(goal, "Watch the queue and tell me what is stuck");
    await followAdvanced();
    expect(field<HTMLTextAreaElement>("Goal").value).toBe(
      "Watch the queue and tell me what is stuck",
    );
    button("Create bot").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]).toMatchObject({
      name: "Watch the queue and tell me what is",
      goal: "Watch the queue and tell me what is stuck",
      memory: true,
      model: "claude-sonnet-4.5",
      effort: "high",
      start: true,
      base_version: 3,
      rules: [{ spec: checkIn({}, every(120, "")) }],
    });
  });

  it("sends the name typed in its title instead of the goal's first line", async () => {
    await showDraft();
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    type(page().querySelector(".bot-adv-name") as HTMLInputElement, "Queue watcher");
    button("Create bot").click();
    await vi.waitFor(() => {
      expect(saves()[0]?.name).toBe("Queue watcher");
    });
  });

  it("sends the name its tab was given beside the page, on the version that rename moved", async () => {
    await showDraft();
    await followAdvanced();
    const reads = server.setupReads;
    const version = writeBeside({ name: "Queue watcher" });
    setSessions([movedSession("c-draft", "draft", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    await new Promise((r) => setTimeout(r, 50));
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    expect((page().querySelector(".bot-adv-name") as HTMLInputElement).placeholder).toBe(
      "Queue watcher",
    );
    button("Create bot").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]).toMatchObject({ name: "Queue watcher", base_version: version });
    expect(await mockSend.mock.results.at(-1)?.value).toMatchObject({ ok: true });
  });

  it("carries the page's edits back to the simple setup, losing nothing", async () => {
    await showDraft();
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Review my pull requests");
    (page().querySelector("a.bot-adv-back") as HTMLAnchorElement).click();
    await vi.waitFor(() => {
      expect(simpleShown()).toBe(true);
    });
    expect(mockConfirm).not.toHaveBeenCalled();
    expect((simple().querySelector("textarea") as HTMLTextAreaElement).value).toBe(
      "Review my pull requests",
    );
    await followAdvanced();
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Review my pull requests");
  });

  /** Create bot on the page, then wait for the started Bot's form. */
  async function createOnPage(): Promise<void> {
    await showDraft();
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    button("Create bot").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(await mockSend.mock.results.at(-1)?.value).toMatchObject({ ok: true });
    const created = server.setup.bot?.spec_version ?? 0;
    setSessions([movedSession("c-draft", "active", created), session("c-other")]);
    await vi.waitFor(() => {
      expect(buttons(page(), "Save changes")).toHaveLength(1);
      expect(field<HTMLTextAreaElement>("Goal").value).toBe("Watch the queue");
    });
  }

  it.each([
    ["a model pick in the composer", { model: "claude-haiku-4.5" }],
    ["Supervised switched on in the composer", { supervised: true }],
    ["a tab rename", { name: "Queue watcher" }],
  ])(
    "reads the Bot it created again after %s, so Save changes is not refused",
    async (_case, over) => {
      await createOnPage();
      const reads = server.setupReads;
      const version = writeBeside(over);
      setSessions([movedSession("c-draft", "active", version), session("c-other")]);
      await vi.waitFor(() => {
        expect(server.setupReads).toBe(reads + 1);
      });
      await new Promise((r) => setTimeout(r, 50));
      expect((page().querySelector(".bot-adv-name") as HTMLInputElement).value).toBe(
        server.setup.name,
      );
      type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
      button("Save changes").click();
      await vi.waitFor(() => {
        expect(announced()).toContain("Saved");
      });
      expect(saves()[1]).toMatchObject({ ...over, base_version: version });
      expect(page().querySelector(".bot-adv-changed")?.textContent).toBe("");
    },
  );

  it("keeps an edit made during the catch-up read after Create bot, and Save changes says another device changed the Bot", async () => {
    await createOnPage();
    const read = deferred();
    server.holdSetup = read;
    const reads = server.setupReads;
    const version = writeBeside({ name: "Queue watcher" });
    setSessions([movedSession("c-draft", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    read.resolve();
    await new Promise((r) => setTimeout(r, 50));
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
    expect(unsaved()).toBe("1 unsaved change");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-changed")?.textContent).toContain(
        "This Bot was changed on another device.",
      );
    });
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
  });

  it("takes no edit on the Bot it created until its first read lands", async () => {
    await showDraft();
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    button("Create bot").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(await mockSend.mock.results.at(-1)?.value).toMatchObject({ ok: true });
    const read = deferred();
    server.holdSetup = read;
    const reads = server.setupReads;
    const created = server.setup.bot?.spec_version ?? 0;
    setSessions([movedSession("c-draft", "active", created), session("c-other")]);
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    expect(page().getAttribute("aria-busy")).toBe("true");
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    expect(unsaved()).toBe("");
    read.resolve();
    await vi.waitFor(() => {
      expect(field<HTMLTextAreaElement>("Goal").value).toBe("Watch the queue");
    });
    await new Promise((r) => setTimeout(r, 50));
    expect(server.setupReads).toBe(reads + 1);
    expect(unsaved()).toBe("");
  });

  it("creates once for a press the browser replays", async () => {
    await showDraft();
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    server.holdNext = deferred();
    const create = button("Create bot");
    create.click();
    create.click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(create.disabled).toBe(true);
    server.holdNext?.resolve();
  });

  it("reads nothing while Create bot is in flight, and reads the Bot once it answers", async () => {
    await showDraft();
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    const create = deferred();
    server.holdNext = create;
    button("Create bot").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    const reads = server.setupReads;
    const version = writeBeside({ name: "Queue watcher" });
    setSessions([movedSession("c-draft", "draft", version), session("c-other")]);
    await new Promise((r) => setTimeout(r, 50));
    expect(server.setupReads).toBe(reads);
    create.resolve();
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-changed")?.textContent).toContain(
        "This Bot was changed on another device.",
      );
      expect(server.setupReads).toBe(reads + 1);
    });
  });

  it("disables Create bot with its hint while the goal is empty", async () => {
    await showDraft();
    await followAdvanced();
    const create = button("Create bot");
    expect(create.disabled).toBe(true);
    expect(described(create)).toContain("Say what it should do");
  });
});

// ---- leaving --------------------------------------------------------------------------------------

describe("leaving the page", () => {
  it("returns to the simple setup on Simple setup, and the location names the chat", async () => {
    await openBotPage();
    (page().querySelector("a.bot-adv-back") as HTMLAnchorElement).click();
    await vi.waitFor(() => {
      expect(pageShown()).toBe(false);
    });
    expect(simpleShown()).toBe(true);
    expect(mockConfirm).not.toHaveBeenCalled();
    expect(vi.mocked(pushRoute).mock.lastCall?.[0]).toEqual({ kind: "chat", id: "c-bot" });
  });

  it("returns to the simple setup on Escape", async () => {
    await openBotPage();
    field<HTMLTextAreaElement>("Goal").focus();
    await userEvent.keyboard("{Escape}");
    await vi.waitFor(() => {
      expect(pageShown()).toBe(false);
    });
    expect(simpleShown()).toBe(true);
  });

  it("returns to the transcript it was reached from on Back", async () => {
    server.setup = setupOf("active", [rule("R1", checkIn())]);
    setSessions([session("c-bot", "active")]);
    setPainted("c-bot");
    openBotAdvanced("c-bot");
    await vi.waitFor(() => {
      expect(pageShown()).toBe(true);
    });
    await expect(closeBotAdvanced()).resolves.toBe(true);
    expect(pageShown()).toBe(false);
    expect(simpleShown()).toBe(false);
  });

  it("asks first with unsaved changes, and Stay keeps the page and its edits", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    (page().querySelector("a.bot-adv-back") as HTMLAnchorElement).click();
    await vi.waitFor(() => {
      expect(mockConfirm).toHaveBeenCalledWith(expect.objectContaining(LEAVE));
    });
    expect(pageShown()).toBe(true);
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
  });

  it("drops the edits on Leave", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    mockConfirm.mockResolvedValueOnce(true);
    (page().querySelector("a.bot-adv-back") as HTMLAnchorElement).click();
    await vi.waitFor(() => {
      expect(pageShown()).toBe(false);
    });
    expect((simple().querySelector("textarea") as HTMLTextAreaElement).value).toBe(
      server.setup.bot?.goal,
    );
    expect(saves()).toEqual([]);
  });

  it("asks before Back leaves unsaved changes, and Stay puts the page's location back", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    vi.mocked(pushRoute).mockClear();
    await expect(closeBotAdvanced()).resolves.toBe(false);
    expect(mockConfirm).toHaveBeenCalledWith(expect.objectContaining(LEAVE));
    expect(pageShown()).toBe(true);
    expect(pushRoute).toHaveBeenCalledWith({ kind: "chat", id: "c-bot", bot: true });
  });

  it("asks before the tab's × closes a page with unsaved changes", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const verdict = confirmBusyClose("Inbox triage", "c-bot", [
      { ref: "c-bot", name: "Inbox triage" },
    ]).verdict;
    expect(mockConfirm).toHaveBeenCalledWith(expect.objectContaining(LEAVE));
    await expect(verdict).resolves.toBe(false);
    expect(pageShown()).toBe(true);
  });

  it("asks nothing before the × closes a page with nothing unsaved", async () => {
    await openBotPage();
    expect(
      confirmBusyClose("Inbox triage", "c-bot", [{ ref: "c-bot", name: "Inbox triage" }]).verdict,
    ).toBe(true);
    expect(mockConfirm).not.toHaveBeenCalled();
  });

  it("keeps the page and its edits while another tab is shown, and shows them again on return", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    setPainted("c-other");
    await vi.waitFor(() => {
      expect(pageShown()).toBe(false);
    });
    setPainted("c-bot");
    await vi.waitFor(() => {
      expect(pageShown()).toBe(true);
    });
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
    expect(mockConfirm).not.toHaveBeenCalled();
    expect(replaceRoute).not.toHaveBeenCalledWith({ kind: "chat", id: "c-bot" });
  });
});
