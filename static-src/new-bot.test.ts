// The sidebar's New Bot button: an icon-only square beside New chat, one Bot draft per gesture, the
// phone drawer dismissed, and a refusal that names its remedy at the tab limit. Real actions framework,
// real stylesheet and the authored markup; only the transport, the network seam, is faked.
import { describe, it, expect, vi, beforeEach, afterEach, beforeAll, afterAll } from "vitest";

vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  ...(await import("./__test-helpers__/toast-mock.js").then((m) => m.toastMock())),
}));
vi.mock("./transport.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  send: vi.fn(),
  newOpID: vi.fn(() => "op-test"),
}));

import indexHtml from "../static/index.html?raw";
import { send as transportSend, type SendResult } from "./transport.js";
import { error as toastError } from "./toast.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { createBot } from "./actions/bots.js";
import { TABS_FULL_REFUSAL } from "./actions/tabs.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { initNewBotControl } from "./new-chat-control.js";
import { ICON_MODEL_UI } from "./icons.js";
import { IDLE_RUN } from "./run-order.js";

const mockSend = vi.mocked(transportSend);
const mockToastError = vi.mocked(toastError);

const botHeader = {
  id: "c-bot",
  name: "New Bot",
  model: "auto",
  usage: { context_pct: 0, context_size: 0, credits: 0, last_turn_ms: 0 },
  created_at: 0,
  updated_at: 0,
  turn_count: 0,
  run: IDLE_RUN,
  bot: { state: "draft", idle_minutes: 0, rules: 0, rules_version: 0, spec_version: 0 },
};

let style: HTMLStyleElement;

/** `.sidebar-actions` as `static/index.html` authors it, inside a desktop-width sidebar. */
function mountActions(): { row: HTMLElement; drawer: HTMLElement } {
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  const authored = doc.querySelector(".sidebar-actions");
  if (authored === null) {
    throw new Error("index.html has no .sidebar-actions");
  }
  const drawer = document.createElement("nav");
  drawer.id = "sidebar";
  drawer.className = "open";
  drawer.style.inlineSize = "280px";
  const row = document.importNode(authored, true) as HTMLElement;
  drawer.appendChild(row);
  document.body.appendChild(drawer);
  return { row, drawer };
}

/** `--tab-row-h` resolved to pixels by a probe that takes it as its block size. */
function tabRowPx(): number {
  const probe = document.createElement("div");
  probe.style.blockSize = "var(--tab-row-h)";
  document.body.appendChild(probe);
  const px = probe.getBoundingClientRect().height;
  probe.remove();
  return px;
}

function pointerClick(btn: HTMLElement): void {
  btn.dispatchEvent(
    new PointerEvent("click", { bubbles: true, cancelable: true, detail: 1, pointerType: "touch" }),
  );
}

const sentCreates = (): unknown[] =>
  mockSend.mock.calls
    .map(([cmd]) => cmd)
    .filter((c) => (c as { type: string }).type === "create_chat");

beforeAll(() => {
  style = mountAppCSS();
});

afterAll(() => {
  style.remove();
});

beforeEach(() => {
  resetActionFramework();
  vi.clearAllMocks();
  mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true, chat: botHeader } });
});

afterEach(() => {
  document.getElementById("sidebar")?.remove();
});

