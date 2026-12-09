// Tests for the security-profile picker in permissions-ui.ts.
import { describe, it, expect, beforeEach, vi } from "vitest";
import indexHtml from "../static/index.html?raw";
import type { PolicyView, PolicyRule } from "./types.js";

type SSEFn = (chatID: string, payload?: unknown) => void;

const mocks = vi.hoisted(() => ({
  apiGet: vi.fn<(path: string, signal?: AbortSignal) => Promise<PolicyView | null>>(),
  editDispatch:
    vi.fn<(args: Record<string, unknown>) => Promise<{ ok?: boolean; error?: string } | null>>(),
  explainDispatch: vi.fn<(args: Record<string, unknown>) => Promise<unknown>>(),
  profileDispatch:
    vi.fn<(args: Record<string, unknown>) => Promise<{ ok?: boolean; error?: string } | null>>(),
  confirm: vi.fn<(q: Confirmation) => Promise<boolean>>(),
  sseHandlers: new Map<string, SSEFn>(),
}));

vi.mock("./api-client.js", () => ({ apiGet: mocks.apiGet }));
vi.mock("./persist.js", () => ({ patchSettings: vi.fn(), settingsAsShown: vi.fn(() => null) }));
vi.mock("./confirm.js", () => ({ confirm: mocks.confirm }));
vi.mock("./bus.js", () => ({
  onSSE: (type: string, fn: SSEFn) => {
    mocks.sseHandlers.set(type, fn);
    return () => mocks.sseHandlers.delete(type);
  },
  onBus: () => () => undefined,
  BUS_ENGINE_READY: "engine:ready",
  // Present-but-inert so real-ESM linking succeeds: the tab projection widened this graph and these
  // names are imported somewhere in it. No case here calls them.
  apiGetTyped: vi.fn(),
}));
// permissions-ui reads the engine's trust from engine-status, whose actions need the apiAction the actions mock omits.
vi.mock("./engine-status.js", async () => {
  const { signal } = await import("@cplieger/reactive");
  return { shownEngineStatus: signal(null) };
});
vi.mock("./actions/index.js", () => ({
  registerCleanup: vi.fn(),
  bindLoadingState: vi.fn(() => vi.fn()),
}));
vi.mock("./actions/permissions.js", () => ({
  editNativeRule: { name: "permissions.edit_native_rule", dispatch: mocks.editDispatch },
  explainPolicy: { name: "permissions.explain", dispatch: mocks.explainDispatch },
  setSecurityProfile: { name: "permissions.set_profile", dispatch: mocks.profileDispatch },
}));

import { initNativePolicyUI, loadNativePolicy } from "./permissions-ui.js";
import { byId } from "./dom.js";
import { shippedAddForm } from "./__test-helpers__/add-forms.js";
import { confirmText } from "./__test-helpers__/confirm-text.js";
import type { Confirmation } from "./confirm.js";

/** The ladder as the server reports it. A short stand-in for policyfile.Profiles(): what matters
 *  is that the client renders the server's list in the server's ORDER, not what that list
 *  happens to hold. Custom last, loosest second-to-last, matching the real ladder's shape. */
const LADDER = [
  { id: "guarded", presets: ["read-workspace"] },
  { id: "read-only", presets: ["read-workspace", "read-all"] },
  { id: "trusted", presets: ["read-workspace", "read-all", "dev-shell"] },
  { id: "delegated", presets: ["read-workspace", "read-all", "dev-shell", "approve-for-me"] },
  { id: "unrestricted", presets: ["allow-all"] },
  { id: "custom", presets: [] },
];

function userRule(capability: string): PolicyRule {
  return {
    capability,
    effect: "allow",
    scope: "user",
    source: "/home/u/.kiro/settings/permissions.yaml",
    editable: true,
  };
}

