// A long chat paged in by a reader scrolling up keeps only the turn cards around the reader mounted, stands for the
// rest at their measured height. Real scroll, layout and observers.
import { describe, it, expect, vi, beforeEach } from "vitest";
import { makeSession } from "./__test-helpers__/model.js";
import { FRAME_BUDGET_MS } from "./__test-helpers__/frame-budget.js";
import { framesDrained } from "./__test-helpers__/frame-queue.js";
import type { Session } from "./types.js";
import type { Entry } from "./wire/types.gen.js";

const VIEWPORT_PX = 300;
const CARD_PX = 200;
/** The column gap between cards, as `.transcript-view` draws it. */
const GAP_PX = 12;
/** The band holds two scrollports of cards each side of the reader's card. */
const BAND_CARDS = 2 * Math.ceil((2 * VIEWPORT_PX) / CARD_PX) + 1;
const PAGE_TURNS = 20;
const PAGES = 9;
const TOTAL_TURNS = PAGE_TURNS * (PAGES + 1);

const outer = document.createElement("div");
outer.id = "messages-wrap-outer";
outer.style.cssText = "position:relative;";
const wrap = document.createElement("div");
wrap.id = "messages-wrap";
wrap.style.cssText = `height:${String(VIEWPORT_PX)}px;overflow-y:auto;position:relative;`;
const messagesEl = document.createElement("div");
messagesEl.id = "messages";
wrap.appendChild(messagesEl);
outer.appendChild(wrap);
document.body.appendChild(outer);
for (const [id, tag] of [
  ["chat-view", "div"],
  ["scroll-bottom", "button"],
  ["send-btn", "button"],
  ["prompt-input", "textarea"],
] as const) {
  const e = document.createElement(tag);
  e.id = id;
  if (id === "scroll-bottom") {
    e.appendChild(document.createElement("span"));
  }
  document.body.appendChild(e);
}
// The column's spacing as 13-messages.css draws it, with every card one fixed height.
const style = document.createElement("style");
style.textContent = [
  `.transcript-view{display:flex;flex-direction:column;gap:${String(GAP_PX)}px}`,
  `.transcript-top{order:-1;block-size:0;margin-block-end:-${String(GAP_PX)}px}`,
  `.turn{block-size:${String(CARD_PX)}px;flex-shrink:0}`,
  `.turn-space{flex-shrink:0}`,
].join("");
document.head.appendChild(style);

// The rail's turn index is a network read; an empty one keeps it out of the scene.
const { apiGetMock } = vi.hoisted(() => ({ apiGetMock: vi.fn() }));
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  apiGet: apiGetMock,
}));

const store = await import("./store.js");
const scroll = await import("./scroll.js");
const messages = await import("./messages.js");

messages.mountChatView();

function sealed(turnID: string, at: number, kind: Entry["kind"], payload: unknown): Entry {
  return { id: `${turnID}-e${String(at)}`, turn: turnID, kind, seq: at, ts: at + 1, payload };
}

/** Whether a seated turn holds a thought beside its reply: its fold hides that, so every turn but the newest folds. */
let folding = false;

/** Seat whole turns `from`..`to` on a session, in front or behind, the shape a page GET lands. */
function seat(s: Session, from: number, to: number, at: "front" | "back"): void {
  const ids: string[] = [];
  for (let n = from; n <= to; n++) {
    const id = `t${String(n)}`;
    s.turns.set(id, {
      entries: [
        sealed(id, 0, "turn_open", {
          prompt: { id: `${id}-p`, text: `prompt ${id}` },
          source: "prompt",
          n,
        }),
        ...(folding ? [sealed(id, 1, "thinking", { text: `thought ${String(n)}` })] : []),
        sealed(id, folding ? 2 : 1, "text", { text: `reply ${String(n)}` }),
        sealed(id, folding ? 3 : 2, "turn_close", { outcome: "completed" }),
      ],
      openEntries: new Map(),
    });
    ids.push(id);
  }
  if (at === "front") {
    s.turn_order.unshift(...ids);
  } else {
    s.turn_order.push(...ids);
  }
}

