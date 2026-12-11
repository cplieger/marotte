// A sub-agent kiro-cli runs as its own session keeps its transcript in its own log under the parent chat
// (GET /api/chats/{id}/subagents/{session}). The server announces each move as subagent_log and a shown log is read
// again whole: a child's log is one task, so it is not paged.

import { signal, type Signal } from "@cplieger/reactive";
import { join, split } from "@cplieger/keyenc";
import { apiGetTyped, apiGetTypedOrError } from "./api-client.js";
import { BUS_RECONCILE, onBus, onSSE } from "./bus.js";
import { seg } from "./path-segment.js";
import { projectTurns, type Turn, type TurnSource } from "./turns.js";
import type { Entry, OpenEntry, TurnState } from "./types.js";
import { decodeSubagentTranscript } from "./wire/decoders.gen.js";

interface ChildLog {
  readonly source: Signal<TurnSource | undefined>;
  readonly working: Signal<boolean | undefined>;
  inFlight: boolean;
  again: boolean;
}

const logs = new Map<string, ChildLog>();

/** Whether a delegate runs as its own session: its invocation's job is the child session itself. */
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
    t.entries.push(e);
  }
  for (const o of open) {
    turns.get(o.turn)?.openEntries.set(o.lane ?? "", o);
  }
  return { turns, turn_order: order };
}

/** One read at a time per log; a move announced while one is out reads once more after it. */
async function fetchLog(chatID: string, session: string, log: ChildLog): Promise<void> {
  if (log.inFlight) {
    log.again = true;
    return;
  }
  log.inFlight = true;
  // A call that found this read out sets `again` across the await, which a direct read of the field cannot show.
  const again = (): boolean => log.again;
  try {
    do {
      log.again = false;
      const v = await apiGetTyped(
        `/api/chats/${seg(chatID)}/subagents/${seg(session)}`,
        decodeSubagentTranscript,
      );
      // A log the page dropped while the read was out stays dropped.
      if (v !== null && logs.get(join(chatID, session)) === log) {
        log.source.value = childSource(v.entries, v.open_entries);
        log.working.value = v.working;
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
    log = {
      source: signal<TurnSource | undefined>(undefined),
      working: signal<boolean | undefined>(undefined),
      inFlight: false,
      again: false,
    };
    logs.set(key, log);
    void fetchLog(chatID, session, log);
  }
  return log;
}

/** The child's turns as the transcript draws them, undefined until the first read lands; tracked. */
export function childTurns(chatID: string, session: string): readonly Turn[] | undefined {
  const src = logFor(chatID, session).source.value;
  return src === undefined ? undefined : projectTurns(src);
}

/** Whether the child can still act (the server's account), undefined until the first read lands; tracked. */
export function childWorking(chatID: string, session: string): boolean | undefined {
  return logFor(chatID, session).working.value;
}

/** One read of whether a child no page shows can still act: a child its chat no longer records cannot, and a read
 *  that got no answer keeps it working. */
export async function readChildWorking(chatID: string, session: string): Promise<boolean> {
  const r = await apiGetTypedOrError(
    `/api/chats/${seg(chatID)}/subagents/${seg(session)}`,
    decodeSubagentTranscript,
  );
  if (r.ok && r.data !== null) {
    return r.data.working;
  }
  return r.status !== 404;
}

/** Drop a log no page shows; the next show reads it again. */
export function forgetChildLog(chatID: string, session: string): void {
  logs.delete(join(chatID, session));
}

/** Wire the reads again from the composition root: a move of a shown log, and every reconnect. */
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
