// The bar is mounted from `static/index.html` rather than a copy of its markup, because what the
// fit measures is the ACTIONS — how many, and how wide the tier makes them — so a hand-written
// fixture would keep passing after the page stopped agreeing with it.

import { describe, it, expect, afterEach, onTestFinished } from "vitest";
import { page } from "vitest/browser";
import indexHtml from "../static/index.html?raw";

import { setPageTitle, setPageSubtitle, clearPageTitle, initPageTitleFit } from "./page-title.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { until } from "./__test-helpers__/until.js";

/** The whole `<div class="chat-toolbar">…</div>` out of the page, matched by counting nested div
 *  tags. Nothing formats `static/index.html` (prettier runs from `static-src/` and the page is
 *  its sibling), so its whitespace is not a contract and a blank-line delimiter would break on a
 *  reindent. */
function toolbarMarkup(): string {
  const start = indexHtml.indexOf('<div class="chat-toolbar">');
  expect(start, "static/index.html has no .chat-toolbar").toBeGreaterThan(-1);
  const tags = /<div\b|<\/div\s*>/g;
  tags.lastIndex = start;
  let depth = 0;
  for (let m = tags.exec(indexHtml); m !== null; m = tags.exec(indexHtml)) {
    depth += m[0].startsWith("</") ? -1 : 1;
    if (depth === 0) {
      return indexHtml.slice(start, m.index + m[0].length);
    }
  }
  throw new Error("unbalanced divs after .chat-toolbar");
}

let styleEl: HTMLStyleElement | null = null;
let app: HTMLElement | null = null;

afterEach(() => {
  app?.remove();
  app = null;
  styleEl?.remove();
  styleEl = null;
  document.documentElement.removeAttribute("data-pointer");
});

function mountBar(width: string): HTMLElement {
  styleEl = mountAppCSS();
  app = document.createElement("div");
  app.id = "app";
  app.innerHTML = `<main id="chat-area">${toolbarMarkup()}</main>`;
  document.body.appendChild(app);
  const area = app.querySelector<HTMLElement>("#chat-area");
  expect(area).not.toBeNull();
  area?.style.setProperty("inline-size", width);
  document.documentElement.setAttribute("data-pointer", "coarse");
  return app.querySelector<HTMLElement>(".titlebar-heading") as HTMLElement;
}

const LONG = "Fix the mobile top bar menu alignment";

/** Under 38.75rem the bar keeps Search and More: two 44px buttons, their gap, the heading's gap and
 *  the 12px gutters leave the title `width - 116px`. At 180px that is 64px, under the ten-character
 *  floor (98px at 14px) for LONG and room for "Git". */
const NARROW = "180px";

/** Two 44px buttons, their gap and the gutters need 114px, so at 110px the actions wrap. */
const WRAPPING = "110px";

/** The heading fits in a frame callback after the write. */
async function nextFrame(): Promise<void> {
  await new Promise<void>((resolve) => {
    requestAnimationFrame(() => {
      resolve();
    });
  });
}

describe("the title bar on a phone", () => {
  /** The bar at a phone viewport, so the sidebar's menu button is in the row, fitted with LONG. */
  async function phoneHeading(px: number): Promise<HTMLElement> {
    await page.viewport(px, 844);
    onTestFinished(async () => {
      await page.viewport(1280, 720);
    });
    const heading = mountBar(`${String(px)}px`);
    setPageTitle(LONG, "chat");
    await nextFrame();
    return heading;
  }

  it.each([390, 430])("gives a chat's title at least the median chat name at %ipx", async (px) => {
    // 228px is the median of real chat names at this title's size, the room the More menu exists to free.
    const heading = await phoneHeading(px);
    expect(heading.classList.contains("sr-only"), "the title shows").toBe(false);
    expect(heading.getBoundingClientRect().width).toBeGreaterThanOrEqual(228);
  });

  it.each([390, 430])("shows a Bot chat's title beside Pause Bot at %ipx", async (px) => {
    // Pause Bot stays on the row and costs the title exactly one button and its gap.
    const heading = await phoneHeading(px);
    const chat = heading.getBoundingClientRect().width;
    document.getElementById("bot-pause-btn")?.classList.remove("hidden");
    await nextFrame();
    expect(heading.classList.contains("sr-only"), "the title shows").toBe(false);
    expect(heading.getBoundingClientRect().width).toBeCloseTo(chat - 46, 0);
  });
});

