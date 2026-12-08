import { vi, describe, it, expect, beforeEach } from "vitest";
import type * as ApiClient from "./api-client.js";
import type * as Confirm from "./confirm.js";
import type * as PowerActions from "./actions/powers.js";

interface Reply {
  ok: boolean;
  status: number;
  data: unknown;
  error: string;
}

let listReply: Reply;
let serversReply: unknown;
let confirmAnswer = true;
const installed: string[] = [];
const removed: string[] = [];
let listCalls = 0;
let hold: Promise<void> | null = null;
/** Replies taken in call order, ahead of listReply. */
const queued: Reply[] = [];

vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGetTypedOrError: vi.fn(async (_path: string, decode: (v: unknown) => unknown) => {
    listCalls++;
    const reply = queued.shift() ?? listReply;
    if (hold !== null) {
      await hold;
    }
    return reply.ok ? { ...reply, data: decode(reply.data) } : reply;
  }),
  apiGetTyped: vi.fn(async (_path: string, decode: (v: unknown) => unknown) =>
    decode(serversReply),
  ),
}));
vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Confirm>()),
  confirm: vi.fn(async () => confirmAnswer),
}));
vi.mock("./actions/powers.js", async (importOriginal) => ({
  ...(await importOriginal<typeof PowerActions>()),
  installPower: {
    dispatch: vi.fn(async (args: { name: string }) => {
      installed.push(args.name);
      return undefined;
    }),
  },
  uninstallPower: {
    dispatch: vi.fn(async (args: { name: string }) => {
      removed.push(args.name);
      return undefined;
    }),
  },
}));

import {
  renderPowersPanel,
  setPowerCountsListener,
  powerSections,
  serverSentence,
  _resetPowersForTest,
} from "./powers.js";
import type { PowerRow } from "./powers.js";
import { confirm } from "./confirm.js";
import { apiGetTyped } from "./api-client.js";
import { BUS_ENGINE_READY, dispatch, emitBus } from "./bus.js";

function row(name: string, over: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    name,
    display_name: name.toUpperCase(),
    description: `${name} description`,
    category: "Data",
    installed: false,
    in_catalog: true,
    ...over,
  };
}

function ok(data: unknown): Reply {
  return { ok: true, status: 200, data, error: "" };
}

async function settle(): Promise<void> {
  for (let i = 0; i < 6; i++) {
    await Promise.resolve();
    await new Promise((r) => setTimeout(r, 0));
  }
}

let panel: HTMLElement;

async function mount(filter = ""): Promise<void> {
  renderPowersPanel(panel, filter);
  await settle();
}

function sectionLabels(): string[] {
  return [...panel.querySelectorAll(".docs-section > .entry-section-label")].map(
    (n) => n.textContent ?? "",
  );
}

function names(): string[] {
  return [...panel.querySelectorAll("[data-power]")].map((n) => n.getAttribute("data-power") ?? "");
}

function pr(name: string, over: Partial<PowerRow> = {}): PowerRow {
  return {
    name,
    displayName: "",
    description: "",
    category: "",
    publisherTier: "",
    authType: "",
    origin: "",
    mcpServers: [],
    issues: [],
    issueCount: 0,
    installed: false,
    inCatalog: true,
    ...over,
  };
}

beforeEach(() => {
  _resetPowersForTest();
  document.body.replaceChildren();
  panel = document.createElement("div");
  document.body.appendChild(panel);
  installed.length = 0;
  removed.length = 0;
  listCalls = 0;
  hold = null;
  queued.length = 0;
  confirmAnswer = true;
  vi.mocked(confirm).mockClear();
  serversReply = { servers: ["postman"], known: true };
  listReply = ok({
    catalog: "ready",
    installed: "ready",
    powers: [
      row("zeta", { category: "Zebra" }),
      row("alpha", { category: "" }),
      row("beta", { category: "Apps" }),
      row("gamma", { installed: true, category: "Apps", origin: "workspace" }),
    ],
  });
});

describe("powerSections", () => {
  it("puts Installed first, categories alphabetically, and Other last", () => {
    const out = powerSections([
      pr("a", { category: "Zebra" }),
      pr("b"),
      pr("c", { category: "Apps" }),
      pr("d", { installed: true, category: "Apps" }),
    ]);
    expect(out.map((s) => s.label)).toEqual(["Installed", "Apps", "Zebra", "Other"]);
    expect(out[0]?.rows.map((r) => r.name)).toEqual(["d"]);
  });
});

