// The Active-policy table's own surfaces in permissions-ui.ts: the per-row hints, the capability
// pickers, and the "Test a decision (why?)" box. The profile picker's tests live beside them in
// permissions-profile.test.ts.
import { describe, it, expect, beforeEach, vi } from "vitest";
import type { PolicyView, PolicyRule, PolicyExplainResult } from "./types.js";

type SSEFn = (chatID: string, payload?: unknown) => void;

const mocks = vi.hoisted(() => ({
  apiGet: vi.fn<(path: string, signal?: AbortSignal) => Promise<PolicyView | null>>(),
  editDispatch:
    vi.fn<(args: Record<string, unknown>) => Promise<{ ok?: boolean; error?: string } | null>>(),
  explainDispatch: vi.fn<(args: Record<string, unknown>) => Promise<PolicyExplainResult | null>>(),
  profileDispatch:
    vi.fn<(args: Record<string, unknown>) => Promise<{ ok?: boolean; error?: string } | null>>(),
  confirm: vi.fn<(msg: string, label?: string, variant?: string) => Promise<boolean>>(),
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
  // Present-but-inert so real-ESM linking succeeds: this graph reaches names no case here calls.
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

const SOURCE = "/home/u/.kiro/settings/permissions.yaml";

function userRule(capability: string, over: Partial<PolicyRule> = {}): PolicyRule {
  return { capability, effect: "allow", scope: "user", source: SOURCE, editable: true, ...over };
}

function view(rules: PolicyRule[], caps = ["fs_read", "fs_write", "shell"]): PolicyView {
  return {
    available: true,
    writable_scopes: ["user", "workspace"],
    capabilities: caps,
    // Custom, so the table is editable and its rows carry their controls.
    profiles: [
      { id: "guarded", presets: ["read-workspace"] },
      { id: "unrestricted", presets: ["allow-all"] },
      { id: "custom", presets: [] },
    ],
    profile: "custom",
    run_profile: "custom",
    profile_saved: true,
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

async function mount(v: PolicyView): Promise<void> {
  mocks.apiGet.mockResolvedValue(v);
  initNativePolicyUI();
  loadNativePolicy();
  await flush();
}

/** A second load, as a `permissions_changed` frame produces. */
async function reload(v: PolicyView): Promise<void> {
  mocks.apiGet.mockResolvedValue(v);
  loadNativePolicy();
  await flush();
}

/** Read out of the DOM, because what a reader gets is the rendered row rather than the builder's
 *  return. */
function rowFor(capability: string): HTMLElement {
  const rows = [...byId("native-policy-list").querySelectorAll<HTMLElement>(".native-rule")];
  const found = rows.find((r) => r.querySelector(".native-rule-cap")?.textContent === capability);
  if (!found) {
    throw new Error(`no rule row for ${capability}`);
  }
  return found;
}

function capabilityOptions(id: string): string[] {
  return [...byId<HTMLSelectElement>(id).options].map((o) => o.value);
}

async function runExplain(capability: string, resource = ""): Promise<string> {
  byId<HTMLSelectElement>("native-explain-capability").value = capability;
  byId<HTMLInputElement>("native-explain-resource").value = resource;
  byId<HTMLButtonElement>("native-explain-run").click();
  await flush();
  return byId("native-explain-result").textContent ?? "";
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
  section.appendChild(shippedAddForm("native-explain-capability"));
  section.appendChild(tag("p", "native-explain-result"));
  document.body.appendChild(section);

  document.body.appendChild(tag("div", "security-profile-list"));
  document.body.appendChild(tag("button", "security-profile-customize"));
  document.body.appendChild(tag("p", "security-profile-status"));

  mocks.editDispatch.mockResolvedValue({ ok: true });
  mocks.profileDispatch.mockResolvedValue({ ok: true });
  mocks.confirm.mockResolvedValue(true);
});

// A native `title` is the browser's own tooltip: it misses the styled treatment every other hover
// in the app uses, and it publishes no accessible description, so it reaches mouse users only.
describe("a rule row's hints", () => {
  it("carries the provenance path on the app's tooltip, not a native title", async () => {
    await mount(view([userRule("shell")]));
    const src = rowFor("shell").querySelector<HTMLElement>(".native-rule-src");

    expect(src?.getAttribute("data-tooltip")).toBe(SOURCE);
    expect(src?.hasAttribute("title")).toBe(false);
  });

  // `shortSource` elides the path on screen, so without a label the whole of it reaches nobody who
  // is not hovering.
  it("names the provenance path for a reader who cannot hover", async () => {
    await mount(view([userRule("shell")]));
    const src = rowFor("shell").querySelector<HTMLElement>(".native-rule-src");

    expect(src?.textContent).not.toContain("/home/u");
    expect(src?.getAttribute("aria-label")).toContain(SOURCE);
  });

  it("says nothing about a rule with no source", async () => {
    await mount(view([userRule("shell", { source: "" })]));
    const src = rowFor("shell").querySelector<HTMLElement>(".native-rule-src");

    expect(src?.hasAttribute("data-tooltip")).toBe(false);
    expect(src?.hasAttribute("aria-label")).toBe(false);
  });

  it("puts the remove and effect hints on the same channel", async () => {
    await mount(view([userRule("shell")]));
    const row = rowFor("shell");
    const rm = row.querySelector<HTMLButtonElement>(".native-rule-remove");
    const sel = row.querySelector<HTMLSelectElement>("select");

    expect(rm?.getAttribute("data-tooltip")).toBe("Remove rule");
    expect(rm?.hasAttribute("title")).toBe(false);
    expect(sel?.getAttribute("data-tooltip")).toBe("Change this rule's effect");
    expect(sel?.hasAttribute("title")).toBe(false);
  });
});

// KAS ranks evaluate between ask and allow, so the table shows it as itself and a move toward allow
// through it widens.
describe("an evaluate rule", () => {
  it("renders with evaluate selected, not allow", async () => {
    await mount(view([userRule("all", { effect: "evaluate" })]));
    const sel = rowFor("all").querySelector<HTMLSelectElement>("select");
    expect(sel?.value).toBe("evaluate");
    expect([...(sel?.options ?? [])].map((o) => o.value)).toContain("evaluate");
  });

  it.each([
    ["ask", "evaluate", true],
    ["evaluate", "allow", true],
    ["evaluate", "ask", false],
  ])("asks before %s -> %s widens: %s", async (from, to, widens) => {
    await mount(view([userRule("shell", { effect: from })]));
    const sel = rowFor("shell").querySelector<HTMLSelectElement>("select");
    if (sel === null) {
      throw new Error("no effect select on a writable row");
    }
    sel.value = to;
    sel.dispatchEvent(new Event("change"));
    await flush();
    expect(mocks.confirm).toHaveBeenCalledTimes(widens ? 1 : 0);
    expect(mocks.editDispatch).toHaveBeenCalledWith(
      expect.objectContaining({ op: "update", effect: from, new_effect: to, confirm: widens }),
    );
  });
});

// The server's capability list is a UNION of marotte's suggested set and every capability the
// returned rules already use, so it exists in order to GROW: a cold no-bridge view names only what
// the two writable files hold, and the live view is wider.
describe("the capability pickers", () => {
  it("follows a capability set that grew", async () => {
    await mount(view([], ["fs_read", "shell"]));
    expect(capabilityOptions("native-rule-capability")).toEqual(["fs_read", "shell"]);

    await reload(view([], ["fs_read", "shell", "mcp"]));

    expect(capabilityOptions("native-rule-capability")).toEqual(["fs_read", "shell", "mcp"]);
    expect(capabilityOptions("native-explain-capability")).toEqual(["fs_read", "shell", "mcp"]);
  });

  it("keeps a selection the reader had made", async () => {
    await mount(view([], ["fs_read", "shell"]));
    const sel = byId<HTMLSelectElement>("native-rule-capability");
    sel.value = "shell";

    await reload(view([], ["fs_read", "shell", "mcp"]));

    expect(sel.value).toBe("shell");
  });

  // A frame that changes nothing about the set must not rebuild it: an open `<select>` closes and
  // the keyboard loses its place for no information at all. Object identity is the assertion,
  // because a rebuilt option is indistinguishable from a kept one by value.
  it("rebuilds nothing when the set did not move", async () => {
    await mount(view([], ["fs_read", "shell"]));
    const before = [...byId<HTMLSelectElement>("native-rule-capability").options];

    await reload(view([], ["fs_read", "shell"]));

    const after = [...byId<HTMLSelectElement>("native-rule-capability").options];
    expect(after).toHaveLength(before.length);
    for (const [i, opt] of before.entries()) {
      expect(after[i], `option ${String(i)} was replaced`).toBe(opt);
    }
  });

  // An empty answer says the view could not name a capability, not that there are none, so
  // replacing a populated picker with nothing would take the form's only input away on a transient
  // view.
  it("keeps what it has when the view names no capability", async () => {
    await mount(view([], ["fs_read", "shell"]));

    await reload(view([], []));

    expect(capabilityOptions("native-rule-capability")).toEqual(["fs_read", "shell"]);
  });
});

// The control is labelled "Test a decision (why?)". Effect plus scope answers which LAYER decided,
// and the kiro layer holds dozens of match globs, so the reader was left to find the deciding rule
// by eye. Both fields are decoded server-side already.
describe("Test a decision", () => {
  it("names the rule that decided, with its globs", async () => {
    await mount(view([]));
    mocks.explainDispatch.mockResolvedValue({
      capability: "fs_write",
      effect: "ask",
      is_explicit_ask: true,
      matched_rule: {
        capability: "fs_write",
        effect: "ask",
        match: ["**/.git/**"],
        exclude: ["**/tmp/**"],
      },
      scope: "kiro",
      source: "kiro-scope",
    });

    const out = await runExplain("fs_write", ".git/config");

    expect(out).toContain("rule: fs_write ask");
    expect(out).toContain("+**/.git/**");
    expect(out).toContain("\u2212**/tmp/**");
    expect(out).toContain("scope: kiro");
  });

  // An ask a rule STATES, as opposed to the implicit ask that means nothing matched.
  it("distinguishes an explicit ask from an implicit one", async () => {
    await mount(view([]));
    mocks.explainDispatch.mockResolvedValue({
      capability: "fs_write",
      effect: "ask",
      is_explicit_ask: true,
    });
    expect(await runExplain("fs_write", "src/x.go")).toContain("explicit ask");

    mocks.explainDispatch.mockResolvedValue({
      capability: "fs_write",
      effect: "ask",
      is_explicit_ask: false,
    });
    const implicit = await runExplain("fs_write", "src/x.go");
    expect(implicit).not.toContain("explicit");
    expect(implicit).not.toContain("rule:");
  });

  it("still answers when the reply names no rule", async () => {
    await mount(view([]));
    mocks.explainDispatch.mockResolvedValue({
      capability: "fs_read",
      effect: "allow",
      is_explicit_ask: false,
      scope: "session",
      source: "preset:read-workspace",
    });

    const out = await runExplain("fs_read", "src/x.go");

    expect(out).toContain("Effect: allow");
    expect(out).not.toContain("rule:");
  });
});

// A rule's identity leaves its effect out, and a policy file can hold one rule twice with two
// effects: the add row stores `shell` allow and then `shell` deny as two rules.
describe("two rules that differ only in effect", () => {
  const rows = (): string[] =>
    [...byId("native-policy-list").querySelectorAll<HTMLElement>(".native-rule")].map(
      (r) => `${r.className}:${r.querySelector(".native-rule-cap")?.textContent ?? ""}`,
    );

  it("renders both rows, and leaves neither behind when the view moves on", async () => {
    await mount(view([userRule("shell"), userRule("shell", { effect: "deny" })]));
    expect(rows()).toEqual([
      "native-rule native-rule-allow:shell",
      "native-rule native-rule-deny:shell",
    ]);

    await reload(view([userRule("fs_read")]));
    expect(rows()).toEqual(["native-rule native-rule-allow:fs_read"]);
  });
});

// A row keeps its key across refetches: another client removing one of two same-identity rules,
// or moving a rule's effect, never hands the surviving row's key to another row.
describe("a kept rule row across refetches", () => {
  const selectOf = (row: HTMLElement): HTMLSelectElement => {
    const sel = row.querySelector<HTMLSelectElement>("select.native-rule-effect");
    if (sel === null) {
      throw new Error("no effect select");
    }
    return sel;
  };
  const ruleRows = (): HTMLElement[] => [
    ...byId("native-policy-list").querySelectorAll<HTMLElement>(".native-rule"),
  ];

  it("keeps the deny row and its focused select when its allow sibling goes", async () => {
    await mount(view([userRule("shell"), userRule("shell", { effect: "deny" })]));
    const deny = ruleRows()[1]!;
    const sel = selectOf(deny);
    sel.focus();

    await reload(view([userRule("shell", { effect: "deny" })]));
    expect(ruleRows()).toEqual([deny]);
    expect(selectOf(deny)).toBe(sel);
    expect(document.activeElement).toBe(sel);
    expect(sel.value).toBe("deny");
  });

  it("moves an effect in place, and the next edit starts from the effect shown", async () => {
    await mount(view([userRule("shell")]));
    const row = ruleRows()[0]!;
    const sel = selectOf(row);
    sel.focus();

    await reload(view([userRule("shell", { effect: "deny" })]));
    expect(ruleRows()).toEqual([row]);
    expect(selectOf(row)).toBe(sel);
    expect(document.activeElement).toBe(sel);
    expect(row.className).toBe("native-rule native-rule-deny");
    expect(sel.value).toBe("deny");

    mocks.confirm.mockResolvedValue(true);
    mocks.editDispatch.mockResolvedValue({ ok: true });
    sel.value = "ask";
    sel.dispatchEvent(new Event("change"));
    await flush();
    expect(mocks.editDispatch).toHaveBeenCalledWith(
      expect.objectContaining({ op: "update", effect: "deny", new_effect: "ask" }),
    );
  });
});

// A refresh can make a rule read-only (the server marks a `prompt` rule so) or writable again; the
// row then carries exactly the controls the rule allows.
describe("a rule row whose editability moves", () => {
  const ruleRows = (): HTMLElement[] => [
    ...byId("native-policy-list").querySelectorAll<HTMLElement>(".native-rule"),
  ];

  it("drops its select and Remove when the rule turns read-only, and gets them back", async () => {
    await mount(view([userRule("shell")]));
    expect(ruleRows()[0]?.querySelector("select")).not.toBeNull();

    await reload(view([userRule("shell", { effect: "prompt", editable: false })]));
    expect(ruleRows()).toHaveLength(1);
    expect(ruleRows()[0]?.querySelector("select")).toBeNull();
    expect(ruleRows()[0]?.querySelector(".native-rule-remove")).toBeNull();
    expect(ruleRows()[0]?.textContent).toContain("prompt");

    await reload(view([userRule("shell", { effect: "ask" })]));
    const sel = ruleRows()[0]?.querySelector<HTMLSelectElement>("select");
    expect(sel?.value).toBe("ask");
    mocks.editDispatch.mockResolvedValue({ ok: true });
    sel!.value = "deny";
    sel!.dispatchEvent(new Event("change"));
    await flush();
    expect(mocks.editDispatch).toHaveBeenCalledWith(
      expect.objectContaining({ op: "update", effect: "ask", new_effect: "deny" }),
    );
  });
});

// An edit waits on its confirm and its write; a refresh landing meanwhile is what the row shows
// after, whether the edit is cancelled, refused or superseded.
describe("an effect edit a refresh overtakes", () => {
  const select = (): HTMLSelectElement => {
    const sel = byId("native-policy-list").querySelector<HTMLSelectElement>("select");
    if (sel === null) {
      throw new Error("no effect select");
    }
    return sel;
  };
  const heldConfirm = (): ((ok: boolean) => void) => {
    let answer: (ok: boolean) => void = () => undefined;
    mocks.confirm.mockImplementationOnce(
      () =>
        new Promise<boolean>((resolve) => {
          answer = resolve;
        }),
    );
    return (ok) => {
      answer(ok);
    };
  };

  it("shows the newer effect after a cancelled confirm", async () => {
    await mount(view([userRule("shell", { effect: "deny" })]));
    const answer = heldConfirm();
    select().value = "allow";
    select().dispatchEvent(new Event("change"));
    await flush();
    await reload(view([userRule("shell", { effect: "ask" })]));
    answer(false);
    await flush();
    expect(select().value).toBe("ask");
  });

  it("sends nothing for an edit the refresh superseded", async () => {
    await mount(view([userRule("shell", { effect: "deny" })]));
    const answer = heldConfirm();
    select().value = "allow";
    select().dispatchEvent(new Event("change"));
    await flush();
    await reload(view([userRule("shell", { effect: "ask" })]));
    answer(true);
    await flush();
    expect(mocks.editDispatch).not.toHaveBeenCalled();
    expect(select().value).toBe("ask");
  });

  it("sends nothing for an edit whose rule turned read-only while the confirm was open", async () => {
    await mount(view([userRule("shell", { effect: "deny" })]));
    const answer = heldConfirm();
    select().value = "allow";
    select().dispatchEvent(new Event("change"));
    await flush();
    await reload(view([userRule("shell", { effect: "deny", editable: false })]));
    answer(true);
    await flush();
    expect(mocks.editDispatch).not.toHaveBeenCalled();
  });

  it("shows the newer effect after a refused write", async () => {
    await mount(view([userRule("shell", { effect: "allow" })]));
    let refuse: (v: { error: string }) => void = () => undefined;
    mocks.editDispatch.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          refuse = resolve;
        }),
    );
    select().value = "deny";
    select().dispatchEvent(new Event("change"));
    await flush();
    await reload(view([userRule("shell", { effect: "ask" })]));
    refuse({ error: "nope" });
    await flush();
    expect(select().value).toBe("ask");
  });
});

// A confirm left open on a row a refresh removed never acts, even once the same rule is back.
describe("a confirm whose row a refresh removed", () => {
  const select = (): HTMLSelectElement | null =>
    byId("native-policy-list").querySelector<HTMLSelectElement>("select");

  it("sends no effect edit after the rule went and came back", async () => {
    await mount(view([userRule("shell", { effect: "deny" })]));
    let answer: (ok: boolean) => void = () => undefined;
    mocks.confirm.mockImplementationOnce(() => new Promise<boolean>((r) => (answer = r)));
    const sel = select()!;
    sel.value = "allow";
    sel.dispatchEvent(new Event("change"));
    await flush();
    await reload(view([]));
    await reload(view([userRule("shell", { effect: "deny" })]));
    answer(true);
    await flush();
    expect(mocks.editDispatch).not.toHaveBeenCalled();
  });

  it("sends no removal after the rule went and came back", async () => {
    await mount(view([userRule("shell", { effect: "deny" })]));
    let answer: (ok: boolean) => void = () => undefined;
    mocks.confirm.mockImplementationOnce(() => new Promise<boolean>((r) => (answer = r)));
    byId("native-policy-list").querySelector<HTMLButtonElement>(".native-rule-remove")!.click();
    await flush();
    await reload(view([]));
    await reload(view([userRule("shell", { effect: "deny" })]));
    answer(true);
    await flush();
    expect(mocks.editDispatch).not.toHaveBeenCalled();
  });
});

// Many repeats of one rule keep their rows across a refresh, each row its own key.
describe("a rule a file repeats many times", () => {
  it("keeps every row across a refresh and drops none", async () => {
    const effects = ["allow", "ask", "deny", "evaluate"] as const;
    const rules = Array.from({ length: 200 }, (_, i) =>
      userRule("shell", { effect: effects[i % 4] ?? "allow" }),
    );
    await mount(view(rules));
    const before = [...byId("native-policy-list").querySelectorAll<HTMLElement>(".native-rule")];
    expect(before).toHaveLength(200);
    await reload(view(rules));
    const after = [...byId("native-policy-list").querySelectorAll<HTMLElement>(".native-rule")];
    expect(after).toEqual(before);
    expect(after.every((r, i) => r === before[i])).toBe(true);
  });
});
