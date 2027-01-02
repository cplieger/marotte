// SSE handlers for turn lifecycle, the three decision types, and errors. A decision is ENQUEUED in
// `decision-dock.ts`'s per-chat queue, so a background chat's permission still reaches the dock.

import { onSSE } from "../bus.js";
import { appendEntry, setWorkingLabel, get, getActiveId, stateTurnIdle } from "../store.js";
import { payloadOf, turnOpenOf } from "../turns.js";
import { giveBackComposerText } from "../composer-state.js";
import { isSignInFailure } from "../signin-health.js";
import type { EntryTurnClose } from "../wire/types.gen.js";
import { closeNotificationsFor } from "../notify.js";
import { askTarget } from "../push-subject.js";
import {
  pushDecision,
  collapseSettledDecision,
  dropTurnDecisions,
  type AnswerOutcome,
} from "../decision-dock.js";
import { setAgentDown, clearAgentDown } from "../send-state.js";
import { reportFailure } from "../failure-notice.js";
import { refreshGitBadge } from "../git.js";
import type { ToastRetry } from "../toast.js";
import { openSetting } from "../settings-highlight.js";
import { respondPermission, respondElicitation, respondUserInput } from "../actions/chat.js";
import { ERROR_ROUTES, type ErrorAction } from "./error-routing.js";
import { clearTurnState } from "../turn-teardown.js";
import { refreshTurnRail } from "../turn-rail.js";
import { forgetTurnSilence, noteTurnActivity } from "../silence.js";

onSSE("working_label", (chatID, p) => {
  setWorkingLabel(chatID, p.label);
});

/** Whether another turn of this chat has no `turn_close`, asked AFTER appending this close: a
 *  prompt's turn is stored from admission, so an agent turn closing meanwhile leaves the chat live. */
function anotherTurnOpen(chatID: string, closedTurn: string): boolean {
  const s = get(chatID);
  if (s === undefined) {
    return false;
  }
  for (const [id, state] of s.turns) {
    if (id !== closedTurn && state.closeAt === undefined) {
      return true;
    }
  }
  return false;
}

/** A typed prompt that never ran (its turn has no `turn_bind`) because the sign-in failed or a UserPromptSubmit hook
 *  blocked it goes back to its chat's composer through the failed-send path, which keeps a draft typed since. Live
 *  frames only, so a reload never hands it back twice. */
function giveBackUnsentPrompt(
  chatID: string,
  turnID: string,
  close: EntryTurnClose | undefined,
): void {
  const kind = close?.failure_kind;
  if (!isSignInFailure(kind) && kind !== "prompt_blocked") {
    return;
  }
  const state = get(chatID)?.turns.get(turnID);
  if (state === undefined || state.entries.some((e) => e.kind === "turn_bind")) {
    return;
  }
  const prompt = turnOpenOf(state)?.prompt;
  if (prompt === undefined || prompt.caller !== undefined) {
    return;
  }
  giveBackComposerText(chatID, prompt.text);
}

// ONE arm. The frame names its turn in the entry and every turn a chat's log holds is the
// chat's, so there is nothing left to scope. What decides whether this close SETTLES the
// chat is the log itself — whether any other turn of it is still open.
onSSE("turn_closed", (chatID, p) => {
  // A RUN's turn, which `handlers/run.ts` owns: it carries an empty chat id, so without this
  // the settle below would run a chat teardown against "".
  if (p.workflow_id !== undefined && p.workflow_id !== "") {
    return;
  }
  // An APPEND like any other, so the store's `seq` check applies and a close that does not
  // fit asks for the turn's range read rather than settling off a frame in the wrong place.
  appendEntry(chatID, p.entry);
  const close = payloadOf(p.entry, "turn_close");
  giveBackUnsentPrompt(chatID, p.entry.turn, close);
  // A close states nothing of the chat's own turn: the registry's finish follows it, and `turn_idle` says idle.
  const settles = !anotherTurnOpen(chatID, p.entry.turn);
  // Read off the close itself: its turn_open may not be resident, and the repair read is async.
  const agentRan = close?.carrier !== true;
  // Every ask this turn raised is over; a workflow run's survives, since it outlives the
  // turn that launched it. Gated with the rest because the sweep keeps only RUN-scoped asks,
  // so on a close leaving another turn open it would strand a live JSON-RPC request.
  if (settles) {
    dropTurnDecisions(chatID);
    clearTurnState(chatID);
    forgetTurnSilence(chatID);
  } else {
    noteTurnActivity(chatID);
  }
  // This chat's turn index changed, so its rail record needs a re-read. Ungated:
  // it is the one effect that reads the server's own authoritative liveness.
  void refreshTurnRail(chatID);
  if (agentRan) {
    clearAgentDown();
  }
  refreshGitBadge();
});

