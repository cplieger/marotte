// The simple setup: a draft Bot's whole view, and a cover the Bot pill opens over a started Bot's
// transcript. It paints the Bot's editor store (bot-editor.ts) and holds only view state; a started Bot's changes
// save through the store's autosave, a draft's through Create Bot.
import { computed, effect, signal, untracked } from "@cplieger/reactive";
import { el } from "@cplieger/reactive/dom";
import { importBotFile, runRuleNow } from "./actions/bots.js";
import {
  _resetEditorsForTest,
  anyDirty,
  dirty,
  edit,
  editorFor,
  findEditor,
  importFile,
  importRefused,
  keepMine,
  mintRuleID,
  mintTriggerID,
  onHeader,
  pressLine,
  read,
  retry,
  settle,
  startBot,
  useTheirs,
  view,
  watchEditors,
  type Editor,
  type Form,
} from "./bot-editor.js";
import { BOT_FILE_MAX_BYTES, FILE_TOO_BIG, importRefusal, remintFile } from "./bot-file.js";
import { setBotPageOpen, syncBotCovers, watchBotPage } from "./bot-view.js";
import { confirm } from "./confirm.js";
import { byId } from "./dom.js";
import { openFileDialog } from "./file-dialog.js";
import { iconEl } from "./icon-el.js";
import { ICON_CHEVRON_LEFT, ICON_MODEL_UI } from "./icons.js";
import { announce } from "./legacy-ui/announce.js";
import { rovingFocus } from "./legacy-ui/roving-focus.js";
import { buildPath } from "./route-path.js";
import { pushRoute } from "./router.js";
import {
  applyStart,
  simpleShapeOf,
  startingPoint,
  startingPointsFor,
  type SimplePick,
  type StartingPoint,
} from "./rule-simple.js";
import { _resetRuleCatalogForTest, ensureRuleCatalog, watchRuleCatalog } from "./rule-catalog.js";
import { ruleNext, ruleStatus } from "./rule-status.js";
import { ruleSummaryParts, simpleSummary } from "./rule-summary.js";
import { get, turnLive, watchPaintedId, watchSession } from "./store.js";
import { closeTab, tabIdFor } from "./tabs.js";
import { newOpID } from "./transport.js";
import { holdUnsaved } from "./unsaved.js";
import type { Rule, RuleCatalog, RuleSpec } from "./wire/types.gen.js";

const DESC = "Say what it should do. Pick when it acts. You can change anything later.";
const DESC_ONE = "Say what it should do and how often it checks in. You can change anything later.";
const DESC_LIST = "Say what it should do. You can change anything later.";
const PLACEHOLDER = "For example: keep my open pull requests reviewed and tell me what needs me";
const OFF = "This is turned off, so it will not run. Turn it on in Advanced setup.";
const NO_RULES = "This Bot acts only when you or its workflows wake it.";
const NOT_CREATED = "Could not create the Bot. Try again.";
const UNREAD_FILE = "Couldn't import this file: it could not be read.";
const NO_ANSWER = "Couldn't import this file. Try again.";
const GOAL_SAVE_MS = 1_000;

/** The started Bot whose cover the pill opened, "" for none. */
const openFor = signal("");
let refocus: HTMLElement | null = null;
/** The goal's pending settle per chat: typing becomes one 1 second after the last keystroke. */
const goalTimers = new Map<string, ReturnType<typeof setTimeout>>();
/** The store the screen painted, bound on each change of the shown Bot. */
let bound: Editor | null = null;
/** Each store's saved count when the screen last said "Saved". */
const heard = new WeakMap<Editor, number>();

/** "<id>|draft", "<id>|bot" or "" for the painted chat. */
const viewKey = computed(() => {
  const id = watchPaintedId();
  const bot = id === "" ? undefined : watchSession(id)?.bot;
  if (bot === undefined || watchBotPage(id)) {
    return "";
  }
  if (bot.state === "draft") {
    return `${id}|draft`;
  }
  return openFor.value === id ? `${id}|bot` : "";
});

