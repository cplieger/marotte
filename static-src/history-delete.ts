// The one sequence of Delete presses on History, the page's chat, Bot and run rows and the sidebar section's closed
// rows alike: they share one confirm, so a press whose reads answer after a later press must ask and send nothing.

let latest = 0;

/** One Delete press: `current()` is true until a later press begins. */
export interface DeleteIntent {
  current(): boolean;
}

/** Begin a Delete press, superseding every earlier one. Check `current()` after each await, before a confirm and
 *  before a dispatch. */
export function beginHistoryDelete(): DeleteIntent {
  const mine = ++latest;
  return { current: () => mine === latest };
}
