// The agent-ignore chip rendering and the supervised-default toggle in permissions-ui.ts.
import { describe, it, expect, beforeEach, vi } from "vitest";
import indexHtml from "../static/index.html?raw";
import type { EffectiveSettings } from "./persist.js";
import { settingsPayload } from "./__test-helpers__/settings.js";

const mocks = vi.hoisted(() => ({
  apiGet: vi.fn<(path: string, signal?: AbortSignal) => Promise<unknown>>(),
  patchSettings:
    vi.fn<
      (patch: Partial<EffectiveSettings>, ...rest: unknown[]) => Promise<{ outcome: string }>
    >(),
  /** What persist.settingsAsShown answers. */
  shown: null as EffectiveSettings | null,
}));

// Mock only the I/O edges. chip (buildChip), reconcile,
// @cplieger/reactive (el), icons, and dom (byId/maybeEl over the real
// document) stay real so we exercise the actual DOM behaviour.
vi.mock("./api-client.js", () => ({ apiGet: mocks.apiGet }));
vi.mock("./persist.js", () => ({
  patchSettings: mocks.patchSettings,
  settingsAsShown: () => mocks.shown,
}));
vi.mock("./actions/index.js", () => ({
  registerCleanup: vi.fn(),
  bindLoadingState: vi.fn(() => vi.fn()),
  // Present-but-inert so real-ESM linking succeeds: the tab projection widened this graph and these
  // names are imported somewhere in it. No case here calls them.
  apiGetTyped: vi.fn(),
}));
vi.mock("./engine-status.js", async () => {
  const { signal } = await import("@cplieger/reactive");
  return { shownEngineStatus: signal<{ untrusted: boolean } | null>(null) };
});
vi.mock("./actions/permissions.js", () => ({
  editNativeRule: { dispatch: vi.fn() },
  explainPolicy: { dispatch: vi.fn() },
  setSecurityProfile: { dispatch: vi.fn() },
}));

import {
  applyPermissionsPanel,
  initPermissionsUI,
  agentIgnoreEntryError,
  AGENT_IGNORE_FLOOR,
} from "./permissions-ui.js";
import { byId } from "./dom.js";
import { shownEngineStatus } from "./engine-status.js";
import { fill, shippedAddForm } from "./__test-helpers__/add-forms.js";

function div(id: string): HTMLDivElement {
  const e = document.createElement("div");
  e.id = id;
  return e;
}
function hint(id: string): HTMLParagraphElement {
  const e = document.createElement("p");
  e.id = id;
  e.className = "section-hint hidden";
  return e;
}
function checkbox(id: string): HTMLInputElement {
  const e = document.createElement("input");
  e.id = id;
  e.type = "checkbox";
  return e;
}

async function flush(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
}

function initWith(ignoreFiles: string[], supervised = false): void {
  initPermissionsUI(
    settingsPayload({ agent_ignore_files: ignoreFiles, supervised_default: supervised }),
  );
}

function ignoreChips(): HTMLElement[] {
  const c = byId<HTMLDivElement>("agent-ignore-chips");
  return Array.from(c.querySelectorAll<HTMLElement>(".chip"));
}
function chipLabel(ch: HTMLElement): string | null {
  return ch.querySelector<HTMLElement>(".chip-label")?.textContent ?? null;
}

beforeEach(() => {
  vi.clearAllMocks();
  document.body.replaceChildren();

  // Supervised default toggle.
  document.body.appendChild(checkbox("supervised-default-checkbox"));

  // Agent ignore section.
  document.body.appendChild(div("agent-ignore-chips"));
  document.body.appendChild(hint("agent-ignore-empty-hint"));
  document.body.appendChild(shippedAddForm("agent-ignore-input"));

  mocks.patchSettings.mockResolvedValue({ outcome: "failed" });
  mocks.shown = null;
});

// Supervised default toggle.

describe("supervised default toggle", () => {
  it("seeds from settings and PATCHes on change", async () => {
    initWith([], true);
    const box = byId<HTMLInputElement>("supervised-default-checkbox");
    expect(box.checked).toBe(true);

    box.checked = false;
    box.dispatchEvent(new Event("change"));
    await flush();

    expect(mocks.patchSettings).toHaveBeenCalledWith(
      { supervised_default: false },
      { el: box, key: "supervised_default", on: true },
    );
  });
});