describe("serverSentence", () => {
  it("names one server and says it runs unsandboxed", () => {
    expect(serverSentence({ servers: ["postman"], known: true })).toBe(
      "It starts the MCP server postman, which runs unsandboxed, with your access.",
    );
  });

  it("says it could not read the servers when the answer is unknown or missing", () => {
    const unknown =
      "Its MCP servers could not be read ahead of time; any it declares start right away, in open chats too, and run unsandboxed, with your access.";
    expect(serverSentence({ servers: ["x"], known: false })).toBe(unknown);
    expect(serverSentence(null)).toBe(unknown);
  });

  it("says a Power with no servers declares none", () => {
    expect(serverSentence({ servers: [], known: true })).toBe("It declares no MCP servers.");
  });
});

describe("the list", () => {
  it("renders the sections and marks an installed row with its origin", async () => {
    await mount();
    expect(sectionLabels()).toEqual(["Installed", "Apps", "Zebra", "Other"]);
    const g = panel.querySelector('[data-power="gamma"]');
    expect(g?.textContent).toContain("Installed");
    expect(g?.textContent).toContain("workspace");
    expect(g?.querySelector(".powers-install")).toBeNull();
  });

  it("a power with no description draws no subtitle, and with MCP servers draws its MCP line alone", async () => {
    listReply = ok({
      catalog: "ready",
      installed: "ready",
      powers: [
        row("bare", { description: "" }),
        row("served", { description: "", mcp_servers: ["postman"] }),
      ],
    });
    await mount();
    const bare = panel.querySelector('[data-power="bare"]');
    expect(bare?.querySelector(".entry-sub")).toBeNull();
    const served = panel.querySelector('[data-power="served"]');
    expect([...(served?.querySelectorAll(".entry-sub") ?? [])].map((l) => l.textContent)).toEqual([
      "MCP: postman",
    ]);
  });

  // A catalogue category may itself be named "Installed", the label of the installed section.
  it("keeps a catalogue category named Installed apart from the installed section", async () => {
    listReply = ok({
      catalog: "ready",
      installed: "ready",
      powers: [
        row("gamma", { installed: true, category: "Apps" }),
        row("delta", { category: "Installed" }),
      ],
    });
    await mount();
    expect(sectionLabels()).toEqual(["Installed", "Installed"]);
    expect(names()).toEqual(["gamma", "delta"]);

    listReply = ok({ catalog: "ready", installed: "ready", powers: [row("beta")] });
    await mount();
    expect(sectionLabels()).toEqual(["Data"]);
    expect(names()).toEqual(["beta"]);
  });

  it("reports counts and filters without refetching", async () => {
    const seen: { total: number; shown: number }[] = [];
    setPowerCountsListener((c) => seen.push(c));
    await mount();
    const before = listCalls;
    await mount("zeta");
    expect(listCalls).toBe(before);
    expect(names()).toEqual(["zeta"]);
    expect(seen.at(-1)).toEqual({ total: 4, shown: 1 });
  });

  it("keeps one initial request in flight while the filter is typed", async () => {
    let release = (): void => undefined;
    hold = new Promise<void>((r) => {
      release = r;
    });
    renderPowersPanel(panel, "");
    renderPowersPanel(panel, "z");
    renderPowersPanel(panel, "ze");
    renderPowersPanel(panel, "zeta");
    await settle();
    expect(listCalls).toBe(1);
    release();
    await settle();
    expect(listCalls).toBe(1);
    expect(names()).toEqual(["zeta"]);
  });

  it("notes a missing catalogue and a missing installed list", async () => {
    listReply = ok({ catalog: "unavailable", installed: "unavailable", powers: [] });
    await mount();
    const notes = [...panel.querySelectorAll(".powers-note")].map((n) => n.textContent ?? "");
    expect(notes).toEqual([
      "Couldn't load the Powers catalogue, so only installed Powers are listed.",
      "Couldn't read which Powers are installed, so every Power shows Install.",
    ]);
  });

  it("lists each installed Power KAS could not load, with each reason on its own line", async () => {
    listReply = ok({
      catalog: "ready",
      installed: "partial",
      powers: [row("gamma", { installed: true })],
      load_errors: [
        { name: "bad", reasons: ["hooks are blocked by policy", "see the trust settings"] },
        { name: "worse", reasons: ["missing POWER.md."] },
        { name: "", reasons: ["an unnamed failure"] },
      ],
    });
    await mount();
    const note = panel.querySelector(".powers-note");
    expect(note?.firstChild?.textContent).toBe("Couldn't load 3 installed Powers:");
    const items = [...panel.querySelectorAll(".powers-load-errors > li")].map((li) => [
      li.querySelector(".powers-load-name")?.textContent ?? "",
      ...[...li.querySelectorAll(".powers-load-reason")].map((r) => r.textContent ?? ""),
    ]);
    expect(items).toEqual([
      ["bad", "hooks are blocked by policy", "see the trust settings"],
      ["worse", "missing POWER.md."],
      ["", "an unnamed failure"],
    ]);
    expect(names()).toEqual(["gamma"]);
  });

  it("names a single failed Power in the singular", async () => {
    listReply = ok({
      catalog: "ready",
      installed: "partial",
      powers: [],
      load_errors: [{ name: "bad", reasons: [] }],
    });
    await mount();
    expect(panel.querySelector(".powers-note")?.firstChild?.textContent).toBe(
      "Couldn't load an installed Power:",
    );
    expect(panel.querySelectorAll(".powers-load-reason")).toHaveLength(0);
  });

  it("lists an installed Power's issues under its description, and repaints when one changes", async () => {
    const issues = [
      { component: "mcp", name: "srv", message: "could not start" },
      { component: "steering", message: "bad front matter" },
      { component: "mcp", message: "no servers file" },
    ];
    listReply = ok({
      catalog: "ready",
      installed: "ready",
      powers: [row("gamma", { installed: true, issues })],
    });
    await mount();
    const lines = (): string[] =>
      [...(panel.querySelector('[data-power="gamma"]')?.querySelectorAll(".entry-sub") ?? [])].map(
        (l) => l.textContent ?? "",
      );
    expect(lines()).toEqual([
      "gamma description",
      "MCP server srv: could not start",
      "bad front matter",
      "no servers file",
    ]);
    expect(panel.querySelector('[data-power="gamma"] .docs-badge-warn')?.textContent).toBe(
      "3 issues",
    );

    listReply = ok({
      catalog: "ready",
      installed: "ready",
      powers: [
        row("gamma", {
          installed: true,
          issues: [{ component: "mcp", name: "srv", message: "timed out" }],
        }),
      ],
    });
    dispatch({ type: "powers_changed", chat_id: "" });
    await settle();
    expect(lines()).toEqual(["gamma description", "MCP server srv: timed out"]);
    expect(panel.querySelector('[data-power="gamma"] .docs-badge-warn')?.textContent).toBe(
      "1 issue",
    );
  });

  it("counts every issue in the badge and says how many the list leaves out", async () => {
    listReply = ok({
      catalog: "ready",
      installed: "ready",
      powers: [
        row("gamma", {
          installed: true,
          issue_count: 20,
          issues: [{ component: "mcp", name: "srv", message: "could not start" }],
        }),
      ],
    });
    await mount();
    const lines = [
      ...(panel.querySelector('[data-power="gamma"]')?.querySelectorAll(".entry-sub") ?? []),
    ].map((l) => l.textContent ?? "");
    expect(lines).toEqual(["gamma description", "MCP server srv: could not start", "and 19 more"]);
    expect(panel.querySelector('[data-power="gamma"] .docs-badge-warn')?.textContent).toBe(
      "20 issues",
    );
  });

  it("offers no Install while an administrator blocks Powers, and keeps Uninstall", async () => {
    listReply = ok({
      catalog: "ready",
      installed: "ready",
      blocked: "Powers are blocked by your organization",
      powers: [row("zeta"), row("gamma", { installed: true })],
    });
    await mount();
    expect(panel.querySelector(".powers-install")).toBeNull();
    expect(panel.querySelector('[aria-label="Uninstall GAMMA"]')).not.toBeNull();
    const notes = [...panel.querySelectorAll(".powers-note")].map((n) => n.textContent ?? "");
    expect(notes).toEqual([
      "Powers are blocked by your organization. Installed Powers can still be removed.",
    ]);
  });

  it("disables Install until the organization's settings load", async () => {
    listReply = ok({
      catalog: "ready",
      installed: "ready",
      policy_pending: true,
      powers: [row("zeta")],
    });
    await mount();
    const install = panel.querySelector<HTMLButtonElement>('[aria-label="Install ZETA"]');
    expect(install?.disabled).toBe(true);
    const notes = [...panel.querySelectorAll(".powers-note")].map((n) => n.textContent ?? "");
    expect(notes).toEqual([
      "Your organization's settings have not loaded yet, so Powers cannot be installed.",
    ]);

    listReply = ok({ catalog: "ready", installed: "ready", powers: [row("zeta")] });
    dispatch({ type: "powers_changed", chat_id: "" });
    await settle();
    expect(panel.querySelector<HTMLButtonElement>('[aria-label="Install ZETA"]')?.disabled).toBe(
      false,
    );
  });

  it("offers Retry on a failed load", async () => {
    listReply = { ok: false, status: 502, data: null, error: "powers request failed" };
    await mount();
    expect(panel.textContent).toContain("Couldn't load Powers.");
    listReply = ok({ catalog: "ready", installed: "ready", powers: [row("back")] });
    panel.querySelector<HTMLButtonElement>(".powers-failed button")?.click();
    await settle();
    expect(names()).toEqual(["back"]);
  });

  it("refetches on powers_changed while showing", async () => {
    await mount();
    listReply = ok({ catalog: "ready", installed: "ready", powers: [row("fresh")] });
    dispatch({ type: "powers_changed", chat_id: "" });
    await settle();
    expect(names()).toEqual(["fresh"]);
  });
});