function view(profile: string, rules: PolicyRule[] = [], saved = true): PolicyView {
  return {
    available: true,
    writable_scopes: ["user", "workspace"],
    capabilities: ["fs_read", "fs_write", "shell"],
    profiles: LADDER,
    profile,
    run_profile: saved ? profile : "trusted",
    profile_saved: saved,
    rules,
    load_errors: [],
  };
}

async function flush(): Promise<void> {
  for (let i = 0; i < 8; i++) {
    await Promise.resolve();
  }
}

function tag<T extends HTMLElement>(name: string, id: string): T {
  const e = document.createElement(name) as T;
  e.id = id;
  return e;
}

function radios(): HTMLInputElement[] {
  return [...byId("security-profile-list").querySelectorAll<HTMLInputElement>("input[type=radio]")];
}
function radioFor(id: string): HTMLInputElement {
  const found = radios().find((r) => r.value === id);
  if (!found) {
    throw new Error(`no radio for profile ${id}`);
  }
  return found;
}
function customizeBtn(): HTMLButtonElement {
  return byId<HTMLButtonElement>("security-profile-customize");
}
function statusText(): string {
  return byId("security-profile-status").textContent ?? "";
}
/** Read out of the DOM rather than imported, because what a reader sees is the rendered row. */
function descriptionFor(id: string): string {
  return radioFor(id).closest("label")?.querySelector(".profile-desc")?.textContent ?? "";
}
/** The Security-profile section's hint, straight out of the shipped markup. */
function securityProfileHint(): string {
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  return doc.querySelector("#security-profile-section .section-hint")?.textContent ?? "";
}
function ruleRemoveButtons(): HTMLButtonElement[] {
  return [...byId("native-policy-list").querySelectorAll<HTMLButtonElement>("button")];
}
function addRuleBtn(): HTMLButtonElement {
  return byId<HTMLButtonElement>("native-rule-add");
}

async function mount(v: PolicyView): Promise<void> {
  mocks.apiGet.mockResolvedValue(v);
  initNativePolicyUI();
  loadNativePolicy();
  await flush();
}

/** Click a profile radio the way a user does: the browser sets checked, then the change event
 *  fires. */
async function pick(id: string): Promise<void> {
  const r = radioFor(id);
  r.checked = true;
  r.dispatchEvent(new Event("change"));
  await flush();
}

function profileCalls(): Record<string, unknown>[] {
  return mocks.profileDispatch.mock.calls.map((c) => c[0]);
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.sseHandlers.clear();
  document.body.replaceChildren();
  const section = tag("div", "native-policy-section");
  section.appendChild(tag("p", "native-policy-status"));
  section.appendChild(tag("div", "native-policy-list"));
  section.appendChild(tag("p", "native-policy-empty-hint"));
  section.appendChild(shippedAddForm("native-rule-capability"));
  document.body.appendChild(section);

  document.body.appendChild(tag("div", "security-profile-list"));
  document.body.appendChild(tag("button", "security-profile-customize"));
  document.body.appendChild(tag("p", "security-profile-customize-hint"));
  document.body.appendChild(tag("p", "security-profile-status"));

  mocks.editDispatch.mockResolvedValue({ ok: true });
  mocks.profileDispatch.mockResolvedValue({ ok: true });
  mocks.confirm.mockResolvedValue(true);
});

