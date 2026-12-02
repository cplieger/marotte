// Deleting a chat that has no open tab for good: the one door the History page's chat rows and the
// sidebar History section's closed rows share, so both ask the same question and send the same delete.

import { loadBotSetup } from "./actions/bots.js";
import { deleteChat as deleteChatAction, loadSessions } from "./actions/chat.js";
import { retryNetwork } from "./actions/index.js";
import { serverImpactOf } from "./actions/close-impact.js";
import { deleteStopsWork } from "./close-busy.js";
import { confirm } from "./confirm.js";
import { formatSize } from "./files-shared.js";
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

/** What deleting a Bot removes beyond a chat's history: every rule, on or off, and its memory file whenever one
 *  exists, an empty one included; with no setup read, both without numbers. */
function botHoldings(setup: BotSetup | null): string {
  if (setup === null) {
    return " Deleting also removes this Bot's rules and its memory file.";
  }
  const rules = setup.bot?.rules?.length ?? 0;
  const parts: string[] = [];
  if (rules > 0) {
    parts.push(`${String(rules)} ${rules === 1 ? "rule" : "rules"}`);
  }
  if (setup.memory_file !== undefined) {
    parts.push(`memory file, ${formatSize(setup.memory_file.bytes)}`);
  }
  return parts.length === 0 ? "" : ` Deleting removes this Bot's ${parts.join(" and its ")}.`;
}

/** The latest Delete pressed on either History surface. A press whose reads answer after a later
 *  press asks nothing, so a late read never retitles or rebinds the later press's confirm. */
let latestIntent = 0;

/**
 * Ask, then run `delete_chat`: the chat file, its `runCount` runs, its KAS session chain, and the
 * chat tabs under its tabs, whose work the confirm names. For a Bot (`bot`), the confirm also names
 * its rules and memory file from `GET /api/bots/{id}`, without numbers when that read fails, since
 * History's Delete is the only way to remove a Bot. Not recoverable. True when gone.
 */
export function confirmDeleteChat(
  chatID: string,
  title: string,
  runCount: number,
  bot: boolean,
): Promise<boolean> {
  return askDelete(++latestIntent, chatID, title, runCount, bot);
}

async function askDelete(
  intent: number,
  chatID: string,
  title: string,
  runCount: number,
  bot: boolean,
): Promise<boolean> {
  const setup = bot ? await loadBotSetup.dispatch(chatID) : null;
  if (intent !== latestIntent) {
    return false;
  }
  const holdings = bot ? botHoldings(setup) : "";
  const runs =
    runCount === 0
      ? ""
      : ` It also deletes the ${runCount === 1 ? "workflow run" : `${String(runCount)} workflow runs`} it started.`;
  const stops = deleteStopsWork(descendantChatsOf(chatID));
  const ok = await confirm({
    title: bot ? "Delete this Bot?" : "Delete this conversation?",
    body: `"${title}" and its stored history are removed for good.${holdings}${runs}${
      stops.text === "" ? "" : ` ${stops.text}`
    }`,
    confirmLabel: "Delete",
    variant: "destructive",
  });
  return ok && deleteChatAsked(intent, chatID, title, stops.impact, setup?.bot?.spec_version);
}

/** `confirmDeleteChat` for a caller holding no run list: reads `/api/sessions` for the runs the
 *  confirm names, and asks nothing when that read fails, since the confirm could not say them. */
export async function deleteClosedChat(
  chatID: string,
  title: string,
  bot: boolean,
): Promise<boolean> {
  const intent = ++latestIntent;
  const listed = await loadSessions.dispatch(undefined);
  if (listed === null || intent !== latestIntent) {
    return false;
  }
  return askDelete(intent, chatID, title, runsLaunched(listed.runs).get(chatID) ?? 0, bot);
}

/** Send the delete with what the confirm named: the work it stops in the chats under its tabs and, for a Bot whose
 *  setup was read, the spec version its rule count came from. A stale confirm (another device changed either) asks
 *  again unless a later press (`intent`) has asked since, and each answer is a person's, so the loop needs no cap.
 *  The tab is not closed here: the membership coordinator closes tabs for a deleted chat under the same lock. */
async function deleteChatAsked(
  intent: number,
  chatID: string,
  title: string,
  named: CloseImpact,
  version: number | undefined,
): Promise<boolean> {
  let impact = named;
  let specVersion = version;
  for (;;) {
    const args = { id: chatID, impact, ...(specVersion === undefined ? {} : { specVersion }) };
    const outcome = await deleteChatAction.dispatch(args).outcome;
    if (outcome.status !== "error") {
      return outcome.status === "success";
    }
    if (outcome.error.code === BOT_CHANGED) {
      if (intent !== latestIntent) {
        return false;
      }
      const setup = await loadBotSetup.dispatch(chatID);
      if (intent !== latestIntent) {
        return false;
      }
      const yes = await confirm({
        title: `Delete "${title}" anyway?`,
        body: `This Bot changed since you were asked.${botHoldings(setup)}`,
        confirmLabel: "Delete",
        variant: "destructive",
      });
      if (!yes) {
        return false;
      }
      specVersion = setup?.bot?.spec_version;
      continue;
    }
    const server = serverImpactOf(outcome.error);
    if (server === undefined) {
      if (outcome.error.code !== "cancelled") {
        // The Retry is a press of its own, so it goes through the same re-asks as the first send.
        const sent = { impact, specVersion };
        const retry = retryNetwork(outcome.error)
          ? {
              onClick: () => {
                void deleteChatAsked(++latestIntent, chatID, title, sent.impact, sent.specVersion);
              },
            }
          : undefined;
        actionNotice(chatID, `Could not delete chat: ${outcome.error.message}`, "error", retry);
      }
      return false;
    }
    if (intent !== latestIntent) {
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
