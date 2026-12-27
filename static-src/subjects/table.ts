// One entry per kind the server registers (`internal/subject`), keyed by the generated kind list so
// a kind the server adds fails the typecheck until it has its arms here.

import { inventoryHeld } from "../git-prs-state.js";
import { mcpState } from "../mcp-state.js";
import { refetchLiveRuns, runTurnHeldSeq } from "../run-store.js";
import { requestRunTurnRange } from "../run-turn-range.js";
import { fetchCatalog } from "../session-catalog.js";
import { chatHoldingTurn, get } from "../store.js";
import { loadList, loadMessages, requestTurnRange } from "../store-load.js";
import { hasSubject } from "../subject-versions.js";
import { listTabs } from "../tabs-sync.js";
import type { SubjectStamp } from "../types.js";
import type { SubjectKind } from "../wire/types.gen.js";

export interface SubjectEntry {
  /** Whether this page holds the projection a stamp of this kind certifies, so the stamp may be
   *  observed and a refused frame repaired. */
  held(stamp: SubjectStamp): boolean;
  /** The read a moved stamp earns. Resolves true when the subject has no read of its own and only a
   *  fresh hello carries it, which the caller runs after every other read has settled. */
  read(stamp: SubjectStamp, signal?: AbortSignal): Promise<boolean>;
}

const always = (): boolean => true;
const hello = (): Promise<boolean> => Promise.resolve(true);

const TABLE: Readonly<Record<SubjectKind, SubjectEntry>> = {
  chats: {
    // Unheld, the page's own list read is still owed, and a repair read would abort it.
    held: (stamp) => hasSubject(stamp.kind, stamp.ref),
    read: (_stamp, signal) => loadList(signal).then(() => false),
  },
  chat: {
    held: (stamp) => get(stamp.ref)?.residency === "loaded",
    read: (stamp, signal) => loadMessages(stamp.ref, undefined, signal).then(() => false),
  },
  live_turn: {
    held: (stamp) => {
      const chatID = chatHoldingTurn(stamp.ref);
      return chatID !== "" && get(chatID)?.residency === "loaded";
    },
    // The ref is a TURN id: a turn whose version moved is one this client holds entries for, so the
    // read asks past the newest `seq` it has rather than for the whole window.
    read: (stamp) => {
      const chatID = chatHoldingTurn(stamp.ref);
      if (chatID !== "") {
        requestTurnRange(chatID, stamp.ref, newestHeldSeq(chatID, stamp.ref));
      }
      return Promise.resolve(false);
    },
  },
  run_turn: {
    held: (stamp) => runTurnHeldSeq(runTurnWorkflow(stamp.ref), runTurnID(stamp.ref)) !== undefined,
    read: (stamp) => {
      const workflowID = runTurnWorkflow(stamp.ref);
      const turnID = runTurnID(stamp.ref);
      if (workflowID !== "" && turnID !== "") {
        requestRunTurnRange(workflowID, turnID, runTurnHeldSeq(workflowID, turnID));
      }
      return Promise.resolve(false);
    },
  },
  pending: { held: always, read: hello },
  runs: { held: always, read: (_stamp, signal) => refetchLiveRuns(signal).then(() => false) },
  tabs: { held: always, read: (_stamp, signal) => listTabs(signal).then(() => false) },
  catalog: {
    held: always,
    read: (_stamp, signal) =>
      fetchCatalog(signal === undefined ? {} : { signal }).then(() => false),
  },
  status: { held: always, read: hello },
  forge_inventory: {
    held: () => inventoryHeld(),
    // One read answers every connection's entry; the git view is a lazy chunk, and a failed import
    // leaves the stamp for the next digest.
    read: (_stamp, signal) =>
      import("../git-prs-tab.js")
        .then(({ refreshPRs }) => refreshPRs(signal))
        .then(
          () => false,
          () => false,
        ),
  },
  mcp_status: {
    held: always,
    read: (_stamp, signal) => mcpState.refetchStatus(signal).then(() => false),
  },
  mcp_identity_provider: {
    held: always,
    read: (_stamp, signal) => mcpState.refetchIdentityProvider(signal).then(() => false),
  },
};

/** The entry for a stamp's kind; undefined for a kind this build does not know. */
export function subjectEntry(kind: string): SubjectEntry | undefined {
  return Object.hasOwn(TABLE, kind) ? TABLE[kind as SubjectKind] : undefined;
}

/** The newest `seq` this client holds for a turn. `entries[i].seq === i` is the store's invariant,
 *  so the length answers it; a turn held with no entries answers `undefined`, the whole turn. */
function newestHeldSeq(chatID: string, turnID: string): number | undefined {
  const held = get(chatID)?.turns.get(turnID);
  return held === undefined || held.entries.length === 0 ? undefined : held.entries.length - 1;
}

/** The workflow id half of a `run_turn` ref, which the server spells `<workflowID>/<turn>`
 *  (`internal/subject`). A ref with no separator names no run and answers "". */
function runTurnWorkflow(ref: string): string {
  const at = ref.indexOf("/");
  return at < 0 ? "" : ref.slice(0, at);
}

/** The turn id half, split on the FIRST separator: a workflow id carries none and a turn id is what
 *  follows, whatever it holds. A ref with no separator answers "". */
function runTurnID(ref: string): string {
  const at = ref.indexOf("/");
  return at < 0 ? "" : ref.slice(at + 1);
}