describe("the title bar's measured fit", () => {
  it("clips the heading when the actions leave too little room for the title", async () => {
    // A three-character stub is worth less than nothing. `.sr-only` and not `display: none`: the
    // assertions below are what say the `<h1>` survives.
    const heading = mountBar(NARROW);
    setPageTitle(LONG, "chat");
    await nextFrame();
    expect(heading.classList.contains("sr-only"), `clipped at ${NARROW}`).toBe(true);
  });

  it("ellipsizes a title wider than its room once ten characters show", async () => {
    // A long title at the phone's width loses its tail, not the whole heading.
    const heading = mountBar("390px");
    setPageTitle(LONG.repeat(2), "chat");
    await nextFrame();
    expect(heading.classList.contains("sr-only"), "shown at 390px").toBe(false);
    const title = heading.querySelector<HTMLElement>(".titlebar-title");
    expect(title?.scrollWidth, "the title is truncated").toBeGreaterThan(title?.clientWidth ?? 0);
    expect(
      title?.clientWidth,
      "ten characters and the ellipsis, 7em at 14px",
    ).toBeGreaterThanOrEqual(98);
  });

  it("shows the heading where the title fits whole", async () => {
    // A tablet-width chat area: the actions need the same room, and what is left is more than the
    // title wants.
    const heading = mountBar("768px");
    setPageTitle(LONG, "chat");
    await nextFrame();
    expect(heading.classList.contains("sr-only"), "shown at 768px").toBe(false);
    const title = heading.querySelector<HTMLElement>(".titlebar-title");
    expect(title?.scrollWidth, "the title renders untruncated").toBe(title?.clientWidth);
  });

  it("clips a SHORT title once the ACTIONS have wrapped", async () => {
    // The title's own overflow is not the whole test: the heading is `flex: 1 1 0`, so it
    // contributes no basis to the line, but it is still a flex item and the bar is still charged
    // its 2px GAP — which the row's 44px targets and their gaps cannot spare.
    const heading = mountBar(WRAPPING);
    setPageTitle("Git", "chat");
    await nextFrame();
    expect(heading.classList.contains("sr-only"), "clipped although the title is short").toBe(true);

    // The title genuinely fits, which is what makes this case about the ACTIONS.
    const title = heading.querySelector<HTMLElement>(".titlebar-title");
    heading.classList.remove("sr-only");
    const basis = heading.style.flex;
    heading.style.flex = "0 0 auto";
    expect(title?.scrollWidth, "the short title is not truncated").toBe(title?.clientWidth);
    heading.style.flex = basis;
    heading.classList.add("sr-only");

    const bar = heading.parentElement;
    expect(bar).not.toBeNull();
    const rows = new Set(
      [...(bar?.querySelectorAll<HTMLElement>(":scope > .icon-btn") ?? [])]
        .filter((b) => b.getBoundingClientRect().width > 0)
        .map((b) => Math.round(b.getBoundingClientRect().top)),
    );
    expect(rows.size, "the actions wrapped, which is what clipped the title").toBe(2);
  });

  it("re-decides when the BAR resizes, not only when the heading does", async () => {
    // The clip is `.sr-only`, a 1x1 absolutely positioned box at every width — so an observer
    // watching only the heading goes silent exactly while the clip is in force, and the clip
    // becomes a latch that only a title change breaks. Measured
    const heading = mountBar(WRAPPING);
    setPageTitle("Git", "chat");
    await nextFrame();
    expect(heading.classList.contains("sr-only"), "clipped while narrow").toBe(true);
    // A fit over a clipped heading always rewrites its class (remove, then re-add), so each record
    // past init's own is a delivery's fit.
    let fits = 0;
    const fitWrites = new MutationObserver(() => {
      fits++;
    });
    fitWrites.observe(heading, { attributes: true, attributeFilter: ["class"] });
    onTestFinished(() => {
      fitWrites.disconnect();
    });
    initPageTitleFit();
    fitWrites.takeRecords();

    // The observation's OWN first delivery is drained here, before the width moves. Without this
    // the case cannot tell the two observers apart: that first callback lands after a synchronous
    // resize and unclips for a reason that has nothing to do with which element is watched.
    await until(() => fits > 0, "the observer's first delivery to re-fit the title");
    expect(heading.classList.contains("sr-only"), "still clipped after the first delivery").toBe(
      true,
    );

    const area = document.getElementById("chat-area");
    expect(area).not.toBeNull();
    area?.style.setProperty("inline-size", "900px");
    await until(
      () => !heading.classList.contains("sr-only"),
      "the title shown once the bar has room",
    );
  });

  it("keeps the h1 and its text in the accessibility tree while clipped", async () => {
    // The whole reason the clip is `.sr-only`. A phone is where this bar is the only thing naming
    // the view, so `display: none` there would leave the document with no heading at all.
    const heading = mountBar(NARROW);
    setPageTitle(LONG, "chat");
    await nextFrame();
    expect(heading.classList.contains("sr-only"), "clipped").toBe(true);
    const title = heading.querySelector<HTMLElement>(".titlebar-title");
    expect(heading.getAttribute("aria-hidden"), "not hidden from AT").toBeNull();
    expect(title?.tagName).toBe("H1");
    expect(title?.textContent).toBe(LONG);
  });

  it("re-decides when the title changes, in both directions", async () => {
    // The observer watches the heading's SIZE, and a clipped heading is 1px whatever its text says
    // — so a title change has to re-measure explicitly or the verdict sticks at whatever the
    // previous title earned.
    const heading = mountBar(NARROW);
    setPageTitle("Git", "chat");
    await nextFrame();
    expect(heading.classList.contains("sr-only")).toBe(false);

    setPageTitle(LONG, "chat");
    await nextFrame();
    expect(heading.classList.contains("sr-only"), "a longer title stops fitting").toBe(true);

    setPageTitle("Git", "chat");
    await nextFrame();
    expect(heading.classList.contains("sr-only"), "a short title fits again").toBe(false);
  });

  it("re-decides when a subtitle lands, because it competes for the same room", async () => {
    // `setPageSubtitle` writes half the heading without touching the title, so it owns its own
    // re-measure. Both terms carry margin rather than straddling the fit boundary, which moves with
    // the font stack — 768px is where the sibling above measures it untruncated.
    const heading = mountBar("768px");
    setPageTitle(LONG, "git");
    await nextFrame();
    expect(heading.classList.contains("sr-only"), "the title alone fits at 768px").toBe(false);

    setPageSubtitle("git", "Changes and section names ".repeat(12));
    await nextFrame();
    expect(heading.classList.contains("sr-only"), "the subtitle pushes it over").toBe(true);
  });

  it("fits a changed title in the next frame, reading no width in the writer's task", async () => {
    // A tab switch writes the title inside the click, beside the strip and the cover; a
    // `scrollWidth` read there forces a layout of every write before it.
    const heading = mountBar(NARROW);
    const title = heading.querySelector<HTMLElement>(".titlebar-title");
    expect(title).not.toBeNull();
    const desc = Object.getOwnPropertyDescriptor(Element.prototype, "scrollWidth");
    let reads = 0;
    Object.defineProperty(title, "scrollWidth", {
      configurable: true,
      get(this: Element): number {
        reads += 1;
        return desc?.get?.call(this) as number;
      },
    });
    onTestFinished(() => {
      Reflect.deleteProperty(title as HTMLElement, "scrollWidth");
    });

    setPageTitle(LONG, "chat");
    expect(reads, "no scrollWidth read in the task that wrote the title").toBe(0);

    await new Promise<void>((resolve) => {
      requestAnimationFrame(() => {
        requestAnimationFrame(() => {
          resolve();
        });
      });
    });
    expect(heading.classList.contains("sr-only"), "clipped once the frame ran").toBe(true);
  });

  it("writes a title for a caller with no bar mounted", () => {
    // The fit is a refinement over a laid-out bar, so no bar is not an error — unlike the WRITE,
    // which must fail loudly if its target is missing.
    document.body.innerHTML = `<h1 id="titlebar-title"></h1><span id="titlebar-subtitle"></span>`;
    setPageTitle("Git", "git");
    expect(document.getElementById("titlebar-title")?.textContent).toBe("Git");
    clearPageTitle();
    expect(document.getElementById("titlebar-title")?.textContent).toBe("");
    document.body.innerHTML = "";
  });

  it("fails loudly when the composition root wires a bar that is not there", () => {
    // The other half of that asymmetry. Boot is the one moment the bar's absence is a defect rather
    // than a caller's business.
    document.body.innerHTML = "";
    expect(() => {
      initPageTitleFit();
    }).toThrow(/titlebar-heading/);
  });
});
