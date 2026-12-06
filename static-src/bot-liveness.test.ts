// The Bot row's and the chat dot's liveness over the sequences that broke receipt ordering. The
// server mints `{epoch, n}`, the client keeps the highest within its epoch, and
// a frame-delivery gap leaves every chat owed until a stated handshake, a page read after the gap or a delete.

import { beforeEach, describe, expect, it } from "vitest";
import { effect } from "@cplieger/reactive";

import {
  appendEntry,
  botTurnLive,
  drawLivenessGap,
  evictChatMessages,
  forgetLiveness,
  get,
  livenessGap,
  livenessOwed,
  openTurn,
  setSessions,
  setTurnOpen,
  stateHandshake,
  stateTurnIdle,
  stateTurnOpened,
  turnLive,
} from "./store.js";
import { _resetForTest as resetLiveness } from "./turn-liveness.js";
import { makeSession } from "./__test-helpers__/model.js";
import type { BusyChat, Entry, LiveRev } from "./wire/types.gen.js";

const EPOCH = "e1";
const rev = (n: number, epoch = EPOCH): LiveRev => ({ epoch, n });
const busyRow = (chat: string, n: number, live = true): BusyChat => ({
  chat,
  live,
  live_rev: rev(n),
});

function live(id: string): boolean {
  const s = get(id);
  return s !== undefined && botTurnLive(s);
}

function dot(id: string): boolean {
  const s = get(id);
  return s !== undefined && turnLive(s);
}

function turnOpen(turn: string, seq = 0): Entry {
  return {
    id: `${turn}-open`,
    turn,
    kind: "turn_open",
    seq,
    ts: 1,
    payload: { source: "event", n: 1 },
  };
}

function turnClose(turn: string): Entry {
  return {
    id: `${turn}-close`,
    turn,
    kind: "turn_close",
    seq: 9,
    ts: 2,
    payload: { outcome: "completed" },
  };
}

function message(turn: string, seq: number): Entry {
  return {
    id: `${turn}-m${String(seq)}`,
    turn,
    kind: "text",
    seq,
    ts: 1,
    payload: { text: "hi" },
  };
}

beforeEach(() => {
  resetLiveness();
  setSessions([makeSession({ id: "b" }), makeSession({ id: "c" })]);
  stateHandshake(true, [], rev(1));
});

describe("the highest revision wins", () => {
  it("refuses an old turn_idle that arrives after a newer open", () => {
    stateTurnOpened("b", rev(5));
    stateTurnIdle("b", rev(4));
    expect(live("b")).toBe(true);
  });

  it("refuses a reservation release minted before the open it arrives after", () => {
    stateTurnOpened("b", rev(7));
    stateTurnIdle("b", rev(6));
    expect(live("b")).toBe(true);
    stateTurnIdle("b", rev(8));
    expect(live("b")).toBe(false);
  });

  it("keeps a chat busy when a close leaves another turn open in an evicted window", () => {
    stateTurnOpened("b", rev(2));
    openTurn("b", turnOpen("t1"));
    stateTurnOpened("b", rev(3));
    openTurn("b", turnOpen("t2"));
    appendEntry("b", turnClose("t2"));
    evictChatMessages("b");
    expect(live("b")).toBe(true);
    expect(dot("b")).toBe(true);
  });

  it("refuses a page read before the close that answers after turn_idle, and the dot reads idle", () => {
    stateTurnOpened("b", rev(2));
    stateTurnIdle("b", rev(3));
    setTurnOpen("b", true, rev(2), 0);
    expect(live("b")).toBe(false);
    expect(dot("b")).toBe(false);
  });

  it("refuses a page whose revision is below the winner, after any number of newer pages", () => {
    setTurnOpen("b", false, rev(5), 0);
    setTurnOpen("b", true, rev(3), 0);
    expect(live("b")).toBe(false);
    setTurnOpen("b", true, rev(5), 0);
    expect(live("b"), "an equal revision is refused too").toBe(false);
  });

  it("keeps a winner above a stated handshake's revision, listed or omitted", () => {
    stateTurnOpened("b", rev(5));
    stateTurnOpened("c", rev(6));
    stateHandshake(true, [busyRow("c", 3, false)], rev(4));
    expect(live("b"), "omitted at a lower busy_rev").toBe(true);
    expect(live("c"), "listed idle at a lower revision").toBe(true);
  });

  it("keeps a chat the stated handshake named busy busy through its entry frames, unloaded or not", () => {
    stateHandshake(true, [busyRow("b", 4)], rev(4));
    appendEntry("b", message("t1", 1));
    appendEntry("b", turnClose("t1"));
    expect(live("b")).toBe(true);
    expect(dot("b")).toBe(true);
  });

  it("states nothing from a turn_opened that carries no revision (a rewind's carrier)", () => {
    stateTurnIdle("b", rev(3));
    stateTurnOpened("b", undefined);
    expect(live("b")).toBe(false);
  });
});

