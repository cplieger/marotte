// Workflow-run actions. Cancel, pause and resume are KAS's own verbs; cancel doubles as the
// tab-close gesture for a launcher-owned run tab.

import { ActionError, apiAction, defineAction, retryNetwork, RETRY_STANDARD } from "./index.js";
import type { RequestSpec } from "@cplieger/reactive/actions";
import { retryOutcomeNotice } from "../run-controls.js";
import { invalidateRun } from "../run-store.js";
import { errorAbout, noticeAbout } from "./subject.js";
import { serverSentence } from "./server-sentence.js";
import { mayStillApply } from "./still-applying.js";
import { decodeRunRetriedResponse, decodeRunStepMessageResponse } from "../wire/decoders.gen.js";
import type {
  RunRetriedResponse,
  RunStepEndRequest,
  RunStepMessageRequest,
  RunStepMessageResponse,
  RunStepSteerRequest,
} from "../wire/types.gen.js";
import type {
  RecipesResponse,
  RunLaunchRequest,
  RunLaunchedResponse,
  SessionListResponse,
} from "../types.js";
import { decodeSessionListResponse } from "../wire/decoders.gen.js";

/** A run's notification subject, the `run:` key `noticeSubject` names by label. */
const onRun = (workflowID: string): string => `run:${workflowID}`;

/** The launchable recipe list, bundled + workspace. */
export const loadRecipes = apiAction<
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
  void,
  RecipesResponse
>({
  name: "runs.recipes",
  effect: "read",
  dedupe: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: () => ({ method: "GET", path: "/api/recipes" }),
  error: "Could not load workflows",
});

/** The current run inventory: the history page's endpoint, but its own action, so history
 *  cancelling its dispatch on teardown cannot cost the Workflows tab its refresh. */
export const loadRuns = apiAction<
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
  void,
  SessionListResponse
>({
  name: "runs.list",
  effect: "read",
  dedupe: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: () => ({ method: "GET", path: "/api/sessions" }),
  // The same reply as chat.load_sessions, so one generated decoder.
  decode: decodeSessionListResponse,
  error: false,
});

/** Launch one run, parentless unless the request names a chat. A 409 is surfaced verbatim, whether the recipe
 *  already has a live run or the named chat cannot take one; a launch kiro-cli has not answered may still start, and
 *  run_started shows it if it does. */
export const launchRun = apiAction<RunLaunchRequest, RunLaunchedResponse>({
  name: "runs.launch",
  effect: "write",
  request: (body) => ({ method: "POST", path: "/api/runs", body }),
  error: (_args, err) =>
    mayStillApply(err)
      ? "Still starting the run; it appears if kiro-cli starts it"
      : (serverSentence(err) ?? "Could not launch"),
});

/** A verb's success can move what the run offers with no frame to say so (a landed Pause only
 *  sets `pausePending`), so the run is re-read, which carries its verbs. */
function rereadAfterVerb(workflowID: string): void {
  invalidateRun(workflowID);
}

/** Ask a run to stop. The reply confirms the ASK — cancel is a node-boundary
 *  verb, so the terminal state (and the run_finished event) follows at the
 *  in-flight node's end. */
export const cancelRun = apiAction<string, { ok: boolean }>({
  name: "runs.cancel",
  effect: "write",
  request: (workflowID) => ({
    method: "POST",
    path: `/api/runs/${encodeURIComponent(workflowID)}/cancel`,
  }),
  error: errorAbout(onRun, "Could not cancel the run"),
  onSuccess: (_res, workflowID) => {
    rereadAfterVerb(workflowID);
  },
});

/** A run-control verb's request: POST to a sub-path, no body, `{ok:true}` back. */
function controlRequest(verb: string): (workflowID: string) => RequestSpec {
  return (workflowID) => ({
    method: "POST",
    path: `/api/runs/${encodeURIComponent(workflowID)}/${verb}`,
  });
}

function runControl(verb: string, errorText: string) {
  return apiAction<string, { ok: boolean }>({
    name: `runs.${verb}`,
    effect: "write",
    request: controlRequest(verb),
    error: errorAbout(onRun, errorText),
    onSuccess: (_res, workflowID) => {
      rereadAfterVerb(workflowID);
    },
  });
}

