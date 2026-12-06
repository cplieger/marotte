// Deleting a chat that has no open tab for good: the one door the History page's chat rows and the
// sidebar History section's closed rows share, so both ask the same question and send the same delete.

import { deleteChat as deleteChatAction } from "./actions/chat.js";
import { retryNetwork } from "./actions/index.js";
import { serverImpactOf } from "./actions/close-impact.js";
import { deleteStopsWork } from "./close-busy.js";
import { confirm } from "./confirm.js";
import { actionNotice } from "./notice-subject.js";
import { descendantChatsOf } from "./tabs.js";
import type { WorkflowRun } from "./types.js";
import type { CloseImpact, SessionListResponse } from "./wire/types.gen.js";

/** How many of `runs` each chat launched, by chat id; deleting a chat deletes them too. */
export function runsLaunched(runs: readonly WorkflowRun[]): Map<string, number> {
  const launched = new Map<string, number>();
  for (const r of runs) {
    const parent = r.parent_chat_id ?? "";
    if (parent !== "") {
      launched.set(parent, (launched.get(parent) ?? 0) + 1);
    }
  }
  return launched;
}

/**
 * Ask, then run `delete_chat`: the chat file, the runs it launched, its KAS session chain, and the
 * chat tabs under its tabs, whose work the confirm names. Not recoverable. True when gone.
 * `runCount` undefined names the runs without a count (no run list was read); null says the count
 * is unknown, since the run list was read and answered unavailable.
 */
export async function confirmDeleteChat(
  chatID: string,
  title: string,
  runCount: number | null | undefined,
): Promise<boolean> {
  const runs =
    runCount === undefined
      ? " It also deletes any workflow runs it started."
      : runCount === null
        ? " It also deletes any workflow runs it started; the run list could not be read, so how many is unknown."
        : runCount === 0
          ? ""
          : ` It also deletes the ${runCount === 1 ? "workflow run" : `${String(runCount)} workflow runs`} it started.`;
  const stops = deleteStopsWork(descendantChatsOf(chatID));
  const ok = await confirm({
    title: "Delete this conversation?",
    body: `"${title}" and its stored history are removed for good.${runs}${
      stops.text === "" ? "" : ` ${stops.text}`
    }`,
    confirmLabel: "Delete",
    variant: "destructive",
  });
  return ok && deleteChatAsked(chatID, title, stops.impact);
}

/** `runsLaunched` over a session list, or null when its run list was answered unavailable: the
 *  empty `runs` then says nothing about any chat's runs. */
export function runsLaunchedIn(
  listed: Pick<SessionListResponse, "runs" | "runs_state">,
): Map<string, number> | null {
  return listed.runs_state === "unavailable" ? null : runsLaunched(listed.runs);
}

/** A chat's count from `runsLaunchedIn`: null (unknown) when the run list was answered unavailable. */
export function runCountIn(
  launched: ReadonlyMap<string, number> | null,
  chatID: string,
): number | null {
  return launched === null ? null : (launched.get(chatID) ?? 0);
}

/** `confirmDeleteChat` for a caller holding no run list. It reads none, so the confirm opens at
 *  once: the full `/api/sessions` read waits on the engine's session list, which a busy engine can
 *  hold for minutes. */
export function deleteClosedChat(chatID: string, title: string): Promise<boolean> {
  return confirmDeleteChat(chatID, title, undefined);
}

/** Send the delete with what the confirm named; a stale confirm (another device changed what the delete stops in
 *  the chats under its tabs) asks again on the merge, and each answer is a person's, so the loop needs no cap.
 *  The tab is not closed here: the membership coordinator closes tabs for a deleted chat under the same lock. */
async function deleteChatAsked(
  chatID: string,
  title: string,
  named: CloseImpact,
): Promise<boolean> {
  let impact = named;
  for (;;) {
    const args = { id: chatID, impact };
    const outcome = await deleteChatAction.dispatch(args).outcome;
    if (outcome.status !== "error") {
      return outcome.status === "success";
    }
    const server = serverImpactOf(outcome.error);
    if (server === undefined) {
      if (outcome.error.code !== "cancelled") {
        const retry = retryNetwork(outcome.error)
          ? {
              onClick: () => {
                void deleteChatAction.dispatch(args);
              },
            }
          : undefined;
        actionNotice(chatID, `Could not delete chat: ${outcome.error.message}`, "error", retry);
      }
      return false;
    }
    const again = deleteStopsWork(descendantChatsOf(chatID), { sent: impact, server });
    const yes = await confirm({
      title: `Delete "${title}" anyway?`,
      body: `What deleting it also stops changed.${again.text === "" ? "" : ` ${again.text}`}`,
      confirmLabel: "Delete",
      variant: "destructive",
    });
    if (!yes) {
      return false;
    }
    impact = again.impact;
  }
}