async function until(pred: () => boolean, what: string): Promise<void> {
  const deadline = Date.now() + FRAME_BUDGET_MS;
  while (!pred()) {
    if (Date.now() > deadline) {
      throw new Error(`timed out waiting for ${what}`);
    }
    await new Promise((r) => setTimeout(r, 8));
  }
}

/** Frames until the scroller's position and size have held for two frames. */
async function land(): Promise<void> {
  const scene = (): string =>
    [wrap.scrollTop, wrap.scrollHeight, wrap.clientHeight, view().childElementCount].join("|");
  const start = performance.now();
  let seen = scene();
  let still = 0;
  while (still < 2) {
    if (performance.now() - start > FRAME_BUDGET_MS) {
      throw new Error(`the scroller was still moving after ${String(FRAME_BUDGET_MS)}ms: ${seen}`);
    }
    await nextFrame();
    await new Promise((r) => setTimeout(r, 0));
    const now = scene();
    still = now === seen ? still + 1 : 0;
    seen = now;
  }
  await framesDrained("the controller's queued frames");
}

function nextFrame(): Promise<void> {
  return new Promise<void>((r) => {
    requestAnimationFrame(() => {
      r();
    });
  });
}

function view(): HTMLElement {
  const v = messages.activeTranscriptView();
  if (v === null) {
    throw new Error("no active transcript view");
  }
  return v;
}

function readerScrollTo(top: number): void {
  wrap.dispatchEvent(new WheelEvent("wheel", { deltaY: top < wrap.scrollTop ? -1 : 1 }));
  wrap.scrollTop = top;
}

function mountedCards(): number {
  return view().querySelectorAll(":scope > .turn").length;
}

function cardFor(turnID: string): HTMLElement | null {
  return view().querySelector<HTMLElement>(`:scope > .turn[data-reconcile-key="${turnID}"]`);
}

/** The turn card holding the scroll owner's reading line. */
function readerCard(): HTMLElement {
  const card = scroll.readerAt()?.closest<HTMLElement>(".turn") ?? null;
  if (card === null) {
    throw new Error("the reader holds no turn card");
  }
  return card;
}

/** Scroll up a scrollport at a time, as a reader's wheel does, to the history edge; the card count after each step. */
async function scrollToTop(): Promise<number[]> {
  const counts: number[] = [];
  for (let step = 0; wrap.scrollTop > 0; step++) {
    if (step > TOTAL_TURNS * 2) {
      throw new Error(`still at ${String(wrap.scrollTop)} after ${String(step)} steps`);
    }
    readerScrollTo(Math.max(0, wrap.scrollTop - VIEWPORT_PX));
    await land();
    counts.push(mountedCards());
  }
  return counts;
}

/** Land one older page as `loadOlderTurns` and `chat.ts` do: the page through one `load` bump in the fetch's
 *  continuation, the skeleton dropped in the promise's next step. */
function answerPage(s: Session, page: number): void {
  const to = TOTAL_TURNS - PAGE_TURNS * page;
  seat(s, to - PAGE_TURNS + 1, to, "front");
  store.bumpMessages(s.id, "load");
  void Promise.resolve().then(() => {
    document.getElementById("load-more-skeleton")?.remove();
  });
}

async function openNewestPage(): Promise<Session> {
  const s = makeSession({ id: "c1", name: "c1", turn_count: TOTAL_TURNS, has_more: true });
  seat(s, TOTAL_TURNS - PAGE_TURNS + 1, TOTAL_TURNS, "back");
  store.setSessions([s]);
  store.setActive("c1");
  store.setPainted("c1");
  await until(
    () => messages.activeTranscriptView()?.querySelector(".turn") !== null,
    "the first paint",
  );
  await land();
  scroll.setLoadMore(() => undefined, true);
  return s;
}

beforeEach(() => {
  folding = false;
  messages.teardownAll();
  store.setActive("");
  store.setPainted("");
  store.setSessions([]);
  apiGetMock.mockImplementation(() => Promise.resolve({ turns: [] } as never));
});

/** How much of the scrollport shows a gap where the reader expects cards. */
function gapShown(): number {
  const port = wrap.getBoundingClientRect();
  let px = 0;
  for (const gap of view().querySelectorAll(":scope > .turn-gap")) {
    const r = gap.getBoundingClientRect();
    px += Math.max(0, Math.min(r.bottom, port.bottom) - Math.max(r.top, port.top));
  }
  return px;
}