describe("the profile ladder", () => {
  // The ladder decides what one click grants, so policyfile owns it and the client renders it. A
  // client that filtered or sorted this would offer a posture the server does not have, or put the
  // loosest option in the middle of a list a reader scans from cautious to permissive.
  it("renders the server's ladder in the server's order", async () => {
    await mount(view("guarded"));
    expect(radios().map((r) => r.value)).toEqual(LADDER.map((p) => p.id));
  });

  it("selects the profile the server says is in force", async () => {
    await mount(view("trusted"));
    expect(radioFor("trusted").checked).toBe(true);
    expect(radios().filter((r) => r.checked)).toHaveLength(1);
  });

  it("renders nothing at all when the server reports no ladder", async () => {
    await mount({ ...view("guarded"), profiles: [] });
    expect(radios()).toHaveLength(0);
  });

  // Re-selecting the active profile would otherwise clear the policy and rewrite it for no reason,
  // and on a Custom profile it would delete the user's own rules behind a confirm they did not
  // expect to see.
  it("does nothing when the profile already in force is re-selected", async () => {
    await mount(view("trusted"));
    await pick("trusted");
    expect(mocks.profileDispatch).not.toHaveBeenCalled();
    expect(mocks.confirm).not.toHaveBeenCalled();
  });

  // A checked radio fires no change event, and parentless runs stay on Trusted until a profile is
  // saved, so the default the picker shows on a fresh config has to save on a click.
  it("saves the default it shows checked when no profile is saved yet", async () => {
    await mount(view("delegated", [], false));
    mocks.profileDispatch.mockResolvedValue({ ok: true });
    radioFor("delegated").click();
    await flush();
    expect(profileCalls()).toEqual([{ profile: "delegated", seed: false }]);
  });

  it("writes nothing for a click on the checked profile once it is saved", async () => {
    await mount(view("delegated"));
    radioFor("delegated").click();
    await flush();
    expect(mocks.profileDispatch).not.toHaveBeenCalled();
  });

  it("writes once when another profile is clicked on an unsaved config", async () => {
    await mount(view("delegated", [], false));
    mocks.profileDispatch.mockResolvedValue({ ok: true });
    radioFor("trusted").click();
    await flush();
    expect(profileCalls()).toEqual([{ profile: "trusted", seed: false }]);
  });
});

// An unsaved default and a saved pick of it check the same radio, yet a parentless run opens on
// Trusted only while nothing is saved, so the picker has to say which one it is showing.
describe("a profile that is not saved yet", () => {
  it("says new chats start on it and workflow runs on the run profile until a click saves one", async () => {
    await mount(view("delegated", [], false));
    expect(statusText()).toContain("No saved profile is in use");
    expect(statusText()).toContain("New chats start on Approve for me");
    expect(statusText()).toContain("use Trusted until you click a profile");
  });

  it("names the run profile the server reports, not a copy of its default", async () => {
    await mount({ ...view("delegated", [], false), run_profile: "guarded" });
    expect(statusText()).toContain("use Guarded until you click a profile");
  });

  it("says nothing once the profile is saved", async () => {
    await mount(view("delegated"));
    expect(statusText()).toBe("");
  });

  it("clears the line once the click that saves the default reloads a saved view", async () => {
    await mount(view("delegated", [], false));
    mocks.apiGet.mockResolvedValue(view("delegated"));
    radioFor("delegated").click();
    await flush();
    expect(profileCalls()).toEqual([{ profile: "delegated", seed: false }]);
    expect(statusText()).toBe("");
  });
});

describe("the Customize button", () => {
  it("is offered on a named profile and hidden on Custom", async () => {
    await mount(view("trusted"));
    expect(customizeBtn().classList.contains("hidden")).toBe(false);

    await mount(view("custom", [userRule("shell")]));
    expect(customizeBtn().classList.contains("hidden")).toBe(true);
  });

  // The seeding door. `seed` is the entire difference between the two ways into Custom, so it is
  // the flag worth pinning rather than the endpoint.
  it("switches to Custom asking the server to seed from the profile in force", async () => {
    await mount(view("trusted"));
    customizeBtn().click();
    await flush();
    expect(profileCalls()).toEqual([{ profile: "custom", seed: true }]);
  });

  it("takes no confirmation, because it loses nothing", async () => {
    await mount(view("trusted"));
    customizeBtn().click();
    await flush();
    expect(mocks.confirm).not.toHaveBeenCalled();
  });

  // The copied rules are saved rules, which every chat keeps whatever its own profile, so a chat
  // set stricter on its pill gains them too: the door says so before it writes.
  it("says beside it that the copied rules reach every chat, and only while it shows", async () => {
    const hint = byId("security-profile-customize-hint");
    await mount(view("trusted"));
    expect(hint.classList.contains("hidden")).toBe(false);

    await mount(view("custom", [userRule("shell")]));
    expect(hint.classList.contains("hidden")).toBe(true);
  });

  it("ships a hint naming the copy into saved rules and their reach into every chat", () => {
    const doc = new DOMParser().parseFromString(indexHtml, "text/html");
    const text = doc.getElementById("security-profile-customize-hint")?.textContent ?? "";
    expect(text).toContain("copies this profile's rules into your saved rules");
    expect(text).toContain("Saved rules apply in every chat, whatever its shield pill says");
  });
});

