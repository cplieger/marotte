// The applier's ref and its third input: two refs of one kind hold two mirrors that a reconcile
// reads again each, and a `since` answer (rows changed, keys removed, the version) applies under
// the same version order as a frame and a whole read.
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { BUS_RECONCILE, emitBus } from "../bus.js";
import { versionMap, _resetForTest as resetVersions } from "../subject-versions.js";
import type { SubjectStamp } from "../wire/types.gen.js";
import { EPOCH_A, EPOCH_B } from "../__test-helpers__/sse-fetch.js";
import { until } from "../__test-helpers__/until.js";
import {
  createMirror,
  installMirrors,
  isMirrorSubject,
  type Mirror,
  type MirrorChange,
  type MirrorSince,
} from "./mirror.js";

interface Row {
  readonly rv: string;
  readonly name: string;
}

let uninstall: () => void = () => undefined;
let kinds = 0;

function stamp(kind: string, ref: string, version: string, epoch?: string): SubjectStamp {
  return epoch === undefined ? { kind, ref, version } : { kind, ref, version, epoch };
}

/** A mirror of `kind` at `ref` whose whole reads count into `reads` and answer `rows` at
 *  `version`. */
function counted(
  kind: string,
  ref: string,
  reads: string[],
  answer: () => { rows: [string, Row][]; version: string },
  changes: MirrorChange<string, Row>[] = [],
): Mirror<string, Row> {
  return createMirror<string, Row>({
    kind,
    ref,
    fetch: () => {
      reads.push(ref);
      const a = answer();
      return Promise.resolve({ rows: new Map(a.rows), stamp: stamp(kind, ref, a.version) });
    },
    onChange: (c) => changes.push(...c),
  });
}

function nextKind(): string {
  kinds++;
  return `since_case_${String(kinds)}`;
}

function reconcile(): void {
  emitBus(BUS_RECONCILE, { cause: "full:hello", signal: new AbortController().signal });
}

function since(
  kind: string,
  ref: string,
  version: string,
  rows: [string, Row][],
  removed: string[],
  whole = false,
  epoch?: string,
): MirrorSince<string, Row> {
  return { rows: new Map(rows), removed, whole, stamp: stamp(kind, ref, version, epoch) };
}

beforeEach(() => {
  resetVersions();
  uninstall = installMirrors();
});

afterEach(() => {
  uninstall();
});

describe("a mirror per kind and ref", () => {
  it("two refs of one kind hold two mirrors, and a reconcile reads both again", async () => {
    const kind = nextKind();
    const reads: string[] = [];
    const a = counted(kind, "a", reads, () => ({
      rows: [["x", { rv: "1", name: "a" }]],
      version: "1",
    }));
    const b = counted(kind, "b", reads, () => ({
      rows: [["x", { rv: "1", name: "b" }]],
      version: "1",
    }));
    await a.refetch();
    await b.refetch();
    expect(a.get("x")?.name).toBe("a");
    expect(b.get("x")?.name).toBe("b");
    expect(isMirrorSubject(kind, "a")).toBe(true);
    expect(isMirrorSubject(kind, "b")).toBe(true);
    expect(isMirrorSubject(kind, "c")).toBe(false);

    reads.length = 0;
    reconcile();
    await until(() => reads.length === 2, "both refs read again");
    expect([...reads].sort()).toEqual(["a", "b"]);
  });

  it("a frame stamped with another ref of the kind moves neither mirror", async () => {
    const kind = nextKind();
    const reads: string[] = [];
    const a = counted(kind, "a", reads, () => ({ rows: [], version: "1" }));
    const b = counted(kind, "b", reads, () => ({ rows: [], version: "1" }));
    await a.refetch();
    await b.refetch();
    expect(a.applyFrame("x", { rv: "2", name: "for b" }, stamp(kind, "b", "2"))).toBeUndefined();
    expect(a.get("x"), "a frame for ref b is not a's").toBeUndefined();
    expect(b.applyFrame("x", { rv: "2", name: "for b" }, stamp(kind, "b", "2"))?.next?.name).toBe(
      "for b",
    );
  });

  it("an event at or below the version a ref holds is ignored, and another ref's is not", async () => {
    const kind = nextKind();
    const reads: string[] = [];
    const a = counted(kind, "a", reads, () => ({
      rows: [["x", { rv: "5", name: "held" }]],
      version: "5",
    }));
    const b = counted(kind, "b", reads, () => ({ rows: [], version: "1" }));
    await a.refetch();
    await b.refetch();
    expect(a.applyFrame("x", { rv: "5", name: "same" }, stamp(kind, "a", "5"))).toBeUndefined();
    expect(a.applyFrame("x", { rv: "4", name: "older" }, stamp(kind, "a", "4"))).toBeUndefined();
    expect(a.get("x")?.name).toBe("held");
    expect(b.applyFrame("x", { rv: "2", name: "b's" }, stamp(kind, "b", "2"))?.next?.name).toBe(
      "b's",
    );
  });

  it("a released ref leaves the registry, so a reconcile reads only the refs still held", async () => {
    const kind = nextKind();
    const reads: string[] = [];
    const a = counted(kind, "a", reads, () => ({ rows: [], version: "1" }));
    counted(kind, "b", reads, () => ({ rows: [], version: "1" }));
    a.release();
    expect(isMirrorSubject(kind, "a")).toBe(false);
    reads.length = 0;
    reconcile();
    await until(() => reads.length === 1, "the held ref read again");
    expect(reads).toEqual(["b"]);
  });
});

