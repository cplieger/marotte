// The simple setup (design.md §9.3): a draft Bot's whole view, and a cover the Bot pill opens over a started Bot's
// transcript. A draft's fields stay on this page until Create bot; a started Bot's changes save as they are made,
// one save after another, each on the version the last one answered.
import { computed, effect, signal, untracked } from "@cplieger/reactive";
import { el } from "@cplieger/reactive/dom";
import {
  readBotSetup,
  runRuleNow,
  saveBot,
  type BotFieldError,
  type BotSaveResult,
} from "./actions/bots.js";
import {
  _resetDraftsForTest,
  draftFor,
  draftStart,
  forgetDraft,
  mintRuleKey,
  setDraft,
  watchAnyDraftTyped,
} from "./bot-draft.js";
import { setBotPageOpen, syncBotCovers, watchBotPage } from "./bot-view.js";
import { byId } from "./dom.js";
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
import { error as toastError } from "./toast.js";
import { newOpID, type BotSavePayload } from "./transport.js";
import { holdUnsaved, recheckUnsaved } from "./unsaved.js";
import type { BotSetup, Rule, RuleCatalog } from "./wire/types.gen.js";

const DESC = "Say what it should do. Pick when it acts. You can change anything later.";
const PLACEHOLDER = "For example: keep my open pull requests reviewed and tell me what needs me";
const CHANGED = "This Bot was changed on another device.";
const OFF = "This is turned off, so it will not run. Turn it on in Advanced setup.";
const NO_RULES = "This Bot acts only when you or its workflows wake it.";
const UNREAD = "Could not read this Bot.";
const GOAL_SAVE_MS = 1_000;

/** What the screen holds for one Bot. A draft's goal and rules live in `bot-draft.ts`; a started Bot's in `goal` and
 *  `rules`, which are what the next save sends. */
interface Model {
  setup: BotSetup | null;
  version: number;
  /** The highest header version a catch-up read was sent for. */
  asked: number;
  goal: string;
  /** A rule the server has not minted yet has id "". */
  rules: Rule[];
  saving: boolean;
  dirty: boolean;
  rulesDirty: boolean;
  goalTimer: ReturnType<typeof setTimeout> | null;
  /** The read that failed twice, which Retry sends again; null while none has. */
  unread: { seed: boolean; above: number } | null;
  /** The marked edit's last save failed with no field to fix, so Retry sends it again. */
  unsent: boolean;
  status: string;
  statusWarn: boolean;
  notice: string;
  changed: boolean;
  goalError: string;
  choiceError: string;
}

const models = new Map<string, Model>();
/** The started Bot whose cover the pill opened, "" for none. */
const openFor = signal("");
/** Moves whenever a model changes, so the screen repaints. */
const revision = signal(0);
let refocus: HTMLElement | null = null;

const bump = (): void => {
  revision.value++;
};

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

function newModel(): Model {
  return {
    setup: null,
    version: 0,
    asked: 0,
    goal: "",
    rules: [],
    saving: false,
    dirty: false,
    rulesDirty: false,
    goalTimer: null,
    unread: null,
    unsent: false,
    status: "",
    statusWarn: false,
    notice: "",
    changed: false,
    goalError: "",
    choiceError: "",
  };
}

/** The rules the screen shows: a draft's from `bot-draft.ts`, unsaved and so unnamed by the server. */
function rulesOf(id: string, m: Model, draft: boolean): Rule[] {
  return draft ? draftFor(id).rules.map((r) => ({ id: "", spec: r.spec, status: {} })) : m.rules;
}

/** The pick of rules the simple choices express as one, else null. */
function onlyPick(rules: readonly Rule[]): SimplePick | null {
  const [only, ...more] = rules;
  return only === undefined || more.length > 0 ? null : simpleShapeOf(only.spec);
}

// ---- reads ----------------------------------------------------------------------------------------

/** Read the setup, once more if the read fails. `seed` takes the Bot's goal and rules as the screen's own when the
 *  read is above `above`, and drops the read if an edit of the screen's is pending by the time it lands, so that
 *  edit's save 409s; otherwise only the version and the fields a save sends back as read move. `above` is a failed
 *  save's base_version: that save's read seeds over the edit it left unsent. A read older than a save's answer is
 *  dropped. */