// A read the server refused while no engine was ready is asked again when the engine is back.
describe("the engine's return", () => {
  const back = ok({ catalog: "ready", installed: "ready", powers: [row("back")] });

  it("re-asks a list whose read failed", async () => {
    listReply = { ok: false, status: 502, data: null, error: "engine not ready" };
    await mount();
    listReply = back;
    emitBus(BUS_ENGINE_READY);
    await settle();
    expect(names()).toEqual(["back"]);
  });

  it("re-asks a list whose catalog or installed half was unavailable", async () => {
    for (const half of ["catalog", "installed"]) {
      listReply = ok({ catalog: "ready", installed: "ready", [half]: "unavailable", powers: [] });
      await mount();
      listReply = back;
      emitBus(BUS_ENGINE_READY);
      await settle();
      expect(names(), half).toEqual(["back"]);
    }
  });

  it.each([
    {
      order: "a refused read",
      first: { ok: false, status: 502, data: null, error: "engine not ready" },
      readies: 1,
    },
    {
      order: "an answering read",
      first: ok({ catalog: "ready", installed: "ready", powers: [] }),
      readies: 1,
    },
    {
      order: "a refused read, twice",
      first: { ok: false, status: 502, data: null, error: "x" },
      readies: 2,
    },
  ])("reads once more after $order the engine came back during", async ({ first, readies }) => {
    queued.push(first);
    let release = (): void => undefined;
    hold = new Promise((r) => {
      release = r;
    });
    await mount();
    for (let i = 0; i < readies; i++) {
      emitBus(BUS_ENGINE_READY);
    }
    await settle();
    expect(listCalls, "no second read beside the one out").toBe(1);
    listReply = back;
    release();
    await settle();
    expect(listCalls, "one more read after it").toBe(2);
    expect(names()).toEqual(["back"]);
  });

  it("asks nothing for a list that answered, or while the tab is off screen", async () => {
    await mount();
    const answered = listCalls;
    emitBus(BUS_ENGINE_READY);
    await settle();
    expect(listCalls, "a list that answered").toBe(answered);

    listReply = { ok: false, status: 502, data: null, error: "engine not ready" };
    await mount();
    panel.classList.add("hidden");
    const hidden = listCalls;
    emitBus(BUS_ENGINE_READY);
    await settle();
    expect(listCalls, "off screen").toBe(hidden);
  });
});

