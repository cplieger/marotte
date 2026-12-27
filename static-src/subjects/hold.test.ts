// holdSubject's three catch-up paths: a first hold reads with setScope and closes the gap with one
// close-up read, a subject held again reads once after setScope resolves, and a run keeps its
// demand and shape through the same call.
import { signal } from "@cplieger/reactive";
import { ScopeError } from "@cplieger/sse";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { runStateDemanded } from "../run-store.js";
import { _resetForTest as resetVersions } from "../subject-versions.js";
import type * as Topics from "../wire/topics.gen.js";
import type { SubjectKind, SubjectStamp } from "../wire/types.gen.js";
import { until } from "../__test-helpers__/until.js";
import { defineSubject } from "./define.js";
import { heldShown, holdSubject, rescopeOwed, setTopicsPresenter } from "./hold.js";
import {
  createMirror,
  installMirrors,
  isMirrorSubject,
  type Mirror,
  type MirrorChange,
} from "./mirror.js";

// The generated table has no row kind with a topic yet, so the canned subject adds one row to it.
vi.mock("../wire/topics.gen.js", async (importOriginal) => {
  const real = await importOriginal<typeof Topics>();
  return {
    ...real,
    topicOf: (kind: string, ref: string): string => {
      if (kind === "probe") {
        return `probe:${ref}`;
      }
      if (kind === "probe_broadcast") {
        return "";
      }
      return real.topicOf(kind as Parameters<typeof real.topicOf>[0], ref);
    },
  };
});

// The canned kinds stand outside the generated union; the topicOf mock above gives them rows.
const PROBE = "probe" as string as SubjectKind;
const PROBE_BROADCAST = "probe_broadcast" as string as SubjectKind;

/** A server for the canned subject: a version counter over keyed rows, whose every read waits
 *  until the case answers it, taking its snapshot then. */
function cannedServer(kind: string, ref: string) {
  let version = 0;
  const rows = new Map<string, string>();
  const changedAt = new Map<string, number>();
  const reads: string[] = [];
  const pending: (() => void)[] = [];
  function stampAt(v: number): SubjectStamp {
    return { kind, ref, version: String(v) };
  }
  return {
    reads,
    mint(key: string, value: string): SubjectStamp {
      version++;
      rows.set(key, value);
      changedAt.set(key, version);
      return stampAt(version);
    },
    /** Answer the oldest read still out. */
    answer(): void {
      pending.shift()?.();
    },
    whole(): Promise<{ rows: ReadonlyMap<string, string>; stamp: SubjectStamp }> {
      reads.push("whole");
      return new Promise((resolve) => {
        pending.push(() => {
          resolve({ rows: new Map(rows), stamp: stampAt(version) });
        });
      });
    },
    since(after: string) {
      reads.push(`since:${after}`);
      return new Promise<{
        rows: ReadonlyMap<string, string>;
        removed: readonly string[];
        whole: boolean;
        stamp: SubjectStamp;
      }>((resolve) => {
        pending.push(() => {
          const moved = [...rows].filter(([k]) => (changedAt.get(k) ?? 0) > Number(after));
          resolve({ rows: new Map(moved), removed: [], whole: false, stamp: stampAt(version) });
        });
      });
    },
  };
}

/** The stream's scope endpoint: each ask waits until the case settles it. */
function scriptedScope() {
  const asks: (readonly string[] | null)[] = [];
  const settles: { resolve: () => void; reject: (e: unknown) => void }[] = [];
  setTopicsPresenter((topics) => {
    asks.push(topics);
    return new Promise<void>((resolve, reject) => {
      settles.push({ resolve, reject });
    });
  });
  return {
    asks,
    resolve(i: number): void {
      settles[i]?.resolve();
    },
    reject(i: number, failure: "superseded" | "link" | "stopped"): void {
      settles[i]?.reject(new ScopeError(failure));
    },
  };
}

async function flush(): Promise<void> {
  for (let i = 0; i < 20; i++) {
    await Promise.resolve();
  }
}

let uninstall: () => void = () => undefined;
const releases: (() => void)[] = [];

/** The canned subject at `ref`, defined so its first holder creates its mirror over `server`. */
function canned(ref: string) {
  const server = cannedServer(PROBE, ref);
  const changes: MirrorChange<string, string>[] = [];
  let mirror: Mirror<string, string> | undefined;
  defineSubject(PROBE, (r) => {
    const m = createMirror<string, string>({
      kind: PROBE,
      ref: r,
      fetch: () => server.whole(),
      fetchSince: (v) => server.since(v),
      onChange: (c) => changes.push(...c),
    });
    if (r === ref) {
      mirror = m;
    }
    return m;
  });
  return {
    server,
    changes,
    mirror(): Mirror<string, string> {
      if (mirror === undefined) {
        throw new Error(`no mirror for ${ref} yet`);
      }
      return mirror;
    },
  };
}