describe("a gap owes a restatement", () => {
  it("reads idle while owed, and neither an entry nor a late turn_idle discharges", () => {
    stateTurnOpened("b", rev(2));
    drawLivenessGap();
    expect(livenessOwed("b")).toBe(true);
    expect(live("b")).toBe(false);
    appendEntry("b", message("t1", 1));
    stateTurnIdle("b", rev(1));
    stateTurnOpened("b", rev(3));
    expect(livenessOwed("b")).toBe(true);
    expect(live("b")).toBe(false);
  });

  it("discharges every chat on a stated handshake after the gap, listed or omitted", () => {
    stateTurnOpened("b", rev(2));
    stateTurnOpened("c", rev(3));
    drawLivenessGap();
    stateHandshake(true, [busyRow("b", 2)], rev(4));
    expect(livenessOwed("b")).toBe(false);
    expect(livenessOwed("c")).toBe(false);
    expect(live("b")).toBe(true);
    expect(live("c"), "omitted means idle at busy_rev").toBe(false);
  });

  it("discharges nothing on an unstated handshake", () => {
    stateTurnOpened("b", rev(2));
    drawLivenessGap();
    stateHandshake(false, [], rev(4));
    expect(livenessOwed("b")).toBe(true);
  });

  it("discharges on a page whose GET started after the gap, never on one that started before", () => {
    stateTurnOpened("b", rev(2));
    const before = livenessGap();
    drawLivenessGap();
    setTurnOpen("b", false, rev(5), before);
    expect(livenessOwed("b")).toBe(true);
    setTurnOpen("b", true, rev(6), livenessGap());
    expect(livenessOwed("b")).toBe(false);
    expect(live("b")).toBe(true);
  });

  it("restates busy after a reservation then a port repair, and the open turn's frames change nothing", () => {
    stateTurnIdle("b", rev(3));
    stateTurnOpened("b", rev(4));
    openTurn("b", turnOpen("t1"));
    drawLivenessGap();
    stateHandshake(true, [busyRow("b", 5)], rev(5));
    appendEntry("b", message("t1", 1));
    expect(live("b")).toBe(true);
  });

  it("discharges on the chat's delete", () => {
    stateTurnOpened("b", rev(2));
    drawLivenessGap();
    forgetLiveness("b");
    expect(livenessOwed("b")).toBe(false);
  });
});

describe("a new epoch", () => {
  it("drops every winner and obligation at its handshake, then accepts its low revisions", () => {
    stateTurnOpened("b", rev(90));
    stateTurnOpened("c", rev(91));
    drawLivenessGap();
    stateHandshake(
      true,
      [busyRow("c", 2)].map((r) => ({ ...r, live_rev: rev(2, "e2") })),
      rev(2, "e2"),
    );
    expect(live("b")).toBe(false);
    expect(live("c")).toBe(true);
    expect(livenessOwed("b")).toBe(false);
    stateTurnOpened("b", rev(3, "e2"));
    expect(live("b")).toBe(true);
  });

  it("refuses a late frame or page of the old epoch", () => {
    stateHandshake(true, [], rev(2, "e2"));
    stateTurnOpened("b", rev(95));
    setTurnOpen("c", true, rev(96), livenessGap());
    expect(live("b")).toBe(false);
    expect(live("c")).toBe(false);
  });
});

describe("lifetime", () => {
  it("keeps the winner of a row an optimistic rollback forgot", () => {
    stateTurnOpened("b", rev(2));
    const [b, c] = [get("b"), get("c")];
    if (b === undefined || c === undefined) {
      throw new Error("the fixture rows are missing");
    }
    setSessions([c]);
    setSessions([b, c]);
    expect(live("b")).toBe(true);
  });

  it("does not notify B's readers when A is deleted", () => {
    stateHandshake(true, [busyRow("b", 2), busyRow("c", 2)], rev(2));
    let runs = 0;
    const stop = effect(() => {
      live("c");
      runs++;
    });
    const before = runs;
    forgetLiveness("b");
    expect(runs).toBe(before);
    stop();
  });

  it("notifies no one for a refused statement", () => {
    stateTurnOpened("b", rev(5));
    let runs = 0;
    const stop = effect(() => {
      live("b");
      runs++;
    });
    const before = runs;
    stateTurnIdle("b", rev(4));
    stateTurnOpened("b", rev(5));
    expect(runs).toBe(before);
    stop();
  });
});
