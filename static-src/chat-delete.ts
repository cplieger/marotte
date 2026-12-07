// Deleting a chat that has no open tab for good: the one door the History page's chat rows and the
// sidebar History section's closed rows share, so both ask the same question and send the same delete.

import { loadBotSetup } from "./actions/bots.js";
import { type DeleteGuard, deleteChat as deleteChatAction, loadSessions } from "./actions/chat.js";
import { retryNetwork } from "./actions/index.js";
import { serverImpactOf } from "./actions/close-impact.js";
import { deleteStopsWork } from "./close-busy.js";
import { confirm } from "./confirm.js";
import { formatSize } from "./files-shared.js";
import { beginHistoryDelete, type DeleteIntent } from "./history-delete.js";
import { actionNotice } from "./notice-subject.js";
import { descendantChatsOf } from "./tabs.js";
import type { WorkflowRun } from "./types.js";
import type { BotSetup, CloseImpact, SessionListResponse } from "./wire/types.gen.js";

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
/** The delete's refusal when no record is left at the id the confirm named. */
const CHAT_GONE = "chat_not_found";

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

/** What the confirm says about the runs the chat launched: every one, a later launch included, with the count the
 *  inventory read as observed; `null` is an inventory that could not be read. */
function runsLine(runCount: number | null): string {
  if (runCount === null) {
    return " It also deletes every workflow run it started, which marotte could not list.";
  }
  return ` It also deletes every workflow run it started, ${runCount === 0 ? "none" : String(runCount)} when last listed.`;
}

/** A Bot's setup read: the setup, a definitive 404 (no Bot at the id), or a failure that says nothing. */
type SetupRead =
  | { readonly kind: "read"; readonly setup: BotSetup }
  | { readonly kind: "gone" }
  | { readonly kind: "failed" };

async function readSetup(id: string): Promise<SetupRead> {
  const outcome = await loadBotSetup.dispatch(id).outcome;
  if (outcome.status === "success") {
    return { kind: "read", setup: outcome.value };
  }
  return outcome.status === "error" && outcome.error.status === 404
    ? { kind: "gone" }
    : { kind: "failed" };
}

/** What the refusals call the pressed record. */
function kindOf(target: Target): string {
  return target.bot ? "Bot" : "conversation";
}

/** Nothing was deleted: the pressed record is gone from its id. */
function deletedElsewhere(target: Target): false {
  actionNotice(
    target.chatID,
    `This ${kindOf(target)} was deleted elsewhere, so nothing was deleted.`,
    "error",
  );
  return false;
}

/** Nothing was deleted: another record holds the pressed record's id now. */
function replacedElsewhere(target: Target): false {
  actionNotice(
    target.chatID,
    `Another chat now holds this ${kindOf(target)}'s place, so nothing was deleted.`,
    "error",
  );
  return false;
}

/** The name a Bot's confirm uses: the setup's, read with the version the delete sends, else the row's. */
function nameOf(setup: BotSetup | null, title: string): string {
  return setup !== null && setup.name !== "" ? setup.name : title;
}

/**
 * Ask, then run `delete_chat`: the chat file, its `runCount` runs (`null` when they could not be listed), its KAS
 * session chain, and the chat tabs under its tabs, whose work the confirm names. For a Bot (`bot`), the confirm
 * also names its rules and notes folder from `GET /api/bots/{id}/setup`, without numbers when that read fails,
 * since History's Delete is the only way to remove a Bot. Every delete names `record`, the row's `Chat.Record`, and
 * its kind through every re-ask and Retry, so it never removes another record at the id. Not recoverable. True when
 * gone; `onGone` also runs when a later Retry deletes it.
 */
export function confirmDeleteChat(
  chatID: string,
  title: string,
  runCount: number | null,
  bot: boolean,
  record: string,
  onGone: () => void = () => undefined,
): Promise<boolean> {
  return askDelete(beginHistoryDelete(), { chatID, title, bot, record, onGone }, runCount);
}

