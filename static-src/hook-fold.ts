// Which hook cards a reader sees: a row, folded into a hooks badge, or hidden. The one owner of
// that decision; every hook visibility question routes here. internal/chat/hook_visibility.go is its server twin, so
// find-in-chat counts no hook this hides. DOM-free at import: block-window.ts reads it under Node, so the badge
// and its popover live in hook-badge.ts.

import type { ToolStatus } from "./types.js";
import type { HookRefusal } from "./wire/types.gen.js";

/** The fields of a settled hook call the rules read. */
interface HookFacts {
  readonly status: ToolStatus;
  readonly output?: string | undefined;
  /** The server's mark that the output printed before a bound cut it. */
  readonly printed?: boolean | undefined;
  readonly hook_trigger?: string | undefined;
  readonly hook_plugin?: string | undefined;
}

/** A hook's settled facts: the result's status, and its output with its printed mark where it has one, else the
 *  call's (the twin of internal/chat/hook_visibility.go hookQuiet's read). */
export function settledHookFacts(
  call: HookFacts,
  result:
    | { readonly status: ToolStatus; readonly output?: string; readonly printed?: boolean }
    | undefined,
): HookFacts {
  if (result === undefined) {
    return call;
  }
  const own = (result.output ?? "") !== "";
  return {
    status: result.status,
    output: own ? result.output : call.output,
    printed: own ? result.printed : call.printed,
    hook_trigger: call.hook_trigger,
  };
}

// kiro-cli's default for hooks.showStatus, held until the settings read answers.
let statusShown = true;
const listeners = new Set<() => void>();

/** kiro-cli's hooks.showStatus as last adopted. */
export function hookStatusShown(): boolean {
  return statusShown;
}

/** Adopt hooks.showStatus; a change runs every `onHookVisibility` listener. */
export function setHookStatusShown(shown: boolean): void {
  if (shown === statusShown) {
    return;
  }
  statusShown = shown;
  for (const fn of listeners) {
    fn();
  }
}