describe("a since answer, the applier's third input", () => {
  async function heldAt3(
    kind: string,
    changes: MirrorChange<string, Row>[],
  ): Promise<Mirror<string, Row>> {
    const m = counted(
      kind,
      "r",
      [],
      () => ({
        rows: [
          ["a", { rv: "1", name: "a" }],
          ["b", { rv: "3", name: "b" }],
        ],
        version: "3",
      }),
      changes,
    );
    await m.refetch();
    changes.length = 0;
    return m;
  }

  it("upserts the rows changed and drops the keys removed, at the answer's version", async () => {
    const kind = nextKind();
    const changes: MirrorChange<string, Row>[] = [];
    const m = await heldAt3(kind, changes);
    const applied = m.applySince(
      since(
        kind,
        "r",
        "5",
        [
          ["b", { rv: "4", name: "b2" }],
          ["c", { rv: "5", name: "c" }],
        ],
        ["a"],
      ),
    );
    expect(applied).toBe(true);
    expect(m.entries().map(([k, v]) => [k, v.name])).toEqual([
      ["b", "b2"],
      ["c", "c"],
    ]);
    expect(changes.map((c) => c.key).sort()).toEqual(["a", "b", "c"]);
    expect(m.version()).toBe("5");
    expect(
      m.applyFrame("c", { rv: "5", name: "again" }, stamp(kind, "r", "5")),
      "a frame the answer reflects",
    ).toBeUndefined();
    expect(
      m.applyFrame("b", { rv: "4", name: "old" }, stamp(kind, "r", "4")),
      "an older frame",
    ).toBeUndefined();
    expect(m.applyFrame("b", { rv: "6", name: "b3" }, stamp(kind, "r", "6"))?.next?.name).toBe(
      "b3",
    );
  });

  it("an answer at or below the held version applies nothing", async () => {
    const kind = nextKind();
    const changes: MirrorChange<string, Row>[] = [];
    const m = await heldAt3(kind, changes);
    expect(m.applySince(since(kind, "r", "2", [["a", { rv: "2", name: "late" }]], ["b"]))).toBe(
      false,
    );
    expect(m.get("a")?.name).toBe("a");
    expect(m.get("b")?.name).toBe("b");
    expect(changes).toEqual([]);
  });

  it("whole: true replaces the rows as a whole read does", async () => {
    const kind = nextKind();
    const changes: MirrorChange<string, Row>[] = [];
    const m = await heldAt3(kind, changes);
    expect(m.applySince(since(kind, "r", "9", [["c", { rv: "9", name: "c" }]], [], true))).toBe(
      true,
    );
    expect(m.entries().map(([k]) => k)).toEqual(["c"]);
    expect(m.version()).toBe("9");
  });

  it("an answer from another server process is refused", async () => {
    const kind = nextKind();
    versionMap().bind(EPOCH_A);
    const changes: MirrorChange<string, Row>[] = [];
    const m = await heldAt3(kind, changes);
    expect(
      m.applySince(since(kind, "r", "7", [["z", { rv: "7", name: "z" }]], ["a"], false, EPOCH_B)),
    ).toBe(false);
    expect(m.get("z")).toBeUndefined();
    expect(m.get("a")?.name).toBe("a");
  });

  it("a row whose rv did not move is the same row, so it reports no change", async () => {
    const kind = nextKind();
    const changes: MirrorChange<string, Row>[] = [];
    const m = await heldAt3(kind, changes);
    const before = m.get("b");
    expect(m.applySince(since(kind, "r", "5", [["b", { rv: "3", name: "b" }]], []))).toBe(true);
    expect(changes, "an upsert at the held rv is no change").toEqual([]);
    expect(m.get("b")).toBe(before);
  });

  it("after a restart, a read that reuses a row's rv with a new value applies it", async () => {
    const kind = nextKind();
    versionMap().bind(EPOCH_A);
    let name = "b";
    const reads: string[] = [];
    const m = counted(kind, "r", reads, () => ({ rows: [["b", { rv: "3", name }]], version: "3" }));
    await m.refetch();
    versionMap().bind(EPOCH_B);
    name = "b after the restart";
    reconcile();
    await until(() => m.version() === "3" && reads.length === 2, "the reconcile's read");
    expect(m.get("b")?.name).toBe("b after the restart");
  });

  it("after a restart first seen in a frame, a frame that reuses a row's rv applies", async () => {
    const kind = nextKind();
    versionMap().bind(EPOCH_A);
    const m = await heldAt3(kind, []);
    versionMap().bind(EPOCH_B);
    const change = m.applyFrame("b", { rv: "3", name: "b2" }, stamp(kind, "r", "3"));
    expect(change?.next?.name).toBe("b2");
    expect(m.get("b")?.name).toBe("b2");
  });

  it("readSince asks past the held version and applies the answer", async () => {
    const kind = nextKind();
    const asked: string[] = [];
    const m = createMirror<string, Row>({
      kind,
      ref: "r",
      fetch: () =>
        Promise.resolve({
          rows: new Map([["a", { rv: "2", name: "a" }]]),
          stamp: stamp(kind, "r", "2"),
        }),
      fetchSince: (version) => {
        asked.push(version);
        return Promise.resolve(since(kind, "r", "4", [["b", { rv: "4", name: "b" }]], ["a"]));
      },
    });
    await m.refetch();
    await m.readSince();
    expect(asked).toEqual(["2"]);
    expect(m.entries().map(([k]) => k)).toEqual(["b"]);
    expect(m.version()).toBe("4");
  });

  it("readSince asks past the whole read after a frame moved one key, and its answer applies", async () => {
    const kind = nextKind();
    const asked: string[] = [];
    const m = createMirror<string, Row>({
      kind,
      ref: "r",
      fetch: () =>
        Promise.resolve({
          rows: new Map([["a", { rv: "1", name: "a" }]]),
          stamp: stamp(kind, "r", "1"),
        }),
      fetchSince: (version) => {
        asked.push(version);
        return Promise.resolve(
          since(
            kind,
            "r",
            "3",
            [
              ["b", { rv: "2", name: "b" }],
              ["c", { rv: "3", name: "c" }],
            ],
            [],
          ),
        );
      },
    });
    await m.refetch();
    m.applyFrame("c", { rv: "3", name: "c" }, stamp(kind, "r", "3"));
    await m.readSince();
    expect(asked, "a frame past the offset does not stand for the rows minted before it").toEqual([
      "1",
    ]);
    expect(m.get("b")?.name, "the row minted before the frame's offset").toBe("b");
  });
});
