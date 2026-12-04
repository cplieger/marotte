// The Bot row's liveness (`store.ts` `botTurnLive`) over the sequences that broke earlier orderings: each is the
// statements a handler makes, in the order they reach the tab, read by the one reader. The rule is the redesign
// note's "Bot turn liveness": the newest valid statement wins, and only a frame-delivery gap voids one.

import { beforeEach, describe, expect, it } from "vitest";
import { effect } from "@cplieger/reactive";

import {
  appendEntry,
  botTurnLive,
  drawLivenessGap,
  evictChatMessages,
  turnLive,
  get,
  openTurn,
  setSessions,
  setThinking,
  setTurnOpen,
  stateHandshake,
  stateTurnBusy,
  stateTurnIdle,
  thinkingOlderThan,
  upsertHeader,
  isThinking,
} from "./store.js";
import {
  asOf,
  newestStatement,
  noteFrame,
  notePage,
  stamp,
  _resetForTest as resetLiveness,
} from "./turn-liveness.js";
import { makeSession } from "./__test-helpers__/model.js";
import { IDLE_RUN } from "./run-order.js";
import type { Entry } from "./wire/types.gen.js";

function live(id: string): boolean {
  const s = get(id);
  return s !== undefined && botTurnLive(s);
}

function turnOpen(turn: string): Entry {
  return {
    id: `${turn}-open`,
    turn,
    kind: "turn_open",
    seq: 0,
    ts: 1,
    payload: { source: "event", n: 1 },
  };
}

function turnClose(turn: string): Entry {
  return {
    id: `${turn}-close`,
    turn,
    kind: "turn_close",
    seq: 1,
    ts: 2,
    payload: { outcome: "completed" },
  };
}

function header(id: string) {
  return {
    id,
    name: id,
    run: IDLE_RUN,
    usage: { context_pct: 0, context_size: 0, credits: 0, last_turn_ms: 0, has_real_data: false },
    turn_count: 1,
    created_at: 0,
    updated_at: 0,
  };
}

beforeEach(() => {
  resetLiveness();
  setSessions([makeSession({ id: "b" })]);
});

describe("the Bot row reads the newest valid statement", () => {
  it("reads idle on the server's idle edge after a page that read the turn live while it was closing", () => {
    // The page GET starts after the close is published and before the registry lets the turn go.
    asOf(stamp(), () => {
      stateTurnIdle("b");
    });
    setTurnOpen("b", true, stamp());
    expect(live("b"), "the page is newer than the close").toBe(true);
    asOf(stamp(), () => {
      stateTurnIdle("b");
    });
    expect(live("b"), "the idle edge is newer still").toBe(false);
  });

  it("reads idle for a resident open turn whose close was missed, after a gap and a stated idle handshake", () => {
    asOf(stamp(), () => {
      openTurn("b", turnOpen("t1"));
    });
    expect(live("b")).toBe(true);
    drawLivenessGap();
    asOf(stamp(), () => {
      stateHandshake(true, []);
    });
    expect(live("b")).toBe(false);
  });

  it("reads idle for an open turn a page read before the gap installed after it", () => {
    const pageAt = stamp();
    drawLivenessGap();
    asOf(pageAt, () => {
      openTurn("b", turnOpen("t1"));
    });
    expect(live("b")).toBe(false);
  });

  it("keeps a close that reached no row over an older handshake once the row appears", () => {
    setSessions([]);
    asOf(stamp(), () => {
      stateHandshake(true, ["b"]);
    });
    asOf(stamp(), () => {
      stateTurnIdle("b");
    });
    upsertHeader(header("b"));
    expect(live("b")).toBe(false);
  });

  it("keeps a close over an older handshake when a newer page omits live", () => {
    asOf(stamp(), () => {
      stateHandshake(true, ["b"]);
    });
    asOf(stamp(), () => {
      openTurn("b", turnOpen("t1"));
      appendEntry("b", turnClose("t1"));
      stateTurnIdle("b");
    });
    expect(live("b")).toBe(false);
  });

  it("reads busy from a handshake held in the hydration queue, the gap at its hello being older", () => {
    drawLivenessGap();
    const arrived = stamp();
    const later = stamp();
    asOf(arrived, () => {
      stateHandshake(true, ["b"]);
    });
    expect(later).toBeGreaterThan(arrived);
    expect(live("b")).toBe(true);
  });

  it("voids an old page's positive at a fresh connection's gap when its handshake states nothing", () => {
    setTurnOpen("b", true, stamp());
    drawLivenessGap();
    asOf(stamp(), () => {
      stateHandshake(false, []);
    });
    expect(live("b")).toBe(false);
  });

  it("voids a handshake at a port repair's gap, until the reconnect's handshake restates it", () => {
    asOf(stamp(), () => {
      stateHandshake(true, ["b"]);
    });
    drawLivenessGap();
    expect(live("b")).toBe(false);
    asOf(stamp(), () => {
      stateHandshake(true, ["b"]);
    });
    expect(live("b")).toBe(true);
  });
});

