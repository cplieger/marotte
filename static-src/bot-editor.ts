// One editor store per Bot, shared by the simple setup and the Advanced page: `base` is the last
// record the server answered, `changes` the edits over it, keyed by field and by rule id. A read rebases the
// changes onto the record it brings and never replaces one; a save sends base with its changes and leaves only the
// edits made while it was out.
import { signal } from "@cplieger/reactive";
import {
  readBotSetup,
  saveBot,
  saveCommand,
  type BotFieldError,
  type BotSaveResult,
} from "./actions/bots.js";
import { error as toastError } from "./toast.js";
import { randomID } from "./random-id.js";
import type { BotSavePayload } from "./transport.js";
import type {
  BotImportError,
  BotImportNotice,
  BotSetup,
  RuleCond,
  RuleSpec,
  RuleStatus,
} from "./wire/types.gen.js";

/** The editable part of a Bot: its rules in order, each with its id. */
export interface Form {
  readonly name: string;
  readonly goal: string;
  readonly steering: string;
  readonly memory: boolean;
  readonly supervised: boolean;
  readonly model: string;
  readonly effort: string;
  readonly rules: readonly { readonly id: string; readonly spec: RuleSpec }[];
}

type Field = Exclude<keyof Form, "rules">;
const FIELDS: readonly Field[] = [
  "name",
  "goal",
  "steering",
  "memory",
  "supervised",
  "model",
  "effort",
];
const LABELS: Readonly<Record<Field, string>> = {
  name: "Name",
  goal: "Goal",
  steering: "Custom steering",
  memory: "Memory file",
  supervised: "Supervised",
  model: "Model",
  effort: "Effort",
};

/** A top-level member's label, its own name for one the page has no field for. */
export function fieldLabel(member: string): string {
  return Object.hasOwn(LABELS, member) ? LABELS[member as Field] : member;
}

/** One exact request: Retry resends `payload` unchanged under `key`, so the server replays its first answer. */
interface Sent {
  readonly payload: BotSavePayload;
  readonly form: Form;
  /** The base `form` was built over. */
  readonly was: Form;
  readonly base: number;
  readonly key: string;
  readonly start: boolean;
}

type SaveState =
  | { readonly kind: "idle" }
  | { readonly kind: "sending"; readonly sent: Sent }
  /** No answer: the first read sent after `after` decides whether it landed. `error` is the server's sentence, ""
   *  when nothing answered. */
  | {
      readonly kind: "unknown";
      readonly sent: Sent;
      readonly after: number;
      readonly error: string;
    }
  /** "lost": a read showed it did not land; "changed": a second 409 bot_changed. */
  | {
      readonly kind: "failed";
      readonly sent: Sent;
      readonly reason: "lost" | "changed";
      readonly error: string;
    };

/** A refused save's error; `ruleID` names the sent rule a `rules[i]…` field is under. */
export interface FieldError extends BotFieldError {
  readonly ruleID?: string;
}

/** An import's notice; `ruleID` names the imported rule a `rules[i]…` field is under. */
interface ImportNotice extends BotImportNotice {
  readonly ruleID?: string;
}

interface Changes {
  fields: Partial<Record<Field, string | boolean>>;
  /** By rule id: an edited or added rule's spec, null for a removed one. */
  rules: Map<string, RuleSpec | null>;
  /** null keeps the natural order: base's, then the added rules. */
  order: readonly string[] | null;
}

export interface Editor {
  readonly chatID: string;
  base: Form | null;
  version: number;
  /** The header rules_version last heard. */
  rulesVersion: number;
  statuses: Map<string, RuleStatus>;
  setup: BotSetup | null;
  changes: Changes;
  /** Change keys both sides changed: a field name or `rule:<id>`. */
  conflicts: Set<string>;
  /** Displayed input the form cannot hold, by control path (`rule:<id>/trigger:<tid>/at.time`). */
  invalid: Map<string, string>;
  /** The last 400 or 502 bot_supervised, or a refused import; cleared by the next edit. A field of "" is the
   *  save's own error. */
  fieldErrors: readonly FieldError[];
  /** The last import's notices, each cleared by an edit of its field. */
  importNotices: readonly ImportNotice[];
  /** The file the draft was imported from, "" for none. */
  importedFrom: string;
  /** Set by a simple-setup edit, cleared by an Advanced one. */
  autosave: boolean;
  save: SaveState;
  /** The saves answered ok since the last one that was not. */
  saved: number;
  /** A Save changes or Create Bot press made while a save was out. */
  again: boolean;
  /** The 409 bot_changed answers in a row and the read that rebases the last one. */
  changed: { readonly count: number; readonly sent: Sent; readonly after: number } | null;
  reading: boolean;
  readAgain: boolean;
  readSeq: number;
  unread: boolean;
  /** The save found the Bot deleted; the store is dropped. */
  gone: boolean;
}

