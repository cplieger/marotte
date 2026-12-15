// The worker's push handler over a fake worker scope and a fake tray. A push waits out a settle
// window for the rest of its batch. A batch with no late push pops each under its subject's tag, or
// goes to the focused window alone; a batch holding a late push (sent over two minutes ago, by its
// pushed_at, as a closed browser drains the pushes its push service stored) folds whole into one
// silent summary, and so does the drain's next page, which opens just after. Every push shows a
// notification, the userVisibleOnly contract.

import { describe, it, expect, vi, beforeAll, beforeEach, afterEach } from "vitest";

interface FakeClient {
  readonly url: string;
  readonly focused: boolean;
  readonly posted: unknown[];
  focus: () => Promise<FakeClient>;
  postMessage: (m: unknown) => void;
}

function client(url: string, focused: boolean): FakeClient {
  const c: FakeClient = {
    url,
    focused,
    posted: [],
    focus: async () => c,
    postMessage: (m) => {
      c.posted.push(m);
    },
  };
  return c;
}

interface TrayEntry {
  readonly title: string;
  readonly tag: string;
  readonly body: string;
  readonly silent: boolean;
  readonly data: unknown;
  close: () => void;
}

/** The OS tray: one entry per tag, a same-tag show replacing it, `data` stored as a copy the way
 *  the browser serializes it. It outlives a worker restart, as the real one does. */
const tray = new Map<string, TrayEntry>();
const showNotification = vi.fn(
  async (title: string, options: NotificationOptions = {}): Promise<void> => {
    const tag = options.tag ?? "";
    tray.set(tag, {
      title,
      tag,
      body: options.body ?? "",
      silent: options.silent === true,
      data: structuredClone(options.data) as unknown,
      close: () => {
        tray.delete(tag);
      },
    });
  },
);

const handlers = new Map<string, (event: unknown) => void>();
let windows: FakeClient[] = [];
const openWindow = vi.fn(async (_url: string): Promise<null> => null);

const scope = {
  addEventListener: (type: string, fn: (event: unknown) => void) => {
    handlers.set(type, fn);
  },
  clients: {
    matchAll: async () => windows,
    openWindow,
    claim: async () => undefined,
  },
  registration: {
    showNotification,
    getNotifications: async (filter?: GetNotificationOptions): Promise<TrayEntry[]> =>
      [...tray.values()].filter((n) => filter?.tag === undefined || n.tag === filter.tag),
    pushManager: {},
  },
};

let boots = 0;
/** Load the worker again: a browser stops an idle worker and starts it for the next event, so
 *  nothing but the tray carries over. */
async function startWorker(): Promise<void> {
  boots++;
  vi.stubGlobal("self", scope);
  await import(/* @vite-ignore */ `./sw.ts?boot=${String(boots)}`);
}

beforeAll(startWorker);

const NOW = 1_800_000_000_000;
const MINUTE = 60_000;
/** sw.ts `SETTLE_MS`. */
const SETTLE_MS = 2_000;
/** sw.ts `NEXT_PAGE_MS`. */
const NEXT_PAGE_MS = 2_000;

beforeEach(() => {
  tray.clear();
  windows = [];
  showNotification.mockClear();
  openWindow.mockClear();
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  vi.spyOn(Date, "now").mockReturnValue(NOW);
});

afterEach(() => {
  // Ends a drain a test left open, which would otherwise make the next test's batches late.
  vi.runAllTimers();
  vi.useRealTimers();
});

/** Hand the event to its handler; the promise settles once every `waitUntil` promise has. */
function deliver(type: string, event: Record<string, unknown>): Promise<unknown> {
  const waits: Promise<unknown>[] = [];
  handlers.get(type)?.({
    ...event,
    waitUntil: (p: Promise<unknown>) => {
      waits.push(p);
    },
  });
  return Promise.all(waits);
}

async function dispatch(type: string, event: Record<string, unknown>): Promise<void> {
  const done = deliver(type, event);
  await vi.advanceTimersByTimeAsync(SETTLE_MS);
  await done;
}

function pushEvent(data: Record<string, unknown>): Record<string, unknown> {
  return { data: { json: () => data, text: () => JSON.stringify(data) } };
}

/** One push and its settle window: a batch of one. */
async function push(data: Record<string, unknown>): Promise<void> {
  await dispatch("push", pushEvent(data));
}

/** Several pushes landing at once, as a push service drains its queue; settles once each has. */
function arrive(...batch: Record<string, unknown>[]): Promise<unknown> {
  return Promise.all(batch.map((data) => deliver("push", pushEvent(data))));
}

function notice(over: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    id: "n-1",
    kind: "agent_finished",
    chat_id: "c1",
    title: "Fix login",
    body: "Response complete",
    raised_at: NOW,
    pushed_at: NOW,
    ...over,
  };
}