function hold(kind: SubjectKind, ref: string, holds: ReturnType<typeof signal<boolean>>): void {
  releases.push(holdSubject(kind, ref, holds));
}

beforeEach(() => {
  resetVersions();
  uninstall = installMirrors();
});

afterEach(() => {
  for (const release of releases.splice(0)) {
    release();
  }
  uninstall();
  setTopicsPresenter(() => Promise.resolve());
});

describe("a first hold", () => {
  it("starts its whole read with setScope, then one close-up read once both settle", async () => {
    const scope = scriptedScope();
    const { server, changes, mirror } = canned("p1");
    server.mint("a", "1");
    const shown = signal(true);
    hold(PROBE, "p1", shown);

    expect(scope.asks.at(-1), "the hold adds the topic").toContain("probe:p1");
    expect(server.reads, "the read is out before setScope resolves").toEqual(["whole"]);
    expect(heldShown(PROBE, "p1")).toBe(true);

    server.answer();
    // Minted after the read's snapshot and before the scope's offset: no frame carries it.
    server.mint("b", "1");
    await flush();
    expect(server.reads, "no close-up while setScope is pending").toEqual(["whole"]);

    scope.resolve(scope.asks.length - 1);
    await until(() => server.reads.length === 2, "the close-up read");
    expect(server.reads[1], "the close-up asks past the answered version").toBe("since:1");
    server.answer();
    await until(() => mirror().get("b") === "1", "the close-up's row");

    expect(mirror().applyFrame("b", "1", { kind: PROBE, ref: "p1", version: "2" })).toBeUndefined();
    expect(
      changes.filter((c) => c.key === "b"),
      "the gap's change appears exactly once",
    ).toHaveLength(1);
    await flush();
    expect(server.reads, "one close-up and no more").toHaveLength(2);
  });

  it("waits for the read when setScope resolves first", async () => {
    const scope = scriptedScope();
    const { server } = canned("p1");
    hold(PROBE, "p1", signal(true));
    scope.resolve(scope.asks.length - 1);
    await flush();
    expect(server.reads, "no close-up while the read is out").toEqual(["whole"]);
    server.answer();
    await until(() => server.reads.length === 2, "the close-up read");
    expect(server.reads[1]).toBe("since:0");
  });

  it("a broadcast subject reads once with no scope to wait for and no close-up", async () => {
    const scope = scriptedScope();
    const server = cannedServer(PROBE_BROADCAST, "");
    defineSubject(PROBE_BROADCAST, (r) =>
      createMirror<string, string>({
        kind: PROBE_BROADCAST,
        ref: r,
        fetch: () => server.whole(),
        fetchSince: (v) => server.since(v),
      }),
    );
    hold(PROBE_BROADCAST, "", signal(true));
    expect(scope.asks.flat(), "a broadcast adds no topic").not.toContain("");
    server.answer();
    await flush();
    expect(server.reads).toEqual(["whole"]);
  });
});

/** A canned subject held, read and closed up, then released while the page keeps its store. */
async function keptAfterRelease(scope: ReturnType<typeof scriptedScope>) {
  const c = canned("p1");
  c.server.mint("a", "1");
  const shown = signal(true);
  hold(PROBE, "p1", shown);
  c.server.answer();
  scope.resolve(scope.asks.length - 1);
  await until(() => c.server.reads.length === 2, "the close-up read");
  c.server.answer();
  await flush();
  shown.value = false;
  await flush();
  expect(scope.asks.at(-1), "the last holder's release drops the topic").not.toContain("probe:p1");
  expect(heldShown(PROBE, "p1")).toBe(false);
  return { ...c, shown };
}

describe("two holds on one signal", () => {
  it("releasing one keeps the subject held and its mirror", async () => {
    const scope = scriptedScope();
    canned("p1");
    const shown = signal(true);
    const first = holdSubject(PROBE, "p1", shown);
    hold(PROBE, "p1", shown);
    first();
    await flush();
    expect(heldShown(PROBE, "p1"), "the other hold still holds").toBe(true);
    expect(isMirrorSubject(PROBE, "p1"), "the mirror is kept").toBe(true);
    expect(scope.asks.at(-1), "the topic stays in scope").toContain("probe:p1");
    releases.pop()?.();
    expect(heldShown(PROBE, "p1")).toBe(false);
    expect(isMirrorSubject(PROBE, "p1"), "the last release drops the mirror").toBe(false);
  });

  it("a run released by one holder stays held by the other", () => {
    const shown = signal(true);
    const first = holdSubject("run", "wf_twice", shown, "glance");
    const second = holdSubject("run", "wf_twice", shown, "glance");
    first();
    expect(heldShown("run", "wf_twice"), "the other hold still holds").toBe(true);
    expect(runStateDemanded("wf_twice")).toBe(true);
    second();
    expect(heldShown("run", "wf_twice")).toBe(false);
    expect(runStateDemanded("wf_twice")).toBe(false);
  });
});