describe("install and uninstall", () => {
  it("names the server in the confirm and installs on yes", async () => {
    await mount();
    panel.querySelector<HTMLButtonElement>('[aria-label="Install ZETA"]')?.click();
    await settle();
    expect(vi.mocked(confirm).mock.calls[0]?.[0]).toMatchObject({
      title: "Install the ZETA Power?",
      body: "It starts the MCP server postman, which runs unsandboxed, with your access.",
    });
    expect(installed).toEqual(["zeta"]);
  });

  it.each([".", ".."])(
    "reads no servers for a Power named %j and leaves the refusal to the install",
    async (name) => {
      listReply = ok({ catalog: "ready", installed: "ready", powers: [row(name)] });
      await mount();
      panel.querySelector<HTMLButtonElement>(`[aria-label="Install ${name}"]`)?.click();
      await settle();
      expect(vi.mocked(apiGetTyped)).not.toHaveBeenCalled();
      expect(vi.mocked(confirm).mock.calls[0]?.[0].body).toBe(serverSentence(null));
      expect(installed).toEqual([name]);
    },
  );

  it("installs nothing when the confirm is refused", async () => {
    confirmAnswer = false;
    await mount();
    panel.querySelector<HTMLButtonElement>('[aria-label="Install ZETA"]')?.click();
    await settle();
    expect(installed).toEqual([]);
  });

  it("uninstalls behind a destructive confirm", async () => {
    await mount();
    panel.querySelector<HTMLButtonElement>('[aria-label="Uninstall GAMMA"]')?.click();
    await settle();
    expect(vi.mocked(confirm).mock.calls[0]?.[0].variant).toBe("destructive");
    expect(removed).toEqual(["gamma"]);
  });
});