const editors = new Map<string, Editor>();
const revision = signal(0);

function changed(): void {
  revision.value++;
}

/** Moves whenever any store changes; tracked. */
export function watchEditors(): number {
  return revision.value;
}

export function editorFor(chatID: string): Editor {
  let e = editors.get(chatID);
  if (e === undefined) {
    e = {
      chatID,
      base: null,
      version: 0,
      rulesVersion: 0,
      statuses: new Map(),
      setup: null,
      changes: { fields: {}, rules: new Map(), order: null },
      conflicts: new Set(),
      invalid: new Map(),
      fieldErrors: [],
      importNotices: [],
      importedFrom: "",
      autosave: false,
      save: { kind: "idle" },
      saved: 0,
      again: false,
      changed: null,
      reading: false,
      readAgain: false,
      readSeq: 0,
      unread: false,
      gone: false,
    };
    editors.set(chatID, e);
  }
  return e;
}

/** The store `chatID` has, without making one. */
export function findEditor(chatID: string): Editor | undefined {
  return editors.get(chatID);
}

/** Forget `chatID`'s store and everything it held; a later `editorFor` starts a new one. */
export function dropEditor(chatID: string): void {
  if (editors.delete(chatID)) {
    changed();
  }
}

const live = (e: Editor): boolean => editors.get(e.chatID) === e;

// ---- values ---------------------------------------------------------------------------------------

/** Structural equality, with an undefined property the same as an absent one. */
function same(a: unknown, b: unknown): boolean {
  if (a === b) {
    return true;
  }
  if (typeof a !== "object" || typeof b !== "object" || a === null || b === null) {
    return false;
  }
  if (Array.isArray(a) || Array.isArray(b)) {
    return (
      Array.isArray(a) &&
      Array.isArray(b) &&
      a.length === b.length &&
      a.every((x, i) => same(x, b[i]))
    );
  }
  const ra = a as Record<string, unknown>;
  const rb = b as Record<string, unknown>;
  const ka = Object.keys(ra).filter((k) => ra[k] !== undefined);
  const kb = Object.keys(rb).filter((k) => rb[k] !== undefined);
  return ka.length === kb.length && ka.every((k) => same(ra[k], rb[k]));
}

function formOf(s: BotSetup): Form {
  return {
    name: s.name,
    goal: s.bot?.goal ?? "",
    steering: s.bot?.steering ?? "",
    memory: s.bot?.memory ?? true,
    supervised: s.supervised,
    model: s.model,
    effort: s.effort,
    rules: (s.bot?.rules ?? []).map((r) => ({ id: r.id, spec: r.spec })),
  };
}

const specsOf = (f: Form): Map<string, RuleSpec> => new Map(f.rules.map((r) => [r.id, r.spec]));

/** Base's rule order with removed rules dropped, then the added rules. */
function naturalOrder(base: Form, rules: ReadonlyMap<string, RuleSpec | null>): string[] {
  const kept = base.rules.filter((r) => rules.get(r.id) !== null).map((r) => r.id);
  const inBase = new Set(base.rules.map((r) => r.id));
  const added = [...rules].filter(([id, s]) => s !== null && !inBase.has(id)).map(([id]) => id);
  return kept.concat(added);
}

function applyChanges(base: Form, c: Changes): Form {
  const specs = specsOf(base);
  const natural = naturalOrder(base, c.rules);
  const present = new Set(natural);
  const order =
    c.order === null
      ? natural
      : c.order
          .filter((id) => present.has(id))
          .concat(natural.filter((id) => !c.order?.includes(id)));
  const rules = order.flatMap((id) => {
    const spec = c.rules.get(id) ?? specs.get(id);
    return spec === undefined ? [] : [{ id, spec }];
  });
  return { ...base, ...(c.fields as Partial<Form>), rules };
}

/** Base with the changes applied; null before the first read. Every page paints from it. */
export function view(e: Editor): Form | null {
  return e.base === null ? null : applyChanges(e.base, e.changes);
}