describe("selecting a profile", () => {
  it("starts Custom blank when picked from the list", async () => {
    await mount(view("trusted"));
    await pick("custom");
    expect(profileCalls()).toEqual([{ profile: "custom", seed: false }]);
  });

  // The server MERGES rather than replaces, so hand-authored rules SURVIVE the switch and keep
  // applying beside the new profile.
  it("warns that rules the user authored survive the switch and keep applying", async () => {
    await mount(view("custom", [userRule("shell"), userRule("fs_write")]));
    await pick("trusted");

    expect(mocks.confirm).toHaveBeenCalledTimes(1);
    const q = mocks.confirm.mock.calls[0]?.[0];
    const [message, label, variant] = [confirmText(q), q?.confirmLabel, q?.variant];
    expect(message).toContain("2 custom rules STAY");
    expect(message).toContain("keep applying");
    expect(message).toContain("Trusted");
    expect(message).not.toContain("DELETED");
    expect(label).toBe("Switch anyway");
    // Still destructive styling: a grant persisting past a posture change is the security surprise
    // that styling is for.
    expect(variant).toBe("destructive");
    expect(profileCalls()).toEqual([{ profile: "trusted", seed: false }]);
  });

  it("writes nothing when that confirmation is declined", async () => {
    await mount(view("custom", [userRule("shell")]));
    mocks.confirm.mockResolvedValue(false);
    await pick("trusted");
    expect(mocks.profileDispatch).not.toHaveBeenCalled();
  });

  // Leaving a Custom profile that holds nothing loses nothing, so a confirm there would be a dialog
  // that teaches the reader to click through dialogs.
  it("does not confirm when Custom holds no rules of its own", async () => {
    await mount(view("custom"));
    await pick("guarded");
    expect(mocks.confirm).not.toHaveBeenCalled();
    expect(profileCalls()).toEqual([{ profile: "guarded", seed: false }]);
  });

  // A read-only baseline rule is not the user's to lose: it comes from a scope they cannot edit, so
  // counting it would confirm a deletion that is not happening.
  it("counts only rules in writable scopes as the user's own", async () => {
    await mount(
      view("custom", [
        {
          capability: "fs_write",
          effect: "ask",
          scope: "kiro",
          source: "kiro-scope",
          editable: false,
        },
        {
          capability: "fs_read",
          effect: "allow",
          scope: "session",
          source: "preset:read-workspace",
          editable: false,
        },
      ]),
    );
    await pick("guarded");
    expect(mocks.confirm).not.toHaveBeenCalled();
  });

  // The loosest profile earns its own confirm: it is the one that grants `power`, and it must state
  // what it cannot silence or a prompt afterwards reads as broken rather than as bounded.
  it("confirms the loosest profile by naming power and the prompts it keeps", async () => {
    await mount(view("guarded"));
    await pick("unrestricted");

    expect(mocks.confirm).toHaveBeenCalledTimes(1);
    const q = mocks.confirm.mock.calls[0]?.[0];
    const [message, label] = [confirmText(q), q?.confirmLabel];
    expect(message).toContain("power");
    expect(message).toContain("does NOT");
    expect(message).toContain(".git");
    expect(message).toMatch(/shell command[^.]*no prompt/);
    expect(label).toBe("Allow everything");
    expect(profileCalls()).toEqual([{ profile: "unrestricted", seed: false }]);
  });

  it("writes nothing when the loosest confirmation is declined", async () => {
    await mount(view("guarded"));
    mocks.confirm.mockResolvedValue(false);
    await pick("unrestricted");
    expect(mocks.profileDispatch).not.toHaveBeenCalled();
  });

  // The paint comes from the server, never from the click. A refused switch that left the radio
  // where the user put it would show a posture that is not in force, which is the class of lie this
  // whole panel was rebuilt to stop telling.
  it("repaints from the server and reports a refused switch", async () => {
    await mount(view("guarded"));
    mocks.profileDispatch.mockResolvedValue({ error: "policy file is not writable" });
    await pick("trusted");

    expect(radioFor("guarded").checked).toBe(true);
    expect(statusText()).toContain("policy file is not writable");
  });
});