describe("a fresh push while a window is focused", () => {
  it("posts the arrival, with its id and raise time, to the focused window only", async () => {
    const focused = client("https://m.example/chat/c1", true);
    const other = client("https://m.example/chat/c2", false);
    windows = [other, focused];
    await push(notice({ raised_at: NOW - MINUTE }));
    expect(other.posted).toEqual([]);
    expect(focused.posted).toEqual([
      {
        type: "push",
        reason: "arrived",
        id: "n-1",
        chatId: "c1",
        subject: "",
        kind: "agent_finished",
        title: "Fix login",
        body: "Response complete",
        late: false,
      },
    ]);
  });

  it("still shows a notification, silent and closed at once, so the page's own is the only pop", async () => {
    windows = [client("https://m.example/chat/c1", true)];
    await push(notice());
    expect(showNotification).toHaveBeenCalledTimes(1);
    expect(showNotification.mock.calls[0]?.[1]).toMatchObject({ silent: true });
    expect(showNotification.mock.calls[0]?.[1]?.tag).not.toBe("marotte:c1");
    expect([...tray.keys()]).toEqual([]);
  });
});

describe("a fresh push with no window focused", () => {
  it("pops under its subject's tag with the PNG app icon and the alpha-only badge logo.test.ts pins", async () => {
    windows = [client("https://m.example/chat/c2", false)];
    await push(notice({ raised_at: NOW - 2 * MINUTE, pushed_at: NOW - 2 * MINUTE }));
    expect(showNotification).toHaveBeenCalledWith(
      "Fix login",
      expect.objectContaining({
        icon: "/icon-192.png",
        badge: "/badge-96.png",
        tag: "marotte:c1",
        renotify: true,
      }),
    );
    expect(tray.get("marotte:c1")?.silent).toBe(false);
  });

  it("counts a push sent ahead of this device's clock as fresh", async () => {
    await push(notice({ raised_at: NOW + 10 * MINUTE, pushed_at: NOW + 10 * MINUTE }));
    expect([...tray.keys()]).toEqual(["marotte:c1"]);
  });

  it("pops a push raised long ago that the server sent just now, as it sends a notice it held", async () => {
    await push(notice({ raised_at: NOW - 30 * MINUTE, pushed_at: NOW - 1000 }));
    expect([...tray.keys()]).toEqual(["marotte:c1"]);
    expect(tray.get("marotte:c1")?.silent).toBe(false);
  });

  it("counts a push with no send time as late", async () => {
    const { pushed_at: _, ...bare } = notice();
    await push(bare);
    expect([...tray.keys()]).toEqual(["marotte:away"]);
  });
});

describe("a late push with no window focused", () => {
  it("closes its subject's banner and shows one silent summary instead", async () => {
    await push(notice());
    expect([...tray.keys()]).toEqual(["marotte:c1"]);
    await push(
      notice({ id: "n-2", raised_at: NOW - 2 * MINUTE - 1, pushed_at: NOW - 2 * MINUTE - 1 }),
    );
    expect([...tray.keys()]).toEqual(["marotte:away"]);
    expect(tray.get("marotte:away")).toMatchObject({
      silent: true,
      body: "1 update while you were away · Fix login",
    });
  });

  it("counts every late push in the one summary and names the newest", async () => {
    await push(
      notice({
        chat_id: "c1",
        title: "Fix login",
        raised_at: NOW - 60 * MINUTE,
        pushed_at: NOW - 60 * MINUTE,
      }),
    );
    await push(
      notice({
        chat_id: "c2",
        title: "Ship docs",
        raised_at: NOW - 30 * MINUTE,
        pushed_at: NOW - 30 * MINUTE,
      }),
    );
    await push(
      notice({
        chat_id: "",
        subject: "run:wf_1",
        title: "Nightly run",
        raised_at: NOW - 5 * MINUTE,
        pushed_at: NOW - 5 * MINUTE,
      }),
    );
    expect([...tray.keys()]).toEqual(["marotte:away"]);
    expect(tray.get("marotte:away")?.body).toBe("3 updates while you were away · Nightly run");
    expect(showNotification).toHaveBeenCalledTimes(3);
  });

  it("keeps counting when the drain lands as concurrent events", async () => {
    await Promise.all([
      push(notice({ chat_id: "c1", raised_at: NOW - 9 * MINUTE, pushed_at: NOW - 9 * MINUTE })),
      push(notice({ chat_id: "c2", raised_at: NOW - 8 * MINUTE, pushed_at: NOW - 8 * MINUTE })),
      push(notice({ chat_id: "c3", raised_at: NOW - 7 * MINUTE, pushed_at: NOW - 7 * MINUTE })),
    ]);
    expect(tray.get("marotte:away")?.body).toMatch(/^3 updates while you were away/);
  });

  it("keeps the count across a worker restart, read back from the summary itself", async () => {
    await push(notice({ chat_id: "c1", raised_at: NOW - 9 * MINUTE, pushed_at: NOW - 9 * MINUTE }));
    await push(notice({ chat_id: "c2", raised_at: NOW - 8 * MINUTE, pushed_at: NOW - 8 * MINUTE }));
    await startWorker();
    await push(
      notice({
        chat_id: "c3",
        title: "Last one",
        raised_at: NOW - 7 * MINUTE,
        pushed_at: NOW - 7 * MINUTE,
      }),
    );
    expect(tray.get("marotte:away")?.body).toBe("3 updates while you were away · Last one");
  });

  it("starts over once the summary was dismissed", async () => {
    await push(notice({ raised_at: NOW - 9 * MINUTE, pushed_at: NOW - 9 * MINUTE }));
    tray.get("marotte:away")?.close();
    await push(notice({ raised_at: NOW - 8 * MINUTE, pushed_at: NOW - 8 * MINUTE }));
    expect(tray.get("marotte:away")?.body).toBe("1 update while you were away · Fix login");
  });

  it("opens the app on a click on the summary", async () => {
    await push(notice({ raised_at: NOW - 9 * MINUTE, pushed_at: NOW - 9 * MINUTE }));
    const summary = tray.get("marotte:away");
    expect(summary).toBeDefined();
    await dispatch("notificationclick", { notification: summary });
    expect(openWindow).toHaveBeenCalledWith("/");
    expect([...tray.keys()]).toEqual([]);
  });
});