/** Run fn whenever hooks.showStatus changes, until the returned function is called. */
export function onHookVisibility(fn: () => void): () => void {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

/** A hook that ran, passed and printed nothing. Every other hook keeps its row whatever the switch says. */
export function hookQuiet(call: HookFacts): boolean {
  return call.status === "completed" && call.printed !== true && (call.output ?? "").trim() === "";
}

/** Where a hook that fires for one tool call sits beside that call's card: before it runs, or once its card exists. */
type HookCallSeat = "" | "before" | "after";

// PermissionRequest runs inside the call's permission check, after its card exists.
const HOOK_CALL_SEATS: ReadonlyMap<string, HookCallSeat> = new Map([
  ["PreToolUse", "before"],
  ["PermissionRequest", "after"],
  ["PostToolUse", "after"],
]);

/** The seat of a hook fired by `trigger`; "" for a trigger that fires for no single call, or an unresolved one. */
export function hookCallSeat(trigger: string | undefined): HookCallSeat {
  return trigger === undefined ? "" : (HOOK_CALL_SEATS.get(trigger) ?? "");
}

/** A hook that gates one tool call. An unresolved trigger is not one. */
export function isToolTriggerHook(call: HookFacts): boolean {
  return hookCallSeat(call.hook_trigger) !== "";
}

/** Whether a hook's entry draws a card, and so whether the chat's ledger counts it: every hook while the switch is on,
 *  else only one that failed or printed. */
export function hookRenders(call: HookFacts, showStatus: boolean): boolean {
  return showStatus || !hookQuiet(call);
}

/** Stamp the hook facts a group reads off a mounted card; the outcome is `data-outcome`, written by the card. */
export function stampHookCard(card: HTMLElement, call: Partial<HookFacts>): void {
  if (card.dataset["kind"] !== "hook") {
    return;
  }
  // One-way: a later frame carrying no output does not make a hook that printed quiet.
  if (call.printed === true || (call.output ?? "").trim() !== "") {
    card.dataset["hookPrinted"] = "1";
  }
  if (call.hook_plugin !== undefined && call.hook_plugin !== "") {
    card.dataset["hookPlugin"] = call.hook_plugin;
  }
  if (call.hook_trigger !== undefined) {
    card.dataset["hookTrigger"] = call.hook_trigger;
    card.toggleAttribute("data-hook-gates", isToolTriggerHook(call as HookFacts));
  }
}

/** The claim-row line of a call a hook refused (`internal/marotte` `HookRefusalOf` reads it off the result). */
export function hookRefusalLine(refusal: HookRefusal): string {
  return refusal.hook === undefined || refusal.hook === ""
    ? "Blocked by a hook"
    : `Blocked by a hook: ${refusal.hook}`;
}

/** What a group shows of its members: the rows, the hooks folded into its badge, and the cards that are no hook. */
export interface HookFold {
  readonly rows: HTMLElement[];
  readonly folded: HTMLElement[];
  readonly work: HTMLElement[];
  /** Rows of a group with no work: quiet hooks that gate no tool call, which the nearest group with work in the
   *  same container may fold (`foldStrayHook`); a row until one does. */
  readonly strays: HTMLElement[];
  /** Quiet tool-trigger hooks of a group with no work, in `rows` whether shown or not: the delegate's or run's card
   *  that call started may fold them (`tool-group.ts` `setHookHosts`). A row while hook status shows, else hidden. */
  readonly gated: HTMLElement[];
  /** Every hook a badge may list, in member order: the folded ones and, while hook status shows, the hook rows. */
  readonly listed: HTMLElement[];
}

/** Hide or show each member per the hook rules and return what is left as rows and folded hooks. */
export function foldGroupHooks(members: readonly HTMLElement[]): HookFold {
  const work = members.filter((c) => c.dataset["kind"] !== "hook");
  const rows: HTMLElement[] = [];
  const folded: HTMLElement[] = [];
  const strays: HTMLElement[] = [];
  const gated: HTMLElement[] = [];
  const listed: HTMLElement[] = [];
  for (const c of members) {
    const fate = hookFate(c, work.length > 0);
    const row = fate === "row" || fate === "stray" || (fate === "gated" && statusShown);
    c.hidden = !row;
    c.toggleAttribute("data-hook-folded", fate === "folded");
    if (row || fate === "gated") {
      rows.push(c);
    } else if (fate === "folded") {
      folded.push(c);
    }
    if (fate === "stray") {
      strays.push(c);
    }
    if (fate === "gated") {
      gated.push(c);
    }
    if (fate === "folded" || (row && statusShown && c.dataset["kind"] === "hook")) {
      listed.push(c);
    }
  }
  return { rows, folded, work, strays, gated, listed };
}

/** Fold a stray into another group's badge, or give it back its row. */
export function foldStrayHook(card: HTMLElement, folded: boolean): void {
  card.hidden = folded;
  card.toggleAttribute("data-hook-folded", folded);
}

/** A hook that failed or printed is a row. With no non-hook card a quiet tool-trigger hook is gated. Any other quiet
 *  hook hides with status off; with it on, it folds beside a non-hook card, refused or not (a refusal shows on its
 *  call's card, `hookRefusalLine`), and with none it is a stray that `placeStrays` may fold. */
function hookFate(
  c: HTMLElement,
  hasWork: boolean,
): "row" | "folded" | "hidden" | "stray" | "gated" {
  const quiet =
    c.dataset["kind"] === "hook" &&
    c.dataset["outcome"] === "ok" &&
    c.dataset["hookPrinted"] === undefined;
  if (!quiet) {
    return "row";
  }
  if (!hasWork && c.hasAttribute("data-hook-gates")) {
    return "gated";
  }
  if (!statusShown) {
    return "hidden";
  }
  return hasWork ? "folded" : "stray";
}