/** `confirmDeleteChat` for a caller holding no run list, pinned to the `record` and kind its row was closed with:
 *  reads `/api/sessions` for the runs the confirm names, and asks nothing when that read fails, since the confirm
 *  could not say them, or when it lists another record or kind at the id. */
export async function deleteClosedChat(
  chatID: string,
  title: string,
  bot: boolean,
  record: string,
  onGone: () => void = () => undefined,
): Promise<boolean> {
  const intent = beginHistoryDelete();
  const target: Target = { chatID, title, bot, record, onGone };
  const listed = await loadSessions.dispatch(undefined);
  if (listed === null || !intent.current()) {
    return false;
  }
  const row = listed.sessions.find((s) => s.chat_id === chatID);
  if (row !== undefined && (row.record !== record || (row.bot === true) !== bot)) {
    return replacedElsewhere(target);
  }
  return askDelete(intent, target, runCountIn(runsLaunchedIn(listed), chatID));
}

/** The chat a Delete press is about. */
interface Target {
  readonly chatID: string;
  readonly title: string;
  readonly bot: boolean;
  /** The row's `Chat.Record` at the press; the delete is pinned to it. */
  readonly record: string;
  readonly onGone: () => void;
}

/** What the delete sends: the work its confirm named, the setup that confirm showed (null when its read failed),
 *  and the guard: the target's record and kind, at that setup's spec version when it was read. */
interface Named {
  readonly impact: CloseImpact;
  readonly setup: BotSetup | null;
  readonly guard: DeleteGuard;
}

/** The target's guard: its record and kind, at the spec version of the setup the confirm showed when it was read. */
function guardOf(target: Target, setup: BotSetup | null): DeleteGuard {
  const version = setup?.bot?.spec_version;
  const guard = { record: target.record, bot: target.bot };
  return version === undefined ? guard : { ...guard, specVersion: version };
}

async function askDelete(
  intent: DeleteIntent,
  target: Target,
  runCount: number | null,
): Promise<boolean> {
  const read = target.bot ? await readSetup(target.chatID) : null;
  if (!intent.current()) {
    return false;
  }
  if (read?.kind === "gone") {
    return deletedElsewhere(target);
  }
  const setup = read?.kind === "read" ? read.setup : null;
  if (setup !== null && setup.record !== target.record) {
    // The row the person pressed is another record than the one at the id now.
    return replacedElsewhere(target);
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
  const named: Named = { impact: stops.impact, setup, guard: guardOf(target, setup) };
  return ok && intent.current() && deleteChatAsked(intent, target, named);
}

/** `runsLaunched` over a session list, or null when its run list was answered unavailable: the
 *  empty `runs` then says nothing about any chat's runs. */
export function runsLaunchedIn(
  listed: Pick<SessionListResponse, "runs" | "runs_state">,
): Map<string, number> | null {
  return listed.runs_state === "unavailable" ? null : runsLaunched(listed.runs);
}

/** A chat's count from `runsLaunchedIn`: null (unknown) when the run list was not read. */
export function runCountIn(
  launched: ReadonlyMap<string, number> | null,
  chatID: string,
): number | null {
  return launched === null ? null : (launched.get(chatID) ?? 0);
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
    const args = { id: target.chatID, impact: sent.impact, guard: sent.guard };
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
      return replacedElsewhere(target);
    }
    if (outcome.error.code === CHAT_GONE) {
      return deletedElsewhere(target);
    }
    if (outcome.error.code === BOT_CHANGED) {
      const read = await readSetup(target.chatID);
      if (!intent.current()) {
        return false;
      }
      const setup = read.kind === "read" ? read.setup : null;
      if (read.kind === "gone") {
        return deletedElsewhere(target);
      }
      if (setup !== null && setup.record !== target.record) {
        return replacedElsewhere(target);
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
      // A failed re-read keeps the record and drops the version the person no longer saw.
      named = { impact: sent.impact, setup, guard: guardOf(target, setup) };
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
    named = { ...sent, impact: again.impact };
  }
}