/** The changes that turn `base` into `next`, with anything back at base dropped. */
function diff(base: Form, next: Form): Changes {
  const fields: Changes["fields"] = {};
  for (const f of FIELDS) {
    if (!same(next[f], base[f])) {
      fields[f] = next[f];
    }
  }
  const specs = specsOf(base);
  const rules = new Map<string, RuleSpec | null>();
  for (const r of next.rules) {
    const b = specs.get(r.id);
    if (b === undefined || !same(b, r.spec)) {
      rules.set(r.id, r.spec);
    }
  }
  const ids = new Set(next.rules.map((r) => r.id));
  for (const r of base.rules) {
    if (!ids.has(r.id)) {
      rules.set(r.id, null);
    }
  }
  const order = next.rules.map((r) => r.id);
  return { fields, rules, order: same(order, naturalOrder(base, rules)) ? null : order };
}

const hasChanges = (e: Editor): boolean =>
  Object.keys(e.changes.fields).length > 0 || e.changes.rules.size > 0 || e.changes.order !== null;

const started = (e: Editor): boolean => (e.setup?.bot?.started_at ?? 0) > 0;

/** Whether leaving would drop something: an edit (a text field holding only added spaces is none), displayed input
 *  the form cannot hold, or a save not settled. */
export function dirty(e: Editor): boolean {
  const { fields, rules, order } = e.changes;
  const edited =
    rules.size > 0 ||
    order !== null ||
    (Object.keys(fields) as Field[]).some((f) => {
      const v = fields[f];
      const b = e.base?.[f];
      return typeof v !== "string" || typeof b !== "string" || v.trim() !== b.trim();
    });
  return edited || e.invalid.size > 0 || e.save.kind !== "idle";
}

/** Whether any Bot's store `where` takes is dirty, shown or not; tracked. */
export function anyDirty(where: (chatID: string) => boolean = () => true): boolean {
  watchEditors();
  return [...editors.values()].some((e) => where(e.chatID) && dirty(e));
}

/** Each changed field (model and effort as one), each rule added, removed or changed, and the order. */
export function unsavedCount(e: Editor): number {
  const fields = Object.keys(e.changes.fields);
  const model = fields.includes("model") && fields.includes("effort") ? 1 : 0;
  return fields.length - model + e.changes.rules.size + (e.changes.order === null ? 0 : 1);
}

/** What the conflict line names, in the order the conflicts were found. */
export function conflictLabels(e: Editor): string[] {
  const f = view(e);
  const labels = [...e.conflicts].map((k) => {
    if (k.startsWith("rule:")) {
      const id = k.slice("rule:".length);
      return `rule “${f?.rules.find((r) => r.id === id)?.spec.name ?? ""}”`;
    }
    return LABELS[k as Field];
  });
  return [...new Set(labels)];
}

const UNREAD = "Could not read this Bot.";
const UNSAVED = "Could not save this Bot.";
const AGAIN = "Changed on another device again.";

/** The line that asks for a press: the conflict line (Use theirs, Keep mine), else a failed read's or save's
 *  (Retry); null for none. A draft's lost Create Bot is its notice's, not a line's. */
export function pressLine(
  e: Editor,
  draft: boolean,
): { readonly text: string; readonly retry: boolean } | null {
  if (e.conflicts.size > 0) {
    return {
      text: `Also changed on another device: ${conflictLabels(e).join(", ")}.`,
      retry: false,
    };
  }
  if (e.unread) {
    return { text: UNREAD, retry: true };
  }
  if (e.save.kind === "failed" && (e.save.reason === "changed" || !draft)) {
    return { text: e.save.reason === "changed" ? AGAIN : UNSAVED, retry: true };
  }
  return null;
}

// ---- ids and names --------------------------------------------------------------------------------

const BASE32 = "abcdefghijklmnopqrstuvwxyz234567";

/** `bytes` random bytes as unpadded lowercase base32, the shape the server's ids.New(…, ids.StdLower) gives. */
function mintID(bytes: number): string {
  const raw = crypto.getRandomValues(new Uint8Array(bytes));
  let out = "";
  let acc = 0;
  let bits = 0;
  for (const b of raw) {
    acc = (acc << 8) | b;
    bits += 8;
    while (bits >= 5) {
      bits -= 5;
      out += BASE32.charAt((acc >> bits) & 31);
    }
  }
  return bits > 0 ? out + BASE32.charAt((acc << (5 - bits)) & 31) : out;
}

/** A new rule's id, minted once where the rule is created. */
export const mintRuleID = (): string => mintID(16);

/** A new trigger's id, minted once where the trigger is created. */
export const mintTriggerID = (): string => mintID(8);

const NAME_CHARS = 40;
/** The name the server gives a Bot draft; a draft still holding it was never renamed. */
const DEFAULT_NAME = "New Bot";
/** A joining word a name cut on a word does not end on. */
const TRAILING_JOINER = /\s+(?:and|or|to|a|the)$/i;