/** The shown Bot's id and header versions, so the store hears each header move once. */
const shownHeader = computed(() => {
  const key = viewKey.value;
  const id = key.slice(0, key.lastIndexOf("|"));
  const bot = key === "" ? undefined : watchSession(id)?.bot;
  return bot === undefined
    ? ""
    : JSON.stringify([id, bot.spec_version, bot.rules_version] as const);
});

/** The view the screen shows, or null when it is hidden. */
function current(): { id: string; draft: boolean } | null {
  const key = viewKey.value;
  if (key === "") {
    return null;
  }
  const at = key.lastIndexOf("|");
  return { id: key.slice(0, at), draft: key.slice(at + 1) === "draft" };
}

/** The store the screen painted, while the screen still shows its Bot and it is that Bot's store: every dispatch
 *  checks this at the press. */
function shownEditor(): Editor | null {
  const v = current();
  return v !== null && bound?.chatID === v.id && findEditor(v.id) === bound ? bound : null;
}

/** The rules the screen shows, each with its last read status. */
function rulesOf(e: Editor): Rule[] {
  return (view(e)?.rules ?? []).map((r) => ({ ...r, status: e.statuses.get(r.id) ?? {} }));
}

/** The pick of rules the simple choices express as one, else null. */
function onlyPick(rules: readonly { readonly spec: RuleSpec }[]): SimplePick | null {
  const [only, ...more] = rules;
  return only === undefined || more.length > 0 ? null : simpleShapeOf(only.spec);
}

const saved = (e: Editor, ruleID: string): boolean =>
  e.base?.rules.some((r) => r.id === ruleID) ?? false;

const busy = (e: Editor): boolean => e.save.kind === "sending" || e.save.kind === "unknown";

// ---- edits ----------------------------------------------------------------------------------------

/** A trigger a pick wrote new takes its id here, once. */
const withIDs = (spec: RuleSpec): RuleSpec => ({
  ...spec,
  triggers: spec.triggers.map((t) => (t.id === "" ? { ...t, id: mintTriggerID() } : t)),
});

/** A pick is a settle point at once. */
function editRules(e: Editor, fn: (rules: Form["rules"]) => Form["rules"]): void {
  edit(e, (f) => ({ ...f, rules: fn(f.rules) }), "simple");
  settle(e);
}

function pickRule(e: Editor, index: number, pick: SimplePick): void {
  editRules(e, (rules) =>
    rules.map((r, i) => (i === index ? { ...r, spec: withIDs(applyStart(r.spec, pick)) } : r)),
  );
}

function onPickStart(start: string): void {
  const e = shownEditor();
  const f = e === null ? null : view(e);
  const p = startingPoint(start);
  if (e === null || f === null || p === undefined) {
    return;
  }
  const fresh = { start, choice: p.defaultChoice };
  if (f.rules.length === 0) {
    editRules(e, () => [{ id: mintRuleID(), spec: withIDs(applyStart(null, fresh)) }]);
    return;
  }
  const pick = onlyPick(f.rules);
  if (pick !== null && pick.start !== start) {
    pickRule(e, 0, fresh);
  }
}

function onPickChoice(choice: string): void {
  const e = shownEditor();
  const f = e === null ? null : view(e);
  const pick = f === null ? null : onlyPick(f.rules);
  if (e !== null && pick !== null) {
    pickRule(e, 0, { ...pick, choice });
  }
}

function settleGoal(e: Editor): void {
  const timer = goalTimers.get(e.chatID);
  if (timer !== undefined) {
    clearTimeout(timer);
    goalTimers.delete(e.chatID);
    settle(e);
  }
}

function onGoalInput(): void {
  const e = shownEditor();
  if (refs === null || e?.base == null) {
    return;
  }
  const value = refs.goal.value;
  edit(e, (f) => ({ ...f, goal: value }), "simple");
  clearTimeout(goalTimers.get(e.chatID));
  goalTimers.set(
    e.chatID,
    setTimeout(() => {
      settleGoal(e);
    }, GOAL_SAVE_MS),
  );
}