describe("the New Bot button as index.html authors it", () => {
  it("is the second and last child of the actions row, after New chat", () => {
    const { row } = mountActions();
    expect([...row.children].map((c) => c.id)).toEqual(["new-chat", "new-bot"]);
  });

  it("is an icon-only button named New Bot that draws the model bot icon", () => {
    const { row } = mountActions();
    const btn = row.querySelector<HTMLButtonElement>("#new-bot");
    expect(btn?.type).toBe("button");
    expect(btn?.classList.contains("sidebar-square-btn")).toBe(true);
    expect(btn?.getAttribute("aria-label")).toBe("New Bot");
    expect(btn?.dataset["tooltip"]).toBe("New Bot");
    expect(btn?.textContent.trim(), "no text label").toBe("");
    // Parsed as HTML, as index.html is, so both sides serialize the same way.
    const want = new DOMParser().parseFromString(ICON_MODEL_UI, "text/html").querySelector("svg");
    const glyph = btn?.querySelector("svg");
    expect(glyph?.getAttribute("class")).toBe("ic-ui");
    expect(glyph?.innerHTML.replace(/\s+/g, "")).toBe(want?.innerHTML.replace(/\s+/g, ""));
  });

  it("is a square of the tab row's height, and New chat keeps its label and takes the rest", () => {
    const { row } = mountActions();
    const bot = row.querySelector("#new-bot") as HTMLElement;
    const chat = row.querySelector("#new-chat") as HTMLElement;
    const px = tabRowPx();
    const b = bot.getBoundingClientRect();
    expect([b.width, b.height]).toEqual([px, px]);
    expect(chat.textContent.trim()).toBe("New chat");
    const gap = parseFloat(getComputedStyle(row).columnGap);
    const c = chat.getBoundingClientRect();
    expect(c.width + gap + b.width).toBeCloseTo(row.getBoundingClientRect().width, 0);
  });
});

describe("pressing New Bot", () => {
  const createOnPress = (): Promise<unknown> => createBot.dispatch({ opID: "op-1" });

  it("sends one create_chat for a Bot draft, with the op id and nothing else", () => {
    const { row, drawer } = mountActions();
    initNewBotControl(row.querySelector("#new-bot") as HTMLButtonElement, drawer, createOnPress);
    pointerClick(row.querySelector("#new-bot") as HTMLElement);
    expect(sentCreates()).toHaveLength(1);
    expect(sentCreates()[0]).toMatchObject({
      type: "create_chat",
      payload: { op_id: "op-1", bot: true },
    });
    expect((sentCreates()[0] as { payload: object }).payload).toEqual({ op_id: "op-1", bot: true });
  });

  it("creates once for a gesture the browser replays as two clicks", () => {
    const { row, drawer } = mountActions();
    const btn = row.querySelector("#new-bot") as HTMLButtonElement;
    initNewBotControl(btn, drawer, createOnPress);
    pointerClick(btn);
    pointerClick(btn);
    expect(sentCreates()).toHaveLength(1);
  });

  it("dismisses the phone drawer", () => {
    const { row, drawer } = mountActions();
    initNewBotControl(row.querySelector("#new-bot") as HTMLButtonElement, drawer, createOnPress);
    pointerClick(row.querySelector("#new-bot") as HTMLElement);
    expect(drawer.classList.contains("open")).toBe(false);
  });

  it("answers the Bot draft the server created", async () => {
    await expect(createBot.dispatch({ opID: "op-1" })).resolves.toMatchObject({
      chat: { id: "c-bot", bot: { state: "draft" } },
    });
  });

  it("names the remedy when the workspace is at its tab limit", async () => {
    mockSend.mockResolvedValue({
      ok: false,
      status: 409,
      error: "too many tabs",
      reason: "tabs_full",
    } as SendResult);
    expect(await createBot.dispatch({ opID: "op-1" })).toBeNull();
    expect(mockToastError.mock.calls[0]?.[0]).toBe(
      "Close a tab first, because this workspace has too many open.",
    );
  });

  it.each([
    ["a server error", { ok: false, status: 500, error: "boom" }],
    ["another 409", { ok: false, status: 409, error: "request already in progress" }],
  ])("reads Could not create a Bot, with the server's reason, for %s", async (_case, reply) => {
    mockSend.mockResolvedValue(reply as SendResult);
    expect(await createBot.dispatch({ opID: "op-1" })).toBeNull();
    expect(mockToastError.mock.calls[0]?.[0]).toBe(`Could not create a Bot: ${reply.error}`);
  });
});

describe("the tab limit's sentence", () => {
  it("is one constant, the open refusal's", () => {
    expect(TABS_FULL_REFUSAL).toBe("Close a tab first, because this workspace has too many open.");
  });
});