/** The goal's first line, cut on a word at 40 characters (a longer word is cut at 40), with any joining word left
 *  at the cut dropped. */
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

/** The name Create Bot sends: the one typed, else the record's unless it is the default, else the goal's. */
export function createName(e: Editor): string {
  const typed = e.changes.fields.name;
  if (typeof typed === "string" && typed.trim() !== "") {
    return typed.trim();
  }
  const name = e.base?.name ?? "";
  return name.trim() === "" || name === DEFAULT_NAME ? botNameFrom(view(e)?.goal ?? "") : name;
}

// ---- rebase ---------------------------------------------------------------------------------------

const CONFLICT = Symbol("conflict");

/** One value's three-way pick: mine (`m`) over base (`b`) against theirs (`t`), where `s` is what a save of mine
 *  sent (theirs equal to it is my own write) and `landed` says that save is known to have landed. Undefined is an
 *  absent item. */
function pick<T>(
  b: T,
  m: T,
  t: T,
  s: { readonly v: T } | null,
  landed: boolean,
): T | typeof CONFLICT {
  if (same(m, b) || (landed && s !== null && same(m, s.v))) {
    return t;
  }
  if (same(t, m) || same(t, b) || (s !== null && same(t, s.v))) {
    return m;
  }
  return CONFLICT;
}

/** The trigger ids a condition names. */
function namedTriggers(c: RuleCond | undefined): string[] {
  if (c === undefined) {
    return [];
  }
  const scoped = c.leaf?.event?.trigger;
  const own = [...(c.leaf?.by?.triggers ?? []), ...(scoped === undefined ? [] : [scoped])];
  return own.concat((c.children ?? []).flatMap(namedTriggers));
}

/** `mine`'s order over the ids `keep` holds, each id only `theirs` holds inserted after its nearest preceding
 *  neighbour in `theirs` that the result holds (first when none). */
function mergeOrder(
  mine: readonly string[],
  theirs: readonly string[],
  keep: ReadonlySet<string>,
): string[] {
  const out = mine.filter((id) => keep.has(id));
  theirs.forEach((id, i) => {
    if (!keep.has(id) || out.includes(id)) {
      return;
    }
    const before = theirs.slice(0, i).findLast((p) => out.includes(p));
    out.splice(before === undefined ? 0 : out.indexOf(before) + 1, 0, id);
  });
  return out;
}

/** A rule both sides changed, merged part by part and its triggers by id; null when a part conflicts or the merged
 *  condition names a trigger the merged rule lacks. */
function mergeRule(
  b: RuleSpec,
  m: RuleSpec,
  t: RuleSpec,
  s: RuleSpec | undefined,
  landed: boolean,
): RuleSpec | null {
  const sv = <T>(v: T | undefined): { readonly v: T | undefined } | null =>
    s === undefined ? null : { v };
  const parts = {
    name: pick(b.name, m.name, t.name, sv(s?.name), landed),
    enabled: pick(b.enabled, m.enabled, t.enabled, sv(s?.enabled), landed),
    prompt: pick(b.prompt, m.prompt, t.prompt, sv(s?.prompt), landed),
    condition: pick(b.condition, m.condition, t.condition, sv(s?.condition), landed),
  };
  const byID = (spec: RuleSpec | undefined): Map<string, RuleSpec["triggers"][number]> =>
    new Map((spec?.triggers ?? []).map((x) => [x.id, x]));
  const [bt, mt, tt, st] = [byID(b), byID(m), byID(t), byID(s)];
  const merged = new Map<string, RuleSpec["triggers"][number]>();
  for (const id of new Set([...bt.keys(), ...mt.keys(), ...tt.keys()])) {
    const got = pick(bt.get(id), mt.get(id), tt.get(id), sv(st.get(id)), landed);
    if (got === CONFLICT) {
      return null;
    }
    if (got !== undefined) {
      merged.set(id, got);
    }
  }
  if (Object.values(parts).includes(CONFLICT)) {
    return null;
  }
  const order = mergeOrder(
    m.triggers.map((x) => x.id),
    t.triggers.map((x) => x.id),
    new Set(merged.keys()),
  );
  const { condition, ...rest } = parts as Omit<RuleSpec, "triggers">;
  const spec: RuleSpec = {
    ...rest,
    ...(condition === undefined ? {} : { condition }),
    triggers: order.flatMap((id) => merged.get(id) ?? []),
  };
  return namedTriggers(spec.condition).every((id) => merged.has(id)) ? spec : null;
}

/** Rebase the changes onto `theirs`: what equals theirs drops out, what only this page changed stays, what both
 *  changed stays as a conflict. `sent` is the form of a save not known to have failed. */