function onGoalBlur(): void {
  const e = shownEditor();
  if (e !== null) {
    settleGoal(e);
  }
}

function runNow(e: Editor, ruleID: string): void {
  if (shownEditor() === e && saved(e, ruleID)) {
    void runRuleNow.dispatch({ chatID: e.chatID, ruleID, opID: newOpID() });
  }
}

/** Run `fn` on the painted store, if the screen still shows it. */
function onShown(fn: (e: Editor) => void): () => void {
  return () => {
    const e = shownEditor();
    if (e !== null) {
      fn(e);
    }
  };
}

// ---- importing a Bot file ------------------------------------------------------------------------

/** Open the Advanced page on the draft: the full review an import, or Advanced setup, leads to. */
function openAdvanced(id: string): void {
  pushRoute({ kind: "chat", id, bot: true });
  setBotPageOpen(id, true);
}

/** Replace the draft with `file` once the server has read it, asking first when the draft holds edits. */
async function importPicked(e: Editor, file: File): Promise<void> {
  if (file.size > BOT_FILE_MAX_BYTES) {
    importRefused(e, FILE_TOO_BIG);
    return;
  }
  const yes =
    !dirty(e) ||
    (await confirm({
      title: "Replace this draft with the file?",
      body: "What you set up here is lost.",
      confirmLabel: "Replace",
      cancelLabel: "Keep editing",
      variant: "destructive",
    }));
  // Bytes, not file.text(): decoding would turn an invalid UTF-8 byte into U+FFFD before the server's check sees it.
  const bytes = yes ? await file.arrayBuffer().catch(() => null) : null;
  if (!yes || shownEditor() !== e) {
    return;
  }
  if (bytes === null) {
    importRefused(e, UNREAD_FILE);
    return;
  }
  const r = await importBotFile.dispatch({ chatID: e.chatID, bytes });
  if (shownEditor() !== e) {
    return;
  }
  if (r?.ok !== true) {
    importRefused(e, r === null ? NO_ANSWER : importRefusal(r.fields, r.error));
    return;
  }
  importFile(e, remintFile(r.answer.file), r.answer.notices, r.answer.errors, file.name);
  openAdvanced(e.chatID);
}

function onImport(trigger: HTMLElement): void {
  const e = shownEditor();
  if (e === null || current()?.draft !== true) {
    return;
  }
  openFileDialog(
    trigger,
    (files) => {
      const file = files[0];
      if (file !== undefined) {
        void importPicked(e, file);
      }
    },
    { multiple: false, accept: ".json" },
  );
}

// ---- the screen -----------------------------------------------------------------------------------

type Mode = "none" | "one" | "list";

function modeOf(rules: readonly Rule[]): Mode {
  if (rules.length === 0) {
    return "none";
  }
  return onlyPick(rules) === null ? "list" : "one";
}

interface Refs {
  readonly root: HTMLElement;
  readonly back: HTMLButtonElement;
  readonly nameText: HTMLElement;
  readonly desc: HTMLElement;
  readonly goal: HTMLTextAreaElement;
  readonly goalError: HTMLElement;
  readonly or: HTMLElement;
  readonly starts: HTMLElement;
  readonly choiceRow: HTMLElement;
  readonly summary: HTMLElement;
  readonly none: HTMLElement;
  readonly runRow: HTMLElement;
  readonly run: HTMLButtonElement;
  readonly rules: HTMLElement;
  readonly rulesNote: HTMLElement;
  readonly status: HTMLElement;
  readonly changed: HTMLElement;
  readonly notice: HTMLElement;
  readonly cta: HTMLElement;
  readonly create: HTMLButtonElement;
  readonly createHint: HTMLElement;
  readonly advanced: HTMLAnchorElement;
  readonly importRow: HTMLElement;
}

let refs: Refs | null = null;
/** What the drawn options, choice and rule list were built from, so a repaint rebuilds only what changed; null
 *  is "not drawn for this view yet". */
let drawn: { options: string | null; choice: string | null; rules: string | null } = {
  options: null,
  choice: null,
  rules: null,
};