describe("a long chat paged in by scrolling up", () => {
  it("mounts only the cards around the reader and keeps the reader and the column height in place", async () => {
    const s = await openNewestPage();
    const counts = [mountedCards()];
    for (let page = 1; page <= PAGES; page++) {
      counts.push(...(await scrollToTop()));
      const reader = readerCard();
      const was = reader.getBoundingClientRect().top;
      answerPage(s, page);
      await land();
      counts.push(mountedCards());
      expect
        .soft(
          Math.abs(reader.getBoundingClientRect().top - was),
          `page ${String(page)} moved the reader's card`,
        )
        .toBeLessThanOrEqual(1);
    }
    counts.push(...(await scrollToTop()));
    expect(
      counts.filter((n) => n > BAND_CARDS),
      `card counts over the band of ${String(BAND_CARDS)}: ${counts.join(",")}`,
    ).toEqual([]);
    // The turns' column alone: the history skeleton above it is the scene's, not the band's.
    const column = [...view().querySelectorAll(":scope > .turn, :scope > .turn-gap")];
    const span =
      (column.at(-1)?.getBoundingClientRect().bottom ?? 0) -
      (column[0]?.getBoundingClientRect().top ?? 0);
    const whole = TOTAL_TURNS * CARD_PX + (TOTAL_TURNS - 1) * GAP_PX;
    expect(
      Math.abs(span - whole),
      `the turns' column is ${String(span)}px against ${String(whole)}`,
    ).toBeLessThanOrEqual(CARD_PX + GAP_PX);
  }, 120_000);
});

describe("a long chat of folded turns", () => {
  it("keeps cards on screen all the way up, though the next open turn is the newest", async () => {
    folding = true;
    const s = await openNewestPage();
    const blank: string[] = [];
    for (let page = 1; page <= 3; page++) {
      while (wrap.scrollTop > 0) {
        readerScrollTo(Math.max(0, wrap.scrollTop - VIEWPORT_PX));
        await land();
        if (gapShown() > 1) {
          blank.push(`${String(gapShown())}px at ${String(wrap.scrollTop)}`);
        }
      }
      const reader = readerCard();
      expect(reader.hasAttribute("data-folded"), "the scene's turns must fold").toBe(true);
      const was = reader.getBoundingClientRect().top;
      answerPage(s, page);
      await land();
      expect(Math.abs(reader.getBoundingClientRect().top - was)).toBeLessThanOrEqual(1);
      expect(mountedCards()).toBeLessThanOrEqual(BAND_CARDS);
    }
    expect(blank, "scroll positions that showed a gap").toEqual([]);
  }, 120_000);
});

