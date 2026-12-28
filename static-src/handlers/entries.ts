// SSE handlers for the entry log, each one call into a store operation. The store owns POSITION
// and every hole rule; no `getActiveId()` gate, since a background chat lands in its own store row.

import { onSSE } from "../bus.js";
import {
  appendEntry,
  applyDelta,
  applyToolProgress,
  clearTurnDropped,
  markSteersCompacted,
  openEntry,
  openTurn,
  sealEntry,
  setCodeReferences,
  setLiveRefusal,
  setThinking,
  stateTurnOpened,
} from "../store.js";
import { requestTurnRange } from "../store-load.js";
import { markGitDirty } from "../git.js";
import { clearCompactionFailure } from "../failure-notice.js";
import { isRepoMutatingKind } from "../tool-schema.js";
import { payloadOf } from "../turns.js";
import { noteJobEnded } from "../job-state.js";
import { noteAppCallState, settleAppCall } from "../app-calls.js";
import { noteTurnActivity, startTurnSilence } from "../silence.js";
import { giveBackComposerText } from "../composer-state.js";
import type { Entry } from "../types.js";
import type { RefusalInfo } from "../wire/types.gen.js";

onSSE("turn_opened", (chatID, p) => {
  // No `thinking` latch: the turn's first entry latches it. The frame's `live_rev` states the chat busy.
  if (forRun(p)) {
    return;
  }
  startTurnSilence(chatID);
  clearTurnDropped(chatID);
  openTurn(chatID, p.entry);
  stateTurnOpened(chatID, p.live_rev);
});

onSSE("entry_opened", (chatID, p) => {
  if (forRun(p)) {
    return;
  }
  noteTurnActivity(chatID);
  latchThinking(chatID);
  openEntry(chatID, p.open);
});

onSSE("entry_delta", (chatID, p) => {
  if (forRun(p)) {
    return;
  }
  noteTurnActivity(chatID);
  latchThinking(chatID);
  applyDelta(chatID, p.turn, p.entry_id, p.lane, p.n, p.delta);
});

onSSE("entry_sealed", (chatID, p) => {
  if (forRun(p)) {
    return;
  }
  noteTurnActivity(chatID);
  sealEntry(chatID, p.turn, p.entry_id, p.lane, p.seq, p.ts, p.n);
  // The seal is the live carrier: a refusal-tagged chunk opens no entry, it SEALS
  // the lane's open one, so this is the frame the refusal branch publishes.
  stampRefusal(chatID, p.turn, p.refusal);
});

onSSE("entry_appended", (chatID, p) => {
  if (forRun(p)) {
    return;
  }
  noteTurnActivity(chatID);
  appendEntry(chatID, p.entry);
  afterAppend(chatID, p.entry);
});

// Never a run step's: the server announces no tool_progress for one.
onSSE("tool_progress", (chatID, p) => {
  noteTurnActivity(chatID);
  if (applyToolProgress(chatID, p.turn, p) === undefined) {
    requestTurnRange(chatID, p.turn);
  }
});

onSSE("app_call_state", (chatID, p) => {
  noteAppCallState(chatID, p);
});

onSSE("code_references", (chatID, p) => {
  // No `forRun` guard: the producer drops a step's or subagent's copy (`foreignSession`,
  // `internal/translate/code_references.go`), so the full list REPLACES. Live only; the footer
  // prefers `turn_close.code_references` once closed.
  setCodeReferences(chatID, p.turn, p.references);
});

/** A frame of a RUN's log, which the run store owns: it arrives with an empty chat id and the
 *  workflow id in the payload, and one `onSSE` registration fans out to every subscriber. */
function forRun(p: { workflow_id?: string }): boolean {
  return p.workflow_id !== undefined && p.workflow_id !== "";
}

/** What an appended entry means BESIDE its position, which the store has already applied. A
 *  TOTAL switch whose default is `never`, so a new kind fails the type check here. */
function afterAppend(chatID: string, entry: Entry): void {
  switch (entry.kind) {
    case "compaction":
      // Arrival order is the whole rule: every row the dock holds NOW was queued before this
      // compaction, so it will be read against a summarized context.
      markSteersCompacted(chatID);
      clearCompactionFailure(chatID);
      return;
    case "tool_result": {
      // A repo-mutating call SETTLING is the fact that the tree changed, where a 15-second
      // poll of 54 worktrees was a guess at it; the call also NAMES what it touched.
      const result = payloadOf(entry, "tool_result");
      if (result?.status !== "completed") {
        return;
      }
      // `kind` is the SETTLED value the appender copied off the call, so absent means none.
      if (isRepoMutatingKind(result.kind ?? "")) {
        markGitDirty(mutatedPaths(result));
      }
      return;
    }
    case "job_ended": {
      const end = payloadOf(entry, "job_ended");
      if (end !== undefined) {
        noteJobEnded(chatID, end);
      }
      return;
    }
    case "app_call":
      settleAppCall(chatID, entry);
      return;
    case "steer":
      // Its dock row left inside `appendEntry`, in the same store update that seated the note.
      giveBackBlockedSteer(chatID, entry);
      return;
    case "turn_open":
    case "turn_bind":
    case "turn_wake":
    case "run_named":
    case "text":
    case "thinking":
    case "tool_call":
    case "steer_ack":
    case "steer_delivered":
    case "steer_cleared":
    case "plan":
    case "compaction_failed":
    case "compact_asked":
    case "safety_blocked":
    case "model_switched":
    case "model_routed":
    case "model_fallback":
    case "mode_switched":
    case "profile_switched":
    case "turn_revert":
    case "context_reset":
    case "reconciled":
    case "tool_ran":
    case "turn_close":
    case "step_graded":
    case "code_review_notice":
      // `turn_close` arrives as `turn_closed` and is the settle handler's.
      return;
    default:
      entry.kind satisfies never;
      return;
  }
}

/** The reader's own steer a UserPromptSubmit hook blocked goes back to the composer, as a blocked prompt does
 *  (`handlers/turn.ts` `giveBackUnsentPrompt`). Live appends only, so a reload never hands it back twice. */
function giveBackBlockedSteer(chatID: string, entry: Entry): void {
  const steer = payloadOf(entry, "steer");
  if (steer?.reason === "hook_blocked" && steer.origin === "user" && steer.caller === undefined) {
    giveBackComposerText(chatID, steer.text);
  }
}

/** Stamp a turn's live refusal from the seal frame (the store stamps once). A steer-only lane and
 *  an empty lane carry no seal frame and defer to `turn_close.refusal`. */
function stampRefusal(chatID: string, turnID: string, refusal: RefusalInfo | undefined): void {
  if (refusal !== undefined) {
    setLiveRefusal(chatID, turnID, refusal);
  }
}

/** ANY entry of a chat's log latches `thinking`, delegate lanes included: a delegate's entries are the parent's. It
 *  states nothing of the chat's own turn, which only a revisioned statement does. */
function latchThinking(chatID: string): void {
  if (chatID !== "") {
    setThinking(chatID, true);
  }
}

/** Two sources because neither is complete alone: `locations` is what a read or a command reports,
 *  `diffs[].path` what a write carries. EMPTY means `markGitDirty` rescans everything, which is the
 *  honest answer. */
function mutatedPaths(call: {
  locations?: readonly { path: string }[];
  diffs?: readonly { path: string }[];
}): string[] {
  const paths: string[] = [];
  for (const l of call.locations ?? []) {
    if (l.path !== "") {
      paths.push(l.path);
    }
  }
  for (const d of call.diffs ?? []) {
    if (d.path !== "") {
      paths.push(d.path);
    }
  }
  return paths;
}