function choiceSelect(
  point: StartingPoint,
  value: string,
  attrs: Record<string, string>,
  onPick: (v: string) => void,
): HTMLSelectElement {
  const select = el(
    "select",
    {
      ...attrs,
      className: "page-select",
      onchange: (e: Event) => {
        onPick((e.currentTarget as HTMLSelectElement).value);
      },
    },
    ...point.choices().map((c) => el("option", { value: c.value }, c.label)),
  ) as HTMLSelectElement;
  select.value = value;
  return select;
}

/** The starting points as a single-select listbox when `framed`, else each as a plain button that adds its rule. */
function drawOptions(
  r: Refs,
  points: readonly StartingPoint[],
  framed: boolean,
  selected: string | null,
): void {
  const key = JSON.stringify([points.map((p) => p.id), framed, selected]);
  if (key === drawn.options) {
    return;
  }
  const keep = r.starts.contains(document.activeElement);
  drawn.options = key;
  if (framed) {
    r.starts.setAttribute("role", "listbox");
    r.starts.setAttribute("aria-labelledby", r.or.id);
  } else {
    r.starts.removeAttribute("role");
    r.starts.removeAttribute("aria-labelledby");
  }
  r.starts.replaceChildren(
    ...points.map((p, i) =>
      el(
        "button",
        {
          type: "button",
          className: "bot-setup-start",
          ...(framed
            ? {
                role: "option",
                "aria-selected": String(p.id === selected),
                tabIndex: p.id === selected || (selected === null && i === 0) ? 0 : -1,
              }
            : {
                "aria-labelledby": `bot-setup-start-${p.id}`,
                "aria-describedby": `bot-setup-start-${p.id}-help`,
              }),
          "data-start": p.id,
          onclick: () => {
            onPickStart(p.id);
          },
        },
        iconEl(p.glyph),
        el(
          "span",
          { className: "bot-setup-start-text" },
          el(
            "span",
            { className: "bot-setup-start-name", id: `bot-setup-start-${p.id}` },
            framed ? p.name : p.add,
          ),
          el(
            "span",
            { className: "bot-setup-start-help", id: `bot-setup-start-${p.id}-help` },
            p.help,
          ),
        ),
      ),
    ),
  );
  if (keep) {
    r.starts.querySelector<HTMLElement>("[tabindex='0']")?.focus();
  }
}

function drawChoice(r: Refs, pick: SimplePick | null, error: string, conflict: boolean): void {
  const point = pick === null ? undefined : startingPoint(pick.start);
  const key = point === undefined ? "" : point.id;
  if (key !== drawn.choice) {
    drawn.choice = key;
    r.choiceRow.replaceChildren();
    if (point !== undefined && pick !== null) {
      r.choiceRow.append(
        el(
          "label",
          { htmlFor: "bot-setup-choice-select", className: "bot-setup-choice-label" },
          point.choiceLabel,
        ),
        choiceSelect(
          point,
          pick.choice,
          { id: "bot-setup-choice-select", "aria-describedby": "bot-setup-choice-error" },
          onPickChoice,
        ),
        el("p", {
          id: "bot-setup-choice-error",
          className: "section-hint field-error",
          hidden: true,
        }),
      );
    }
  }
  const select = r.choiceRow.querySelector("select");
  const errorLine = r.choiceRow.querySelector<HTMLElement>(".field-error");
  if (select === null || errorLine === null || pick === null) {
    return;
  }
  if (select.value !== pick.choice) {
    select.value = pick.choice;
  }
  showError(select, errorLine, error, conflict);
}

/** `error` under `control`, or none: the line's text, and `aria-invalid` while there is one or the control's value
 *  is in conflict with another device's. */
function showError(
  control: HTMLElement,
  line: HTMLElement,
  error: string,
  conflict: boolean,
): void {
  line.textContent = error;
  line.hidden = error === "";
  if (error === "" && !conflict) {
    control.removeAttribute("aria-invalid");
  } else {
    control.setAttribute("aria-invalid", "true");
  }
}