describe("the composer's thinking latch", () => {
  it("moves its stamp on a reaffirmation, so an older page's live false cannot clear it", () => {
    setThinking("b", true, stamp());
    const pageAt = stamp();
    asOf(stamp(), () => {
      stateTurnBusy("b");
    });
    expect(isThinking("b")).toBe(true);
    expect(thinkingOlderThan("b", pageAt), "the page is older than the reaffirmation").toBe(false);
  });

  it("ignores a frame stamped before the gap that latches after it, on a row created meanwhile", () => {
    const frameAt = stamp();
    drawLivenessGap();
    setSessions([makeSession({ id: "c" })]);
    asOf(frameAt, () => {
      stateTurnBusy("c");
    });
    expect(isThinking("c")).toBe(false);
  });
});

// A reader is notified whenever the chat's newest valid statement changes source or value, whatever write moved it.
describe("a tracked reader of the newest statement", () => {
  function watched(id: string): { readonly runs: () => number; readonly stop: () => void } {
    let runs = 0;
    const stop = effect(() => {
      newestStatement(id, []);
      runs++;
    });
    return { runs: () => runs, stop };
  }

  it("re-runs when a void page statement is restated with the same value after the line", () => {
    notePage("b", true, stamp());
    drawLivenessGap();
    const w = watched("b");
    const before = w.runs();
    notePage("b", true, stamp());
    expect(w.runs(), "the newest statement went from none to the page").toBeGreaterThan(before);
    w.stop();
  });

  it("re-runs when a void frame statement is restated after the line with nothing else valid", () => {
    asOf(stamp(), () => {
      noteFrame("b", true);
    });
    drawLivenessGap();
    const w = watched("b");
    const before = w.runs();
    asOf(stamp(), () => {
      noteFrame("b", true);
    });
    expect(w.runs(), "the newest statement went from none to the frame").toBeGreaterThan(before);
    w.stop();
  });

  it("does not re-run for a frame that only moves its own stamp while it stays the newest", () => {
    asOf(stamp(), () => {
      noteFrame("b", true);
    });
    const w = watched("b");
    const before = w.runs();
    asOf(stamp(), () => {
      noteFrame("b", true);
    });
    expect(w.runs()).toBe(before);
    w.stop();
  });
});

// Each reader re-runs when what it reads changes, whichever statement moved: the write snapshot reads what they read.
describe("each reader of a chat's liveness", () => {
  function watching(read: () => boolean): {
    readonly runs: () => number;
    readonly stop: () => void;
  } {
    let runs = 0;
    const stop = effect(() => {
      read();
      runs++;
    });
    return { runs: () => runs, stop };
  }

  function revertFrom(turn: string): Entry {
    return {
      id: `${turn}:revert`,
      turn: "carrier",
      kind: "turn_revert",
      seq: 0,
      ts: 0,
      payload: { from: turn, from_n: 1, through: turn, kas_message_id: "m", cause: "rewind" },
    };
  }

  it("re-runs the Bot row on an older idle page once an evicted window took its open turn's seat", () => {
    setTurnOpen("b", true, stamp());
    const olderAt = stamp();
    asOf(stamp(), () => {
      openTurn("b", turnOpen("t1"));
    });
    evictChatMessages("b");
    const w = watching(() => live("b"));
    const before = w.runs();
    setTurnOpen("b", false, olderAt);
    expect(w.runs(), "the page is the newest valid statement once the seat left").toBeGreaterThan(
      before,
    );
    expect(live("b")).toBe(false);
    w.stop();
  });

  it("re-runs the Bot row on an older idle page once a revert dropped its open turn", () => {
    setTurnOpen("b", true, stamp());
    const olderAt = stamp();
    asOf(stamp(), () => {
      openTurn("b", turnOpen("t1"));
    });
    appendEntry("b", revertFrom("t1"));
    expect(get("b")?.turns.has("t1")).toBe(false);
    const w = watching(() => live("b"));
    const before = w.runs();
    setTurnOpen("b", false, olderAt);
    expect(w.runs()).toBeGreaterThan(before);
    expect(live("b")).toBe(false);
    w.stop();
  });

  it("re-runs the chat dot when a page that is not the newest statement turns live", () => {
    setTurnOpen("b", false, stamp());
    const pageAt = stamp();
    asOf(stamp(), () => {
      stateTurnIdle("b");
    });
    const s = get("b");
    const w = watching(() => s !== undefined && turnLive(s));
    const before = w.runs();
    setTurnOpen("b", true, pageAt);
    expect(w.runs(), "the dot reads the page's live, newest or not").toBeGreaterThan(before);
    expect(s !== undefined && turnLive(s)).toBe(true);
    w.stop();
  });

  it("re-runs the chat dot when a page that is not the newest statement is withdrawn", () => {
    setTurnOpen("b", true, stamp());
    const pageAt = stamp();
    asOf(stamp(), () => {
      stateTurnIdle("b");
    });
    const s = get("b");
    const w = watching(() => s !== undefined && turnLive(s));
    const before = w.runs();
    notePage("b", undefined, pageAt);
    expect(w.runs()).toBeGreaterThan(before);
    expect(s !== undefined && turnLive(s)).toBe(false);
    w.stop();
  });
});
