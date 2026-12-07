// A sub-agent kiro-cli runs as its own session keeps its transcript in a log of its own under the parent chat
// (GET /api/chats/{id}/subagents/{session}). The server announces each move as subagent_log and the page refetches
// the whole log: a child's transcript is one task, so no paging.

import { signal, type Signal } from "@cplieger/reactive";
import { join, split } from "@cplieger/keyenc";
import { apiGetTyped } from "./api-client.js";
import { BUS_RECONCILE, onBus, onSSE } from "./bus.js";
import { seg } from "./path-segment.js";
import { projectTurns, type Turn, type TurnSource } from "./turns.js";
import type { Entry, OpenEntry, TurnState } from "./types.js";
import { decodeSubagentTranscript } from "./wire/decoders.gen.js";

interface ChildLog {
  readonly source: Signal<TurnSource | undefined>;
  inFlight: boolean;
  again: boolean;
}

const logs = new Map<string, ChildLog>();

/** A sub-agent's delegate is session-backed when its card's job is the child session itself. */
export function sessionBacked(
  subtaskID: string,
  job: { readonly id: string } | undefined,
): boolean {
  return subtaskID !== "" && job?.id === subtaskID;
}

/** The log's entries grouped into turns in file order, each lane's open entry beside its turn. */
function childSource(entries: readonly Entry[], open: readonly OpenEntry[]): TurnSource {
  const turns = new Map<string, TurnState>();
  const order: string[] = [];
  for (const e of entries) {
    let t = turns.get(e.turn);
    if (t === undefined) {
      t = { entries: [], openEntries: new Map() };
      turns.set(e.turn, t);
      order.push(e.turn);
    }
    if (e.kind === "turn_close") {
      t.closeAt = t.entries.length;
    }
    t.entries.push(e);
  }
  for (const o of open) {
    turns.get(o.turn)?.openEntries.set(o.lane ?? "", o);
  }
  return { turns, turn_order: order };
}

async function fetchLog(chatID: string, session: string, log: ChildLog): Promise<void> {
  if (log.inFlight) {
    log.again = true;
    return;
  }
  log.inFlight = true;
  try {
    // log.again is set by a fetch that landed while this one awaited, which the loop condition re-reads.
    const again = (): boolean => log.again;
    do {
      log.again = false;
      const v = await apiGetTyped(
        `/api/chats/${seg(chatID)}/subagents/${seg(session)}`,
        decodeSubagentTranscript,
      );
      if (v !== null) {
        log.source.value = childSource(v.entries, v.open_entries);
      }
    } while (again());
  } finally {
    log.inFlight = false;
  }
}

function logFor(chatID: string, session: string): ChildLog {
  const key = join(chatID, session);
  let log = logs.get(key);
  if (log === undefined) {
    log = { source: signal<TurnSource | undefined>(undefined), inFlight: false, again: false };
    logs.set(key, log);
    void fetchLog(chatID, session, log);
  }
  return log;
}

/** The child's turns as the transcript renders them, undefined until the first read lands; tracked. */
export function childTurns(chatID: string, session: string): readonly Turn[] | undefined {
  const src = logFor(chatID, session).source.value;
  return src === undefined ? undefined : projectTurns(src);
}

/** Drop a log no page shows; the next show reads it again. */
export function forgetChildLog(chatID: string, session: string): void {
  logs.delete(join(chatID, session));
}

/** Wire the refetch triggers from the composition root. */
export function installChildLogSubscriber(): void {
  onSSE("subagent_log", (chatID, p) => {
    const log = logs.get(join(chatID, p.session));
    if (log !== undefined) {
      void fetchLog(chatID, p.session, log);
    }
  });
  onBus(BUS_RECONCILE, () => {
    for (const [key, log] of logs) {
      const [chatID = "", session = ""] = split(key);
      void fetchLog(chatID, session, log);
    }
  });
}