function ruleSay(rule: Rule, cat: RuleCatalog, id: string): HTMLElement {
  const pick = simpleShapeOf(rule.spec);
  if (pick !== null) {
    return el("p", { className: "bot-setup-rule-say", id }, simpleSummary(pick));
  }
  const { prompt, flow } = ruleSummaryParts(rule.spec, cat);
  return el(
    "p",
    { className: "bot-setup-rule-say", id },
    "Prompt: “",
    el("bdi", null, prompt),
    `” · when ${flow}`,
  );
}

function drawRules(
  r: Refs,
  e: Editor,
  draft: boolean,
  rules: readonly Rule[],
  cat: RuleCatalog | null,
): void {
  const session = get(e.chatID);
  const savedIDs = rules.map((rule) => saved(e, rule.id));
  const key =
    cat === null
      ? ""
      : JSON.stringify([
          e.chatID,
          rules,
          savedIDs,
          session?.bot,
          session === undefined ? false : turnLive(session),
        ]);
  if (key === drawn.rules) {
    return;
  }
  drawn.rules = key;
  const focusedRule = (document.activeElement as HTMLElement | null)?.closest<HTMLElement>(
    ".bot-setup-rule",
  )?.dataset["rule"];
  if (cat === null) {
    r.rules.replaceChildren();
    return;
  }
  const now = Date.now();
  const working = session !== undefined && turnLive(session);
  r.rules.replaceChildren(
    ...rules.map((rule, i) => {
      const sayID = `bot-setup-rule-say-${String(i)}`;
      const next =
        draft || session?.bot === undefined
          ? null
          : ruleNext(rule.spec.name, session.bot, working, now);
      const lines = ruleStatus(rule, { draft, next, working, now }).folded;
      const status = el("p", { className: "bot-setup-rule-status" });
      lines.forEach((l, j) => {
        if (j > 0) {
          status.append(" · ");
        }
        status.append(el("span", { className: l.warn ? "warn" : null }, l.text));
      });
      const pick = simpleShapeOf(rule.spec);
      const point = pick === null ? undefined : startingPoint(pick.start);
      return el(
        "div",
        { className: "bot-setup-rule", "data-rule": String(i) },
        el("div", { className: "bot-setup-rule-text" }, ruleSay(rule, cat, sayID), status),
        point === undefined || pick === null
          ? null
          : choiceSelect(point, pick.choice, { "aria-label": point.choiceLabel }, (choice) => {
              if (shownEditor() === e) {
                pickRule(e, i, { ...pick, choice });
              }
            }),
        draft
          ? null
          : el(
              "button",
              {
                type: "button",
                className: "btn-small bot-setup-run-now",
                "aria-describedby": sayID,
                disabled: savedIDs[i] !== true,
                onclick: () => {
                  runNow(e, rule.id);
                },
              },
              "Run now",
            ),
      );
    }),
  );
  if (focusedRule !== undefined) {
    r.rules.querySelector<HTMLElement>(`[data-rule="${CSS.escape(focusedRule)}"] select`)?.focus();
  }
}

/** Where each field error shows: the goal's and the name's under the goal box, a rule's under the one choice when
 *  one is drawn, the rest in the status line. */
function placed(e: Editor, mode: Mode): { goal: string; choice: string; rest: string[] } {
  let goal = "";
  let choice = "";
  const rest: string[] = [];
  for (const f of e.fieldErrors) {
    if (f.field === "goal" || f.field === "name") {
      goal ||= f.error;
    } else if (f.field.startsWith("rules[") && mode !== "list") {
      choice ||= f.error;
    } else {
      rest.push(f.error);
    }
  }
  return { goal, choice, rest };
}

/** The store's press line with its buttons, keyed by what it shows. */
function lineOf(e: Editor, draft: boolean): { key: string; parts: HTMLElement[] } {
  const line = pressLine(e, draft);
  if (line === null) {
    return { key: "", parts: [] };
  }
  const buttons = line.retry
    ? [smallButton("Retry", onShown(retry))]
    : [smallButton("Use theirs", onShown(useTheirs)), smallButton("Keep mine", onShown(keepMine))];
  return {
    key: `${String(line.retry)}:${line.text}`,
    parts: [el("span", null, line.text), ...buttons],
  };
}