describe("the Unattended Bot turns switch", () => {
  it("seeds from bot_auto_approve, PATCHes it on change and follows another device's write", async () => {
    document.body.appendChild(checkbox("bot-auto-approve-checkbox"));
    initPermissionsUI(settingsPayload({ bot_auto_approve: true }));
    const box = byId<HTMLInputElement>("bot-auto-approve-checkbox");
    expect(box.checked).toBe(true);

    box.checked = false;
    box.dispatchEvent(new Event("change"));
    await flush();
    expect(mocks.patchSettings).toHaveBeenCalledWith(
      { bot_auto_approve: false },
      { el: box, key: "bot_auto_approve", on: true },
    );

    applyPermissionsPanel(settingsPayload({ bot_auto_approve: true }));
    expect(box.checked).toBe(true);
  });
});

describe("the switch for Bots set up by agents", () => {
  it("seeds from bots_by_agents_enabled, PATCHes it and follows another device's write", async () => {
    document.body.appendChild(checkbox("bots-by-agents-checkbox"));
    initPermissionsUI(settingsPayload({ bots_by_agents_enabled: false }));
    const box = byId<HTMLInputElement>("bots-by-agents-checkbox");
    expect(box.checked).toBe(false);

    box.checked = true;
    box.dispatchEvent(new Event("change"));
    await flush();
    expect(mocks.patchSettings).toHaveBeenCalledWith(
      { bots_by_agents_enabled: true },
      { el: box, key: "bots_by_agents_enabled", on: true },
    );

    applyPermissionsPanel(settingsPayload({ bots_by_agents_enabled: false }));
    expect(box.checked).toBe(false);
  });
});

// Another device's settings reach the panel through applyPermissionsPanel.

describe("the panel follows the settings as shown", () => {
  it("repaints the switch and the ignore list", () => {
    initWith([".gitignore"], true);
    applyPermissionsPanel(
      settingsPayload({
        agent_ignore_files: [".gitignore", ".npmignore"],
        supervised_default: false,
      }),
    );
    expect(byId<HTMLInputElement>("supervised-default-checkbox").checked).toBe(false);
    expect(ignoreChips().map(chipLabel)).toEqual([".gitignore", ".npmignore"]);
  });

  it("builds an add from the list another device saved, not the one this page opened with", async () => {
    initWith([".gitignore"]);
    applyPermissionsPanel(settingsPayload({ agent_ignore_files: [".gitignore", ".npmignore"] }));
    fill(byId<HTMLInputElement>("agent-ignore-input"), ".env.dec");
    byId<HTMLButtonElement>("agent-ignore-add").click();
    await flush();
    expect(mocks.patchSettings).toHaveBeenCalledWith({
      agent_ignore_files: [".gitignore", ".npmignore", ".env.dec"],
    });
  });

  it("shows the list the settings hold once a write settles", async () => {
    initWith([".gitignore"]);
    // The write failed, so the settings as shown are what the server holds.
    mocks.shown = settingsPayload({ agent_ignore_files: [".gitignore"] });
    fill(byId<HTMLInputElement>("agent-ignore-input"), ".env.dec");
    byId<HTMLButtonElement>("agent-ignore-add").click();
    expect(ignoreChips().map(chipLabel), "the add, while its write is out").toEqual([
      ".gitignore",
      ".env.dec",
    ]);
    await flush();
    expect(ignoreChips().map(chipLabel)).toEqual([".gitignore"]);
  });
});

// Agent ignore chips: keyed reconcile add/remove preserves node identity.

