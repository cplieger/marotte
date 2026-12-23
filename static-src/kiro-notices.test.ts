// Kiro service notices (GET /api/kiro-notices and the kiro_notices event) as app-wide banners: one dismissible
// banner per notice, its text inert, an optional https Learn more link, dismissals per device under "*". Driven
// through the real banner stack, store and bus, with the GET answered by MSW. One module instance for the file: its
// bus subscriptions are permanent, so every payload a test sends carries a newer version than the one before it.

import { afterAll, describe, it, expect, beforeEach, vi } from "vitest";
import { http, HttpResponse, type JsonBodyType } from "msw";
import { setupWorker } from "msw/browser";
import { LS_DISMISSED_BANNERS_KEY } from "./ls-keys.js";
import type { KiroNotice, KiroNoticesPayload } from "./wire/types.gen.js";

const container = document.createElement("div");
container.id = "banner-stack";
document.body.append(container);

const worker = setupWorker();
await worker.start({ quiet: true });

afterAll(async () => {
  const kept: unknown[] = [];
  kept.push(worker.stop());
  container.remove();
  await Promise.all(kept);
});

/** Answer GET /api/kiro-notices with `body` at `status`, and count the reads. */
function answer(body: JsonBodyType, status = 200): { reads: number } {
  const seen = { reads: 0 };
  worker.use(
    http.get("/api/kiro-notices", () => {
      seen.reads += 1;
      return HttpResponse.json(body, { status });
    }),
  );
  return seen;
}

const BOOT_MS = 1_760_000_000_000;
let seq = 0;

/** A payload newer than every one built before it, within one process. */
function payload(notices: KiroNotice[]): KiroNoticesPayload {
  seq += 1;
  return { notices, version: { boot_ms: BOOT_MS, seq } };
}

function notice(id: string, text: string, extra: Partial<KiroNotice> = {}): KiroNotice {
  return { id, severity: "info", text, ...extra };
}

const { dispatch, emitBus, BUS_FRAME_GAP, BUS_RECONCILE } = await import("./bus.js");

function push(p: KiroNoticesPayload): void {
  dispatch({ type: "kiro_notices", payload: p });
}

function shown(): HTMLElement[] {
  return [...container.querySelectorAll<HTMLElement>(".banner")];
}

function texts(): string[] {
  return shown().map((b) => b.querySelector(".banner-msg")?.textContent ?? "");
}

function stored(): unknown {
  return JSON.parse(localStorage.getItem(LS_DISMISSED_BANNERS_KEY) ?? "{}");
}

localStorage.clear();
answer(payload([notice("n-boot-1", "first boot notice"), notice("n-boot-2", "second")]));
const { initKiroNotices, _readForTest } = await import("./kiro-notices.js");
initKiroNotices();

describe("the boot read", () => {
  // KAS never re-pushes an unchanged list and a reconcile fires only on a lost stream, so the init read is what shows
  // a list the tab missed.
  it("shows the held notices with no event and no reconcile", async () => {
    await vi.waitFor(() => {
      expect(texts()).toEqual(["first boot notice", "second"]);
    });
  });
});