async function readSetup(id: string, m: Model, seed: boolean, above = -1): Promise<void> {
  let s = await readBotSetup.dispatch(id);
  if (s === null && models.get(id) === m) {
    s = await readBotSetup.dispatch(id);
  }
  if (models.get(id) !== m) {
    return;
  }
  m.unread = s === null ? { seed, above } : null;
  if (s !== null) {
    landRead(m, s, seed, above);
  }
  bump();
}

function landRead(m: Model, s: BotSetup, seed: boolean, above: number): void {
  const version = s.bot?.spec_version ?? 0;
  const take = seed && version > above;
  const pending = m.goalTimer !== null || m.saving || m.changed || (m.dirty && above < 0);
  if (version < m.version || (take && pending)) {
    return;
  }
  m.setup = s;
  m.version = version;
  if (take) {
    m.goal = s.bot?.goal ?? "";
    m.rules = [...(s.bot?.rules ?? [])];
    m.dirty = false;
    m.rulesDirty = false;
    m.unsent = false;
  }
}

/** Read the setup again once the header says a write this screen did not make moved the Bot's version, unless an
 *  edit of this screen's is still to save: that save's 409 says so instead. */
function catchUp(id: string, draft: boolean, version: number): void {
  const m = models.get(id);
  if (
    m?.setup == null ||
    version <= Math.max(m.version, m.asked) ||
    m.saving ||
    m.dirty ||
    m.goalTimer !== null ||
    m.changed
  ) {
    return;
  }
  m.asked = version;
  void readSetup(id, m, !draft);
}

/** A started Bot's screen before its first read: it shows no choice and takes no edit. */
const loading = (m: Model, draft: boolean): boolean => !draft && m.setup === null;

function modelFor(id: string): Model {
  let m = models.get(id);
  if (m === undefined) {
    m = newModel();
    models.set(id, m);
  }
  return m;
}

// ---- saving a started Bot -------------------------------------------------------------------------

function payloadOf(m: Model, rules: readonly Rule[] | null): BotSavePayload | null {
  const s = m.setup;
  if (s?.bot == null) {
    return null;
  }
  return {
    name: s.name,
    goal: m.goal,
    ...(s.bot.steering === undefined ? {} : { steering: s.bot.steering }),
    memory: s.bot.memory,
    ...(s.model === "" ? {} : { model: s.model }),
    ...(s.effort === "" ? {} : { effort: s.effort }),
    ...(rules === null
      ? {}
      : {
          op_id: newOpID(),
          rules: rules.map((r) =>
            r.id === "" ? { spec: r.spec } : { rule_id: r.id, spec: r.spec },
          ),
        }),
    base_version: m.version,
  };
}

/** Name the rules by the ids the server minted for the save, index for index: the simple setup never reorders, so
 *  an edit made while the save was in flight keeps its place and takes the ids too. */
function adoptIDs(m: Model, r: BotSaveResult & { ok: true }): void {
  m.rules = m.rules.map((local, i) => {
    const minted = r.triggerIDs[i] ?? [];
    const triggers = local.spec.triggers.map((t, j) =>
      t.id === "" || t.id.startsWith("new:") ? { ...t, id: minted[j] ?? t.id } : t,
    );
    return {
      ...local,
      id: local.id === "" ? (r.ruleIDs[i] ?? "") : local.id,
      spec: { ...local.spec, triggers },
    };
  });
}

function placeErrors(
  m: Model,
  rules: readonly Rule[],
  fields: readonly BotFieldError[],
  fallback: string,
): string[] {
  const rest: string[] = [];
  for (const f of fields) {
    if (f.field === "goal" || f.field === "name") {
      m.goalError ||= f.error;
    } else if (f.field.startsWith("rules[") && modeOf(rules) !== "list") {
      m.choiceError ||= f.error;
    } else {
      rest.push(f.error);
    }
  }
  return fields.length === 0 ? [fallback] : rest;
}

function requestSave(id: string, m: Model, rules: boolean): void {
  m.dirty = true;
  m.rulesDirty ||= rules;
  if (!m.saving) {
    void flush(id, m);
  }
}