// The server's turn registry left its last open turn or admission, a reservation released with no turn included.
onSSE("turn_idle", (chatID, p) => {
  if (chatID !== "") {
    stateTurnIdle(chatID, p.live_rev);
  }
});

// Each ask's notification is the server's `notification` frame (handlers/notification.ts).

/** A dispatch resolves null on failure or cancellation; either way the ask may still be open. */
async function outcomeOf(
  dispatched: Promise<"answered" | "superseded" | "withdrawn" | null>,
): Promise<AnswerOutcome> {
  return (await dispatched) ?? "failed";
}

onSSE("permission_needed", (chatID, p) => {
  pushDecision({
    kind: "permission",
    chatID,
    runID: p.run_id ?? "",
    requestID: p.request_id,
    payload: p,
    submit: (answer) =>
      outcomeOf(respondPermission.dispatch({ chatID, requestID: p.request_id, ...answer })),
  });
});

onSSE("elicitation_needed", (chatID, p) => {
  pushDecision({
    kind: "elicitation",
    chatID,
    runID: p.run_id ?? "",
    requestID: p.request_id,
    payload: p,
    submit: (action, content) =>
      outcomeOf(
        respondElicitation.dispatch(
          content !== undefined
            ? { chatID, requestID: p.request_id, action, content }
            : { chatID, requestID: p.request_id, action },
        ),
      ),
  });
});

onSSE("user_input_needed", (chatID, p) => {
  pushDecision({
    kind: "user_input",
    chatID,
    runID: p.run_id ?? "",
    requestID: p.request_id,
    payload: p,
    submit: (action, answer, note) =>
      outcomeOf(
        respondUserInput.dispatch(
          action === "answered" && answer !== undefined
            ? {
                chatID,
                requestID: p.request_id,
                action,
                answer,
                ...(note === undefined ? {} : { note }),
              }
            : { chatID, requestID: p.request_id, action },
        ),
      ),
  });
});

// Only the first answer is accepted; this retires the card and its banner everywhere else. The run
// attribution is read back off the dock's record (the frame names the chat); an unknown ask
// retracts the chat's banner. Not `permissions_changed` (the Cedar reload).
onSSE("decision_settled", (chatID, p) => {
  const runID = collapseSettledDecision(chatID, p.kind, p.request_id, p.settled_by);
  void closeNotificationsFor(askTarget(chatID, runID));
});

// --- Data-driven error classification (imported from error-routing.ts) ---

function toastActionFor(action: ErrorAction | undefined): ToastRetry | undefined {
  if (action === undefined) {
    return undefined;
  }
  return {
    label: action.label,
    onClick: () => {
      openSetting(action.tab, action.control);
    },
  };
}

// This handler touches no turn state: the server closes every turn exactly once
// with a `turn_close` entry, so an error is a report only.
onSSE("error", (chatID, p) => {
  const code = p.code;
  const msg = p.message;

  const route = ERROR_ROUTES[code];
  if (route === undefined) {
    reportFailure(chatID, msg !== "" ? msg : code);
    return;
  }
  switch (route.surface) {
    case "toast":
      // Not reported for the chat on screen when turn-scoped (its card carries the reason);
      // `failure-notice.ts` owns that. `turn_scoped` comes off the FRAME; absent means no.
      reportFailure(chatID, msg, toastActionFor(route.action), p.turn_scoped ?? false, "", code);
      break;
    case "agent-down":
      // Active chat only: this DOES paint a shared control, so a background
      // chat's failed session door must not alert the button of the chat in use.
      if (chatID === getActiveId()) {
        setAgentDown(msg !== "" ? msg : "The agent could not be started for this chat.");
      }
      break;
    default:
      route.surface satisfies never;
  }
});