describe("a subject held again", () => {
  it("paints the kept store, reads nothing before setScope resolves, then one since read", async () => {
    const scope = scriptedScope();
    const { server, changes, mirror, shown } = await keptAfterRelease(scope);
    const readsBefore = server.reads.length;
    server.mint("c", "kept-away");

    shown.value = true;
    await flush();
    expect(mirror().get("a"), "the kept store paints at once").toBe("1");
    expect(scope.asks.at(-1)).toContain("probe:p1");
    expect(server.reads, "no read before setScope resolves").toHaveLength(readsBefore);

    // Published while the scope is pending, past the offset it resolves with: frame and read both carry it.
    const d = server.mint("d", "pending");
    mirror().applyFrame("d", "pending", d);
    scope.resolve(scope.asks.length - 1);
    await until(() => server.reads.length === readsBefore + 1, "the catch-up read");
    expect(server.reads.at(-1), "one read past the held version").toBe("since:1");
    server.answer();
    await until(() => mirror().get("c") === "kept-away", "the catch-up's row");
    expect(
      changes.filter((c) => c.key === "d"),
      "the pending change appears exactly once",
    ).toHaveLength(1);
    await flush();
    expect(server.reads, "no close-up after the catch-up").toHaveLength(readsBefore + 1);
  });

  it("a superseded scope waits on its replacement", async () => {
    const scope = scriptedScope();
    const { server, shown } = await keptAfterRelease(scope);
    shown.value = true;
    await flush();
    const first = scope.asks.length - 1;
    hold(PROBE, "p2", signal(true));
    const replacement = scope.asks.length - 1;
    expect(replacement).toBeGreaterThan(first);
    scope.reject(first, "superseded");
    await flush();
    expect(
      server.reads.filter((r) => r.startsWith("since:")),
      "p1 waits on the replacement",
    ).toHaveLength(1);
    // p2's mirror reads the same canned server, so p1's catch-up is the second since read.
    const sinceReads = (): string[] => server.reads.filter((r) => r.startsWith("since:"));
    scope.resolve(replacement);
    await until(() => sinceReads().length === 2, "p1's catch-up after the replacement resolved");
    expect(sinceReads().at(-1)).toBe("since:1");
  });

  it("a link failure waits for the next attach", async () => {
    const scope = scriptedScope();
    const { server, shown } = await keptAfterRelease(scope);
    const readsBefore = server.reads.length;
    shown.value = true;
    await flush();
    scope.reject(scope.asks.length - 1, "link");
    await flush();
    expect(server.reads, "nothing reads on a lost link").toHaveLength(readsBefore);
    const asksBefore = scope.asks.length;
    rescopeOwed();
    expect(scope.asks.length, "the next attach asks again").toBe(asksBefore + 1);
    expect(scope.asks.at(-1)).toContain("probe:p1");
    scope.resolve(scope.asks.length - 1);
    await until(() => server.reads.length === readsBefore + 1, "the catch-up after the re-ask");
    expect(server.reads.at(-1)).toBe("since:1");
  });
});

describe("a run", () => {
  it("holds the run's state in its shape while the signal is true", async () => {
    const shown = signal(true);
    const release = holdSubject("run", "wf_hold", shown, "glance");
    expect(runStateDemanded("wf_hold")).toBe(true);
    expect(runStateDemanded("wf_other")).toBe(false);
    expect(heldShown("run_turn", "wf_hold/t-1"), "the run's hold holds its step turns").toBe(true);
    expect(heldShown("run_turn", "wf_other/t-1")).toBe(false);
    shown.value = false;
    await flush();
    expect(runStateDemanded("wf_hold"), "a false signal holds nothing").toBe(false);
    expect(heldShown("run_turn", "wf_hold/t-1")).toBe(false);
    shown.value = true;
    await flush();
    expect(runStateDemanded("wf_hold")).toBe(true);
    release();
    expect(runStateDemanded("wf_hold"), "a released hold holds nothing").toBe(false);
    expect(heldShown("run", "wf_hold"), "a released hold is not shown").toBe(false);
  });
});
