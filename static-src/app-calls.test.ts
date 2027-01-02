import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { makeSession } from "./__test-helpers__/model.js";
import {
  appCallRows,
  clearLiveAppCalls,
  foldAppCalls,
  forgetAppCalls,
  noteAppCallState,
  settleAppCall,
} from "./app-calls.js";
import { appendEntry, openTurn, setSessions } from "./store.js";
import type { Entry } from "./types.js";
import type { EntryAppCall } from "./wire/types.gen.js";

function appCall(seq: number, p: EntryAppCall, lane = ""): Entry {
  return {
    id: `app_call:${p.call_id ?? `${p.tool_call_id}:more:${String(seq)}`}`,
    turn: "t1",
    seq,
    kind: "app_call",
    lane,
    payload: p,
  } as unknown as Entry;
}

function filed(seq: number, call: string, extra: Partial<EntryAppCall> = {}): Entry {
  return appCall(seq, {
    tool_call_id: "tc1",
    call_id: call,
    tool: "refresh",
    decided_by: "policy",
    status: "done",
    ...extra,
  });
}

function texts(root: HTMLElement): string[] {
  return [...root.querySelectorAll("li")].map((li) => li.textContent);
}

// Seats the turn afresh with these entries at seq 1 on, so each call reads the card's whole record.
function feed(next: Entry[]): void {
  setSessions([makeSession({ id: "c1" })]);
  openTurn("c1", {
    id: "t1-open",
    turn: "t1",
    kind: "turn_open",
    seq: 0,
    ts: 1,
    payload: { source: "wire_turn_start", n: 1 },
  } as Entry);
  for (const e of next) {
    appendEntry("c1", e);
  }
}

beforeEach(() => {
  feed([]);
});

afterEach(() => {
  clearLiveAppCalls();
  setSessions([]);
});

describe("foldAppCalls", () => {
  it("keeps the card's rows in record order across lanes and sums its counters", () => {
    const fold = foldAppCalls(
      [
        filed(1, "a"),
        appCall(2, { tool_call_id: "other", call_id: "x", tool: "t", status: "done" }),
        appCall(3, { tool_call_id: "tc1", call_id: "b", tool: "t", status: "error" }, "sub"),
        appCall(4, { tool_call_id: "tc1", more: 3 }),
        appCall(5, { tool_call_id: "tc1", more: 2 }),
      ],
      "tc1",
    );
    expect(fold.rows.map((r) => r.call_id)).toEqual(["a", "b"]);
    expect(fold.more).toBe(5);
  });

  it("settles a mount's marker by its counter's end row and flags one that never settled", () => {
    const marker = appCall(1, {
      tool_call_id: "tc1",
      call_id: "tc1:more:m1",
      status: "started",
      more: 1,
    });
    expect(foldAppCalls([marker], "tc1")).toEqual({ rows: [], more: 1, uncounted: true });
    const settled = foldAppCalls(
      [marker, appCall(2, { tool_call_id: "tc1", call_id: "tc1:more:m1", more: 7 })],
      "tc1",
    );
    expect(settled).toEqual({ rows: [], more: 7, uncounted: false });
  });

  it("reads only app_call entries", () => {
    const text = { id: "x", turn: "t1", seq: 1, kind: "text", payload: { text: "tc1" } };
    expect(foldAppCalls([text as unknown as Entry], "tc1")).toEqual({
      rows: [],
      more: 0,
      uncounted: false,
    });
  });
});