function rebase(e: Editor, theirs: Form, sent: Form | null, landed: boolean): void {
  const base = e.base;
  if (base === null) {
    return;
  }
  const mine = applyChanges(base, e.changes);
  const fields: Changes["fields"] = {};
  for (const f of Object.keys(e.changes.fields) as Field[]) {
    const got = pick(base[f], mine[f], theirs[f], sent === null ? null : { v: sent[f] }, landed);
    if (got === CONFLICT) {
      e.conflicts.add(f);
      fields[f] = mine[f];
    } else if (!same(got, theirs[f])) {
      fields[f] = got;
    } else {
      e.conflicts.delete(f);
    }
  }
  const [bs, ts, ss] = [specsOf(base), specsOf(theirs), sent === null ? null : specsOf(sent)];
  const rules = new Map<string, RuleSpec | null>();
  for (const [id, m] of e.changes.rules) {
    const key = `rule:${id}`;
    const b = bs.get(id);
    const t = ts.get(id);
    const s = ss?.get(id);
    let got: RuleSpec | null | undefined | typeof CONFLICT;
    if (m === null) {
      got = t === undefined ? undefined : null;
    } else if (same(t, m) || (landed && s !== undefined && same(m, s))) {
      got = undefined;
    } else if (t === undefined) {
      got = b === undefined ? m : CONFLICT;
    } else if (b !== undefined) {
      got = mergeRule(b, m, t, s, landed) ?? CONFLICT;
    } else {
      got = s !== undefined && same(t, s) ? m : CONFLICT;
    }
    if (got === CONFLICT) {
      e.conflicts.add(key);
      rules.set(id, m);
    } else if (got === undefined || (got !== null && same(got, t))) {
      e.conflicts.delete(key);
    } else {
      rules.set(id, got);
    }
  }
  const natural = naturalOrder(theirs, rules);
  const order =
    e.changes.order === null
      ? null
      : mergeOrder(
          mine.rules.map((r) => r.id),
          theirs.rules.map((r) => r.id),
          new Set(natural),
        );
  e.changes = { fields, rules, order: order === null || same(order, natural) ? null : order };
  const ruleIDs = new Set(natural);
  const kept = applyChanges(theirs, e.changes);
  for (const path of e.invalid.keys()) {
    if (!holdsPath(kept, ruleIDs, path)) {
      e.invalid.delete(path);
    }
  }
}

/** Whether `form` still holds the rule and trigger an invalid-input path names. */
function holdsPath(form: Form, ids: ReadonlySet<string>, path: string): boolean {
  const m = /^rule:([^/]+)(?:\/trigger:([^/]+))?/.exec(path);
  if (m === null) {
    return true;
  }
  const [, ruleID = "", triggerID] = m;
  if (!ids.has(ruleID)) {
    return false;
  }
  return (
    triggerID === undefined ||
    (form.rules.find((r) => r.id === ruleID)?.spec.triggers.some((t) => t.id === triggerID) ??
      false)
  );
}

/** Whether every key `sent` changed reads as sent in `theirs`. */
function sentLanded(sent: Sent, theirs: Form, s: BotSetup): boolean {
  if (sent.start && (s.bot?.started_at ?? 0) <= 0) {
    return false;
  }
  for (const f of FIELDS) {
    if (!same(sent.form[f], sent.was[f]) && !same(theirs[f], sent.form[f])) {
      return false;
    }
  }
  const [was, now, got] = [specsOf(sent.was), specsOf(sent.form), specsOf(theirs)];
  for (const id of new Set([...was.keys(), ...now.keys()])) {
    if (!same(was.get(id), now.get(id)) && !same(got.get(id), now.get(id))) {
      return false;
    }
  }
  const order = (f: Form): string[] => f.rules.map((r) => r.id);
  return same(order(sent.form), order(sent.was)) || same(order(theirs), order(sent.form));
}

// ---- reads ----------------------------------------------------------------------------------------

/** Take a record the server answered: drop it below the store's version, else rebase onto it. */
function land(e: Editor, s: BotSetup, sent: Form | null, landed: boolean): void {
  const version = s.bot?.spec_version ?? 0;
  if (e.base !== null && version < e.version) {
    return;
  }
  e.statuses = new Map((s.bot?.rules ?? []).map((r) => [r.id, r.status]));
  const theirs = formOf(s);
  rebase(e, theirs, sent, landed);
  e.base = theirs;
  e.version = version;
}

/** Read the Bot, once more if the read fails; one read is on the wire per store, and a call while one is out sends
 *  one more after it. */
