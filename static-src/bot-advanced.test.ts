// The Advanced page: the Bot's whole setup at /chat/{id}/bot, one form with one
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
vi.mock("./tabs.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  closeTab: vi.fn(async () => undefined),
  tabIdFor: vi.fn(() => ""),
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
import { loadDefaultModel, savedDefaultModel } from "./settings.js";
import { setPainted, setSessions } from "./store.js";
import { closeTab, tabIdFor } from "./tabs.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { _resetForTest as resetAnnounce, mountLiveRegions } from "./legacy-ui/announce.js";
import {
  restoreBrowserLanguages,
  setBrowserLanguages,
} from "./__test-helpers__/browser-languages.js";
import {
  STARTER,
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
  saveKeys,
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
  pickWith,
  pageShown,
  pick,
  showDraft,
  simple,
  simpleShown,
  type,
  unsaved,
  visible,
} from "./__test-helpers__/bot-page.js";
import { forgeRow } from "./__test-helpers__/forge-rows.js";
import { _resetForTest as resetForges, readForges } from "./forge-store.js";
import type {
  BotAgent,
  BotFile,
  BotImportAnswer,
  BotSetup,
  RuleSpec,
  RuleTrigger,
} from "./wire/types.gen.js";
import type { ModelInfo } from "./types.js";
import { editorFor, edit as editStore } from "./bot-editor.js";
import { unsavedOwners } from "./unsaved.js";

const ruleCards = (): HTMLElement[] => [...page().querySelectorAll<HTMLElement>(".bot-rule")];

const LEAVE: Confirmation = {
  title: "Leave without saving?",
  body: "Your changes on this page are lost.",
  confirmLabel: "Leave",
  cancelLabel: "Stay",
};

const SONNET: ModelInfo = {
  model_id: "claude-sonnet-4.5",
  model_name: "Claude Sonnet 4.5",
  effort_tiers: ["low", "medium", "high"],
};
const HAIKU: ModelInfo = { model_id: "claude-haiku-4.5", model_name: "Claude Haiku 4.5" };
const AUTO: ModelInfo = { model_id: "auto", model_name: "Auto" };
const MODELS = [SONNET, HAIKU];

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
  vi.mocked(tabIdFor).mockImplementation(() => "");
  setCatalogModels([]);
  shownSettingsSignal.value = null;
  savedDefaultModel.value = "";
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

  it("offers Create Bot on a draft and Save changes on a started Bot, one each", async () => {
    await showDraft();
    await followAdvanced();
    expect(buttons(page(), "Create Bot")).toHaveLength(1);
    expect(buttons(page(), "Save changes")).toEqual([]);
    mockConfirm.mockResolvedValue(true);
    await closeBotAdvanced();
    await openBotPage();
    expect(buttons(page(), "Save changes")).toHaveLength(1);
    expect(buttons(page(), "Create Bot")).toEqual([]);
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

  it("says which agent made the Bot and which changed it last, and nothing of a person", async () => {
    const at = new Date(2027, 0, 1, 14, 5).getTime();
    const by = (name: string, later = 0): BotAgent => ({ chat_id: "c-1", name, at: at + later });
    const bot = setupOf("active", [rule("R1", checkIn())]).bot!;
    await openBotPage([rule("R1", checkIn())], {
      bot: { ...bot, made_by: by("Plan <b>"), changed_by: by("Review", 1) },
    });
    expect(page().innerText).toMatch(/Made by an agent in “Plan <b>”, .*(14:05|2:05)/);
    expect(page().innerText).toMatch(/Changed by an agent in “Review”, .*(14:05|2:05)/);
    expect(page().innerText).not.toContain("Save it yourself");
    expect(button("Save changes").disabled).toBe(true);
  });

  it("offers a save with nothing changed for a Bot an agent saved last, while Unattended Bot turns is on", async () => {
    shownSettingsSignal.value = settingsPayload({ bot_auto_approve: true });
    const by: BotAgent = { chat_id: "c-1", name: "Plan", at: 1 };
    const bot = setupOf("active", [rule("R1", checkIn())]).bot!;
    await openBotPage([rule("R1", checkIn())], { bot: { ...bot, made_by: by, changed_by: by } });
    expect(page().innerText).toContain("Made by an agent in “Plan”");
    expect(page().innerText).not.toContain("Changed by");
    expect(page().innerText).toContain("Save it yourself to let it use Unattended Bot turns.");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(page().innerText).not.toContain("Save it yourself");
    });
    expect(saves()).toHaveLength(1);
    expect(saves()[0]).not.toHaveProperty("rules");
    expect(button("Save changes").disabled).toBe(true);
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

  describe("with no model or effort saved", () => {
    const UNSET = { model: "", effort: "" };
    const LISTED = [{ ...SONNET, default_effort_level: "medium", is_default: true }, HAIKU, AUTO];
    const texts = (s: HTMLSelectElement): string[] => [...s.options].map((o) => o.text);

    it("names the model a chat opens on, marked (default), among real models only, and saves neither", async () => {
      setCatalogModels(LISTED);
      await openBotPage([rule("R1", checkIn())], UNSET);
      const model = field<HTMLSelectElement>("Model");
      expect(texts(model)).toEqual(["Claude Sonnet 4.5 (default)", "Claude Haiku 4.5", "Auto"]);
      expect(model.selectedOptions[0]?.text).toBe("Claude Sonnet 4.5 (default)");
      const effort = field<HTMLSelectElement>("Effort");
      expect(texts(effort)).toEqual(["low", "medium (default)", "high"]);
      expect(effort.selectedOptions[0]?.text).toBe("medium (default)");
      type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
      button("Save changes").click();
      await vi.waitFor(() => {
        expect(saves()).toHaveLength(1);
      });
      expect(saves()[0]).not.toHaveProperty("model");
      expect(saves()[0]).not.toHaveProperty("effort");
    });

    it("follows kiro-cli's saved default model over the catalog's", async () => {
      setCatalogModels(LISTED);
      server.kiroDefaultModel = "claude-haiku-4.5";
      await openBotPage([rule("R1", checkIn())], UNSET);
      const model = field<HTMLSelectElement>("Model");
      await vi.waitFor(() => {
        expect(model.selectedOptions[0]?.text).toBe("Claude Haiku 4.5 (default)");
      });
      expect(texts(model)).toEqual(["Claude Sonnet 4.5", "Claude Haiku 4.5 (default)", "Auto"]);
      expect(() => field("Effort")).toThrow();
    });

    it("moves the (default) mark when the saved default model changes while the page is open", async () => {
      setCatalogModels(LISTED);
      await openBotPage([rule("R1", checkIn())], UNSET);
      const model = field<HTMLSelectElement>("Model");
      await vi.waitFor(() => {
        expect(model.selectedOptions[0]?.text).toBe("Claude Sonnet 4.5 (default)");
      });
      server.kiroDefaultModel = "claude-haiku-4.5";
      loadDefaultModel();
      await vi.waitFor(() => {
        expect(field<HTMLSelectElement>("Model").selectedOptions[0]?.text).toBe(
          "Claude Haiku 4.5 (default)",
        );
      });
    });

    it("names Auto the default when the catalog marks no model", async () => {
      setCatalogModels([SONNET, HAIKU, AUTO]);
      await openBotPage([rule("R1", checkIn())], UNSET);
      const model = field<HTMLSelectElement>("Model");
      expect(model.selectedOptions[0]?.text).toBe("Auto (default)");
      expect(texts(model)).toEqual(["Claude Sonnet 4.5", "Claude Haiku 4.5", "Auto (default)"]);
    });

    it("pins the default model when a Bot with another saved model picks it", async () => {
      setCatalogModels(LISTED);
      await openBotPage([rule("R1", checkIn())], { model: "claude-haiku-4.5", effort: "" });
      const model = field<HTMLSelectElement>("Model");
      expect(model.selectedOptions[0]?.text).toBe("Claude Haiku 4.5");
      model.value = [...model.options].find((o) => o.text.endsWith("(default)"))?.value ?? "";
      model.dispatchEvent(new Event("change", { bubbles: true }));
      button("Save changes").click();
      await vi.waitFor(() => {
        expect(saves()).toHaveLength(1);
      });
      expect(saves()[0]).toMatchObject({ model: "claude-sonnet-4.5" });
      expect(saves()[0]).not.toHaveProperty("effort");
    });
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

  it("sends one bot_save with every field and base_version, the rules only once one changed, then clears the count", async () => {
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
      supervised: true,
      base_version: 3,
    });
    await vi.waitFor(() => {
      expect(unsaved()).toBe("");
      expect(announced()).toContain("Saved");
    });
    field("Enabled", ruleCards()[0]).click();
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(2);
    });
    expect(saves()[1]?.rules).toEqual([{ rule_id: "R1", spec: checkIn({ enabled: false }) }]);
  });

  it("reads the Bot after a 409 bot_changed and sends the save once more on what it read", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    server.refusals.push({ ok: false, status: 409, reason: "bot_changed", error: "changed" });
    const reads = server.setupReads;
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
    expect(server.setupReads).toBe(reads + 1);
    expect(saves()).toHaveLength(2);
    expect(saveKeys()[1]).not.toBe(saveKeys()[0]);
    expect(server.setup.bot?.goal).toBe("Triage the inbox.");
    expect(unsaved()).toBe("");
    expect(page().querySelector(".bot-adv-changed")?.textContent).toBe("");
    expect(vi.mocked(toastError)).not.toHaveBeenCalled();
  });

  it("shows a 503's line above the bar's action, with every field left as typed", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const line =
      "Could not reach GitHub to check cplieger/animap-source just now. Nothing was saved. Try again.";
    server.refusals.push({ ok: false, status: 503, error: line });
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-notice")?.textContent.trim()).toBe(line);
    });
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
    expect(unsaved()).toBe("1 unsaved change");
    expect(unsavedOwners()).toContain("a Bot's Advanced page");
  });

  it("closes the page with a toast when the save finds the Bot deleted meanwhile, reading nothing more", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const reads = server.setupReads;
    server.refusals.push({
      ok: false,
      status: 409,
      reason: "bot_not_found",
      error: "this Bot no longer exists",
    });
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(pageShown()).toBe(false);
    });
    expect(vi.mocked(toastError)).toHaveBeenCalledWith("This Bot was deleted");
    await new Promise((r) => setTimeout(r, 50));
    expect(server.setupReads).toBe(reads);
    expect(saves()).toHaveLength(1);
  });

  it("closes a draft's tab when Create Bot finds the draft deleted", async () => {
    vi.mocked(tabIdFor).mockImplementation((kind, ref) =>
      kind === "chat" && ref === "c-draft" ? "t-draft" : "",
    );
    await showDraft();
    await followAdvanced();
    server.refusals.push({
      ok: false,
      status: 409,
      reason: "bot_not_found",
      error: "this Bot no longer exists",
    });
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    button("Create Bot").click();
    await vi.waitFor(() => {
      expect(vi.mocked(closeTab)).toHaveBeenCalledWith("t-draft");
    });
    expect(pageShown()).toBe(false);
    expect(vi.mocked(toastError)).toHaveBeenCalledWith("This Bot was deleted");
    expect(saves()).toHaveLength(1);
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

  it("names a goal this page and another device both changed, and Use theirs shows the other device's", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const version = writeBeside({
      bot: { goal: "Watch the queue." } as BotSetup["bot"],
    });
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-changed")?.textContent).toContain(
        "Also changed on another device: Goal.",
      );
    });
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
    expect(field<HTMLTextAreaElement>("Goal").getAttribute("aria-invalid")).toBe("true");
    expect(button("Save changes").disabled).toBe(true);
    button("Use theirs").click();
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Watch the queue.");
    expect(field<HTMLTextAreaElement>("Goal").hasAttribute("aria-invalid")).toBe(false);
    expect(unsaved()).toBe("");
    expect(saves()).toEqual([]);
  });

  it("names Effort when only the effort both changed differs", async () => {
    await openBotPage();
    const effort = field<HTMLSelectElement>("Effort");
    effort.value = "medium";
    effort.dispatchEvent(new Event("change", { bubbles: true }));
    const version = writeBeside({ effort: "low" });
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-changed")?.textContent).toContain(
        "Also changed on another device: Effort.",
      );
    });
  });

  it("writes this page's goal over another device's after Keep mine", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const version = writeBeside({
      bot: { goal: "Watch the queue." } as BotSetup["bot"],
    });
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect(buttons(page(), "Keep mine")).toHaveLength(1);
    });
    button("Keep mine").click();
    expect(saves()).toEqual([]);
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
    expect(saves()[0]).toMatchObject({ goal: "Triage the inbox.", base_version: version });
    expect(server.setup.bot?.goal).toBe("Triage the inbox.");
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
    server.refusals.push({ ok: false, status: 503, error: "Could not reach marotte." });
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
      expect(announced()).toContain("Saved");
    });
    expect(saves()[1]).toMatchObject({ goal: "Triage the inbox.", base_version: 4 });
    expect(server.setup).toMatchObject({
      model: "claude-haiku-4.5",
      effort: "",
      supervised: true,
      bot: { goal: "Triage the inbox." },
    });
  });

  it("keeps a rename and a rule another device saved while its own save failed, and Retry writes both back", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    server.refusals.push({ ok: false, status: 503, error: "Could not reach marotte." });
    const added = rule("R2", checkIn({ name: "Evening check" }, every(360, "T2")));
    writeBeside({
      name: "Queue watcher",
      bot: { rules: [rule("R1", checkIn()), added] } as BotSetup["bot"],
    });
    const reads = server.setupReads;
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    await new Promise((r) => setTimeout(r, 100));
    expect((page().querySelector(".bot-adv-name") as HTMLInputElement).value).toBe("Queue watcher");
    expect(ruleCards().map((c) => c.getAttribute("aria-label"))).toEqual([
      "Check in on the goal",
      "Evening check",
    ]);
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
    expect(unsaved()).toBe("1 unsaved change");
    await vi.waitFor(() => {
      expect(page().textContent).toContain("Could not save this Bot.");
      expect(buttons(page(), "Retry")).toHaveLength(1);
    });
    button("Retry").click();
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
    expect(server.setup.name).toBe("Queue watcher");
    expect(server.setup.bot?.goal).toBe("Triage the inbox.");
    expect(server.setup.bot?.rules?.map((r) => r.id)).toEqual(["R1", "R2"]);
    expect(unsaved()).toBe("");
  });

  it("keeps what is typed on its return to a page it had read, whatever a read sent then answers", async () => {
    await openBotPage();
    setPainted("c-other");
    await vi.waitFor(() => {
      expect(pageShown()).toBe(false);
    });
    const read = deferred();
    server.holdSetup = read;
    setPainted("c-bot");
    await vi.waitFor(() => {
      expect(pageShown()).toBe(true);
    });
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    read.resolve();
    await new Promise((r) => setTimeout(r, 100));
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
    expect(unsaved()).toBe("1 unsaved change");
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

  it("keeps its edits over a rename beside it, reads the rename in, and Save changes writes both", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const reads = server.setupReads;
    const version = writeBeside({ name: "Queue watcher" });
    setSessions([movedSession("c-bot", "active", version), session("c-other")]);
    await vi.waitFor(() => {
      expect((page().querySelector(".bot-adv-name") as HTMLInputElement).value).toBe(
        "Queue watcher",
      );
    });
    expect(server.setupReads).toBe(reads + 1);
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
    expect(unsaved()).toBe("1 unsaved change");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
    expect(saves()).toHaveLength(1);
    expect(server.setup).toMatchObject({
      name: "Queue watcher",
      bot: { goal: "Triage the inbox." },
    });
  });

  it("holds Save changes while a failed save's read is out, then Retry saves on the version it read", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    server.refusals.push({ ok: false, status: 503, error: "Could not reach marotte." });
    const stale = deferred();
    server.holdSetup = stale;
    const reads = server.setupReads;
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(server.setupReads).toBe(reads + 1);
    });
    expect(button("Save changes").disabled).toBe(true);
    stale.resolve();
    await vi.waitFor(() => {
      expect(page().textContent).toContain("Could not save this Bot.");
    });
    button("Retry").click();
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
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
  it("carries what the simple setup held, and Create Bot sends the one start", async () => {
    await showDraft();
    const goal = simple().querySelector("textarea") as HTMLTextAreaElement;
    type(goal, "Watch the queue and tell me what is stuck");
    await followAdvanced();
    expect(field<HTMLTextAreaElement>("Goal").value).toBe(
      "Watch the queue and tell me what is stuck",
    );
    button("Create Bot").click();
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
      rules: [{ rule_id: STARTER.id, spec: STARTER.spec }],
    });
  });

  it("sends the name typed in its title instead of the goal's first line", async () => {
    await showDraft();
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    type(page().querySelector(".bot-adv-name") as HTMLInputElement, "Queue watcher");
    button("Create Bot").click();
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
    button("Create Bot").click();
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

  /** Create Bot on the page, then wait for the started Bot's form. */
  async function createOnPage(): Promise<void> {
    await showDraft([STARTER]);
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    button("Create Bot").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
    const reads = server.setupReads;
    const created = server.setup.bot?.spec_version ?? 0;
    setSessions([movedSession("c-draft", "active", created), session("c-other")]);
    await vi.waitFor(() => {
      expect(buttons(page(), "Save changes")).toHaveLength(1);
      expect(field<HTMLTextAreaElement>("Goal").value).toBe("Watch the queue");
    });
    await new Promise((r) => setTimeout(r, 50));
    expect(server.setupReads, "the save's answer is the started Bot's first read").toBe(reads);
  }

  it.each([
    ["a model pick in the composer", { model: "claude-haiku-4.5" }],
    ["Supervised switched on in the composer", { supervised: true }],
    ["a tab rename", { name: "Queue watcher" }],
  ])(
    "reads the Bot it created once after %s, so Save changes is not refused",
    async (_case, over) => {
      await createOnPage();
      const reads = server.setupReads;
      const version = writeBeside(over);
      setSessions([movedSession("c-draft", "active", version), session("c-other")]);
      await vi.waitFor(() => {
        expect(server.setupReads).toBe(reads + 1);
      });
      await new Promise((r) => setTimeout(r, 50));
      expect(server.setupReads).toBe(reads + 1);
      expect((page().querySelector(".bot-adv-name") as HTMLInputElement).value).toBe(
        server.setup.name,
      );
      type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
      button("Save changes").click();
      await vi.waitFor(() => {
        expect(announced()).toContain("Saved");
      });
      expect(saves()[1]).toMatchObject({ goal: "Triage the inbox.", base_version: version });
      expect(server.setup).toMatchObject(over);
      expect(page().querySelector(".bot-adv-changed")?.textContent).toBe("");
    },
  );

  it("keeps an edit made during the catch-up read after Create Bot, and Save changes writes it with the rename", async () => {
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
    await vi.waitFor(() => {
      expect((page().querySelector(".bot-adv-name") as HTMLInputElement).value).toBe(
        "Queue watcher",
      );
    });
    expect(field<HTMLTextAreaElement>("Goal").value).toBe("Triage the inbox.");
    expect(unsaved()).toBe("1 unsaved change");
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(announced()).toContain("Saved");
    });
    expect(saves()[1]).toMatchObject({
      name: "Queue watcher",
      goal: "Triage the inbox.",
      base_version: version,
    });
    expect(page().querySelector(".bot-adv-changed")?.textContent).toBe("");
  });

  it("keeps an edit made while Create Bot was out as an unsaved change of the started Bot", async () => {
    await showDraft([STARTER]);
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    const reply = deferred();
    server.holdReply = reply;
    button("Create Bot").click();
    await vi.waitFor(() => {
      expect(server.setup.bot?.started_at).toBe(1);
    });
    type(field<HTMLTextAreaElement>("Custom steering"), "Answer in French.");
    reply.resolve();
    const created = server.setup.bot?.spec_version ?? 0;
    setSessions([movedSession("c-draft", "active", created), session("c-other")]);
    await vi.waitFor(() => {
      expect(buttons(page(), "Save changes")).toHaveLength(1);
    });
    expect(field<HTMLTextAreaElement>("Custom steering").value).toBe("Answer in French.");
    await vi.waitFor(() => {
      expect(unsaved()).toBe("1 unsaved change");
    });
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(server.setup.bot?.steering).toBe("Answer in French.");
      expect(unsaved()).toBe("");
    });
    expect(server.setup.bot?.goal).toBe("Watch the queue");
  });

  it("creates once for a press the browser replays", async () => {
    await showDraft();
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    server.holdNext = deferred();
    const create = button("Create Bot");
    create.click();
    create.click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(create.disabled).toBe(true);
    server.holdNext?.resolve();
  });

  it("starts the Bot under the name its tab was given while Create Bot was out", async () => {
    await showDraft([STARTER]);
    await followAdvanced();
    type(field<HTMLTextAreaElement>("Goal"), "Watch the queue");
    const create = deferred();
    server.holdNext = create;
    button("Create Bot").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    const version = writeBeside({ name: "Queue watcher" });
    setSessions([movedSession("c-draft", "draft", version), session("c-other")]);
    create.resolve();
    await vi.waitFor(() => {
      expect(server.setup.bot?.started_at).toBe(1);
    });
    expect(server.setup).toMatchObject({ name: "Queue watcher", bot: { goal: "Watch the queue" } });
    expect(saves()).toHaveLength(2);
    expect(saves()[1]).toMatchObject({ start: true, base_version: version });
    expect(page().querySelector(".bot-adv-changed")?.textContent).toBe("");
  });

  it("disables Create Bot with its hint while the goal is empty", async () => {
    await showDraft();
    await followAdvanced();
    const create = button("Create Bot");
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

  it("saves nothing on a Save changes pressed after Leave, while the tab is still closing", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    const save = button("Save changes");
    mockConfirm.mockResolvedValue(true);
    await expect(
      confirmBusyClose("Inbox triage", "c-bot", [{ ref: "c-bot", name: "Inbox triage" }]).verdict,
    ).resolves.toBe(true);
    save.click();
    await new Promise((r) => setTimeout(r, 50));
    expect(saves()).toEqual([]);
  });

  it("runs nothing on a Run now pressed after Leave, while the tab is still closing", async () => {
    await openBotPage();
    const card = ruleCards()[0] as HTMLElement;
    (card.querySelector(".bot-rule-head") as HTMLButtonElement).click();
    const run = button("Run now", card);
    type(field<HTMLTextAreaElement>("Goal"), "Triage the inbox.");
    mockConfirm.mockResolvedValue(true);
    await expect(
      confirmBusyClose("Inbox triage", "c-bot", [{ ref: "c-bot", name: "Inbox triage" }]).verdict,
    ).resolves.toBe(true);
    run.click();
    await new Promise((r) => setTimeout(r, 50));
    expect(commands("bot_rule_run_now")).toEqual([]);
  });

  it("holds the tab's × while a rule card shows a cleared time", async () => {
    await openBotPage([
      rule(
        "R1",
        checkIn({}, { at: { days: "daily", time: "09:00", weekdays: [] }, id: "T1", kind: "at" }),
      ),
    ]);
    const card = ruleCards()[0] as HTMLElement;
    (card.querySelector(".bot-rule-head") as HTMLButtonElement).click();
    const time = field("Time", card);
    time.value = "";
    time.dispatchEvent(new Event("change", { bubbles: true }));
    const verdict = confirmBusyClose("Inbox triage", "c-bot", [
      { ref: "c-bot", name: "Inbox triage" },
    ]).verdict;
    expect(mockConfirm).toHaveBeenCalledWith(expect.objectContaining(LEAVE));
    await expect(verdict).resolves.toBe(false);
  });

  it("asks nothing before the × closes a page with nothing unsaved", async () => {
    await openBotPage();
    expect(
      confirmBusyClose("Inbox triage", "c-bot", [{ ref: "c-bot", name: "Inbox triage" }]).verdict,
    ).toBe(true);
    expect(mockConfirm).not.toHaveBeenCalled();
  });

  it("asks before the tab's × closes a draft whose only edit is a rule's prompt", async () => {
    await showDraft([STARTER]);
    await followAdvanced();
    const card = ruleCards()[0] as HTMLElement;
    (card.querySelector(".bot-rule-head") as HTMLButtonElement).click();
    type(field<HTMLTextAreaElement>("Prompt", card), "Look at the queue.");
    const verdict = confirmBusyClose("New Bot", "c-draft", [
      { ref: "c-draft", name: "New Bot" },
    ]).verdict;
    expect(mockConfirm).toHaveBeenCalledWith(
      expect.objectContaining({ title: "Discard this Bot?", confirmLabel: "Discard" }),
    );
    await expect(verdict).resolves.toBe(false);
  });

  it("holds a page reload for a draft's rule prompt while another tab is shown", async () => {
    await showDraft([STARTER]);
    await followAdvanced();
    const card = ruleCards()[0] as HTMLElement;
    (card.querySelector(".bot-rule-head") as HTMLButtonElement).click();
    type(field<HTMLTextAreaElement>("Prompt", card), "Look at the queue.");
    setPainted("c-other");
    await vi.waitFor(() => {
      expect(pageShown()).toBe(false);
    });
    expect(unsavedOwners()).not.toEqual([]);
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

// ---- a rule on a git account ---------------------------------------------------------------------

describe("a rule on a git account", () => {
  const HUB = forgeRow({ username: "octocat" });

  afterEach(() => {
    resetForges();
  });

  it("saves one account, and keeps it on screen once it is not connected any more", async () => {
    server.forges = [HUB];
    await openBotPage();
    const card = ruleCards()[0] as HTMLElement;
    (card.querySelector(".bot-rule-head") as HTMLButtonElement).click();
    pick(card.querySelector(".rule-flow-kind") as HTMLSelectElement, "forge_reconnect");
    const account = (): HTMLSelectElement => field<HTMLSelectElement>("Account");
    await vi.waitFor(() => {
      expect([...account().options].map((o) => o.text)).toContain("octocat at github.com");
    });
    pick(account(), HUB.id);
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    const saved = saves()[0]?.rules?.[0]?.spec;
    expect(saved?.triggers).toEqual([
      {
        git: { connection: HUB.id },
        id: "T1",
        kind: "forge_reconnect",
        limits: { hold: "fifo", hold_cap: 10, max_per_hour: 12 },
      },
    ]);

    mockConfirm.mockResolvedValue(true);
    await closeBotAdvanced();
    _resetBotAdvancedForTest();
    server.forges = [];
    await readForges();
    await openBotPage([rule("R1", saved as RuleSpec)]);
    (ruleCards()[0]?.querySelector(".bot-rule-head") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(account().selectedOptions[0]?.text).toBe("github.com (not connected)");
    });
    expect(ruleCards()[0]?.textContent).toContain(
      "when the account at github.com has to sign in again",
    );
  });

  it("saves a new look on the first account, which is read after the kind is picked", async () => {
    server.forges = [HUB];
    await openBotPage();
    const card = ruleCards()[0] as HTMLElement;
    (card.querySelector(".bot-rule-head") as HTMLButtonElement).click();
    pick(card.querySelector(".rule-flow-kind") as HTMLSelectElement, "run_concluded");
    await readForges();
    await vi.waitFor(() => {
      expect(field<HTMLSelectElement>("Account").value).toBe(HUB.id);
    });
    type(field("Repository"), "octocat/hello");
    expect(card.querySelector(".bot-rule-say")?.textContent).toContain(
      "when a workflow fails in octocat/hello",
    );
    button("Save changes").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(saves()[0]?.rules?.[0]?.spec.triggers).toEqual([
      {
        git: { connection: HUB.id, repo: "octocat/hello", results: ["failure"], minutes: 5 },
        id: "T1",
        kind: "run_concluded",
        limits: { hold: "fifo", hold_cap: 10, max_per_hour: 12 },
      },
    ]);
  });
});

describe("a rule whose looks at a git site fail", () => {
  it("says so on its card, a line for each trigger, with the site as text", async () => {
    const at = (h: number, m: number): number => new Date().setHours(h, m, 0, 0);
    const watching = (id: string, connection: string): RuleTrigger => ({
      git: { connection, repo: "octocat/hello", results: ["failure"], minutes: 5 },
      id,
      kind: "run_concluded",
      limits: { hold: "fifo", hold_cap: 10, max_per_hour: 12 },
    });
    const triggers = [watching("T1", "github:github.com"), watching("T2", "gitea:<b>x</b>:3000")];
    await openBotPage(
      [rule("R2", checkIn({}, every(60, "T3"))), rule("R1", checkIn({ triggers }))],
      {
        engine: {
          looks: [
            { rule: "R1", trigger: "T1", reason: "the site is down.", since: at(14, 5) },
            { rule: "R1", trigger: "T2", reason: "<i>no</i>", since: at(9, 0) },
            { rule: "gone", trigger: "T9", reason: "x", since: at(9, 0) },
          ],
        },
      },
    );
    const [second, first] = ruleCards().map((c) => c.querySelector(".bot-rule-notice"));
    const later = "What happens there meanwhile is told once they work again.";
    expect(
      [...(first?.childNodes ?? [])].map((n) => n.textContent).filter((t) => t !== ""),
    ).toEqual([
      `The looks at github.com fail since 14:05: the site is down. ${later}`,
      `The looks at <b>x</b>:3000 fail since 09:00: <i>no</i>. ${later}`,
    ]);
    expect(visible(first)).toBe(true);
    expect(visible(second)).toBe(false);
  });
});

// ---- the Bot file ---------------------------------------------------------------------------------

const FILE: BotFile = {
  format: "marotte-bot",
  version: "1.0",
  name: "CI watcher",
  goal: "Keep CI green on cplieger/marotte and tell me what breaks.",
  steering: "Answer in English.",
  memory: true,
  model: "claude-sonnet-4.5",
  effort: "high",
  supervised: false,
  rules: [
    { id: "filerule1", spec: checkIn({ name: "Check in on the goal" }, every(120, "filetrig1")) },
    { id: "filerule2", spec: checkIn({ name: "Hourly", enabled: false }, every(60, "filetrig2")) },
  ],
};

const IMPORTED =
  "Imported from ci-watcher.marotte-bot.json. Its goal, steering and rule prompts become this Bot's instructions. Read them before you press Create Bot, and import files only from people you trust.";
const OFF_LINE =
  "Imported turned off: anyone who opens a pull request can start this rule. Turn it on once you have checked it.";
const SUPERVISED = "This file turns Supervised off. It stays on until you turn it off here.";
const MODEL_NOTICE =
  "This file's model, claude-opus-4.1, is not on your plan here, so this Bot uses Claude Sonnet 4.5. Pick another above.";
const EFFORT_NOTICE = "This model does not offer the file's effort, max, so it uses high.";
const TOO_BIG =
  "This Bot's setup is more than the 1 MB one save holds. Remove a rule or shorten a prompt.";
const EXPORT_HELP =
  "Holds the goal, steering, rules, model and settings. Never a webhook secret, the Bot's memory or anything the Bot did.";
const EXPORT_UNSAVED = "Exports the saved Bot. Save first to include your changes.";

/** Import `answer` into a fresh draft from its simple setup, landing on the Advanced page. */
async function importInto(
  answer: Partial<BotImportAnswer> = {},
  over: Partial<BotSetup> = {},
): Promise<void> {
  await showDraft();
  if (Object.keys(over).length > 0) {
    server.setup = { ...server.setup, ...over };
  }
  server.importAnswer = {
    status: 200,
    body: { file: FILE, notices: [], errors: [], ...answer },
  };
  pickWith(new File([JSON.stringify(FILE)], "ci-watcher.marotte-bot.json"));
  button("Import a Bot file…", simple()).click();
  await vi.waitFor(() => {
    expect(pageShown()).toBe(true);
    expect(field<HTMLTextAreaElement>("Goal").value).toBe(FILE.goal);
  });
}

const topNotice = (): string => page().querySelector(".bot-adv-import")?.textContent.trim() ?? "";

/** The one control the page marks invalid, with what describes it. */
function invalidControl(): { card: number; label: string; said: string[] } {
  const marked = [...page().querySelectorAll<HTMLElement>("[aria-invalid='true']")].filter(visible);
  expect(marked).toHaveLength(1);
  const c = marked[0] as HTMLElement;
  return {
    card: ruleCards().indexOf(c.closest(".bot-rule") as HTMLElement),
    label: c.getAttribute("aria-label") ?? c.id,
    said: described(c),
  };
}

describe("importing a Bot file", () => {
  it("opens the Advanced page with the file's setup in place of the starter, saving nothing", async () => {
    await importInto();
    expect(pushRoute).toHaveBeenCalledWith({ kind: "chat", id: "c-draft", bot: true });
    expect((page().querySelector(".bot-adv-name") as HTMLInputElement).value).toBe("CI watcher");
    expect(ruleCards()).toHaveLength(2);
    expect(ruleCards()[1]?.textContent).toContain("Hourly");
    expect(saves()).toEqual([]);
  });

  it("says at its top which file it came from and that its texts become instructions", async () => {
    await importInto();
    expect(topNotice()).toBe(IMPORTED);
  });

  it("shows the file's steering in Custom steering, not folded away", async () => {
    await importInto();
    const steering = field<HTMLTextAreaElement>("Custom steering");
    expect(steering.value).toBe("Answer in English.");
    expect(steering.checkVisibility()).toBe(true);
  });

  it("creates the Bot on Create Bot only, under new rule and trigger ids", async () => {
    await importInto();
    button("Create Bot").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    const sent = saves()[0];
    expect(sent).toMatchObject({
      name: "CI watcher",
      goal: FILE.goal,
      steering: "Answer in English.",
      start: true,
    });
    const rules = sent?.rules ?? [];
    expect(rules.map((r) => r.spec.name)).toEqual(["Check in on the goal", "Hourly"]);
    expect(rules.map((r) => r.rule_id)).not.toContain(STARTER.id);
    for (const [i, r] of rules.entries()) {
      expect(r.rule_id).toMatch(/^[a-z2-7]{26}$/);
      expect(r.rule_id).not.toBe(FILE.rules[i]?.id);
      expect(r.spec.triggers[0]?.id).toMatch(/^[a-z2-7]{13}$/);
    }
  });

  it("sends no memory text, and the draft shows no memory notes control", async () => {
    await importInto();
    expect(buttons(page(), "View")).toEqual([]);
    expect(buttons(page(), "Clear memory")).toEqual([]);
    button("Create Bot").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
    });
    expect(Object.keys(saves()[0] ?? {})).not.toContain("memory_notes");
    expect(JSON.stringify(saves()[0])).not.toContain(server.memory.text.trim());
  });

  it("shows the model and effort notices beside their fields", async () => {
    await importInto({
      notices: [
        { field: "model", code: "model_not_offered", text: MODEL_NOTICE },
        { field: "effort", code: "effort_not_offered", text: EFFORT_NOTICE },
      ],
    });
    expect(described(field<HTMLSelectElement>("Model"))).toContain(MODEL_NOTICE);
    expect(described(field<HTMLSelectElement>("Effort"))).toContain(EFFORT_NOTICE);
  });

  it("keeps Supervised on, with its notice at the switch", async () => {
    await importInto(
      {
        file: { ...FILE, supervised: true },
        notices: [{ field: "supervised", code: "supervised_kept", text: SUPERVISED }],
      },
      { supervised: true },
    );
    const sw = field("Supervised");
    expect(sw.checked).toBe(true);
    expect(described(sw)).toContain(SUPERVISED);
  });

  it("drops a notice once its field is changed", async () => {
    await importInto(
      { notices: [{ field: "supervised", code: "supervised_kept", text: SUPERVISED }] },
      { supervised: true },
    );
    field("Supervised").click();
    await vi.waitFor(() => {
      expect(described(field("Supervised"))).not.toContain(SUPERVISED);
    });
  });

  it("shows an imported-off rule's line on its card with Enabled off, and after Create Bot and a reload, Enabled off alone", async () => {
    await importInto({
      file: {
        ...FILE,
        rules: [
          { ...FILE.rules[0], spec: { ...checkIn(), enabled: false } } as BotFile["rules"][number],
        ],
      },
      notices: [{ field: "rules[0].enabled", code: "imported_off", text: OFF_LINE }],
    });
    const card = ruleCards()[0] as HTMLElement;
    expect(card.textContent).toContain(OFF_LINE);
    const enabled = [...card.querySelectorAll<HTMLInputElement>("input[type='checkbox']")].find(
      (c) => c.closest("label")?.textContent.includes("Enabled") === true,
    );
    expect(enabled?.checked).toBe(false);
    button("Create Bot").click();
    await vi.waitFor(() => {
      expect(server.setup.bot?.started_at).toBe(1);
    });
    await closeBotAdvanced();
    _resetBotAdvancedForTest();
    _resetBotSetupForTest();
    setSessions([session("c-draft", "active")]);
    setPainted("c-draft");
    openBotAdvanced("c-draft");
    await vi.waitFor(() => {
      expect(ruleCards()).toHaveLength(1);
    });
    const after = ruleCards()[0] as HTMLElement;
    expect(after.textContent).not.toContain(OFF_LINE);
    expect(topNotice()).toBe("");
    const off = [...after.querySelectorAll<HTMLInputElement>("input[type='checkbox']")].find(
      (c) => c.closest("label")?.textContent.includes("Enabled") === true,
    );
    expect(off?.checked).toBe(false);
  });

  it("puts an import error under the control the same save error goes under", async () => {
    const error = { field: "rules[0].triggers[0].every.minutes", error: "Use at least 5 minutes" };
    await importInto({ errors: [error] });
    const fromImport = invalidControl();
    expect(fromImport.card).toBe(0);
    expect(fromImport.said).toContain("Use at least 5 minutes");
    server.refusals.push({
      ok: false,
      status: 400,
      reason: "bot_invalid",
      error: "this Bot's setup has errors",
      body: { error: "this Bot's setup has errors", reason: "bot_invalid", fields: [error] },
    });
    button("Create Bot").click();
    await vi.waitFor(() => {
      expect(saves()).toHaveLength(1);
      expect(invalidControl()).toEqual(fromImport);
    });
  });

  it("sends nothing for a Create Bot past one save's 1 MB, and says so at the top", async () => {
    await importInto();
    editStore(editorFor("c-draft"), (f) => ({ ...f, steering: "x".repeat(1 << 20) }), "advanced");
    button("Create Bot").click();
    await vi.waitFor(() => {
      expect(page().querySelector(".bot-adv-notice")?.textContent.trim()).toBe(TOO_BIG);
    });
    expect(saves()).toEqual([]);
  });
});