/** A draft's setup is its whole view, so a deleted draft leaves by closing its tab, as its × does. */
export function leaveDraft(id: string): void {
  const tab = tabIdFor("chat", id);
  if (tab !== "") {
    void closeTab(tab);
  }
}

function paint(): void {
  const r = refs;
  const v = current();
  if (r === null || v === null) {
    return;
  }
  if (bound?.gone === true) {
    const id = bound.chatID;
    bound = null;
    if (v.draft) {
      leaveDraft(id);
    } else {
      closeBotSetup();
    }
    return;
  }
  const e = shownEditor();
  if (e === null) {
    return;
  }
  const f = view(e);
  const waiting = f === null;
  const cat = watchRuleCatalog();
  const rules = rulesOf(e);
  const mode = waiting ? "none" : modeOf(rules);
  const goal = f?.goal ?? "";
  const only = rules[0];
  const pick = onlyPick(rules);
  const errors = placed(e, mode);

  if (waiting) {
    r.root.setAttribute("aria-busy", "true");
  } else {
    r.root.removeAttribute("aria-busy");
  }
  r.back.hidden = v.draft;
  r.nameText.textContent = v.draft ? "New Bot" : (f?.name ?? get(v.id)?.name ?? "");
  if (r.goal.value !== goal) {
    r.goal.value = goal;
  }
  r.goal.readOnly = waiting;
  showError(r.goal, r.goalError, errors.goal, e.conflicts.has("goal"));

  const offered = cat === null ? [] : startingPointsFor(cat);
  const desc = mode === "list" ? DESC_LIST : offered.length > 1 ? DESC : DESC_ONE;
  if (r.desc.textContent !== desc) {
    r.desc.textContent = desc;
  }
  const points = mode === "list" || waiting ? [] : offered;
  // One way to act is no choice: its card shows only to add the rule a Bot without one lacks.
  const framed = points.length > 1;
  const cards = framed || pick === null ? points : [];
  r.or.hidden = !framed;
  r.starts.hidden = cards.length === 0;
  drawOptions(r, cards, framed, pick?.start ?? null);
  drawChoice(
    r,
    points.length === 0 ? null : pick,
    errors.choice,
    only !== undefined && e.conflicts.has(`rule:${only.id}`),
  );

  const sentence =
    pick === null || points.length === 0
      ? ""
      : mode === "one" && only?.spec.enabled === false
        ? OFF
        : simpleSummary(pick);
  r.summary.textContent = sentence;
  r.summary.hidden = sentence === "";
  r.runRow.hidden = v.draft || mode !== "one";
  r.run.disabled = only === undefined || !saved(e, only.id);

  if (mode === "list") {
    drawRules(r, e, v.draft, rules, cat);
  } else if (drawn.rules !== "") {
    drawn.rules = "";
    r.rules.replaceChildren();
  }
  shownText(r.none, mode === "none" && !waiting ? NO_RULES : "");
  shownText(r.rulesNote, mode === "list" ? "Change these on the Advanced page." : "");

  const failed = e.save.kind === "failed" ? e.save : null;
  const status = v.draft
    ? ""
    : errors.rest.length > 0
      ? errors.rest.join(" ")
      : failed !== null
        ? failed.error
        : e.saved > 0 && !busy(e)
          ? "Saved"
          : "";
  r.status.textContent = status;
  r.status.hidden = status === "";
  r.status.classList.toggle("warn", status !== "Saved");
  if (e.saved > (heard.get(e) ?? 0)) {
    announce("Saved");
  }
  heard.set(e, e.saved);

  const line = lineOf(e, v.draft);
  if (r.changed.dataset["shows"] !== line.key) {
    r.changed.dataset["shows"] = line.key;
    r.changed.replaceChildren(...line.parts);
  }
  const notice = !v.draft
    ? ""
    : errors.rest.length > 0
      ? errors.rest.join(" ")
      : failed?.reason === "lost"
        ? failed.error || NOT_CREATED
        : "";
  shownText(r.notice, notice);

  r.cta.hidden = !v.draft;
  const typed = goal.trim() !== "";
  r.create.disabled = !typed || waiting || busy(e) || e.conflicts.size > 0 || e.invalid.size > 0;
  r.createHint.hidden = typed;
  r.advanced.href = buildPath({ kind: "chat", id: v.id, bot: true });
  r.importRow.hidden = !v.draft;
}

