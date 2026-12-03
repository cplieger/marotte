// Deleting a chat that has no open tab for good: the one door the History page's chat rows and the
// sidebar History section's closed rows share, so both ask the same question and send the same delete.

import { loadBotSetup } from "./actions/bots.js";
import { deleteChat as deleteChatAction, loadSessions } from "./actions/chat.js";
import { retryNetwork } from "./actions/index.js";
import { serverImpactOf } from "./actions/close-impact.js";
import { deleteStopsWork } from "./close-busy.js";
import { confirm } from "./confirm.js";
import { formatSize } from "./files-shared.js";
import { beginHistoryDelete, type DeleteIntent } from "./history-delete.js";
import { actionNotice } from "./notice-subject.js";
import { descendantChatsOf } from "./tabs.js";
import type { WorkflowRun } from "./types.js";
import type { BotSetup, CloseImpact } from "./wire/types.gen.js";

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

/** The delete's refusal when the Bot's setup moved past the spec version its confirm named. */
const BOT_CHANGED = "bot_changed";
/** The delete's refusal when another record now holds the id the confirm named. */
const CHAT_REPLACED = "chat_replaced";

/** What deleting a Bot removes beyond a chat's history: every rule, on or off, and its whole memory folder, naming the
 *  memory file's size as the read found it; with no setup read, both without numbers. */
function botHoldings(setup: BotSetup | null): string {
  if (setup === null) {
    return " Deleting also removes this Bot's rules and anything in its memory folder.";
  }
  const rules = setup.bot?.rules?.length ?? 0;
  const file =
    setup.memory_file === undefined
      ? ""
      : `, including a memory file of ${formatSize(setup.memory_file.bytes)} when last read`;
  return rules === 0
    ? ` Deleting removes anything in this Bot's memory folder${file}.`
    : ` Deleting removes this Bot's ${String(rules)} ${rules === 1 ? "rule" : "rules"} and anything in its memory folder${file}.`;
}

/** What the confirm says about the runs the chat launched; `null` is an inventory that could not be read. */
function runsLine(runCount: number | null): string {
  if (runCount === null) {
    return " It also deletes every workflow run it started, which marotte could not list.";
  }
  return runCount === 0
    ? ""
    : ` It also deletes the ${runCount === 1 ? "workflow run" : `${String(runCount)} workflow runs`} it started.`;
}

/** The name a Bot's confirm uses: the setup's, read with the version the delete sends, else the row's. */
function nameOf(setup: BotSetup | null, title: string): string {
  return setup !== null && setup.name !== "" ? setup.name : title;
}

/**
 * Ask, then run `delete_chat`: the chat file, its `runCount` runs (`null` when they could not be listed), its KAS
 * session chain, and the chat tabs under its tabs, whose work the confirm names. For a Bot (`bot`), the confirm
 * also names its rules and notes folder from `GET /api/bots/{id}/setup`, without numbers when that read fails,
 * since History's Delete is the only way to remove a Bot. Not recoverable. True when gone; `onGone` also runs when
 * a later Retry deletes it.
 */
export function confirmDeleteChat(
  chatID: string,
  title: string,
  runCount: number | null,
  bot: boolean,
  onGone: () => void = () => undefined,
): Promise<boolean> {
  return askDelete(beginHistoryDelete(), { chatID, title, bot, onGone }, runCount);
}

/** `confirmDeleteChat` for a caller holding no run list: reads `/api/sessions` for the runs the
 *  confirm names, and asks nothing when that read fails, since the confirm could not say them. */
export async function deleteClosedChat(
  chatID: string,
  title: string,
  bot: boolean,
  onGone: () => void = () => undefined,
): Promise<boolean> {
  const intent = beginHistoryDelete();
  const listed = await loadSessions.dispatch(undefined);
  if (listed === null || !intent.current()) {
    return false;
  }
  const runCount =
    listed.runs_state === "unavailable" ? null : (runsLaunched(listed.runs).get(chatID) ?? 0);
  return askDelete(intent, { chatID, title, bot, onGone }, runCount);
}