describe("the Bot file row", () => {
  const row = (): HTMLElement | null => page().querySelector(".bot-adv-file");

  it("closes a started Bot's This Bot block with Export Bot file and its help, and no checkbox", async () => {
    for (const over of [{}, { memory_file: { bytes: 4096, updated_at: 1 } }]) {
      await openBotPage([rule("R1", checkIn())], over);
      const r = row() as HTMLElement;
      expect(r.parentElement?.lastElementChild).toBe(r);
      expect(r.closest(".bot-adv-this")).not.toBeNull();
      expect(r.querySelector(".bot-adv-label, .section-option-label")?.textContent.trim()).toBe(
        "Bot file",
      );
      expect(described(button("Export Bot file"))).toEqual([EXPORT_HELP]);
      expect(r.querySelector("input")).toBeNull();
      await closeBotAdvanced();
      _resetBotAdvancedForTest();
      _resetBotSetupForTest();
    }
  });

  it("adds that it exports the saved Bot while changes are unsaved", async () => {
    await openBotPage();
    type(field<HTMLTextAreaElement>("Goal"), "Something else");
    expect(described(button("Export Bot file"))).toEqual([EXPORT_HELP, EXPORT_UNSAVED]);
  });

  it("downloads the Bot's file from its export, with no query, under the Bot's name", async () => {
    await openBotPage();
    server.exportAnswer = { status: 200, body: '{"format":"marotte-bot"}\n' };
    const clicked: HTMLAnchorElement[] = [];
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
      this: HTMLAnchorElement,
    ) {
      clicked.push(this);
    });
    button("Export Bot file").click();
    await vi.waitFor(() => {
      expect(clicked).toHaveLength(1);
    });
    expect(server.exports).toEqual(["/api/bots/c-bot/export"]);
    expect(clicked[0]?.download).toBe("Inbox triage-c-bot.marotte-bot.json");
    expect(vi.mocked(toastError)).not.toHaveBeenCalled();
  });

  it("says why when the export is refused", async () => {
    await openBotPage();
    server.exportAnswer = {
      status: 409,
      body: JSON.stringify({ error: "Create the Bot first to export it", reason: "bot_draft" }),
    };
    button("Export Bot file").click();
    await vi.waitFor(() => {
      expect(vi.mocked(toastError).mock.calls.map((c) => c[0])).toEqual([
        "Couldn't export this Bot: Create the Bot first to export it",
      ]);
    });
  });

  it("is absent from a draft's page", async () => {
    await showDraft();
    await followAdvanced();
    expect(row()).toBeNull();
    expect(buttons(page(), "Export Bot file")).toEqual([]);
  });
});