/** `p` reads `text`, and is drawn only while it has some, so a hidden line's words never reach the screen's text. */
function shownText(p: HTMLElement, text: string): void {
  p.textContent = text;
  p.hidden = text === "";
}

function smallButton(label: string, onPress: () => void): HTMLElement {
  return el("button", { type: "button", className: "btn-small", onclick: onPress }, label);
}

function build(root: HTMLElement): Refs {
  const r: Refs = {
    root,
    back: el(
      "button",
      {
        type: "button",
        className: "bot-adv-link bot-setup-back",
        onclick: () => {
          closeBotSetup();
        },
      },
      iconEl(ICON_CHEVRON_LEFT),
      "Back to chat",
    ) as HTMLButtonElement,
    nameText: el("bdi"),
    desc: el("p", { className: "bot-setup-desc" }, DESC_ONE),
    goal: el("textarea", {
      id: "bot-setup-goal",
      className: "page-textarea bot-setup-goal",
      placeholder: PLACEHOLDER,
      rows: 3,
      "aria-describedby": "bot-setup-goal-error",
      oninput: onGoalInput,
      onblur: onGoalBlur,
    }) as HTMLTextAreaElement,
    goalError: el("p", {
      id: "bot-setup-goal-error",
      className: "section-hint field-error",
      hidden: true,
    }),
    or: el("p", { id: "bot-setup-or", className: "bot-setup-or" }, "Pick when it acts:"),
    starts: el("div", { className: "bot-setup-starts" }),
    choiceRow: el("div", { className: "bot-setup-choice" }),
    summary: el("p", { className: "bot-setup-summary", "aria-live": "polite" }),
    none: el("p", { className: "bot-setup-none", hidden: true }),
    runRow: el("div", { className: "bot-setup-run" }),
    run: el("button", { type: "button", className: "btn-small" }, "Run now") as HTMLButtonElement,
    rules: el("div", { className: "bot-setup-rules" }),
    rulesNote: el("p", { className: "bot-setup-rules-note", hidden: true }),
    status: el("p", { className: "bot-setup-status" }),
    changed: el("div", { className: "bot-setup-changed" }),
    notice: el("p", { className: "bot-setup-notice", role: "alert", hidden: true }),
    cta: el("div", { className: "bot-setup-cta" }),
    create: el(
      "button",
      {
        type: "button",
        className: "btn-small btn-primary bot-setup-create",
        "aria-describedby": "bot-setup-create-hint",
      },
      "Create Bot",
    ) as HTMLButtonElement,
    createHint: el(
      "p",
      { id: "bot-setup-create-hint", className: "bot-setup-hint" },
      "Say what it should do",
    ),
    advanced: el("a", { className: "bot-setup-advanced" }, "Advanced setup") as HTMLAnchorElement,
    importRow: el("p", { className: "bot-setup-more" }),
  };
  const importLink = el(
    "button",
    {
      type: "button",
      className: "bot-adv-link bot-setup-import",
      "aria-describedby": "bot-setup-import-help",
    },
    "Import a Bot file…",
  ) as HTMLButtonElement;
  importLink.onclick = () => {
    onImport(importLink);
  };
  r.importRow.append(
    importLink,
    el(
      "span",
      { id: "bot-setup-import-help", className: "bot-setup-advanced-help" },
      "Start from a file exported from marotte",
    ),
  );
  r.run.onclick = onShown((e) => {
    runNow(e, view(e)?.rules[0]?.id ?? "");
  });
  r.runRow.append(r.run);
  r.create.onclick = onShown((e) => {
    if (current()?.draft === true && (view(e)?.goal.trim() ?? "") !== "") {
      settleGoal(e);
      startBot(e);
    }
  });
  r.cta.append(r.create, r.createHint);
  r.advanced.onclick = (e: MouseEvent) => {
    const v = current();
    if (v === null || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) {
      return;
    }
    e.preventDefault();
    openAdvanced(v.id);
  };
  root.replaceChildren(
    el(
      "div",
      { className: "bot-setup-col" },
      r.back,
      el(
        "p",
        { className: "bot-setup-name", id: "bot-setup-name" },
        iconEl(ICON_MODEL_UI),
        r.nameText,
      ),
      r.desc,
      el(
        "label",
        { htmlFor: "bot-setup-goal", className: "bot-setup-label" },
        "What should this Bot do?",
      ),
      r.goal,
      r.goalError,
      r.none,
      r.or,
      r.starts,
      r.choiceRow,
      r.summary,
      r.runRow,
      r.rules,
      r.rulesNote,
      r.status,
      r.changed,
      r.notice,
      r.cta,
      el(
        "p",
        { className: "bot-setup-more" },
        r.advanced,
        el(
          "span",
          { className: "bot-setup-advanced-help" },
          "More ways to act, limits, memory, model and approvals",
        ),
      ),
      r.importRow,
    ),
  );
  rovingFocus(r.starts, "[role='option']");
  root.addEventListener("keydown", (e) => {
    const v = current();
    if (e.key === "Escape" && !e.defaultPrevented && v !== null && !v.draft) {
      e.preventDefault();
      closeBotSetup();
    }
  });
  return r;
}