// A selection REPLACES the policy across three files, and the server serializes nothing: two
// overlapping POSTs each snapshot both writable files before writing, so the second's snapshot can
// hold the first's rules and a failure in it then restores the FIRST profile's rules under a
// config.json naming the second.
describe("a selection in flight", () => {
  /** A dispatch that stays pending until the returned function is called. */
  function pendingProfileWrite(): () => void {
    let release = (): void => undefined;
    mocks.profileDispatch.mockReturnValue(
      new Promise((resolve) => {
        release = () => {
          resolve({ ok: true });
        };
      }),
    );
    return () => {
      release();
    };
  }

  it("makes the whole radiogroup inert until the write answers", async () => {
    await mount(view("guarded"));
    const release = pendingProfileWrite();

    await pick("trusted");
    expect(radios().every((r) => r.disabled)).toBe(true);
    expect(customizeBtn().disabled).toBe(true);

    release();
    await flush();
    expect(radios().some((r) => r.disabled)).toBe(false);
    expect(customizeBtn().disabled).toBe(false);
  });

  it("releases the radios when the write fails", async () => {
    await mount(view("guarded"));
    mocks.profileDispatch.mockResolvedValue({ error: "policy file is not writable" });

    await pick("trusted");

    expect(radios().some((r) => r.disabled)).toBe(false);
    expect(statusText()).toContain("policy file is not writable");
  });

  it("covers the Customize door too", async () => {
    await mount(view("trusted"));
    const release = pendingProfileWrite();

    customizeBtn().click();
    await flush();
    expect(radios().every((r) => r.disabled)).toBe(true);

    release();
    await flush();
    expect(radios().some((r) => r.disabled)).toBe(false);
  });
});

describe("the table outside Custom", () => {
  // With a profile in charge, a hand-edit would be a second writer of one posture and the first
  // thing to disagree with the picker.
  it("disables every editing control on a named profile", async () => {
    await mount(view("trusted", [userRule("shell")]));
    expect(addRuleBtn().disabled).toBe(true);
    for (const b of ruleRemoveButtons()) {
      expect(b.disabled).toBe(true);
    }
    expect(byId("native-policy-section").classList.contains("native-policy-locked")).toBe(true);
  });

  it("enables them again on Custom", async () => {
    await mount(view("custom", [userRule("shell")]));
    expect(addRuleBtn().disabled).toBe(false);
    for (const b of ruleRemoveButtons()) {
      expect(b.disabled).toBe(false);
    }
    expect(byId("native-policy-section").classList.contains("native-policy-locked")).toBe(false);
  });

  // The lock runs AFTER the rows are rebuilt. Locking first would disable controls that are about
  // to be replaced by fresh enabled ones, which looks like it works until the row count changes.
  it("locks rows that the same load rebuilt", async () => {
    await mount(view("trusted", [userRule("shell"), userRule("fs_write"), userRule("mcp")]));
    const buttons = ruleRemoveButtons();
    expect(buttons.length).toBeGreaterThan(0);
    for (const b of buttons) {
      expect(b.disabled).toBe(true);
    }
  });
});