async function flush(id: string, m: Model): Promise<void> {
  m.saving = true;
  while (m.dirty && !m.changed) {
    const withRules = m.rulesDirty;
    const payload = payloadOf(m, withRules ? m.rules : null);
    if (payload === null) {
      break;
    }
    m.dirty = false;
    m.rulesDirty = false;
    const r = await saveBot.dispatch({ chatID: id, payload });
    if (models.get(id) !== m) {
      return;
    }
    const saved = settleSave(id, m, withRules, r, payload.base_version);
    bump();
    if (!saved) {
      break;
    }
  }
  m.saving = false;
  bump();
  recheckUnsaved();
}

/** Settle one save's answer; false when it saved nothing. A failed edit stays marked to send with the next, except
 *  after a 409, which shows the changed notice instead. */
function settleSave(
  id: string,
  m: Model,
  withRules: boolean,
  r: BotSaveResult | null,
  sent: number,
): boolean {
  m.goalError = "";
  m.choiceError = "";
  m.unsent = false;
  if (r?.ok === true) {
    m.version = r.version;
    if (withRules) {
      adoptIDs(m, r);
    }
    m.status = "Saved";
    m.statusWarn = false;
    announce("Saved");
    return true;
  }
  m.statusWarn = true;
  if (r !== null && r.status === 409 && r.reason === "bot_changed") {
    m.changed = true;
    m.dirty = false;
    m.status = "";
    return false;
  }
  m.dirty = true;
  m.rulesDirty ||= withRules;
  if (r !== null && r.status === 400) {
    m.status = placeErrors(m, m.rules, r.fields, r.error).join(" ");
    return false;
  }
  m.status =
    r?.error !== undefined && r.error !== "" ? r.error : "Could not save this Bot. Try again.";
  m.unsent = true;
  void readSetup(id, m, true, sent);
  return false;
}

function editRule(id: string, m: Model, draft: boolean, index: number, pick: SimplePick): void {
  if (draft) {
    const d = draftFor(id);
    setDraft(id, {
      ...d,
      rules: d.rules.map((r, i) => (i === index ? { ...r, spec: applyStart(r.spec, pick) } : r)),
    });
    bump();
    return;
  }
  const r = m.rules[index];
  if (r === undefined) {
    return;
  }
  m.rules[index] = { ...r, spec: applyStart(r.spec, pick) };
  requestSave(id, m, true);
  bump();
}

/** Reload replaces what the screen still had to save, so no pending edit holds the read back. */
async function reload(id: string, m: Model, draft: boolean): Promise<void> {
  if (m.goalTimer !== null) {
    clearTimeout(m.goalTimer);
    m.goalTimer = null;
  }
  m.dirty = false;
  m.rulesDirty = false;
  m.unsent = false;
  m.changed = false;
  m.status = "";
  m.notice = "";
  await readSetup(id, m, !draft);
  bump();
}

// ---- creating a draft -----------------------------------------------------------------------------

async function createBot(id: string, m: Model): Promise<void> {
  const d = draftFor(id);
  const s = m.setup;
  if (s === null || d.goal.trim() === "") {
    return;
  }
  m.saving = true;
  m.notice = "";
  m.goalError = "";
  m.choiceError = "";
  bump();
  const r = await saveBot.dispatch({
    chatID: id,
    payload: draftStart(d, s, newOpID(), m.version),
  });
  if (models.get(id) !== m) {
    return;
  }
  m.saving = false;
  if (r?.ok === true) {
    forgetDraft(id);
    const started = newModel();
    models.set(id, started);
    // The cover may have opened while the create was in flight, and its first read was held back then.
    if (viewKey.value === `${id}|bot`) {
      void readSetup(id, started, true);
    }
    if (r.kickoffError !== "") {
      toastError(r.kickoffError);
    }
    bump();
    return;
  }
  if (r !== null && r.status === 409 && r.reason === "bot_changed") {
    m.changed = true;
  } else if (r !== null && r.status === 400) {
    m.notice = placeErrors(m, rulesOf(id, m, true), r.fields, r.error).join(" ");
  } else {
    m.notice =
      r?.error !== undefined && r.error !== "" ? r.error : "Could not create the Bot. Try again.";
    void readSetup(id, m, false);
  }
  bump();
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
}

