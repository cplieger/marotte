// Every box the transcript opens and shuts slides with one motion, in every engine: the `createDisclosure` tween's
// tokens, driven by script, because a CSS `block-size: auto` transition runs only where `interpolate-size` ships.
import { describe, it, expect, beforeAll, afterAll, afterEach, vi } from "vitest";

import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { slideBox, slideTurnFolds } from "./disclosure-row.js";
import { buildReasoning } from "./fundamentals/reasoning.js";
import { buildTurnFooter } from "./fundamentals/turn-footer.js";
import { buildEvent } from "./messages-events.js";
import { syncCodeReferences } from "./code-refs.js";

let style: HTMLStyleElement;
const hosts: HTMLElement[] = [];

beforeAll(() => {
  style = mountAppCSS();
});

afterAll(() => {
  style.remove();
});

afterEach(() => {
  for (const h of hosts.splice(0)) {
    h.remove();
  }
  vi.unstubAllGlobals();
});

function mount(node: HTMLElement): HTMLElement {
  const host = document.createElement("div");
  host.style.width = "600px";
  host.appendChild(node);
  document.body.appendChild(host);
  hosts.push(host);
  return node;
}

function token(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

function ms(t: string): number {
  return t.endsWith("ms") ? parseFloat(t) : parseFloat(t) * 1000;
}

function heightSlides(box: Element): Animation[] {
  return box.getAnimations().filter((a) => {
    const fx = a.effect;
    return fx instanceof KeyframeEffect && fx.getKeyframes().some((k) => "blockSize" in k);
  });
}

/** The one height slide running on `box`, with its timing. */
function slideOn(box: Element): { duration: number; easing: string; from: number; to: number } {
  const slides = heightSlides(box);
  expect(slides, "one height slide").toHaveLength(1);
  const fx = slides[0]?.effect as KeyframeEffect;
  const timing = fx.getTiming();
  const frames = fx.getKeyframes();
  return {
    duration: Number(timing.duration),
    easing: timing.easing ?? "",
    from: parseFloat(String(frames[0]?.["blockSize"])),
    to: parseFloat(String(frames.at(-1)?.["blockSize"])),
  };
}

/** Run `box`'s slides to their end, then let the settle they resolve run. */
async function finish(box: Element): Promise<void> {
  await Promise.all(
    heightSlides(box).map((a) => {
      a.finish();
      return a.finished;
    }),
  );
  await Promise.resolve();
}

function summaryOf(details: Element): HTMLElement {
  const s = details.querySelector<HTMLElement>(":scope > summary");
  if (s === null) {
    throw new Error("no summary");
  }
  return s;
}

/** The transcript's native `<details>` disclosures, each closed and laid out. */
function detailsBoxes(): [string, HTMLDetailsElement][] {
  const reasoning = buildReasoning("the retry helper is in fetch.go, ".repeat(20), false, false);
  const compaction = buildEvent({
    id: "cmp",
    turn: "t",
    seq: 1,
    ts: 1,
    kind: "compaction",
    payload: { summary: "The work so far, **summarised**." },
  } as Parameters<typeof buildEvent>[0]) as HTMLDetailsElement;
  const wrap = document.createElement("div");
  syncCodeReferences(wrap, [
    { license_name: "MIT", repository: "acme/x", url: "https://example.com" },
  ]);
  const refs = wrap.querySelector<HTMLDetailsElement>("details");
  if (refs === null) {
    throw new Error("no code references");
  }
  return [
    ["reasoning", mount(reasoning.root) as HTMLDetailsElement],
    ["compaction", mount(compaction) as HTMLDetailsElement],
    ["code references", mount(refs) as HTMLDetailsElement],
  ];
}

describe("the transcript's <details> disclosures slide open and shut", () => {
  it("open on a summary click with the disclosure tween's timing, from the summary to the full box", async () => {
    for (const [name, d] of detailsBoxes()) {
      const shut = d.getBoundingClientRect().height;
      summaryOf(d).click();
      expect(d.open, name).toBe(true);
      const slide = slideOn(d);
      expect(slide.duration, name).toBe(ms(token("--uip-disclosure-duration")));
      expect(slide.easing, name).toBe(token("--uip-disclosure-easing"));
      expect(slide.from, name).toBeCloseTo(shut, 2);
      await finish(d);
      expect(slide.to, name).toBeCloseTo(d.getBoundingClientRect().height, 2);
      expect(d.getBoundingClientRect().height, `${name} grew`).toBeGreaterThan(shut);
    }
  });

  it("stay open until the closing slide ends, and a second click mid-close reopens", async () => {
    for (const [name, d] of detailsBoxes()) {
      summaryOf(d).click();
      await finish(d);
      summaryOf(d).click();
      expect(d.open, `${name} renders through the close`).toBe(true);
      expect(slideOn(d).to, name).toBeLessThan(d.getBoundingClientRect().height);
      summaryOf(d).click();
      await finish(d);
      expect(d.open, `${name} reopened`).toBe(true);
      summaryOf(d).click();
      await finish(d);
      expect(d.open, `${name} shut`).toBe(false);
    }
  });

  it("flip at once under reduced motion", () => {
    vi.stubGlobal("matchMedia", (q: string) => ({ matches: q.includes("reduce") }));
    for (const [name, d] of detailsBoxes()) {
      summaryOf(d).click();
      expect(d.open, name).toBe(true);
      expect(heightSlides(d), name).toHaveLength(0);
    }
  });

  it("render the compaction's summary before the slide measures it", async () => {
    const [, compaction] = detailsBoxes()[1] ?? [];
    if (compaction === undefined) {
      throw new Error("no compaction");
    }
    summaryOf(compaction).click();
    expect(compaction.querySelector(".compaction-body strong")?.textContent).toBe("summarised");
    await finish(compaction);
  });

  it("rebuild a closing code-reference box shut, not reopened", async () => {
    const wrap = mount(document.createElement("div"));
    const one = { license_name: "MIT", repository: "acme/x", url: "https://example.com" };
    syncCodeReferences(wrap, [one]);
    const first = wrap.querySelector<HTMLDetailsElement>("details");
    if (first === null) {
      throw new Error("no code references");
    }
    summaryOf(first).click();
    await finish(first);
    summaryOf(first).click();
    expect(first.open, "still painted while it slides").toBe(true);
    syncCodeReferences(wrap, [one, { ...one, repository: "acme/y" }]);
    expect(wrap.querySelector<HTMLDetailsElement>("details")?.open).toBe(false);
  });

  it("slide a sealed reasoning trace shut rather than snapping it", async () => {
    const view = buildReasoning("thinking", true, true);
    mount(view.root);
    view.seal();
    expect(view.root.open, "still painted while it slides").toBe(true);
    slideOn(view.root);
    await finish(view.root);
    expect(view.root.open).toBe(false);
  });
});

describe("the turn footer's info panel slides with the footer", () => {
  it("opens and closes through the same slide", async () => {
    const footer = mount(buildTurnFooter({ elapsedMs: 1200, changedFiles: {} }));
    const ledger = footer.querySelector<HTMLElement>(":scope > .turn-ledger-summary");
    if (ledger === null) {
      throw new Error("no ledger");
    }
    const shut = footer.getBoundingClientRect().height;
    ledger.click();
    expect(footer.dataset["info"]).toBe("open");
    expect(slideOn(footer).from).toBeCloseTo(shut, 2);
    await finish(footer);
    expect(footer.getBoundingClientRect().height).toBeGreaterThan(shut);

    ledger.click();
    expect(footer.dataset["info"], "the panel renders through the close").toBe("open");
    await finish(footer);
    expect(footer.dataset["info"]).toBeUndefined();
    expect(footer.getBoundingClientRect().height).toBeCloseTo(shut, 2);
  });
});

/** A turn card holding an open body, laid out with the app's sheet. */
function turnCard(): { card: HTMLElement; body: HTMLElement; fold: (folded: boolean) => void } {
  const card = document.createElement("div");
  card.className = "turn";
  const body = document.createElement("div");
  body.className = "turn-body";
  for (let i = 0; i < 6; i++) {
    const p = document.createElement("p");
    p.textContent = `step ${String(i)}`;
    body.appendChild(p);
  }
  card.appendChild(body);
  mount(card);
  const fold = (folded: boolean): void => {
    slideTurnFolds([{ body, folded, apply: () => card.toggleAttribute("data-folded", folded) }]);
  };
  return { card, body, fold };
}

function beats(box: Element): { fade: Animation; slide: Animation } {
  const anims = box.getAnimations();
  const fade = anims.find((a) =>
    (a.effect as KeyframeEffect).getKeyframes().some((k) => "opacity" in k),
  );
  const [slide] = heightSlides(box);
  expect(anims, "two beats").toHaveLength(2);
  if (fade === undefined || slide === undefined) {
    throw new Error("missing a beat");
  }
  return { fade, slide };
}

async function settle(box: Element): Promise<void> {
  const anims = box.getAnimations();
  for (const a of anims) {
    a.finish();
  }
  await Promise.all(anims.map((a) => a.finished));
  await Promise.resolve();
}

function turnToken(body: Element, name: string): number {
  return ms(getComputedStyle(body).getPropertyValue(name).trim());
}

describe("a turn's fold runs its two beats in every engine", () => {
  it("leaves no CSS transition on the body, so no engine depends on interpolate-size", () => {
    const { card, body } = turnCard();
    expect(getComputedStyle(body).transitionDuration).toBe("0s");
    card.setAttribute("data-folded", "");
    expect(getComputedStyle(body).transitionDuration).toBe("0s");
  });

  it("closes by fading the content out, then sliding shut once the fade is nearly done", async () => {
    const { card, body, fold } = turnCard();
    const open = body.getBoundingClientRect().height;
    fold(true);
    expect(card.hasAttribute("data-folded"), "the card's state flips at once").toBe(true);
    expect(getComputedStyle(body).contentVisibility, "still rendered for the fade").toBe("visible");
    const { fade, slide } = beats(body);
    const exit = turnToken(body, "--dur-exit");
    expect(fade.effect?.getTiming().duration).toBe(exit);
    expect(fade.effect?.getTiming().delay ?? 0).toBe(0);
    const t = slide.effect?.getTiming();
    expect(t?.delay).toBeCloseTo(exit * 0.8, 5);
    expect(t?.duration).toBe(turnToken(body, "--fold-slide"));
    const frames = (slide.effect as KeyframeEffect).getKeyframes();
    expect(parseFloat(String(frames[0]?.["blockSize"]))).toBeCloseTo(open, 1);
    expect(parseFloat(String(frames.at(-1)?.["blockSize"]))).toBe(0);
    await settle(body);
    expect(body.getBoundingClientRect().height).toBe(0);
    expect(getComputedStyle(body).contentVisibility).toBe("hidden");
    expect(body.getAnimations()).toHaveLength(0);
  });

  it("opens by sliding with the content transparent, then fading it in", async () => {
    const { body, fold } = turnCard();
    const open = body.getBoundingClientRect().height;
    fold(true);
    await settle(body);
    fold(false);
    const { fade, slide } = beats(body);
    const slideMs = turnToken(body, "--fold-slide");
    expect(slide.effect?.getTiming().delay ?? 0).toBe(0);
    expect(slide.effect?.getTiming().duration).toBe(slideMs);
    expect(fade.effect?.getTiming().delay).toBe(slideMs);
    expect(fade.effect?.getTiming().duration).toBe(turnToken(body, "--dur-standard"));
    expect(getComputedStyle(body).opacity, "transparent while it slides").toBe("0");
    const frames = (slide.effect as KeyframeEffect).getKeyframes();
    expect(parseFloat(String(frames[0]?.["blockSize"]))).toBe(0);
    expect(parseFloat(String(frames.at(-1)?.["blockSize"]))).toBeCloseTo(open, 1);
    await settle(body);
    expect(body.getBoundingClientRect().height).toBeCloseTo(open, 1);
    expect(getComputedStyle(body).opacity).toBe("1");
  });

  it("reopens from where a close was interrupted", async () => {
    const { body, fold } = turnCard();
    fold(true);
    const { slide } = beats(body);
    slide.currentTime = Number(slide.effect?.getTiming().delay) + 100;
    const mid = body.getBoundingClientRect().height;
    expect(mid).toBeGreaterThan(0);
    fold(false);
    const frames = (beats(body).slide.effect as KeyframeEffect).getKeyframes();
    expect(parseFloat(String(frames[0]?.["blockSize"]))).toBeCloseTo(mid, 1);
    await settle(body);
    expect(getComputedStyle(body).contentVisibility).toBe("visible");
  });

  it.each([true, false])(
    "flips a body above the screen at once, folding %s, with no slide",
    async (folding) => {
      const { card, body, fold } = turnCard();
      if (!folding) {
        fold(true);
        await settle(body);
      }
      card.style.marginBlockStart = "-3000px";
      expect(body.getBoundingClientRect().bottom, "the premise: above the screen").toBeLessThan(0);

      fold(folding);

      expect({ folded: card.hasAttribute("data-folded"), anims: body.getAnimations() }).toEqual({
        folded: folding,
        anims: [],
      });
    },
  );

  it.each([true, false])(
    "flips a body below its scrollport but on the screen at once, folding %s, with no slide",
    async (folding) => {
      const { card, body, fold } = turnCard();
      if (!folding) {
        fold(true);
        await settle(body);
      }
      const port = document.createElement("div");
      port.setAttribute("data-scroll-owner", "");
      port.style.cssText = "height:100px;overflow:auto;";
      const spacer = document.createElement("div");
      spacer.style.blockSize = "200px";
      card.before(port);
      port.append(spacer, card);
      const r = body.getBoundingClientRect();
      expect(
        { belowPort: r.top >= port.getBoundingClientRect().bottom, onScreen: r.top < innerHeight },
        "the premise",
      ).toEqual({ belowPort: true, onScreen: true });

      fold(folding);

      expect({ folded: card.hasAttribute("data-folded"), anims: body.getAnimations() }).toEqual({
        folded: folding,
        anims: [],
      });
    },
  );

  it("flips at once under reduced motion", () => {
    vi.stubGlobal("matchMedia", (q: string) => ({ matches: q.includes("reduce") }));
    const { card, body, fold } = turnCard();
    fold(true);
    expect(card.hasAttribute("data-folded")).toBe(true);
    expect(body.getAnimations()).toHaveLength(0);
    expect(body.getBoundingClientRect().height).toBe(0);
  });
});

describe("a bulk fold", () => {
  it("measures every body before the first flip and flips them all before measuring again", () => {
    const cards = [turnCard(), turnCard(), turnCard()];
    const log: string[] = [];
    const rect = Element.prototype.getBoundingClientRect;
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (
      this: Element,
    ) {
      log.push("read");
      return rect.call(this);
    });
    try {
      slideTurnFolds(
        cards.map(({ card, body }, i) => ({
          body,
          folded: true,
          apply: () => {
            log.push(`flip ${String(i)}`);
            card.toggleAttribute("data-folded", true);
          },
        })),
      );
    } finally {
      vi.restoreAllMocks();
    }
    const firstFlip = log.indexOf("flip 0");
    expect(log.slice(0, firstFlip), "one read per body before the first flip").toEqual([
      "read",
      "read",
      "read",
    ]);
    expect(log.slice(firstFlip, firstFlip + 3)).toEqual(["flip 0", "flip 1", "flip 2"]);
    for (const { body } of cards) {
      expect(body.getAnimations(), "every body still slides").toHaveLength(2);
    }
  });
});