describe("renderIgnoreChips — keyed reconcile", () => {
  it("clears and refocuses the path input after an add (repeat entry)", async () => {
    initWith([]);

    const pathInput = byId<HTMLInputElement>("agent-ignore-input");
    fill(pathInput, ".dockerignore");
    byId<HTMLButtonElement>("agent-ignore-add").click();
    await flush();

    expect(ignoreChips()).toHaveLength(1);
    expect(pathInput.value).toBe("");
    expect(document.activeElement).toBe(pathInput);
  });

  it("preserves existing chip nodes on add and drops only the removed one", async () => {
    initWith([".gitignore", ".env.dec"]);

    expect(ignoreChips()).toHaveLength(2);
    const gitignore = ignoreChips().find((c) => chipLabel(c) === ".gitignore");
    expect(gitignore).toBeDefined();
    expect(byId("agent-ignore-empty-hint").classList.contains("hidden")).toBe(true);

    // Add a third entry; the keyed reconcile must reuse the existing .gitignore node rather than
    // rebuilding the whole row.
    fill(byId<HTMLInputElement>("agent-ignore-input"), ".dockerignore");
    byId<HTMLButtonElement>("agent-ignore-add").click();
    await flush();

    expect(ignoreChips()).toHaveLength(3);
    const gitignoreAfter = ignoreChips().find((c) => chipLabel(c) === ".gitignore");
    expect(gitignoreAfter).toBe(gitignore);

    const added = ignoreChips().find((c) => chipLabel(c) === ".dockerignore");
    added?.querySelector<HTMLButtonElement>(".chip-remove")?.click();
    await flush();

    expect(ignoreChips()).toHaveLength(2);
    expect(ignoreChips().some((c) => chipLabel(c) === ".dockerignore")).toBe(false);
    expect(ignoreChips().find((c) => chipLabel(c) === ".gitignore")).toBe(gitignore);
  });

  it("renders the seeded defaults, and an add persists them beside the new entry", async () => {
    // The server now resolves that default into the response, so the seeded values arrive as
    // ordinary values and the row has nothing to invent. settingsPayload() with no override is the
    // fresh-volume payload.
    initPermissionsUI(settingsPayload());

    expect(ignoreChips().map(chipLabel)).toEqual([".gitignore", ".kiroignore"]);
    expect(byId("agent-ignore-empty-hint").classList.contains("hidden")).toBe(true);

    fill(byId<HTMLInputElement>("agent-ignore-input"), ".env.dec");
    byId<HTMLButtonElement>("agent-ignore-add").click();
    await flush();

    expect(mocks.patchSettings).toHaveBeenCalledWith({
      agent_ignore_files: [".gitignore", ".kiroignore", ".env.dec"],
    });
  });

  it("ignores duplicate adds", async () => {
    initWith([".gitignore"]);

    fill(byId<HTMLInputElement>("agent-ignore-input"), ".gitignore");
    byId<HTMLButtonElement>("agent-ignore-add").click();
    await flush();

    expect(ignoreChips()).toHaveLength(1);
    expect(mocks.patchSettings).not.toHaveBeenCalled();
  });
});

// The copy under these two controls, read out of the shipped markup rather than a fixture, because
// the copy IS the deliverable: both hints make a claim about a SECURITY boundary, and an over-broad
// one leaves an operator with a wrong model of what they achieved, which is the same class of harm
// as an under-enforced one.

function sectionFor(saveStatusKey: string): Element {
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  const section = doc
    .querySelector(`[data-save-status="${saveStatusKey}"]`)
    ?.closest(".page-section");
  if (!section) {
    throw new Error(`no section carrying data-save-status="${saveStatusKey}"`);
  }
  return section;
}

function textOf(el: Element | null | undefined): string {
  return (el?.textContent ?? "").replace(/\s+/g, " ").trim();
}

describe("the agent-ignore hint", () => {
  const hint = (): string =>
    textOf(sectionFor("agent_ignore_files").querySelector(".section-hint"));

  // The hint says what the list does for the reader in two sentences, and the one limit a reader
  // acts on: a shell command still reads a listed file, so the list is not a way to hide a secret.
  it("says the floor is always used while the engine is trusted", () => {
    expect(hint()).toContain(".kiroignore");
    expect(hint()).toContain("always used");
    expect(hint()).toContain("while the agent engine is Trusted");
  });

  it("names the file tools as what the list reaches", () => {
    expect(hint()).toContain("file tools cannot read");
  });

  it("says a shell command still reads a listed file", () => {
    expect(hint()).toContain("Shell commands can still read them");
    expect(hint()).toContain("does not hide secrets");
  });

  // The knowledge index is built by a separate KAS path this list was never shown to reach. Copy
  // that promised it would be a claim nobody measured.
  it("promises nothing about the knowledge index", () => {
    expect(hint()).not.toContain("knowledge");
    expect(hint()).not.toContain("index");
  });

  // The same over-broad claim, one element down: the empty state offered .gitignore as keeping
  // every gitignored path "off-limits to reads".
  it("scopes the empty state's suggestion the same way", () => {
    const doc = new DOMParser().parseFromString(indexHtml, "text/html");
    const empty = textOf(doc.querySelector("#agent-ignore-empty-hint"));
    expect(empty).toContain("away from the file tools");
    expect(empty).not.toContain("off-limits");
  });
});