describe("a place the reader reaches without scrolling there", () => {
  async function openAllFolded(): Promise<void> {
    folding = true;
    const s = makeSession({ id: "c1", name: "c1", turn_count: TOTAL_TURNS, has_more: false });
    seat(s, 1, TOTAL_TURNS, "back");
    store.setSessions([s]);
    store.setActive("c1");
    store.setPainted("c1");
    await until(
      () => messages.activeTranscriptView()?.querySelector(".turn") !== null,
      "the first paint",
    );
    await land();
  }

  it.each([
    { target: `t${String(TOTAL_TURNS)}`, behavior: "smooth" as const },
    { target: `t${String(TOTAL_TURNS)}`, behavior: "instant" as const },
    { target: "t100", behavior: "smooth" as const },
    { target: "t100", behavior: "instant" as const },
  ])(
    "shows cards all around $target after a(n) $behavior jump to it",
    async ({ target, behavior }) => {
      await openAllFolded();
      readerScrollTo(wrap.scrollHeight / 4);
      await land();
      await messages.mountTurnBody("c1", target);
      // The card's own resize is delivered before the jump, so nothing but the landing can ask for its neighbours.
      await land();
      const card = cardFor(target);
      expect(card, "the jump's target has no card").not.toBe(null);
      if (card !== null) {
        const off = card.getBoundingClientRect().top - wrap.getBoundingClientRect().top;
        expect(await scroll.jumpToOffset(wrap.scrollTop + off, behavior)).toBe(true);
      }
      await land();
      expect(gapShown()).toBeLessThanOrEqual(1);
    },
    60_000,
  );

  it("shows cards under the history skeleton after a jump to the very top", async () => {
    folding = true;
    const s = await openNewestPage();
    for (let page = 1; page <= 3; page++) {
      await scrollToTop();
      answerPage(s, page);
      await land();
    }
    document.getElementById("scroll-bottom")?.click();
    await land();
    // Taller than the skeleton, so the turns under it show.
    wrap.style.height = `${String(3 * VIEWPORT_PX)}px`;
    await land();
    // Twice: the skeleton a first arrival at the edge adds goes above the reader.
    for (let press = 0; press < 2; press++) {
      readerScrollTo(0);
      await land();
      expect.soft(gapShown(), `after press ${String(press + 1)}`).toBeLessThanOrEqual(1);
    }
    expect(document.getElementById("load-more-skeleton"), "no skeleton").not.toBe(null);
    wrap.style.height = `${String(VIEWPORT_PX)}px`;
    await land();
  }, 60_000);

  it("keeps the card that holds the keyboard focus", async () => {
    await openAllFolded();
    readerScrollTo(wrap.scrollHeight / 4);
    await land();
    const button = readerCard().querySelector<HTMLElement>("button");
    expect(button, "the scene's card has no button").not.toBe(null);
    button?.focus({ preventScroll: true });
    expect(document.activeElement).toBe(button);
    readerScrollTo(wrap.scrollHeight / 2);
    await land();
    expect(document.activeElement).toBe(button);
    expect(gapShown()).toBeLessThanOrEqual(1);
    button?.blur();
  }, 60_000);

  it.each(["the newest turn", "a turn far up"])(
    "fills a window that grew at %s",
    async (place) => {
      await openAllFolded();
      if (place === "a turn far up") {
        readerScrollTo(wrap.scrollHeight / 4);
        await land();
      }
      wrap.style.height = `${String(5 * VIEWPORT_PX)}px`;
      await land();
      const shown = gapShown();
      wrap.style.height = `${String(VIEWPORT_PX)}px`;
      await land();
      expect(shown).toBeLessThanOrEqual(1);
    },
    60_000,
  );
});

describe("a jump to a turn far from the reader", () => {
  it("mounts the target's card and releases the cards it left on the return to the live edge", async () => {
    const s = makeSession({ id: "c1", name: "c1", turn_count: TOTAL_TURNS, has_more: false });
    seat(s, 1, TOTAL_TURNS, "back");
    store.setSessions([s]);
    store.setActive("c1");
    store.setPainted("c1");
    await until(
      () => messages.activeTranscriptView()?.querySelector(".turn") !== null,
      "the first paint",
    );
    await land();
    expect(mountedCards()).toBeLessThanOrEqual(BAND_CARDS);

    // The turn map's and find's one door to an unmounted turn.
    await messages.mountTurnBody("c1", "t1");
    const target = cardFor("t1");
    expect(target, "the jump's target has no card").not.toBe(null);
    if (target !== null) {
      scroll.jumpTo(target, { block: "start", behavior: "instant" });
    }
    await land();
    const box = cardFor("t1")?.getBoundingClientRect();
    const port = wrap.getBoundingClientRect();
    expect(
      box !== undefined && box.bottom > port.top && box.top < port.bottom,
      "t1 is not on screen",
    ).toBe(true);
    // The band the reader left stays until a pass plans from where they landed.
    expect(mountedCards()).toBeLessThanOrEqual(2 * BAND_CARDS);

    document.getElementById("scroll-bottom")?.click();
    await land();
    expect(cardFor(`t${String(TOTAL_TURNS)}`), "the live edge has no card").not.toBe(null);
    expect(mountedCards()).toBeLessThanOrEqual(BAND_CARDS);
    expect(Math.abs(wrap.scrollTop - (wrap.scrollHeight - wrap.clientHeight))).toBeLessThanOrEqual(
      1,
    );
  }, 60_000);
});