describe("what a profile description promises", () => {
  // read-only grants read-all, which is fs_read OUTSIDE the workspace. "Reads any file on this
  // machine" covers that in general terms and never names the consequence, so a reader picking a
  // rung called read-only was not told it exposes credentials.
  it("names read-only's real escalation rather than describing it in general terms", async () => {
    await mount(view("guarded"));
    const desc = descriptionFor("read-only");
    expect(desc).toContain("outside this workspace");
    expect(desc).toContain("SSH key");
    expect(desc).toContain("no prompt");
  });

  // Read-only sends no shell preset, so a command asks. Claiming it runs "read-only commands" would
  // invite a reader to expect `git status > file` or `git log --output=file` to pass unprompted.
  it("says read-only asks before every shell command", async () => {
    await mount(view("guarded"));
    const desc = descriptionFor("read-only");
    expect(desc).toMatch(/shell command[^.]*asks/i);
    expect(desc).not.toContain("read-only commands");
  });

  // The id is marotte's; the label is upstream's name for the preset it adds.
  it("names the delegated rung Approve for me and says the safety check answers its asks", async () => {
    await mount(view("guarded"));
    const label = radioFor("delegated").closest("label")?.querySelector("span")?.textContent ?? "";
    expect(label).toBe("Approve for me");
    const desc = descriptionFor("delegated");
    expect(desc).toContain("Kiro's safety check");
    expect(desc).toMatch(/asks you when it is unsure/);
    expect(desc).toContain("model call");
    expect(desc).toContain("the requests no rule settles");
    expect(desc).toContain("a file-tool write to .git or .kiro/agents, still asks");
  });

  // KAS never checks a shell redirect's target against fs_write rules or Kiro's own protected paths,
  // so on any rung that allows a shell command, that command can write anywhere unprompted.
  it.each(["trusted", "delegated", "unrestricted"])(
    "says %s lets a shell command write .kiro/agents with no prompt",
    async (id) => {
      await mount(view("guarded"));
      const desc = descriptionFor(id);
      expect(desc).toContain("shell");
      expect(desc).toContain(".kiro/agents");
      expect(desc).toContain("no prompt");
    },
  );

  // marotte refuses an agent shell command naming Kiro's permission files on every rung, so a rung
  // that allows shell commands must not promise that a redirect reaches them.
  it.each(["trusted", "delegated", "unrestricted"])(
    "says %s refuses a shell write to Kiro's permission files",
    async (id) => {
      await mount(view("guarded"));
      const desc = descriptionFor(id);
      expect(desc).toContain("Kiro's permission files");
      expect(desc).toContain("refused");
      expect(desc).not.toContain("any file through a redirect");
      expect(desc).not.toContain("Kiro's settings included");
    },
  );

  // Every rung reaches workflow steps and subagents, a named rung through its presets and Custom
  // through its files, and no rung writes a rule to disk, so a description that singled one rung
  // out for either would push a reader up the ladder on a false premise.
  it("claims no step or subagent coverage and no durable rule on any rung", async () => {
    await mount(view("guarded"));
    for (const id of ["guarded", "read-only", "trusted", "delegated", "unrestricted", "custom"]) {
      const desc = descriptionFor(id);
      expect(desc).not.toMatch(/workflow step/i);
      expect(desc).not.toContain("subagent");
      expect(desc).not.toContain("durable");
      expect(desc).not.toContain("permissions file");
    }
  });
});

describe("the Security profile section hint", () => {
  it("says the user's own rules are kept beside the profile", () => {
    expect(securityProfileHint()).toContain("keep applying alongside the profile");
  });

  it("says it is the profile new chats start on, and names Approve for me as the default", () => {
    const hint = securityProfileHint();
    expect(hint).toContain("New chats start on this profile");
    expect(hint).toContain("Approve for me unless you pick another");
  });

  it("claims no reach into open chats, which keep their own profile", () => {
    expect(securityProfileHint()).not.toMatch(/open chats switch/i);
  });

  it("claims no write, no replacement and no step-coverage difference", () => {
    const hint = securityProfileHint();
    expect(hint).not.toContain("durable");
    expect(hint).not.toContain("permissions file");
    expect(hint).not.toMatch(/workflow step/i);
    expect(hint).not.toContain("replaces the rules below");
  });
});