// An untrusted engine drops every ignore file, .kiroignore included, so the floor row and the panel say so while the
// running engine is untrusted, and only then.
describe("the floor under the running engine's trust", () => {
  const engine = shownEngineStatus as unknown as { value: { untrusted: boolean } | null };
  const shipped = (id: string): Element => {
    const found = new DOMParser().parseFromString(indexHtml, "text/html").getElementById(id);
    if (found === null) {
      throw new Error(`index.html has no #${id}`);
    }
    return document.importNode(found, true);
  };
  const note = (): string => textOf(byId("agent-ignore-floor").querySelector(".chip-note"));
  const untrustedHint = (): HTMLElement => byId("agent-ignore-untrusted-hint");

  beforeEach(() => {
    engine.value = null;
    document.body.appendChild(shipped("agent-ignore-untrusted-hint"));
    document.body.appendChild(div("agent-ignore-floor"));
  });

  it("says always enforced, and hides the untrusted line, while the engine is trusted or not known", () => {
    initWith([]);
    expect(note()).toBe("always enforced");
    expect(untrustedHint().hidden).toBe(true);
    engine.value = { untrusted: false };
    expect(note()).toBe("always enforced");
    expect(untrustedHint().hidden).toBe(true);
  });

  it("says the list is not enforced while the running engine is untrusted", () => {
    initWith([]);
    engine.value = { untrusted: true };
    expect(note()).toBe("not enforced while Untrusted");
    expect(untrustedHint().hidden).toBe(false);
    expect(textOf(untrustedHint())).toContain(".kiroignore included");
    // The panel's lead hint shows above the untrusted line in both modes, so its "always used"
    // must be scoped to a trusted engine or the panel says both.
    const lead = textOf(sectionFor("agent_ignore_files").querySelector(".section-hint"));
    expect(lead).toContain(
      "cannot read while the agent engine is Trusted: .kiroignore is always used",
    );
    engine.value = { untrusted: false };
    expect(note()).toBe("always enforced");
    expect(untrustedHint().hidden).toBe(true);
  });
});

describe("agentIgnoreEntryError", () => {
  // The FLOOR arm is marotte's own and has no server counterpart, so nothing in internal/settings
  // can fail if it goes: .kiroignore is a perfectly valid entry that is already sent to the agent
  // engine, and accepting it produces a duplicate row the panel then renders twice.
  it("refuses the floor, because it is already in the list", () => {
    expect(agentIgnoreEntryError(AGENT_IGNORE_FLOOR)).not.toBeNull();
  });

  // The control: an ordinary basename the floor arm must not swallow.
  it("accepts an ordinary ignore-file name", () => {
    expect(agentIgnoreEntryError(".dockerignore")).toBeNull();
  });
});

describe("the supervised-mode hint", () => {
  const section = (): Element => sectionFor("supervised_default");
  const lead = (): string => textOf(section().querySelector(":scope > .section-hint"));

  // One hint: what the mode does, the per-chat override, and the on-disk hazard a reader needs
  // before turning it on.
  it("states the review, the per-chat override and the on-disk hazard", () => {
    expect(lead()).toContain("review its file changes");
    expect(lead()).toContain("default for new chats");
    expect(lead()).toContain("chat-options menu");
    expect(lead()).toContain("on disk");
  });

  it("keeps the review mechanics in the one hint, with no disclosure", () => {
    expect(section().querySelector("details")).toBeNull();
    expect(lead()).toContain("every file starts ticked");
  });
});

// Empty states live in sibling hint elements, not inside the chip containers.

describe("empty states", () => {
  it("shows the sibling hint and keeps the chip container free of stray nodes", () => {
    initWith([]);

    const ignoreContainer = byId<HTMLDivElement>("agent-ignore-chips");
    expect(ignoreContainer.querySelectorAll(".chip")).toHaveLength(0);
    expect(ignoreContainer.querySelector("p")).toBeNull();
    expect(byId("agent-ignore-empty-hint").classList.contains("hidden")).toBe(false);
  });

  it("hides the hint once an ignore file is present", () => {
    initWith([".gitignore"]);
    expect(byId("agent-ignore-empty-hint").classList.contains("hidden")).toBe(true);
    expect(ignoreChips()).toHaveLength(1);
  });
});

// A config.json edited on disk can list an entry twice; the server refuses such a write.
describe("an ignore list that repeats an entry", () => {
  it("shows the entry once, and leaves no stale chip when the list moves on", () => {
    initWith([".gitignore", ".npmignore", ".gitignore"]);
    expect(ignoreChips().map(chipLabel)).toEqual([".gitignore", ".npmignore"]);

    applyPermissionsPanel(settingsPayload({ agent_ignore_files: [".npmignore", ".npmignore"] }));
    expect(ignoreChips().map(chipLabel)).toEqual([".npmignore"]);
  });

  it("sends a remove without the repeat", async () => {
    initWith([".gitignore", ".npmignore", ".gitignore"]);
    const npm = ignoreChips().find((c) => chipLabel(c) === ".npmignore");
    npm?.querySelector<HTMLButtonElement>(".chip-remove")?.click();
    await flush();
    expect(mocks.patchSettings).toHaveBeenCalledWith({ agent_ignore_files: [".gitignore"] });
  });
});
