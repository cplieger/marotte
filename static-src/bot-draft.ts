// A Bot draft's fields before Create bot (design.md §9.3): the screens' own state until the server holds them, kept
// per chat in memory and shared by the simple setup and the Advanced page, so moving between the two, or leaving the
// draft's tab and coming back, loses nothing, and Create bot on either sends the same command.
import { signal } from "@cplieger/reactive";
import { starterSpec } from "./rule-simple.js";
import type { BotSavePayload } from "./transport.js";
import type { BotSetup, RuleSpec } from "./wire/types.gen.js";

/** One rule of a draft; `key` names it on the screens, which have no server id for it yet. */
interface DraftRule {
  readonly key: string;
  readonly spec: RuleSpec;
}

export interface BotDraft {
  readonly goal: string;
  /** "" names the Bot from the goal. */
  readonly name: string;
  readonly steering: string;
  readonly memory: boolean;
  /** null is the setup's own pick. */
  readonly model: string | null;
  readonly effort: string | null;
  readonly supervised: boolean | null;
  readonly rules: readonly DraftRule[];
}

const NAME_CHARS = 40;
/** The name the server gives a Bot draft; a draft still holding it was never renamed. */
const DEFAULT_NAME = "New Bot";
const drafts = new Map<string, BotDraft>();
/** Moves on every write to `drafts`, so a reader of `watchAnyDraftTyped` hears it. */
const written = signal(0);
let keys = 0;

/** A key no other rule on either screen holds. */
export function mintRuleKey(): string {
  return `k${String(++keys)}`;
}

function newDraft(): BotDraft {
  return {
    goal: "",
    name: "",
    steering: "",
    memory: true,
    model: null,
    effort: null,
    supervised: null,
    rules: [{ key: mintRuleKey(), spec: starterSpec() }],
  };
}

/** The draft for `chatID`, a new one stored on first read so its rule keys hold across reads. */
export function draftFor(chatID: string): BotDraft {
  let d = drafts.get(chatID);
  if (d === undefined) {
    d = newDraft();
    drafts.set(chatID, d);
  }
  return d;
}

export function setDraft(chatID: string, draft: BotDraft): void {
  drafts.set(chatID, draft);
  written.value++;
}

export function forgetDraft(chatID: string): void {
  drafts.delete(chatID);
  written.value++;
}

/** Whether closing the draft would drop text the user typed (spaces alone are nothing). */
export function draftTyped(chatID: string): boolean {
  const d = drafts.get(chatID);
  return d !== undefined && [d.goal, d.name, d.steering].some((t) => t.trim() !== "");
}

/** Whether any draft holds text the user typed; tracked. */
export function watchAnyDraftTyped(): boolean {
  // eslint-disable-next-line @typescript-eslint/no-unused-expressions
  written.value;
  return [...drafts.keys()].some(draftTyped);
}

/** A joining word a name cut on a word does not end on. */
const TRAILING_JOINER = /\s+(?:and|or|to|a|the)$/i;

/** The Bot's name: the goal's first line, cut on a word at 40 characters (a longer word is cut at 40), with any
 *  joining word left at the cut dropped. */
export function botNameFrom(goal: string): string {
  const line =
    goal
      .split("\n")
      .find((l) => l.trim() !== "")
      ?.trim() ?? "";
  const chars = Array.from(line);
  if (chars.length <= NAME_CHARS) {
    return line;
  }
  const space = chars.lastIndexOf(" ", NAME_CHARS);
  if (space <= 0) {
    return chars.slice(0, NAME_CHARS).join("");
  }
  let name = chars.slice(0, space).join("").trimEnd();
  while (TRAILING_JOINER.test(name)) {
    name = name.replace(TRAILING_JOINER, "");
  }
  return name;
}

/** The name Create bot sends: the one typed on the Advanced page, else the one its tab was given, else the goal's. */
export function draftName(d: BotDraft, s: BotSetup | null): string {
  const typed = d.name.trim();
  if (typed !== "") {
    return typed;
  }
  return s === null || s.name.trim() === "" || s.name === DEFAULT_NAME
    ? botNameFrom(d.goal)
    : s.name;
}

/** The one bot_save that starts the draft: only what the draft changed beyond the setup's own picks. */
export function draftStart(
  d: BotDraft,
  s: BotSetup,
  opID: string,
  version: number,
): BotSavePayload {
  const model = d.model ?? s.model;
  const effort = d.effort ?? s.effort;
  const supervised = d.supervised ?? s.supervised;
  return {
    name: draftName(d, s),
    goal: d.goal,
    ...(d.steering.trim() === "" ? {} : { steering: d.steering }),
    memory: d.memory,
    ...(model === "" ? {} : { model }),
    ...(effort === "" ? {} : { effort }),
    ...(supervised === s.supervised ? {} : { supervised }),
    op_id: opID,
    rules: d.rules.map((r) => ({ spec: r.spec })),
    base_version: version,
    start: true,
  };
}

// deadset:ignore DS1001 -- test seam: the module-level draft map, reached only through _resetBotSetupForTest
export function _resetDraftsForTest(): void {
  drafts.clear();
  written.value++;
}
