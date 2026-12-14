// The Docs header holds the switcher and, on a tab that can create, its New button: the button
// shares the switcher's line while every visible segment keeps a hit-floor target and wraps under
// it otherwise, and the panel sits the header's padding plus the shell's gap below whatever the
// header shows. The shipped markup and stylesheet, driven through the Docs page's own initializer
// at real viewport widths.
import { describe, it, expect, vi, beforeAll, afterAll, afterEach } from "vitest";
import { page } from "vitest/browser";
import { resetActionFramework } from "@cplieger/reactive/actions/testing";
import indexHtml from "../static/index.html?raw";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import type * as ApiClient from "./api-client.js";
import type * as Bus from "./bus.js";
import type * as GitStatusStore from "./git-status-store.js";
import type * as Memories from "./memories.js";
import type * as Persist from "./persist.js";
import type * as Powers from "./powers.js";
import type * as Recipes from "./recipes.js";
import type * as Router from "./router.js";
import type * as Tabs from "./tabs.js";
import type * as Toast from "./toast.js";
import type { DocsTab } from "./route-path.js";

const docsRoute = await vi.hoisted(async () => {
  const { signal } = await import("@cplieger/reactive");
  return { cell: signal<DocsTab | null>("steering") };
});
const H = vi.hoisted(() => ({
  memoryMode: "learn",
  sse: new Map<string, () => void>(),
}));

vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  ...(await import("./__test-helpers__/toast-mock.js")).toastMock(),
}));
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGetTyped: vi.fn((path: string) =>
    Promise.resolve(
      path === "/api/workspace/kiro-docs"
        ? { docs: [], truncated: false }
        : path === "/api/steering/issues"
          ? { issues: {} }
          : path === "/api/config/standing"
            ? { standing: [], load_errors: {} }
            : { hooks: [] },
    ),
  ),
}));
vi.mock("./persist.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Persist>()),
  loadSettings: vi.fn(() =>
    Promise.resolve({ memory: { mode: H.memoryMode }, settings_epoch: 0, settings_revision: 0 }),
  ),
  refreshSettings: vi.fn(() =>
    Promise.resolve({ memory: { mode: H.memoryMode }, settings_epoch: 0, settings_revision: 0 }),
  ),
}));
vi.mock("./router.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Router>()),
  pushRoute: vi.fn(),
  replaceRoute: vi.fn(),
}));
vi.mock("./recipes.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Recipes>()),
  renderRecipesPanel: vi.fn(),
}));
vi.mock("./powers.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Powers>()),
  renderPowersPanel: vi.fn(),
}));
vi.mock("./memories.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Memories>()),
  renderMemoriesPanel: vi.fn(),
}));
vi.mock("./tabs.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Tabs>()),
  subTabOf: (kind: string) => (kind === "docs" ? docsRoute.cell.value : null),
  setDocsTab: vi.fn((tab: DocsTab) => {
    docsRoute.cell.value = tab;
  }),
}));
vi.mock("./bus.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Bus>()),
  onSSE: vi.fn((type: string, fn: () => void) => {
    H.sse.set(type, fn);
    return () => undefined;
  }),
}));
vi.mock("./git-status-store.js", async (importOriginal) => ({
  ...(await importOriginal<typeof GitStatusStore>()),
  onGitStatusChange: vi.fn(() => () => undefined),
}));

type Tier = "fine" | "coarse";

let style: HTMLStyleElement;
let view: HTMLElement;
let entry: { width: number; height: number };

beforeAll(async () => {
  entry = { width: window.innerWidth, height: window.innerHeight };
  style = mountAppCSS();
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  view = document.importNode(doc.getElementById("docs-view")!, true) as HTMLElement;
  view.classList.remove("hidden");
  document.body.appendChild(view);
  resetActionFramework();
  (await import("./persist.js")).__testResetTracking();
  (await import("./docs.js")).showDocsTab();
  await vi.waitFor(() => {
    expect(segment("memories").classList.contains("hidden")).toBe(false);
  });
});

afterAll(async () => {
  style.remove();
  view.remove();
  await page.viewport(entry.width, entry.height);
});

afterEach(async () => {
  delete document.documentElement.dataset["pointer"];
  await setMemory("learn");
});

function segment(tab: string): HTMLElement {
  return view.querySelector<HTMLElement>(`[data-docs-tab="${tab}"]`)!;
}

function rect(sel: string): DOMRect {
  return view.querySelector(sel)!.getBoundingClientRect();
}

/** A length token's used value in px, as `host` resolves it. */
function px(token: string, host: Element = view): number {
  const probe = document.createElement("span");
  probe.style.display = "block";
  probe.style.inlineSize = `var(${token})`;
  host.appendChild(probe);
  const n = probe.getBoundingClientRect().width;
  probe.remove();
  return n;
}