describe("appCallRows", () => {
  function rows() {
    const r = appCallRows({ chatID: "c1", turn: "t1", toolCallID: "tc1" });
    document.body.append(r.root);
    return r;
  }

  it("is hidden with no calls", () => {
    const r = rows();
    expect(r.root.hidden).toBe(true);
    r.dispose();
  });

  it("labels each filed call and says the model did not see it", () => {
    const r = rows();
    feed([
      filed(1, "a"),
      filed(2, "b", { status: "denied", decided_by: "user" }),
      filed(3, "c", { status: "denied", decided_by: "bot-floor" }),
      filed(4, "d", { status: "denied" }),
      filed(5, "e", { status: "error" }),
      filed(6, "f", { status: "cancelled" }),
      filed(7, "g", { status: "refused" }),
      filed(8, "h", { status: "error", result_bytes: 9437184, limit_bytes: 8388608 }),
    ]);
    expect(r.root.hidden).toBe(false);
    expect(texts(r.root)).toEqual([
      "refreshdone",
      "refreshdenied by you",
      "refreshdenied: no one can answer in this chat",
      "refreshdenied by policy",
      "refreshfailed",
      "refreshcancelled",
      "refreshrefused by the engine",
      "refreshfailed: the result of 9.0 MB is over the limit of 8.0 MB",
    ]);
    for (const li of r.root.querySelectorAll("li")) {
      expect(li.title).toBe("Ran from the app; the model did not see it");
    }
    r.dispose();
  });

  it("counts the calls past the bound", () => {
    const r = rows();
    feed([appCall(1, { tool_call_id: "tc1", more: 1 })]);
    expect(texts(r.root)).toEqual(["1 more app call"]);
    feed([
      appCall(1, { tool_call_id: "tc1", more: 1 }),
      appCall(2, { tool_call_id: "tc1", more: 4 }),
    ]);
    expect(texts(r.root)).toEqual(["5 more app calls"]);
    r.dispose();
  });

  it("says a count was never filed for calls past the bound that ran", () => {
    const r = rows();
    feed([
      appCall(1, { tool_call_id: "tc1", call_id: "tc1:more:m1", status: "started", more: 1 }),
      appCall(2, { tool_call_id: "tc1", call_id: "tc1:more:m2", more: 3 }),
    ]);
    expect(texts(r.root)).toEqual(["at least 4 more app calls; the count was not recorded"]);
    r.dispose();
  });

  it("shows a live call until its entry is filed", () => {
    const r = rows();
    noteAppCallState("c1", {
      turn: "t1",
      tool_call_id: "tc1",
      call_id: "a",
      tool: "refresh",
      status: "asking",
    });
    expect(texts(r.root)).toEqual(["refreshwaiting for your answer"]);
    noteAppCallState("c1", {
      turn: "t1",
      tool_call_id: "tc1",
      call_id: "a",
      tool: "refresh",
      status: "running",
    });
    expect(texts(r.root)).toEqual(["refreshrunning"]);
    feed([filed(1, "a")]);
    expect(texts(r.root)).toEqual(["refreshdone"]);
    r.dispose();
  });

  it("drops a live row when its entry settles, a terminal frame arrives or the chat goes", () => {
    const r = rows();
    const live = { turn: "t1", tool_call_id: "tc1", tool: "refresh", status: "running" } as const;
    noteAppCallState("c1", { ...live, call_id: "a" });
    noteAppCallState("c1", { ...live, call_id: "b" });
    noteAppCallState("c1", { ...live, call_id: "c" });
    settleAppCall("c1", filed(1, "a"));
    noteAppCallState("c1", { ...live, call_id: "b", status: "done" });
    expect(texts(r.root)).toEqual(["refreshrunning"]);
    forgetAppCalls("c1");
    expect(r.root.hidden).toBe(true);
    r.dispose();
  });

  it("drops every live row on a transport gap", () => {
    const r = rows();
    noteAppCallState("c1", {
      turn: "t1",
      tool_call_id: "tc1",
      call_id: "a",
      tool: "refresh",
      status: "running",
    });
    clearLiveAppCalls();
    expect(r.root.hidden).toBe(true);
    r.dispose();
  });

  it("keeps a card that outlived a transport gap on the live state that follows it", () => {
    const r = rows();
    clearLiveAppCalls();
    noteAppCallState("c1", {
      turn: "t1",
      tool_call_id: "tc1",
      call_id: "a",
      tool: "refresh",
      status: "asking",
    });
    expect(texts(r.root)).toEqual(["refreshwaiting for your answer"]);
    r.dispose();
  });

  it("folds a started row and its end row into one call", () => {
    const r = rows();
    const started = filed(1, "a", { status: "started" });
    const ended = { ...filed(2, "a"), id: "app_call:a:end" } as Entry;
    feed([started]);
    expect(texts(r.root)).toEqual(["refreshno outcome recorded"]);
    feed([started, ended]);
    expect(texts(r.root)).toEqual(["refreshdone"]);
    r.dispose();
  });

  it("shows a started call as running while its live state says so", () => {
    const r = rows();
    noteAppCallState("c1", {
      turn: "t1",
      tool_call_id: "tc1",
      call_id: "a",
      tool: "refresh",
      status: "running",
    });
    const started = filed(1, "a", { status: "started" });
    settleAppCall("c1", started);
    feed([started]);
    expect(texts(r.root)).toEqual(["refreshrunning"]);
    r.dispose();
  });

  it("says when a cancelled call's outcome is unknown", () => {
    const r = rows();
    feed([filed(1, "a", { status: "unknown" })]);
    expect(texts(r.root)).toEqual(["refreshcancelled, outcome unknown"]);
    r.dispose();
  });

  it("ignores another card's live state", () => {
    const r = rows();
    noteAppCallState("c1", {
      turn: "t1",
      tool_call_id: "tc2",
      call_id: "a",
      tool: "refresh",
      status: "running",
    });
    noteAppCallState("c2", {
      turn: "t1",
      tool_call_id: "tc1",
      call_id: "b",
      tool: "refresh",
      status: "running",
    });
    expect(r.root.hidden).toBe(true);
    r.dispose();
  });

  it("stops redrawing once disposed", () => {
    const r = rows();
    r.dispose();
    feed([filed(1, "a")]);
    expect(r.root.hidden).toBe(true);
  });
});