let refs: Refs | null = null;
/** What the drawn options, choice and rule list were built from, so a repaint rebuilds only what changed; null
 *  is "not drawn for this view yet". */
let drawn: { options: string | null; choice: string | null; rules: string | null } = {
  options: null,
  choice: null,
  rules: null,
};

/** The view the screen shows, or null when it is hidden. */
function current(): { id: string; draft: boolean } | null {
  const key = viewKey.value;
  if (key === "") {
    return null;
  }
  const at = key.lastIndexOf("|");
  return { id: key.slice(0, at), draft: key.slice(at + 1) === "draft" };
}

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

function onPickStart(start: string): void {
  const v = current();
  const p = startingPoint(start);
  if (v === null || p === undefined) {
    return;
  }
  const m = modelFor(v.id);
  if (loading(m, v.draft)) {
    return;
  }
  const fresh = { start, choice: p.defaultChoice };
  const rules = rulesOf(v.id, m, v.draft);
  if (rules.length === 0) {
    const spec = applyStart(null, fresh);
    if (v.draft) {
      setDraft(v.id, { ...draftFor(v.id), rules: [{ key: mintRuleKey(), spec }] });
    } else {
      m.rules = [{ id: "", spec, status: {} }];
      requestSave(v.id, m, true);
    }
    bump();
    return;
  }
  const pick = onlyPick(rules);
  if (pick !== null && pick.start !== start) {
    editRule(v.id, m, v.draft, 0, fresh);
  }
}

function onPickChoice(choice: string): void {
  const v = current();
  if (v === null) {
    return;
  }
  const m = modelFor(v.id);
  if (loading(m, v.draft)) {
    return;
  }
  m.choiceError = "";
  const pick = onlyPick(rulesOf(v.id, m, v.draft));
  if (pick !== null) {
    editRule(v.id, m, v.draft, 0, { ...pick, choice });
  }
}

function drawOptions(r: Refs, points: readonly StartingPoint[], selected: string | null): void {
  const key = JSON.stringify([points.map((p) => p.id), selected]);
  if (key === drawn.options) {
    return;
  }
  const keep = r.starts.contains(document.activeElement);
  drawn.options = key;
  r.starts.replaceChildren(
    ...points.map((p, i) =>
      el(
        "button",
        {
          type: "button",
          className: "bot-setup-start",
          role: "option",
          "aria-selected": String(p.id === selected),
          tabIndex: p.id === selected || (selected === null && i === 0) ? 0 : -1,
          "data-start": p.id,
          onclick: () => {
            onPickStart(p.id);
          },
        },
        iconEl(p.glyph),
        el(
          "span",
          { className: "bot-setup-start-text" },
          el("span", { className: "bot-setup-start-name" }, p.name),
          el("span", { className: "bot-setup-start-help" }, p.help),
        ),
      ),
    ),
  );
  if (keep) {
    r.starts.querySelector<HTMLElement>("[tabindex='0']")?.focus();
  }
}

function drawChoice(r: Refs, pick: SimplePick | null, error: string): void {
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
  showError(select, errorLine, error);
}