/** The chat a Delete press is about. */
interface Target {
  readonly chatID: string;
  readonly title: string;
  readonly bot: boolean;
  readonly onGone: () => void;
}

/** What the delete sends: the work its confirm named and, for a Bot whose setup was read, the record and spec
 *  version that read came from. */
interface Named {
  readonly impact: CloseImpact;
  readonly setup: BotSetup | null;
}

async function askDelete(
  intent: DeleteIntent,
  target: Target,
  runCount: number | null,
): Promise<boolean> {
  const setup = target.bot ? await loadBotSetup.dispatch(target.chatID) : null;
  if (!intent.current()) {
    return false;
  }
  const name = nameOf(setup, target.title);
  const holdings = target.bot ? botHoldings(setup) : "";
  const stops = deleteStopsWork(descendantChatsOf(target.chatID));
  const ok = await confirm({
    title: target.bot ? "Delete this Bot?" : "Delete this conversation?",
    body: `"${name}" and its stored history are removed for good.${holdings}${runsLine(runCount)}${
      stops.text === "" ? "" : ` ${stops.text}`
    }`,
    confirmLabel: "Delete",
    variant: "destructive",
  });
  return ok && intent.current() && deleteChatAsked(intent, target, { impact: stops.impact, setup });
}

/** Send the delete with what the confirm named. A stale confirm (another device changed what the delete stops in
 *  the chats under its tabs, or the Bot) asks again unless a later press has begun, and each answer is a person's,
 *  so the loop needs no cap. The tab is not closed here: the membership coordinator closes tabs for a deleted chat
 *  under the same lock. */
async function deleteChatAsked(
  intent: DeleteIntent,
  target: Target,
  first: Named,
): Promise<boolean> {
  let named = first;
  for (;;) {
    const sent = named;
    const bot = sent.setup?.bot;
    const args = {
      id: target.chatID,
      impact: sent.impact,
      ...(bot === undefined || bot === null || sent.setup === null
        ? {}
        : { specVersion: bot.spec_version, createdAt: sent.setup.created_at }),
    };
    const outcome = await deleteChatAction.dispatch(args).outcome;
    if (outcome.status !== "error") {
      const gone = outcome.status === "success";
      if (gone) {
        target.onGone();
      }
      return gone;
    }
    if (!intent.current()) {
      return false;
    }
    if (outcome.error.code === CHAT_REPLACED) {
      actionNotice(
        target.chatID,
        "This Bot was deleted elsewhere, so nothing was deleted.",
        "error",
      );
      return false;
    }
    if (outcome.error.code === BOT_CHANGED) {
      const setup = await loadBotSetup.dispatch(target.chatID);
      if (!intent.current()) {
        return false;
      }
      const yes = await confirm({
        title: `Delete "${nameOf(setup, target.title)}" anyway?`,
        body: `This Bot changed since you were asked.${botHoldings(setup)}`,
        confirmLabel: "Delete",
        variant: "destructive",
      });
      if (!yes || !intent.current()) {
        return false;
      }
      named = { impact: sent.impact, setup };
      continue;
    }
    const server = serverImpactOf(outcome.error);
    if (server === undefined) {
      if (outcome.error.code !== "cancelled") {
        // The Retry is a press of its own, so it goes through the same re-asks as the first send.
        const retry = retryNetwork(outcome.error)
          ? {
              onClick: () => {
                void deleteChatAsked(beginHistoryDelete(), target, sent);
              },
            }
          : undefined;
        actionNotice(
          target.chatID,
          `Could not delete chat: ${outcome.error.message}`,
          "error",
          retry,
        );
      }
      return false;
    }
    const again = deleteStopsWork(descendantChatsOf(target.chatID), {
      sent: sent.impact,
      server,
    });
    const yes = await confirm({
      title: `Delete "${nameOf(sent.setup, target.title)}" anyway?`,
      body: `What deleting it also stops changed.${again.text === "" ? "" : ` ${again.text}`}`,
      confirmLabel: "Delete",
      variant: "destructive",
    });
    if (!yes || !intent.current()) {
      return false;
    }
    named = { impact: again.impact, setup: sent.setup };
  }
}