export function read(e: Editor): void {
  if (e.reading) {
    e.readAgain = true;
    return;
  }
  e.reading = true;
  e.unread = false;
  const seq = ++e.readSeq;
  changed();
  void (async () => {
    let s = await readBotSetup.dispatch(e.chatID);
    if (s === null && live(e)) {
      s = await readBotSetup.dispatch(e.chatID);
    }
    if (!live(e)) {
      return;
    }
    e.reading = false;
    if (s === null) {
      e.unread = true;
    } else {
      landRead(e, s, seq);
    }
    if (e.readAgain) {
      e.readAgain = false;
      read(e);
    }
    changed();
  })();
}

function landRead(e: Editor, s: BotSetup, seq: number): void {
  const save = e.save;
  if (save.kind === "unknown" && seq > save.after) {
    const ok = sentLanded(save.sent, formOf(s), s);
    land(e, s, ok ? save.sent.form : null, ok);
    if (ok) {
      e.saved++;
    }
    e.save =
      ok || e.again
        ? { kind: "idle" }
        : { kind: "failed", sent: save.sent, reason: "lost", error: save.error };
    keepSetup(e, s);
    settle(e);
    return;
  }
  const inflight = save.kind === "sending" || save.kind === "unknown" ? save.sent.form : null;
  land(e, s, inflight, false);
  keepSetup(e, s);
  const c = e.changed;
  if (c === null || seq <= c.after || save.kind !== "idle") {
    return;
  }
  if (!hasChanges(e) || e.conflicts.size > 0) {
    e.changed = null;
  } else if (c.count === 1) {
    send(e, c.sent.start, true);
  } else {
    e.changed = null;
    e.save = { kind: "failed", sent: c.sent, reason: "changed", error: "" };
  }
}

function keepSetup(e: Editor, s: BotSetup): void {
  if ((s.bot?.spec_version ?? 0) >= e.version) {
    e.setup = s;
  }
}

/** Read again when the header says the Bot's spec or its rules' status moved past what the store read. */
export function onHeader(
  e: Editor,
  h: { readonly spec_version: number; readonly rules_version: number },
): void {
  const rulesMoved = h.rules_version !== e.rulesVersion;
  e.rulesVersion = h.rules_version;
  if (e.base !== null && (rulesMoved || h.spec_version > e.version)) {
    read(e);
  }
}

// ---- edits ----------------------------------------------------------------------------------------

/** Apply `fn` to what the page shows. A simple-setup edit turns autosave on and an Advanced one off; either clears
 *  the field errors, a failed save and the conflicts on what it changed. */
export function edit(e: Editor, fn: (f: Form) => Form, from: "simple" | "advanced"): void {
  const before = view(e);
  if (e.base === null || before === null) {
    return;
  }
  const next = fn(before);
  for (const f of FIELDS) {
    if (!same(next[f], before[f])) {
      e.conflicts.delete(f);
    }
  }
  const was = specsOf(before);
  for (const r of next.rules) {
    if (!same(was.get(r.id), r.spec)) {
      e.conflicts.delete(`rule:${r.id}`);
    }
  }
  e.changes = diff(e.base, next);
  e.autosave = from === "simple";
  e.fieldErrors = [];
  e.importNotices = e.importNotices.filter((n) => !touches(n, before, next));
  clearFailed(e);
  changed();
}

/** Record displayed input the form cannot hold at `path`, or clear it with null; the last one clearing is a settle
 *  point. */
export function setInvalid(e: Editor, path: string, message: string | null): void {
  if (message !== null) {
    e.invalid.set(path, message);
  } else if (e.invalid.delete(path) && e.invalid.size === 0) {
    settle(e);
  }
  changed();
}

/** Clear the conflicts so the next save writes this page's values; it supersedes a failed save. */
export function keepMine(e: Editor): void {
  e.conflicts.clear();
  clearFailed(e);
  settle(e);
  changed();
}

function clearFailed(e: Editor): void {
  if (e.save.kind === "failed") {
    e.save = { kind: "idle" };
  }
}

/** Drop every conflicted change, so each conflicted control shows the other device's value; it supersedes a failed
 *  save. */
export function useTheirs(e: Editor): void {
  for (const k of e.conflicts) {
    if (k.startsWith("rule:")) {
      const id = k.slice("rule:".length);
      e.changes.rules.delete(id);
      for (const path of e.invalid.keys()) {
        if (path.startsWith(`${k}/`)) {
          e.invalid.delete(path);
        }
      }
    } else {
      // eslint-disable-next-line @typescript-eslint/no-dynamic-delete -- k is a Field name the rebase added
      delete e.changes.fields[k as Field];
    }
  }
  e.conflicts.clear();
  if (e.base !== null) {
    e.changes = diff(e.base, applyChanges(e.base, e.changes));
  }
  clearFailed(e);
  settle(e);
  changed();
}