async function open(tab: DocsTab, width: number, tier: Tier): Promise<void> {
  await page.viewport(width, 900);
  expect(window.innerWidth, "viewport actually resized").toBe(width);
  document.documentElement.dataset["pointer"] = tier;
  docsRoute.cell.value = tab;
}

async function setMemory(mode: string): Promise<void> {
  H.memoryMode = mode;
  H.sse.get("settings_updated")?.();
  await vi.waitFor(() => {
    expect(segment("memories").classList.contains("hidden")).toBe(mode === "off");
  });
}

/** The panel's distance below the visible bar, or below the wrapped button less its overhang. */
const below = (): number => px("--sp-2") + px("--sp-4");

function button(): HTMLElement | null {
  return view.querySelector<HTMLElement>("#docs-header > .docs-new-btn");
}

/** Every visible segment's target is its box plus half the bar's inset on each side. */
function smallestTarget(): number {
  const bar = view.querySelector("#docs-tab-bar")!;
  const widths = [...bar.querySelectorAll<HTMLElement>("[data-docs-tab]:not(.hidden)")].map(
    (s) => s.getBoundingClientRect().width,
  );
  return Math.min(...widths) + px("--seg-inset", bar);
}

/** The New button sits on the switcher's line, centred on it, at the header's end, and the panel is one gap below. */
function expectInline(): void {
  const btn = button()!.getBoundingClientRect();
  const bar = rect("#docs-tab-bar");
  expect(btn.right).toBeCloseTo(rect("#docs-header").right, 0);
  expect(btn.left).toBeGreaterThan(bar.right);
  expect(btn.top + btn.height / 2).toBeCloseTo(bar.top + bar.height / 2, 0);
  expect(rect('[data-docs-panel="steering"]').top - bar.bottom).toBeCloseTo(below(), 0);
}

/** The New button is on its own line under the switcher at the header's end; its box overhangs the line
 *  equally on both sides, so the panel is one gap below the line it sits on. */
function expectWrapped(): void {
  const btn = button()!.getBoundingClientRect();
  const bar = rect("#docs-tab-bar");
  expect(btn.right).toBeCloseTo(rect("#docs-header").right, 0);
  expect(btn.top).toBeGreaterThanOrEqual(bar.bottom);
  const overhang = (btn.height - bar.height) / 2;
  expect(rect('[data-docs-panel="steering"]').top - btn.bottom).toBeCloseTo(below() - overhang, 0);
}

describe.each([
  ["phone", 390],
  ["tablet", 820],
  ["desktop", 1280],
] as const)("Docs' header at %s width", (_name, width) => {
  for (const tier of ["fine", "coarse"] as const) {
    it(`${tier}: a tab that cannot create gives the switcher the header, the panel one gap below`, async () => {
      await open("workflows", width, tier);
      expect(button()).toBeNull();
      const bar = rect("#docs-tab-bar");
      expect(bar.width).toBeCloseTo(rect("#docs-header").width, 0);
      expect(rect('[data-docs-panel="workflows"]').top - bar.bottom).toBeCloseTo(below(), 0);
    });
  }
});

describe("Docs' New button", () => {
  it.each([
    ["phone", 390, "fine"],
    ["tablet", 820, "fine"],
    ["tablet", 820, "coarse"],
    ["desktop", 1280, "fine"],
    ["desktop", 1280, "coarse"],
  ] as const)(
    "sits beside the switcher at %s width (%i px), %s pointer",
    async (_name, width, tier) => {
      await open("steering", width, tier);
      expectInline();
    },
  );

  it.each(["fine", "coarse"] as const)(
    "takes the switcher's outer height and corner, square, %s pointer",
    async (tier) => {
      await open("steering", 1280, tier);
      const btn = button()!;
      const bar = view.querySelector<HTMLElement>("#docs-tab-bar")!;
      const box = btn.getBoundingClientRect();
      expect(box.height).toBeCloseTo(bar.getBoundingClientRect().height, 1);
      expect(box.width).toBeCloseTo(box.height, 1);
      expect(getComputedStyle(btn).borderTopLeftRadius).toBe(
        getComputedStyle(bar).borderTopLeftRadius,
      );
    },
  );

  it("wraps under the switcher at phone width under a finger", async () => {
    await open("steering", 390, "coarse");
    expectWrapped();
  });
});

describe("Docs' New button under a finger in a 416px header", () => {
  it("wraps when nine segments would lose their target beside it, and rejoins when Memories is withdrawn", async () => {
    await open("steering", 440, "coarse");
    expect(rect("#docs-header").width).toBe(416);
    const floor = px("--hit-floor");
    expectWrapped();
    expect(smallestTarget()).toBeGreaterThanOrEqual(floor);

    await setMemory("off");
    expectInline();
    expect(smallestTarget()).toBeGreaterThanOrEqual(floor);

    await setMemory("learn");
    expectWrapped();
  });
});