/** `error` under `control`, or none: the line's text, and `aria-invalid` while there is one. */
function showError(control: HTMLElement, line: HTMLElement, error: string): void {
  line.textContent = error;
  line.hidden = error === "";
  if (error === "") {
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
  chatID: string,
  m: Model,
  draft: boolean,
  rules: readonly Rule[],
  cat: RuleCatalog | null,
): void {
  const session = get(chatID);
  const key =
    cat === null
      ? ""
      : JSON.stringify([rules, session?.bot, session === undefined ? false : turnLive(session)]);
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
              editRule(chatID, m, draft, i, { ...pick, choice });
            }),
        draft
          ? null
          : el(
              "button",
              {
                type: "button",
                className: "btn-small bot-setup-run-now",
                "aria-describedby": sayID,
                disabled: rule.id === "",
                onclick: () => {
                  runNow(chatID, rule.id);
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

function runNow(chatID: string, ruleID: string): void {
  if (ruleID !== "") {
    void runRuleNow.dispatch({ chatID, ruleID, opID: newOpID() });
  }
}

function paint(): void {
  const r = refs;
  const v = current();
  if (r === null || v === null) {
    return;
  }
  const m = modelFor(v.id);
  const cat = watchRuleCatalog();
  const rules = rulesOf(v.id, m, v.draft);
  const mode = modeOf(rules);
  const goal = v.draft ? draftFor(v.id).goal : m.goal;
  const only = rules[0];
  const pick = onlyPick(rules);
  const waiting = loading(m, v.draft);

  r.back.hidden = v.draft;
  r.nameText.textContent = v.draft ? "New Bot" : (m.setup?.name ?? get(v.id)?.name ?? "");
  if (r.goal.value !== goal) {
    r.goal.value = goal;
  }
  r.goal.readOnly = waiting;
  showError(r.goal, r.goalError, m.goalError);

  const points = cat === null || mode === "list" || waiting ? [] : startingPointsFor(cat);
  r.or.hidden = points.length === 0;
  r.starts.hidden = points.length === 0;
  drawOptions(r, points, pick?.start ?? null);
  drawChoice(r, points.length === 0 ? null : pick, m.choiceError);

  const sentence =
    pick === null || points.length === 0
      ? ""
      : mode === "one" && only?.spec.enabled === false
        ? OFF
        : simpleSummary(pick);
  r.summary.textContent = sentence;
  r.summary.hidden = sentence === "";
  r.runRow.hidden = v.draft || mode !== "one";
  r.run.disabled = only === undefined || only.id === "";

  if (mode === "list") {
    drawRules(r, v.id, m, v.draft, rules, cat);
  } else if (drawn.rules !== "") {
    drawn.rules = "";
    r.rules.replaceChildren();
  }
  shownText(r.none, mode === "none" && !waiting ? NO_RULES : "");
  shownText(r.rulesNote, mode === "list" ? "Change these on the Advanced page." : "");

  r.status.textContent = m.status;
  r.status.hidden = m.status === "";
  r.status.classList.toggle("warn", m.statusWarn);
  const shows = m.changed
    ? "changed"
    : m.unread !== null
      ? "unread"
      : m.unsent && m.dirty && !m.saving
        ? "unsent"
        : "";
  if (r.changed.dataset["shows"] !== shows) {
    r.changed.dataset["shows"] = shows;
    r.changed.replaceChildren(
      ...(shows === "changed" ? lineWith(CHANGED, "Reload", onReload) : []),
      ...(shows === "unread" ? lineWith(UNREAD, "Retry", onRetry) : []),
      ...(shows === "unsent" ? [smallButton("Retry", onResend)] : []),
    );
  }
  r.notice.textContent = m.notice;
  r.notice.hidden = m.notice === "";

  r.cta.hidden = !v.draft;
  const typed = goal.trim() !== "";
  r.create.disabled = !typed || m.saving || m.setup === null;
  r.createHint.hidden = typed;
  r.advanced.href = buildPath({ kind: "chat", id: v.id, bot: true });
}

function onGoalInput(): void {
  const v = current();
  if (refs === null || v === null) {
    return;
  }
  const value = refs.goal.value;
  const m = modelFor(v.id);
  if (loading(m, v.draft)) {
    return;
  }
  m.goalError = "";
  if (v.draft) {
    setDraft(v.id, { ...draftFor(v.id), goal: value });
    bump();
    return;
  }
  m.goal = value;
  if (m.goalTimer !== null) {
    clearTimeout(m.goalTimer);
  }
  const id = v.id;
  m.goalTimer = setTimeout(() => {
    m.goalTimer = null;
    requestSave(id, m, false);
  }, GOAL_SAVE_MS);
  bump();
}

function onGoalBlur(): void {
  const v = current();
  const m = v === null || v.draft ? undefined : models.get(v.id);
  if (v === null || m === undefined || m.goalTimer === null) {
    return;
  }
  clearTimeout(m.goalTimer);
  m.goalTimer = null;
  requestSave(v.id, m, false);
}

/** `p` reads `text`, and is drawn only while it has some, so a hidden line's words never reach the screen's text. */
function shownText(p: HTMLElement, text: string): void {
  p.textContent = text;
  p.hidden = text === "";
}

function lineWith(text: string, label: string, onPress: () => void): HTMLElement[] {
  return [el("span", null, text), smallButton(label, onPress)];
}

function smallButton(label: string, onPress: () => void): HTMLElement {
  return el("button", { type: "button", className: "btn-small", onclick: onPress }, label);
}

function onReload(): void {
  const v = current();
  if (v !== null) {
    void reload(v.id, modelFor(v.id), v.draft);
  }
}

function onResend(): void {
  const v = current();
  const m = v === null || v.draft ? undefined : models.get(v.id);
  if (v !== null && m !== undefined && m.dirty && !m.saving) {
    m.unsent = false;
    void flush(v.id, m);
    bump();
  }
}

function onRetry(): void {
  const v = current();
  const m = v === null ? undefined : models.get(v.id);
  const u = m?.unread;
  if (v !== null && m !== undefined && u != null) {
    m.unread = null;
    bump();
    void readSetup(v.id, m, u.seed, u.above);
  }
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
    starts: el("div", {
      className: "bot-setup-starts",
      role: "listbox",
      "aria-labelledby": "bot-setup-or",
    }),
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
      "Create bot",
    ) as HTMLButtonElement,
    createHint: el(
      "p",
      { id: "bot-setup-create-hint", className: "bot-setup-hint" },
      "Say what it should do",
    ),
    advanced: el("a", { className: "bot-setup-advanced" }, "Advanced setup") as HTMLAnchorElement,
  };
  r.run.onclick = () => {
    const v = current();
    if (v !== null) {
      runNow(v.id, models.get(v.id)?.rules[0]?.id ?? "");
    }
  };
  r.runRow.append(r.run);
  r.create.onclick = () => {
    const v = current();
    if (v?.draft === true) {
      void createBot(v.id, modelFor(v.id));
    }
  };
  r.cta.append(r.create, r.createHint);
  r.advanced.onclick = (e: MouseEvent) => {
    const v = current();
    if (v === null || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) {
      return;
    }
    e.preventDefault();
    pushRoute({ kind: "chat", id: v.id, bot: true });
    setBotPageOpen(v.id, true);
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
      el("p", { className: "bot-setup-desc" }, DESC),
      el(
        "label",
        { htmlFor: "bot-setup-goal", className: "bot-setup-label" },
        "What should this Bot do?",
      ),
      r.goal,
      r.goalError,
      r.or,
      r.starts,
      r.choiceRow,
      r.summary,
      r.none,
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
  holdUnsaved("a Bot's setup", () => {
    // eslint-disable-next-line @typescript-eslint/no-unused-expressions
    revision.value;
    return (
      watchAnyDraftTyped() ||
      [...models.values()].some((m) => m.dirty || m.saving || m.goalTimer !== null)
    );
  });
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
      if (v === null) {
        return;
      }
      ensureRuleCatalog();
      const m = models.get(v.id);
      if (m === undefined || (!v.draft && !m.saving && !m.dirty && m.goalTimer === null)) {
        void readSetup(v.id, modelFor(v.id), !v.draft);
      }
      paint();
      (v.draft ? refs?.goal : refs?.back)?.focus();
    });
  });
  effect(() => {
    // eslint-disable-next-line @typescript-eslint/no-unused-expressions
    revision.value;
    watchRuleCatalog();
    const v = current();
    const version = v === null ? undefined : watchSession(v.id)?.bot?.spec_version;
    untracked(() => {
      if (v !== null && version !== undefined) {
        catchUp(v.id, v.draft, version);
      }
      paint();
    });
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

// deadset:ignore DS1102 -- test seam: the screen's models, the catalogue read and the draft map
export function _resetBotSetupForTest(): void {
  for (const m of models.values()) {
    if (m.goalTimer !== null) {
      clearTimeout(m.goalTimer);
    }
  }
  models.clear();
  _resetRuleCatalogForTest();
  openFor.value = "";
  _resetDraftsForTest();
  bump();
}