describe("a batch of pushes landing together", () => {
  const late = notice({
    id: "n-late",
    chat_id: "c1",
    title: "Fix login",
    raised_at: NOW - 6 * MINUTE,
    pushed_at: NOW - 6 * MINUTE,
  });
  const fresh = notice({
    id: "n-fresh",
    chat_id: "",
    subject: "run:wf_1",
    kind: "run_outcome",
    title: "Nightly run",
    raised_at: NOW - MINUTE,
    pushed_at: NOW - MINUTE,
  });

  for (const [order, batch] of [
    ["late first", [late, fresh]],
    ["fresh first", [fresh, late]],
  ] as const) {
    it(`folds a fresh push into the summary when a late one shares its batch: ${order}`, async () => {
      const done = arrive(...batch);
      await vi.advanceTimersByTimeAsync(SETTLE_MS);
      await done;
      expect([...tray.keys()]).toEqual(["marotte:away"]);
      expect(tray.get("marotte:away")).toMatchObject({
        silent: true,
        body: "2 updates while you were away · Nightly run",
      });
      expect(showNotification).toHaveBeenCalledTimes(2);
    });
  }

  it("shows a lone fresh push on its own once the settle window closes", async () => {
    const done = arrive(notice());
    await vi.advanceTimersByTimeAsync(SETTLE_MS - 1);
    expect(showNotification).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    await done;
    expect([...tray.keys()]).toEqual(["marotte:c1"]);
    expect(tray.get("marotte:c1")?.silent).toBe(false);
  });

  it("shows each push of a batch with no late push, once the settle window closes", async () => {
    const done = arrive(
      notice({ chat_id: "c1" }),
      notice({ chat_id: "c2", pushed_at: NOW - MINUTE }),
      notice({ chat_id: "c3", pushed_at: NOW - 2 * MINUTE }),
    );
    await vi.advanceTimersByTimeAsync(SETTLE_MS - 1);
    expect(showNotification).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    await done;
    expect([...tray.keys()].sort()).toEqual(["marotte:c1", "marotte:c2", "marotte:c3"]);
  });

  it("folds a permission request in a late batch and counts it as asking for an answer", async () => {
    const ask = notice({
      id: "n-ask",
      chat_id: "c2",
      kind: "permission",
      title: "Ship docs",
      raised_at: NOW - 30_000,
      pushed_at: NOW - 30_000,
    });
    const done = arrive(late, ask);
    await vi.advanceTimersByTimeAsync(SETTLE_MS);
    await done;
    expect([...tray.keys()]).toEqual(["marotte:away"]);
    expect(tray.get("marotte:away")?.body).toBe(
      "2 updates while you were away, 1 asked for an answer · Ship docs",
    );
  });

  it("adds each folded permission request to the summary's count of asks", async () => {
    const ask = (chat: string, title: string, at: number) =>
      notice({
        id: `n-${chat}`,
        chat_id: chat,
        kind: "permission",
        title,
        raised_at: at,
        pushed_at: at,
      });
    const done = arrive(
      late,
      ask("c2", "Ship docs", NOW - 40_000),
      ask("c3", "Tag release", NOW - 30_000),
    );
    await vi.advanceTimersByTimeAsync(SETTLE_MS);
    await done;
    expect([...tray.keys()]).toEqual(["marotte:away"]);
    expect(tray.get("marotte:away")?.body).toBe(
      "3 updates while you were away, 2 asked for an answer · Tag release",
    );
  });

  it("tells a focused page every push of a late batch is late, the fresh one included", async () => {
    const focused = client("https://m.example/chat/c2", true);
    windows = [focused];
    const done = arrive(late, fresh);
    await vi.advanceTimersByTimeAsync(SETTLE_MS);
    await done;
    expect(focused.posted).toMatchObject([
      { reason: "arrived", id: "n-late", late: true },
      { reason: "arrived", id: "n-fresh", late: true },
    ]);
    expect([...tray.keys()]).toEqual([]);
  });

  /** One autopush page: its pushes land together and it settles once each push's waitUntil has,
   *  which is when Firefox acks them and autopush sends the next page. */
  async function page(...pushes: Record<string, unknown>[]): Promise<void> {
    const done = arrive(...pushes);
    await vi.advanceTimersByTimeAsync(SETTLE_MS);
    await done;
  }

  it("folds every later page of a late drain, a lone fresh push included", async () => {
    await page(late);
    await page(fresh);
    await page(notice({ id: "n-3", chat_id: "c3", title: "Tag release" }));
    expect([...tray.keys()]).toEqual(["marotte:away"]);
    expect(tray.get("marotte:away")?.body).toBe("3 updates while you were away · Tag release");
  });

  // Firefox on Linux posts a same-tag show as a new OS notification, so every post of the summary
  // pops a banner; autopush drains in pages of up to 11.
  it("posts the summary once for a page of late pushes, and not again for the drain's next page", async () => {
    const lates = (from: number): Record<string, unknown>[] =>
      Array.from({ length: 11 }, (_, i) =>
        notice({
          id: `n-${String(from + i)}`,
          chat_id: `c${String(from + i)}`,
          raised_at: NOW - 30 * MINUTE + from + i,
          pushed_at: NOW - 30 * MINUTE + from + i,
        }),
      );
    await page(...lates(0));
    await page(...lates(11));
    const posts = showNotification.mock.calls.filter(([, o]) => o?.tag === "marotte:away");
    expect(posts).toHaveLength(1);
  });

  it("judges a batch on its own once a late drain's next page is overdue", async () => {
    await page(late);
    await vi.advanceTimersByTimeAsync(NEXT_PAGE_MS);
    await page(fresh);
    expect([...tray.keys()].sort()).toEqual(["marotte:away", "marotte:run:wf_1"]);
    expect(tray.get("marotte:away")?.body).toBe("1 update while you were away · Fix login");
  });

  it("opens no drain after a batch with no late push", async () => {
    await page(notice({ chat_id: "c1" }));
    await page(fresh);
    expect([...tray.keys()].sort()).toEqual(["marotte:c1", "marotte:run:wf_1"]);
  });
});