describe("Kiro notice banners", () => {
  beforeEach(() => {
    push(payload([]));
    localStorage.clear();
    worker.resetHandlers();
  });

  it("shows one banner per notice at its severity's level, critical as an error", () => {
    push(
      payload([
        notice("a", "info text"),
        notice("b", "warning text", { severity: "warning" }),
        notice("c", "critical text", { severity: "critical" }),
      ]),
    );
    expect(texts()).toEqual(["info text", "warning text", "critical text"]);
    expect(shown().map((b) => b.className)).toEqual([
      "banner banner-info",
      "banner banner-warning",
      "banner banner-error",
    ]);
  });

  it("renders the text as text, never as markup", () => {
    const hostile = `<img src=x onerror="globalThis.pwned=1"><b>bold</b>`;
    push(payload([notice("x", hostile)]));
    const msg = container.querySelector(".banner-msg");
    expect(msg?.children).toHaveLength(0);
    expect(msg?.textContent).toBe(hostile);
    expect(container.querySelector("img")).toBeNull();
  });

  it("renders a revised notice's text as text too, leaving its button and its sibling alone", () => {
    const id = `ops:"x"&<y>`;
    push(payload([notice(id, "ordinary text"), notice("sib", "sibling")]));
    const [row, sibling] = shown();
    const button = row?.querySelector(".banner-dismiss")?.outerHTML;
    const siblingHTML = sibling?.outerHTML;

    const hostile = `<img src=x onerror="globalThis.pwned=1"><a href="javascript:alert(1)">x</a>`;
    push(payload([notice(id, hostile), notice("sib", "sibling")]));
    const [revised, sameSibling] = shown();
    const msg = revised?.querySelector(".banner-msg");
    expect(revised).toBe(row);
    expect(msg?.textContent).toBe(hostile);
    expect(msg?.children).toHaveLength(0);
    expect(revised?.querySelector(".banner-dismiss")?.outerHTML).toBe(button);
    expect(container.querySelector("img")).toBeNull();
    expect(sameSibling).toBe(sibling);
    expect(sameSibling?.outerHTML).toBe(siblingHTML);
  });

  it("links Learn more to an https page in a new tab, and drops the link a notice loses", () => {
    push(payload([notice("l", "with link", { learn_more_url: "https://kiro.dev/notice" })]));
    const a = container.querySelector<HTMLAnchorElement>("a.banner-link");
    expect(a?.textContent).toBe("Learn more");
    expect(a?.getAttribute("href")).toBe("https://kiro.dev/notice");
    expect(a?.target).toBe("_blank");
    expect(a?.rel).toBe("noopener noreferrer");

    push(payload([notice("l", "no link now")]));
    expect(texts()).toEqual(["no link now"]);
    expect(container.querySelector(".banner-link")).toBeNull();
  });

  it("shows no link without a URL, and none for a URL that is not http or https", () => {
    push(
      payload([
        notice("plain", "plain"),
        notice("js", "script", { learn_more_url: "javascript:alert(1)" }),
      ]),
    );
    expect(shown()).toHaveLength(2);
    expect(container.querySelector(".banner-link")).toBeNull();
  });

  it("keeps a dismissed notice hidden on a re-push", () => {
    push(payload([notice("d", "dismiss me"), notice("k", "keep me")]));
    shown()[0]?.querySelector<HTMLButtonElement>(".banner-dismiss")?.click();
    expect(texts()).toEqual(["keep me"]);
    expect(stored()).toEqual({ "*": ["kiro_notice:d"] });

    push(payload([notice("d", "dismiss me, reworded"), notice("k", "keep me")]));
    expect(texts()).toEqual(["keep me"]);
  });

  it("drops a shown row another tab dismissed when its notice is revised, link and all", () => {
    push(payload([notice("t", "with link", { learn_more_url: "https://kiro.dev/old" })]));
    expect(container.querySelector(".banner-link")).not.toBeNull();
    // Another tab of this browser profile dismissed it.
    localStorage.setItem(LS_DISMISSED_BANNERS_KEY, JSON.stringify({ "*": ["kiro_notice:t"] }));

    push(payload([notice("t", "link withdrawn")]));
    expect(shown()).toHaveLength(0);
    expect(container.querySelector(".banner-link")).toBeNull();
  });

  it("keeps hidden a notice an earlier page load dismissed on this device", () => {
    localStorage.setItem(LS_DISMISSED_BANNERS_KEY, JSON.stringify({ "*": ["kiro_notice:d"] }));
    push(payload([notice("d", "dismissed before the reload"), notice("k", "keep me")]));
    expect(texts()).toEqual(["keep me"]);
  });

  it("forgets the dismissal of a notice a non-empty list no longer carries", () => {
    push(payload([notice("d", "dismissed"), notice("k", "kept")]));
    shown()[0]?.querySelector<HTMLButtonElement>(".banner-dismiss")?.click();
    // Another device's or an earlier list's dismissal, also gone from Kiro's list.
    localStorage.setItem(
      LS_DISMISSED_BANNERS_KEY,
      JSON.stringify({ "*": ["kiro_notice:d", "kiro_notice:old", "open_external_url"] }),
    );

    push(payload([notice("k", "kept")]));
    expect(texts()).toEqual(["kept"]);
    // Only the notices' own codes are pruned; another banner's dismissal stays.
    expect(stored()).toEqual({ "*": ["open_external_url"] });

    push(payload([notice("d", "back again"), notice("k", "kept")]));
    expect(texts().toSorted()).toEqual(["back again", "kept"]);
  });

  it("hides every notice on an empty list and forgets no dismissal", () => {
    push(payload([notice("d", "dismissed"), notice("k", "kept")]));
    shown()[0]?.querySelector<HTMLButtonElement>(".banner-dismiss")?.click();

    push(payload([]));
    expect(shown()).toHaveLength(0);
    expect(stored()).toEqual({ "*": ["kiro_notice:d"] });

    // After the next Kiro sign-in the dismissed notice stays dismissed.
    push(payload([notice("d", "dismissed"), notice("k", "kept")]));
    expect(texts()).toEqual(["kept"]);
  });

  it("removes a notice Kiro withdraws and leaves the others", () => {
    push(payload([notice("a", "one"), notice("b", "two")]));
    push(payload([notice("b", "two")]));
    expect(texts()).toEqual(["two"]);
  });

  it("ignores a list older than the one shown", () => {
    const older = payload([notice("old", "stale list")]);
    push(payload([notice("new", "current list")]));
    push(older);
    expect(texts()).toEqual(["current list"]);
  });

  it("re-reads on a reconcile, where a new process's list replaces the held one in any order", async () => {
    push(payload([notice("a", "before the restart")]));
    // A new marotte process numbers from the start again, and a stepped-back clock can stamp its boot earlier.
    answer({
      notices: [notice("r", "after the restart")],
      version: { boot_ms: BOOT_MS - 1, seq: 1 },
    } satisfies KiroNoticesPayload);
    emitBus(BUS_RECONCILE, { cause: "test", signal: new AbortController().signal });
    await vi.waitFor(() => {
      expect(texts()).toEqual(["after the restart"]);
    });
  });

  // A phone asleep past the replay window gets a same-epoch hello: a frame gap the digest finds clean, with no
  // reconcile, and the list has no digest subject.
  it("re-reads at a frame gap, so a list withdrawn meanwhile goes", async () => {
    push(payload([notice("a", "withdrawn while asleep")]));
    answer(payload([]));
    emitBus(BUS_FRAME_GAP, { at: performance.now() });
    await vi.waitFor(() => {
      expect(shown()).toHaveLength(0);
    });
  });

  it("drops a read's answer a later read superseded, even from another process", async () => {
    push(payload([notice("a", "before the restart")]));
    let release = (): void => {
      /* set below */
    };
    const held = new Promise<void>((r) => {
      release = r;
    });
    let reads = 0;
    worker.use(
      http.get("/api/kiro-notices", async () => {
        reads += 1;
        if (reads === 1) {
          // The replaced process's answer, delivered last.
          await held;
          return HttpResponse.json(payload([notice("old", "the replaced process's list")]));
        }
        // The new process, its clock stepped back.
        return HttpResponse.json({
          notices: [notice("new", "the new process's list")],
          version: { boot_ms: BOOT_MS - 2, seq: 1 },
        } satisfies KiroNoticesPayload);
      }),
    );
    const first = _readForTest();
    await vi.waitFor(() => {
      expect(reads).toBe(1);
    });
    await _readForTest();
    expect(texts()).toEqual(["the new process's list"]);
    release();
    await first;
    expect(texts()).toEqual(["the new process's list"]);
  });

  it.each([
    ["fails", { error: "boom" }, 500],
    ["answers a body that is not a notice list", { notices: [{ id: "x" }] }, 200],
  ])("changes nothing when the read %s", async (_case, body, status) => {
    push(payload([notice("a", "still here")]));
    const seen = answer(body, status);
    await _readForTest();
    expect(seen.reads).toBe(1);
    expect(texts()).toEqual(["still here"]);
  });
});