/** Show or hide the screen as the painted chat and the pill decide. Called once, from app.ts. */
export function initBotSetup(): void {
  const root = byId("bot-setup");
  refs = build(root);
  holdUnsaved("a Bot's setup", () => anyDirty((id) => !watchBotPage(id)));
  let shownKey = "";
  effect(() => {
    const key = viewKey.value;
    untracked(() => {
      const v = current();
      root.classList.toggle("hidden", v === null);
      root.toggleAttribute("data-draft", v?.draft === true);
      syncBotCovers();
      if (key === shownKey) {
        return;
      }
      shownKey = key;
      drawn = { options: null, choice: null, rules: null };
      bound = v === null ? null : editorFor(v.id);
      if (bound === null) {
        return;
      }
      heard.set(bound, bound.saved);
      ensureRuleCatalog();
      if (bound.base === null && !bound.reading) {
        read(bound);
      }
      paint();
      (v?.draft === true ? refs?.goal : refs?.back)?.focus();
    });
  });
  effect(() => {
    const header = shownHeader.value;
    untracked(() => {
      if (header === "") {
        return;
      }
      const [id, spec, rules] = JSON.parse(header) as [string, number, number];
      onHeader(editorFor(id), { spec_version: spec, rules_version: rules });
    });
  });
  effect(() => {
    watchEditors();
    watchRuleCatalog();
    untracked(paint);
  });
}

/** Open the simple setup over a started Bot's transcript; the Bot pill's press. */
export function openBotSetup(chatID: string): void {
  const active = document.activeElement;
  refocus =
    active instanceof HTMLElement && !(refs?.root.contains(active) ?? false) ? active : null;
  openFor.value = chatID;
}

/** Close the cover, returning focus where it was before it opened. */
export function closeBotSetup(): void {
  if (openFor.value === "") {
    return;
  }
  const inside = refs?.root.contains(document.activeElement) ?? false;
  openFor.value = "";
  if (inside && refocus?.isConnected === true) {
    refocus.focus();
  }
  refocus = null;
}

/** The started Bot whose cover is open, "" for none; tracked. */
export function watchBotSetupOpen(): string {
  return openFor.value;
}

// deadset:ignore DS1102 -- test seam: the goal timers, the editor stores and the catalogue read
export function _resetBotSetupForTest(): void {
  for (const t of goalTimers.values()) {
    clearTimeout(t);
  }
  goalTimers.clear();
  bound = null;
  _resetEditorsForTest();
  _resetRuleCatalogForTest();
  openFor.value = "";
}