/** One run a batch addresses, named as the reader saw it when the batch began. */
export interface RunRef {
  readonly id: string;
  readonly name: string;
}

/** A verb sent to many runs at once through each run's own route, every POST in flight together. Each run is re-read
 *  after its answer, refused or not, so a surface shows what the runs did; one toast names every run that refused. */
function runBatch(verb: "pause" | "resume", errorLead: string) {
  const one = apiAction<string, { ok: boolean }>({
    name: `runs.${verb}_one`,
    effect: "write",
    request: controlRequest(verb),
    error: false,
    onSettled: rereadAfterVerb,
  });
  return defineAction<readonly RunRef[], undefined>({
    name: `runs.${verb}_all`,
    effect: "write",
    run: async (runs) => {
      const outcomes = await Promise.all(runs.map((r) => one.dispatch(r.id).outcome));
      const failed = runs.filter((_, i) => outcomes[i]?.status === "error");
      if (failed.length > 0) {
        const count = failed.length === 1 ? "1 run" : `${String(failed.length)} runs`;
        throw new ActionError(`${errorLead} ${count}: ${failed.map((r) => r.name).join(", ")}`, {
          code: "partial",
        });
      }
    },
    error: (_runs, err) => err.message,
  });
}

/** Stop a run, keeping it resumable: KAS cancels its in-flight turn, and a resume picks up from there. The reply
 *  confirms the ASK; the paused state arrives as a run_progress invalidation. */
export const pauseRun = runControl("pause", "Could not pause the run");

/** `pauseRun` for every run given. */
export const pauseRuns = runBatch("pause", "Could not pause");

/** `resumeRun` for every run given. */
export const resumeRuns = runBatch("resume", "Could not resume");

/** Reset a failed run's failed and aborted steps (plus ancestors) and re-drive it, keeping every
 *  completed step. Not a `runControl`: it decodes the OUTCOME (which nodes were reset), reports a
 *  zero-node reset as a no-op rather than a success, and refetches the run and its affordance,
 *  since a no-op produces no `run_progress` frame. Refusals show the server's sentence alone. */
export const retryRun = apiAction<string, RunRetriedResponse>({
  name: "runs.retry",
  effect: "write",
  request: (workflowID) => ({
    method: "POST",
    path: `/api/runs/${encodeURIComponent(workflowID)}/retry`,
  }),
  decode: (data) => decodeRunRetriedResponse(data),
  error: errorAbout(onRun, (_args, err) =>
    mayStillApply(err)
      ? "Still retrying the run; it updates if kiro-cli takes the retry"
      : (serverSentence(err) ?? "Could not retry the run"),
  ),
  onSuccess: (res, workflowID) => {
    const notice = retryOutcomeNotice(res.retried_node_ids.length);
    noticeAbout(onRun(workflowID), notice.text, notice.level);
    // Even on a zero-node outcome: the status and the verbs it offers can have moved.
    rereadAfterVerb(workflowID);
  },
});

/** Re-drive a paused run. Works even when the launching process is gone (KAS reloads the run
 *  from disk), so it is offered on any paused run. */
export const resumeRun = runControl("resume", "Could not resume the run");

/** One run step's address, `/api/runs/{id}/steps/{path}` with `{path}` one encoded `nodePathKey`; its
 *  verbs are sub-paths. The workflow id and the node path are independent, so neither is derived from
 *  the other. */
export function runStepURL(workflowID: string, nodePath: string): string {
  return `/api/runs/${encodeURIComponent(workflowID)}/steps/${encodeURIComponent(nodePath)}`;
}

/** GET a step's whole captured output, which the run read carries only as its summary. */
export function runStepCaptureURL(workflowID: string, nodePath: string): string {
  return `${runStepURL(workflowID, nodePath)}/capture`;
}

interface StepAddress {
  workflowID: string;
  nodePath: string;
}

/** Send the user's words to one run step; the server picks the verb from the step's live state (steer,
 *  answer, or resume). The rejection carries the server's sentence and its machine reason (`code`) for
 *  the run composer to word, which owns the failure, so there is no toast. The idempotency key is the
 *  message id, so a retry of a send whose reply was lost replays its answer instead of delivering the
 *  words twice; a retry of a refused send therefore needs a fresh id. */