/** Drop every change, conflict, invalid input, field error and import. */
export function discard(e: Editor): void {
  e.changes = { fields: {}, rules: new Map(), order: null };
  e.conflicts.clear();
  e.invalid.clear();
  e.fieldErrors = [];
  forgetImport(e);
  clearFailed(e);
  changed();
}

/** The value at a rule-relative `path` ("enabled", "triggers[0].every.minutes"). */
function valueAt(v: unknown, path: string): unknown {
  for (const k of path.split(/[.[\]]+/).filter((s) => s !== "")) {
    v = typeof v === "object" && v !== null ? (v as Record<string, unknown>)[k] : undefined;
  }
  return v;
}

/** Whether the edit from `before` to `next` changed the field notice `n` stands beside. */
function touches(n: ImportNotice, before: Form, next: Form): boolean {
  if (n.ruleID !== undefined) {
    const path = n.field.replace(/^rules\[\d+\]\.?/, "");
    const spec = (f: Form): RuleSpec | undefined => f.rules.find((r) => r.id === n.ruleID)?.spec;
    return !same(valueAt(spec(before), path), valueAt(spec(next), path));
  }
  return (
    (FIELDS as readonly string[]).includes(n.field) &&
    !same(before[n.field as Field], next[n.field as Field])
  );
}

/** `fields` with each `rules[i]…` one naming the rule `ids[i]`. */
function withRuleIDs<T extends { readonly field: string }>(
  fields: readonly T[],
  ids: readonly string[],
): (T & { readonly ruleID?: string })[] {
  return fields.map((f) => {
    const id = ids[Number(/^rules\[(\d+)\]/.exec(f.field)?.[1] ?? -1)];
    return id === undefined ? f : { ...f, ruleID: id };
  });
}

function forgetImport(e: Editor): void {
  e.importNotices = [];
  e.importedFrom = "";
}

/** Replace a draft's view with an imported `form`, keeping the import's notices and errors beside their fields. */
export function importFile(
  e: Editor,
  form: Form,
  notices: readonly BotImportNotice[],
  errors: readonly BotImportError[],
  fileName: string,
): void {
  if (started(e) || e.base === null) {
    return;
  }
  edit(e, () => form, "advanced");
  const ids = form.rules.map((r) => r.id);
  e.fieldErrors = withRuleIDs(errors, ids);
  e.importNotices = withRuleIDs(notices, ids);
  e.importedFrom = fileName;
}

/** Show `text` as the draft's own error, as a refused import does, until the next edit. */
export function importRefused(e: Editor, text: string): void {
  e.fieldErrors = [{ field: "", error: text }];
  changed();
}

// ---- saves ----------------------------------------------------------------------------------------

/** The server's bound on one command's body (`httpserver.MaxJSONBody`), which a save past it gets a 413 for. */
const MAX_SAVE_BYTES = 1 << 20;
const TOO_BIG =
  "This Bot's setup is more than the 1 MB one save holds. Remove a rule or shorten a prompt.";
const utf8 = new TextEncoder();

const blocked = (e: Editor): boolean => e.conflicts.size > 0 || e.invalid.size > 0;

/** The autosave rule, asked at every settle point: a started Bot's simple-setup changes save when nothing holds
 *  them, and a press made while a save was out sends one follow-up. */
export function settle(e: Editor): void {
  if (e.save.kind !== "idle" || !live(e)) {
    return;
  }
  const again = e.again;
  e.again = false;
  if (blocked(e) || e.fieldErrors.length > 0 || !hasChanges(e)) {
    return;
  }
  if (again) {
    send(e, !started(e), false);
  } else if (e.autosave && started(e)) {
    send(e, false, false);
  }
}

/** Save changes: a started Bot's changes, now. */
export function saveChanges(e: Editor): void {
  press(e, false);
}

/** Create Bot: the draft whole, starting the Bot. */
export function startBot(e: Editor): void {
  press(e, true);
}

function press(e: Editor, start: boolean): void {
  if (start === started(e)) {
    return;
  }
  if (e.save.kind === "sending" || e.save.kind === "unknown") {
    e.again = true;
    return;
  }
  if (e.save.kind === "failed") {
    e.save = { kind: "idle" };
  }
  // A press on an agent's save with nothing changed makes it the person's.
  if (start || hasChanges(e) || e.setup?.bot?.changed_by !== undefined) {
    send(e, start, false);
  }
}