describe("slideBox", () => {
  it("still flips a box whose easing the engine refuses", () => {
    const box = mount(document.createElement("div"));
    box.style.setProperty("--uip-disclosure-easing", "not-an-easing");
    let open = false;
    const apply = (o: boolean): void => {
      open = o;
      box.style.blockSize = o ? "80px" : "20px";
    };
    apply(false);
    expect(() => {
      slideBox(box, true, apply);
    }).not.toThrow();
    expect(open).toBe(true);
    slideBox(box, false, apply);
    expect(open).toBe(false);
    expect(heightSlides(box)).toHaveLength(0);
  });

  it("fades with the slide, and a reversal fades on from where the cut slide stood", async () => {
    const box = mount(document.createElement("div"));
    const apply = (o: boolean): void => {
      box.style.blockSize = o ? "80px" : "20px";
    };
    apply(false);
    slideBox(box, true, apply, { fade: true });
    const [opening] = heightSlides(box);
    const ends = (a: Animation | undefined): unknown[] =>
      ((a?.effect as KeyframeEffect | undefined)?.getKeyframes() ?? []).map((k) => k["opacity"]);
    expect(ends(opening)).toEqual(["0", "1"]);
    if (opening === undefined) {
      throw new Error("no open slide");
    }
    opening.pause();
    opening.currentTime = Number(opening.effect?.getTiming().duration) / 2;
    const mid = getComputedStyle(box).opacity;
    expect(Number(mid)).toBeGreaterThan(0);
    expect(Number(mid)).toBeLessThan(1);
    slideBox(box, false, apply, { fade: true });
    const [closing] = heightSlides(box);
    expect(ends(closing)).toEqual([mid, "0"]);
    await finish(box);
    expect(heightSlides(box)).toHaveLength(0);
  });

  it("closes to a known height without laying the shut box out, so a scroller beside it stays put", async () => {
    const column = mount(document.createElement("div"));
    column.style.cssText = "display: flex; flex-direction: column; block-size: 300px";
    // The transcript's shape: the scroller fills a flex item, as `#messages-wrap` fills `#messages-wrap-outer`. With
    // native anchoring off, as a scroll owner that pins by script sets it, Chromium clamps the offset on the layout read.
    const outer = document.createElement("div");
    outer.style.cssText = "flex: 1; min-block-size: 0; position: relative";
    const scroller = document.createElement("div");
    scroller.style.cssText =
      "position: absolute; inset: 0; overflow-y: auto; overflow-anchor: none";
    const content = document.createElement("div");
    content.style.blockSize = "1000px";
    scroller.append(content);
    outer.append(scroller);
    const box = document.createElement("div");
    box.style.flexShrink = "0";
    column.append(outer, box);
    const applied: boolean[] = [];
    const apply = (o: boolean): void => {
      applied.push(o);
      box.style.blockSize = o ? "80px" : "0px";
    };
    const atEnd = (): void => {
      apply(true);
      applied.length = 0;
      scroller.scrollTop = scroller.scrollHeight;
    };

    // The premise: a measured close lays the shut box out, and the grown scroller clamps its offset.
    atEnd();
    const pinned = scroller.scrollTop;
    slideBox(box, false, apply);
    expect(applied).toEqual([false, true]);
    expect(scroller.scrollTop).toBeLessThan(pinned);
    await finish(box);

    atEnd();
    const before = scroller.scrollTop;
    slideBox(box, false, apply, { closedHeight: 0 });
    expect(applied).toEqual([]);
    expect(scroller.scrollTop).toBe(before);
    const frames = (heightSlides(box)[0]?.effect as KeyframeEffect).getKeyframes();
    expect(frames.map((k) => k["blockSize"])).toEqual(["80px", "0px"]);
    await finish(box);
    expect(applied).toEqual([false]);
  });

  it("keeps a scroller around a measured close at its offset, clamping only as the slide shuts", async () => {
    const scroller = mount(document.createElement("div"));
    scroller.style.cssText = "block-size: 200px; overflow-y: auto";
    const content = document.createElement("div");
    content.style.blockSize = "300px";
    const box = document.createElement("div");
    scroller.append(content, box);
    const applied: boolean[] = [];
    const apply = (o: boolean): void => {
      applied.push(o);
      box.style.blockSize = o ? "200px" : "0px";
    };
    apply(true);
    applied.length = 0;
    scroller.scrollTop = scroller.scrollHeight;
    const before = scroller.scrollTop;
    expect(before, "scrolled to the end").toBe(300);

    slideBox(box, false, apply);
    expect(applied, "the close measured the shut box").toEqual([false, true]);
    expect(scroller.scrollTop).toBe(before);
    await finish(box);
    expect(scroller.scrollTop, "the shut box's layout").toBe(100);
  });

  it("keeps a scroller scrolled mid-slide, and clips a plain box without making it one", async () => {
    const scroller = mount(document.createElement("div"));
    scroller.style.overflowY = "auto";
    const content = document.createElement("div");
    content.style.blockSize = "400px";
    scroller.append(content);
    const plain = mount(document.createElement("div"));
    const apply =
      (box: HTMLElement) =>
      (o: boolean): void => {
        box.style.blockSize = o ? "100px" : "0px";
      };
    apply(scroller)(true);
    apply(plain)(true);
    scroller.scrollTop = 150;

    slideBox(scroller, false, apply(scroller));
    slideBox(plain, false, apply(plain));
    for (const slide of [...heightSlides(scroller), ...heightSlides(plain)]) {
      slide.pause();
      slide.currentTime = Number(slide.effect?.getTiming().duration) / 2;
    }
    expect(scroller.scrollTop).toBe(150);
    expect(getComputedStyle(plain).overflowY).toBe("clip");
    await finish(scroller);
    await finish(plain);
  });

  it("holds a scroller's offset through the open layout it measures, clamping only where the slide's height does", async () => {
    const box = mount(document.createElement("div"));
    box.style.overflowY = "auto";
    const content = document.createElement("div");
    content.style.blockSize = "400px";
    box.append(content);
    const apply = (o: boolean): void => {
      box.style.blockSize = o ? "300px" : "0px";
    };
    apply(false);
    box.scrollTop = 150;
    expect(box.scrollTop, "a shut scroller keeps its offset").toBe(150);

    slideBox(box, true, apply);
    const [slide] = heightSlides(box);
    if (slide === undefined) {
      throw new Error("no slide");
    }
    slide.pause();
    slide.currentTime = Number(slide.effect?.getTiming().duration) / 5;
    expect(box.getBoundingClientRect().height, "room for the offset mid-slide").toBeLessThanOrEqual(
      250,
    );
    expect(box.scrollTop).toBe(150);
    await finish(box);
    expect(box.scrollTop, "the open height's own limit").toBe(100);
  });

  it("slides a box whose open state holds a floor over a lower cap smoothly both ways", async () => {
    // Runs' shape on a short screen: open, the content would be 150px, the cap 62px and the floor 87px, which wins.
    const box = mount(document.createElement("div"));
    const content = document.createElement("div");
    box.append(content);
    const apply = (o: boolean): void => {
      content.style.blockSize = o ? "150px" : "40px";
      box.style.minBlockSize = o ? "87px" : "";
      box.style.maxBlockSize = o ? "62px" : "";
    };
    const sampled = (open: boolean): void => {
      slideBox(box, open, apply);
      const [slide] = heightSlides(box);
      const fx = slide?.effect;
      if (slide === undefined || !(fx instanceof KeyframeEffect)) {
        throw new Error("no slide");
      }
      const { from, to } = slideOn(box);
      expect([from, to]).toEqual(open ? [40, 87] : [87, 40]);
      slide.pause();
      for (const at of [0.1, 0.5, 0.9]) {
        slide.currentTime = at * Number(fx.getTiming().duration);
        const eased = fx.getComputedTiming().progress ?? Number.NaN;
        const h = box.getBoundingClientRect().height;
        expect(
          Math.abs(h - (from + (to - from) * eased)),
          `${String(at)} of the way`,
        ).toBeLessThanOrEqual(1);
      }
    };
    apply(false);

    sampled(true);
    await finish(box);
    expect(box.getBoundingClientRect().height).toBe(87);
    sampled(false);
    await finish(box);
    expect(box.getBoundingClientRect().height).toBe(40);
  });

  it("slides with no fade unless asked", () => {
    const box = mount(document.createElement("div"));
    const apply = (o: boolean): void => {
      box.style.blockSize = o ? "80px" : "20px";
    };
    apply(false);
    slideBox(box, true, apply);
    const frames = (heightSlides(box)[0]?.effect as KeyframeEffect).getKeyframes();
    expect(frames.some((k) => "opacity" in k)).toBe(false);
  });

  it("flips an unrendered box at once", () => {
    const box = document.createElement("div");
    const applied: boolean[] = [];
    slideBox(box, true, (o) => applied.push(o));
    expect(applied).toEqual([true]);
    expect(heightSlides(box)).toHaveLength(0);
  });
});