export const messageRunStep = apiAction<
  StepAddress & RunStepMessageRequest,
  RunStepMessageResponse
>({
  name: "runs.message_step",
  effect: "write",
  idempotencyKey: ({ message_id }) => message_id,
  request: ({ workflowID, nodePath, text, message_id, ask_id }) => ({
    method: "POST",
    path: `${runStepURL(workflowID, nodePath)}/message`,
    body: ask_id === undefined ? { text, message_id } : { text, message_id, ask_id },
  }),
  decode: decodeRunStepMessageResponse,
  error: false,
});

/** Delete one unread row of a step's dock (the chat's steer_remove, on the step's session). Rejects
 *  with the server's sentence and status, so Edit can tell a refusal from a lost reply. */
export const removeRunStepSteer = apiAction<StepAddress & RunStepSteerRequest, { deleted: string }>(
  {
    name: "runs.remove_step_steer",
    effect: "write",
    request: ({ workflowID, nodePath, steer_id }) => ({
      method: "POST",
      path: `${runStepURL(workflowID, nodePath)}/steer-remove`,
      body: { steer_id },
    }),
    error: false,
  },
);

/** Discard every unread row of a step's dock (the chat's steer_clear, on the step's session). */
export const clearRunStepSteers = apiAction<StepAddress, { ok: boolean }>({
  name: "runs.clear_step_steers",
  effect: "write",
  request: ({ workflowID, nodePath }) => ({
    method: "POST",
    path: `${runStepURL(workflowID, nodePath)}/steer-clear`,
  }),
  error: errorAbout(
    ({ workflowID }: { workflowID: string }) => onRun(workflowID),
    "Could not discard",
  ),
});

/** End one paused step as done or failed, whatever its siblings are doing. A refusal (the step moved
 *  on, a twin execution shares its id, KAS's own decline) shows the server's sentence. */
export const endRunStep = apiAction<StepAddress & RunStepEndRequest, { ok: boolean }>({
  name: "runs.end_step",
  effect: "write",
  request: ({ workflowID, nodePath, status }) => ({
    method: "POST",
    path: `${runStepURL(workflowID, nodePath)}/end`,
    body: { status },
  }),
  error: errorAbout(
    ({ workflowID }) => onRun(workflowID),
    (_args, err) => serverSentence(err) ?? "Couldn't end the step",
  ),
  onSuccess: (_res, { workflowID }) => {
    rereadAfterVerb(workflowID);
  },
});

export const extendRunRepeat = apiAction<
  { workflowID: string; nodeID: string; iterations: number },
  { ok: boolean }
>({
  name: "runs.extend",
  effect: "write",
  request: ({ workflowID, nodeID, iterations }) => ({
    method: "POST",
    path: `/api/runs/${encodeURIComponent(workflowID)}/extend`,
    body: { node_id: nodeID, iterations },
  }),
  error: errorAbout(
    ({ workflowID }) => onRun(workflowID),
    (_args, err) => serverSentence(err) ?? "Couldn't add passes",
  ),
  onSuccess: (_res, { workflowID }) => {
    rereadAfterVerb(workflowID);
  },
});

export const finishRunRepeat = apiAction<{ workflowID: string; nodeID: string }, { ok: boolean }>({
  name: "runs.finish_loop",
  effect: "write",
  request: ({ workflowID, nodeID }) => ({
    method: "POST",
    path: `/api/runs/${encodeURIComponent(workflowID)}/finish-loop`,
    body: { node_id: nodeID },
  }),
  error: errorAbout(
    ({ workflowID }) => onRun(workflowID),
    (_args, err) => serverSentence(err) ?? "Couldn't end the loop",
  ),
  onSuccess: (_res, { workflowID }) => {
    rereadAfterVerb(workflowID);
  },
});

/** Delete a run and its on-disk state, from any status (KAS cancels a live run first). The one
 *  run verb that cannot be undone, so the caller confirms first (`modals.ts`). */
export const deleteRun = apiAction<string, { ok: boolean }>({
  name: "runs.delete",
  effect: "write",
  request: (workflowID) => ({
    method: "DELETE",
    path: `/api/runs/${encodeURIComponent(workflowID)}`,
  }),
  error: errorAbout(onRun, "Could not delete the run"),
});