describe("a late push while a window is focused", () => {
  it("tells the page it is late, closes the subject's banner and pops nothing", async () => {
    await push(notice());
    const focused = client("https://m.example/chat/c2", true);
    windows = [focused];
    await push(notice({ id: "n-2", raised_at: NOW - 3 * MINUTE, pushed_at: NOW - 3 * MINUTE }));
    expect(focused.posted).toMatchObject([{ reason: "arrived", id: "n-2", late: true }]);
    expect(showNotification).toHaveBeenCalledTimes(2);
    expect(showNotification.mock.calls[1]?.[1]).toMatchObject({ silent: true });
    expect([...tray.keys()]).toEqual([]);
  });
});

describe("every push shows a notification", () => {
  const arms: readonly [string, boolean, number | undefined][] = [
    ["fresh, focused", true, NOW],
    ["fresh, unfocused", false, NOW],
    ["late, focused", true, NOW - 10 * MINUTE],
    ["late, unfocused", false, NOW - 10 * MINUTE],
    ["ahead of the clock", false, NOW + MINUTE],
    ["no send time", true, undefined],
  ];
  for (const [arm, focused, pushedAt] of arms) {
    it(`calls showNotification once: ${arm}`, async () => {
      windows = [client("https://m.example/chat/c1", focused)];
      await push(notice({ pushed_at: pushedAt }));
      expect(showNotification).toHaveBeenCalledTimes(1);
    });
  }

  it("calls showNotification once for a push with no payload, and pops nothing", async () => {
    await dispatch("push", { data: null });
    expect(showNotification).toHaveBeenCalledTimes(1);
    expect([...tray.keys()]).toEqual([]);
  });
});
