// What a tab's × says closing it does: its tooltip and the row's description. DOM-free.

import type { TabKind } from "./types.js";

/** The tab facts the words depend on: a closed Bot survives a close under any retention. */
export interface ClosingTab {
  readonly kind: TabKind;
  readonly bot: boolean;
  /** False for a view, whose close tears nothing down. */
  readonly owns: boolean;
}

export interface CloseWords {
  readonly text: string;
  /** Whether the close deletes the chat, which the × shows in the danger tone. */
  readonly deletes: boolean;
}

/** A chat says where it goes under chat retention (`retained`), plus the running-turn sentence
 *  while its turn runs (`turnRunning`); a view only closes. */
export function closeWords(tab: ClosingTab, retained: boolean, turnRunning: boolean): CloseWords {
  if (tab.kind !== "chat") {
    return { text: tab.owns ? "Close tab" : "Close view", deletes: false };
  }
  const deletes = !retained && !tab.bot;
  const outcome = deletes ? "Close and delete" : "Close (kept in History)";
  return { text: turnRunning ? `${outcome}\nClosing stops the running turn.` : outcome, deletes };
}