describe("an empty Custom policy", () => {
  // Custom sends no presets, so with no rules of its own the agent asks before it may even read a
  // file. Leaving that to be discovered one prompt at a time is the same defect as a control that
  // silently does nothing.
  it("says that everything asks, including reading a file", async () => {
    await mount(view("custom"));
    expect(statusText()).toContain("no rules");
    expect(statusText()).toContain("reading a file");
  });

  it("says nothing once the table holds a rule", async () => {
    await mount(view("custom", [userRule("fs_read")]));
    expect(statusText()).toBe("");
  });

  it("says nothing on a named profile, which has presets behind it", async () => {
    await mount(view("guarded"));
    expect(statusText()).toBe("");
  });
});

// A `permissions_changed` frame usually changes nothing about the picker or the table — KAS
// hot-reloads the file, and a profile write touches it twice — so a repaint that rebuilt them threw
// away the keyboard's place and any open `<select>` for no information at all.
describe("a repaint keeps what it did not change", () => {
  /** Element-by-element IDENTITY. `toEqual` over two arrays of DOM nodes compares them
   *  STRUCTURALLY, so it passes for a rebuilt row holding the same markup — the exact thing
   *  these cases exist to detect. */
  function sameElements(after: readonly Element[], before: readonly Element[]): void {
    expect(after).toHaveLength(before.length);
    for (const [i, el] of before.entries()) {
      expect(after[i], `element ${String(i)} was replaced`).toBe(el);
    }
  }

  /** A second load with the same answer, as a `permissions_changed` frame produces. */
  async function reload(v: PolicyView): Promise<void> {
    mocks.apiGet.mockResolvedValue(v);
    loadNativePolicy();
    await flush();
  }

  it("keeps every profile radio, so focus and the checked state survive", async () => {
    await mount(view("trusted"));
    const before = radios();
    radioFor("trusted").focus();

    await reload(view("trusted"));

    sameElements(radios(), before);
    expect(document.activeElement).toBe(before[2]);
  });

  // The paint still comes from the server: a kept row is repainted, not left alone.
  it("still moves the checked radio when the server's answer changed", async () => {
    await mount(view("trusted"));
    const before = radios();

    await reload(view("guarded"));

    sameElements(radios(), before);
    expect(radioFor("guarded").checked).toBe(true);
    expect(radioFor("trusted").checked).toBe(false);
  });

  it("keeps a rule row a frame left alone", async () => {
    const rules = [userRule("fs_read"), userRule("shell")];
    await mount(view("custom", rules));
    const before = [...byId("native-policy-list").children];
    expect(before.length).toBeGreaterThan(2);

    await reload(view("custom", rules));

    sameElements([...byId("native-policy-list").children], before);
  });

  // One rule's effect moving repaints THAT row IN PLACE and leaves its neighbour untouched. In
  // place rather than remounted, because replacing a row mid-list re-seats every row before it — a
  // property of the shared reconcile that `permissions-ui.ts` records at the call site.
  it("repaints only the rule whose effect moved, in place", async () => {
    const read = userRule("fs_read");
    const shell = userRule("shell");
    await mount(view("custom", [read, shell]));
    const before = [...byId("native-policy-list").children];
    const readSelect = before[1]?.querySelector("select");
    expect(readSelect).not.toBeNull();

    await reload(view("custom", [read, { ...shell, effect: "deny" }]));

    // Every element survives, the edited one included.
    sameElements([...byId("native-policy-list").children], before);
    // The untouched row kept its own control, not just its box.
    expect(before[1]?.querySelector("select")).toBe(readSelect);
    // And the edited row tells the truth about its new effect, on both channels.
    expect(before[2]?.className).toContain("native-rule-deny");
    expect(before[2]?.querySelector<HTMLSelectElement>("select")?.value).toBe("deny");
  });
});