/** Retry what failed: a read that failed twice, or a save. A lost save resends its exact request while the base it
 *  was built on still holds; anything else is a new request. */
export function retry(e: Editor): void {
  if (e.unread) {
    read(e);
  }
  const save = e.save;
  if (save.kind !== "failed") {
    return;
  }
  e.save = { kind: "idle" };
  if (save.reason === "lost" && e.version === save.sent.base) {
    e.changed = null;
    dispatch(e, save.sent);
  } else {
    send(e, save.sent.start, false);
  }
  changed();
}

function payloadOf(e: Editor, base: Form, form: Form, start: boolean): BotSavePayload {
  const rules = start || e.changes.rules.size > 0 || e.changes.order !== null;
  return {
    name: form.name,
    goal: form.goal,
    steering: form.steering,
    memory: form.memory,
    ...(form.model === "" ? {} : { model: form.model }),
    ...(form.effort === "" ? {} : { effort: form.effort }),
    ...(form.supervised === base.supervised ? {} : { supervised: form.supervised }),
    ...(rules ? { rules: form.rules.map((r) => ({ rule_id: r.id, spec: r.spec })) } : {}),
    base_version: e.version,
    ...(start ? { start: true } : {}),
  };
}

/** Send the view under a new key; `auto` is the one resend after a 409 bot_changed, which keeps its count. */
function send(e: Editor, start: boolean, auto: boolean): void {
  const base = e.base;
  const form = view(e);
  if (e.save.kind !== "idle" || blocked(e) || base === null || form === null) {
    return;
  }
  if (!auto) {
    e.changed = null;
  }
  const named = start ? { ...form, name: createName(e) } : form;
  const payload = payloadOf(e, base, named, start);
  const key = randomID();
  // Measured without the key, which transport sends as a header: this is the body the server bounds.
  if (
    utf8.encode(JSON.stringify(saveCommand(e.chatID, payload, undefined))).length > MAX_SAVE_BYTES
  ) {
    e.fieldErrors = [{ field: "", error: TOO_BIG }];
    changed();
    return;
  }
  dispatch(e, { payload, form: named, was: base, base: e.version, key, start });
}

function dispatch(e: Editor, sent: Sent): void {
  e.save = { kind: "sending", sent };
  changed();
  void (async () => {
    const o = await saveBot.dispatch({ chatID: e.chatID, payload: sent.payload, key: sent.key })
      .outcome;
    if (live(e)) {
      answer(e, sent, o.status === "success" ? o.value : null);
      changed();
    }
  })();
}

/** Settle a save's answer; null is no answer at all. */
function answer(e: Editor, sent: Sent, r: BotSaveResult | null): void {
  if (r?.ok === true) {
    e.save = { kind: "idle" };
    e.saved++;
    e.changed = null;
    if (sent.start) {
      forgetImport(e);
    }
    if (r.version > e.version) {
      const old = e.setup;
      land(e, r.setup, sent.form, true);
      e.setup = {
        ...r.setup,
        engine: old?.engine ?? r.setup.engine,
        ...(old?.memory_file === undefined ? {} : { memory_file: old.memory_file }),
      };
    }
    if (r.kickoffError !== "") {
      toastError(r.kickoffError);
    }
    settle(e);
    return;
  }
  e.saved = 0;
  const unknown = (): void => {
    e.save = { kind: "unknown", sent, after: e.readSeq, error: r?.error ?? "" };
    read(e);
  };
  if (r === null || (r.status >= 500 && r.reason !== "bot_supervised")) {
    unknown();
    return;
  }
  if (r.status === 409) {
    if (r.reason === "bot_not_found") {
      toastError("This Bot was deleted");
      e.save = { kind: "idle" };
      editors.delete(e.chatID);
      e.gone = true;
    } else if (r.reason === "bot_changed") {
      e.save = { kind: "idle" };
      e.changed = { count: (e.changed?.count ?? 0) + 1, sent, after: e.readSeq };
      read(e);
    } else {
      unknown();
    }
    return;
  }
  e.save = { kind: "idle" };
  const sentIDs = sent.payload.rules?.map((x) => x.rule_id) ?? sent.was.rules.map((x) => x.id);
  e.fieldErrors =
    r.fields.length === 0 ? [{ field: "", error: r.error }] : withRuleIDs(r.fields, sentIDs);
  if (r.reason === "bot_supervised") {
    read(e);
  }
}

// deadset:ignore DS1102 -- test seam: the module-level store map
export function _resetEditorsForTest(): void {
  editors.clear();
  changed();
}
