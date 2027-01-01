// The Advanced page: a Bot's whole setup at /chat/{id}/bot, one form with one Save. It paints the
// Bot's editor store (bot-editor.ts), which the simple setup shares, and holds only view state: a started Bot's
// edits wait there for Save changes, a draft's for Create Bot.
import { computed, effect, signal, touch, untracked } from "@cplieger/reactive";
import { el } from "@cplieger/reactive/dom";
import { clearBotMemory, exportBot, loadBotMemory, runRuleNow } from "./actions/bots.js";
import {
  anyDirty,
  createName,
  discard,
  edit as editStore,
  editorFor,
  findEditor,
  keepMine,
  onHeader,
  pressLine,
  read,
  retry,
  saveChanges,
  setInvalid,
  startBot,
  unsavedCount,
  useTheirs,
  view,
  watchEditors,
  type Editor,
  type FieldError,
  type Form,
} from "./bot-editor.js";
import { buildRulesBlock, type RuleError, type RulesBlock } from "./bot-rules.js";
import { closeBotSetup, leaveDraft, openBotSetup, watchBotSetupOpen } from "./bot-setup.js";
import {
  _resetBotViewForTest,
  botPageHoldsEdits,
  botPageOpen,
  LEAVE_PAGE,
  openBotPages,
  setBotPageOpen,
  syncBotCovers,
  watchBotPage,
} from "./bot-view.js";
import { confirm } from "./confirm.js";
import { byId, maybeEl } from "./dom.js";
import { effortLabel } from "./effort.js";
import { formatSize } from "./files-shared.js";
import { forgeRows } from "./forge-store.js";
import { iconEl } from "./icon-el.js";
import { ICON_CHEVRON_LEFT } from "./icons.js";
import { announce } from "./legacy-ui/announce.js";
import { formatDateClock } from "./locale-time.js";
import {
  catalogNotice,
  getCachedModels,
  MODEL_AUTO,
  RETRY_LABEL,
  retryCatalog,
  watchCatalog,
} from "./model-list.js";
import { shownSettingsSignal } from "./persist.js";
import { buildPath, type Route } from "./route-path.js";
import type { GitAccounts } from "./rule-flow.js";
import { accountSite } from "./rule-phrase.js";
import { ruleTime } from "./rule-status.js";
import { _resetRuleCatalogForTest, ensureRuleCatalog, watchRuleCatalog } from "./rule-catalog.js";
import { pushRoute, replaceRoute } from "./router.js";
import { getEffortDefaultFor } from "./session-context.js";
import { openSetting } from "./settings-highlight.js";
import { loadDefaultModel, savedDefaultModel } from "./settings.js";
import { watchPaintedId, watchSession } from "./store.js";
import { newOpID } from "./transport.js";
import { holdUnsaved } from "./unsaved.js";
import type { BotAgent } from "./wire/types.gen.js";

/** Beside the line of an agent's save, while Unattended Bot turns is on. */
const AGENT_SAVED = "Save it yourself to let it use Unattended Bot turns.";
const UNATTENDED =
  "Settings → Permissions → Unattended Bot turns decides what an automatic turn may approve.";
const WORKFLOWS_OFF = "Workflows are off in Settings, so this Bot can't hand work to a workflow.";
const NOT_CREATED = "Could not create the Bot. Try again.";
const EXPORT_HELP =
  "Holds the goal, steering, rules, model and settings. Never a webhook secret, the Bot's memory or anything the Bot did.";
const EXPORT_UNSAVED = "Exports the saved Bot. Save first to include your changes.";
/** The fields whose import notice shows beside their control; any other shows at the page's top. */
const NOTED = ["model", "effort", "supervised"] as const;

const importedFrom = (file: string): string =>
  `Imported from ${file}. Its goal, steering and rule prompts become this Bot's instructions. Read them before you press Create Bot, and import files only from people you trust.`;

/** The memory file's text while View shows it, by chat. */
const memoryTexts = new Map<string, string>();
const revision = signal(0);
const bump = (): void => {
  revision.value++;
};
let rereadCatalog: () => Promise<void> = () => Promise.resolve();
/** The store the page painted, bound on each change of the shown Bot. */
let bound: Editor | null = null;
/** Each store's saved count when the page last said "Saved". */
const heard = new WeakMap<Editor, number>();
/** The field errors the page last drew, and the sentence of those no field shows. */
let drawnErrors: { readonly of: readonly FieldError[] | null; readonly rest: string } = {
  of: null,
  rest: "",
};

/** "<id>|draft", "<id>|bot" or "" for the painted chat. */
const viewKey = computed(() => {
  const id = watchPaintedId();
  const bot = id === "" ? undefined : watchSession(id)?.bot;
  if (bot === undefined || !watchBotPage(id)) {
    return "";
  }
  return `${id}|${bot.state === "draft" ? "draft" : "bot"}`;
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

function current(): { id: string; draft: boolean } | null {
  const key = viewKey.value;
  if (key === "") {
    return null;
  }
  const at = key.lastIndexOf("|");
  return { id: key.slice(0, at), draft: key.slice(at + 1) === "draft" };
}

/** The store the page painted, while the page still shows its Bot and it is that Bot's store: every dispatch
 *  checks this at the press. */
function shownEditor(): Editor | null {
  const v = current();
  return v !== null && bound?.chatID === v.id && findEditor(v.id) === bound ? bound : null;
}

const pageRoute = (id: string): Route => ({ kind: "chat", id, bot: true });

/** Canonical JSON, objects with their keys sorted. */
function canon(v: unknown): string {
  return JSON.stringify(v, (_k, x: unknown) =>
    x !== null && typeof x === "object" && !Array.isArray(x)
      ? Object.fromEntries(Object.entries(x).sort(([a], [b]) => (a < b ? -1 : 1)))
      : x,
  );
}

// ---- edits and saves -----------------------------------------------------------------------------

function edit(fn: (f: Form) => Form): void {
  const e = shownEditor();
  if (e !== null) {
    editStore(e, fn, "advanced");
  }
}

function onSave(e: Editor): void {
  if (refs?.rules.validate() !== false) {
    saveChanges(e);
  }
}

function onCreate(e: Editor): void {
  if ((view(e)?.goal.trim() ?? "") !== "" && refs?.rules.validate() !== false) {
    startBot(e);
  }
}

function runNow(e: Editor, ruleID: string): void {
  if (shownEditor() === e && (e.base?.rules.some((r) => r.id === ruleID) ?? false)) {
    void runRuleNow.dispatch({ chatID: e.chatID, ruleID, opID: newOpID() });
  }
}

function clearFieldErrors(): void {
  refs?.errors.replaceChildren();
  if (refs !== null) {
    refs.errors.hidden = true;
  }
}

/** A refused save's errors under their fields; one takes focus, two or more list in the focused summary at the top.
 *  Answers the sentence of the errors no field shows. */
function showFieldErrors(fields: readonly FieldError[]): string {
  const x = refs;
  if (x === null) {
    return "";
  }
  const shown = fields
    .filter((f) => f.field !== "")
    .map((f) => {
      const m = /^rules\[\d+\]\.(.+)$/.exec(f.field);
      if (m !== null && f.ruleID !== undefined) {
        const e: RuleError = { ruleID: f.ruleID, field: m[1] ?? "", error: f.error };
        return { error: f.error, control: x.rules.showErrors([e])[0] ?? null, inline: true };
      }
      const control = f.field === "goal" ? x.goal : f.field === "name" ? x.name : null;
      return { error: f.error, control, inline: false };
    });
  if (shown.length === 1) {
    shown[0]?.control?.focus();
  } else if (shown.length > 1) {
    x.errors.replaceChildren(
      el("p", null, `${String(shown.length)} settings need a fix before they save`),
      el(
        "ul",
        null,
        ...shown.map((e) => {
          const target = e.control;
          if (target === null) {
            return el("li", null, e.error);
          }
          const link = el("a", { href: `#${target.id}` }, e.error) as HTMLAnchorElement;
          link.onclick = (ev: MouseEvent) => {
            ev.preventDefault();
            const now = target.id === "" ? null : maybeEl(target.id);
            (now ?? target).focus();
          };
          return el("li", null, link);
        }),
      ),
    );
    x.errors.hidden = false;
    x.errors.focus();
  }
  return [
    ...fields.filter((f) => f.field === "").map((f) => f.error),
    ...shown.filter((e) => !e.inline).map((e) => e.error),
  ].join(" ");
}

/** The store's field errors, drawn once per refusal; answers the sentence of those no field shows. */
function drawFieldErrors(e: Editor): string {
  if (drawnErrors.of !== e.fieldErrors) {
    clearFieldErrors();
    drawnErrors = { of: e.fieldErrors, rest: showFieldErrors(e.fieldErrors) };
  }
  return drawnErrors.rest;
}

// ---- memory --------------------------------------------------------------------------------------

async function viewMemory(e: Editor): Promise<void> {
  const id = e.chatID;
  if (memoryTexts.delete(id)) {
    bump();
    return;
  }
  const m = await loadBotMemory.dispatch(id);
  if (m !== null && shownEditor() === e) {
    memoryTexts.set(id, m.text);
    bump();
  }
}

async function clearMemory(e: Editor): Promise<void> {
  const yes = await confirm({
    title: "Clear this Bot's memory?",
    body: "Its notes go back to the starting note. This can't be undone.",
    confirmLabel: "Clear memory",
    variant: "destructive",
  });
  if (!yes || shownEditor() !== e || (await clearBotMemory.dispatch(e.chatID)) !== true) {
    return;
  }
  const shown = memoryTexts.delete(e.chatID);
  read(e);
  bump();
  if (shown && shownEditor() === e) {
    await viewMemory(e);
  }
}

// ---- leaving -------------------------------------------------------------------------------------

function dropPage(id: string): void {
  memoryTexts.delete(id);
  if (bound?.chatID === id) {
    bound = null;
  }
  setBotPageOpen(id, false);
}

/** Whether `id`'s page may go: nothing a leave drops, or the user chose Leave, which drops it. */
async function mayLeave(id: string): Promise<boolean> {
  if (!botPageHoldsEdits(id)) {
    return true;
  }
  if (!(await confirm(LEAVE_PAGE))) {
    return false;
  }
  const e = findEditor(id);
  if (e !== undefined) {
    discard(e);
  }
  return true;
}

/** Simple setup and Escape: back to the simple setup, a started Bot's over its transcript. */
async function toSimple(): Promise<void> {
  const v = current();
  if (v === null || !(await mayLeave(v.id))) {
    return;
  }
  dropPage(v.id);
  pushRoute({ kind: "chat", id: v.id });
  if (!v.draft && watchBotSetupOpen() !== v.id) {
    openBotSetup(v.id);
  }
}

// ---- the page ------------------------------------------------------------------------------------

interface Refs {
  readonly root: HTMLElement;
  readonly back: HTMLAnchorElement;
  readonly name: HTMLInputElement;
  readonly unsaved: HTMLElement;
  readonly save: HTMLButtonElement;
  readonly create: HTMLButtonElement;
  readonly createHint: HTMLElement;
  readonly notice: HTMLElement;
  readonly errors: HTMLElement;
  readonly changed: HTMLElement;
  readonly madeBy: HTMLElement;
  readonly changedBy: HTMLElement;
  readonly agentSaved: HTMLElement;
  readonly goal: HTMLTextAreaElement;
  readonly rules: RulesBlock;
  readonly memory: HTMLInputElement;
  readonly memorySize: HTMLElement;
  readonly view: HTMLButtonElement;
  readonly clear: HTMLButtonElement;
  readonly memoryText: HTMLElement;
  readonly steering: HTMLTextAreaElement;
  readonly modelRow: HTMLElement;
  readonly modelNotice: HTMLElement;
  readonly model: HTMLSelectElement;
  readonly effortRow: HTMLElement;
  readonly effort: HTMLSelectElement;
  readonly supervised: HTMLInputElement;
  readonly workflowsOff: HTMLElement;
  readonly imported: HTMLElement;
  readonly notes: Readonly<Record<(typeof NOTED)[number], HTMLElement>>;
  readonly thisBot: HTMLElement;
  readonly fileRow: HTMLElement;
  readonly fileUnsaved: HTMLElement;
  readonly fileExport: HTMLButtonElement;
}

let refs: Refs | null = null;
let drawnModels = "";

/** The listed model an unset Bot model runs on: kiro-cli's saved default, else the one Kiro marks, else Auto; ""
 *  when the list names none of them. */
function defaultModelID(): string {
  const models = getCachedModels();
  return (
    [
      savedDefaultModel.value,
      models.find((m) => m.is_default === true)?.model_id ?? "",
      MODEL_AUTO,
    ].find((id) => id !== "" && models.some((m) => m.model_id === id)) ?? ""
  );
}

/** The listed tier `model` runs on when no effort is chosen: kiro-cli's saved level for it, else its own default. */
function defaultTier(model: string, tiers: readonly string[]): string {
  const info = getCachedModels().find((m) => m.model_id === model);
  return (
    [getEffortDefaultFor(model), info?.default_effort_level ?? ""].find((t) => tiers.includes(t)) ??
    ""
  );
}

function setValue(c: HTMLInputElement | HTMLTextAreaElement, value: string): void {
  if (c.value !== value) {
    c.value = value;
  }
}

/** The effort a model change keeps: unset stays unset, a chosen one stays when the new model offers it, else that
 *  model's default tier. */
function effortFor(model: string, effort: string): string {
  const runs = model === "" ? defaultModelID() : model;
  const tiers = getCachedModels().find((m) => m.model_id === runs)?.effort_tiers ?? [];
  if (tiers.length === 0 || tiers.includes(effort)) {
    return tiers.length === 0 ? "" : effort;
  }
  return effort === "" ? "" : defaultTier(runs, tiers);
}

function option(value: string, text: string): HTMLOptionElement {
  return el("option", { value }, text) as HTMLOptionElement;
}

function drawModel(r: Refs, f: Form): void {
  const notice = catalogNotice();
  const models = getCachedModels();
  r.modelNotice.hidden = notice === null;
  r.modelRow.hidden = notice !== null;
  if (notice !== null) {
    r.modelNotice.replaceChildren(
      el("span", null, notice.text),
      ...(notice.retry
        ? [
            el(
              "button",
              {
                type: "button",
                className: "btn-small",
                "aria-label": RETRY_LABEL,
                onclick: () => {
                  retryCatalog(rereadCatalog);
                },
              },
              "Retry",
            ),
          ]
        : []),
    );
    r.effortRow.hidden = true;
    drawnModels = "";
    return;
  }
  const def = defaultModelID();
  const runs = f.model === "" ? def : f.model;
  const tiers = models.find((m) => m.model_id === runs)?.effort_tiers ?? [];
  const defTier = defaultTier(runs, tiers);
  const key = canon([
    models.map((m) => [m.model_id, m.model_name]),
    f.model,
    def,
    tiers,
    defTier,
    f.effort,
  ]);
  if (key !== drawnModels) {
    drawnModels = key;
    // The default's entry stands for "unset" while nothing is chosen, and names the model once one is: a save omits
    // an unset model, so picking it back from another must send its id.
    const pick = (id: string, chosen: string): string => (chosen === "" ? "" : id);
    const known = f.model === "" ? def !== "" : models.some((m) => m.model_id === f.model);
    r.model.replaceChildren(
      ...(known ? [] : [option(f.model, f.model === "" ? "Kiro default" : f.model)]),
      ...models.map((m) =>
        m.model_id === def
          ? option(pick(m.model_id, f.model), `${m.model_name} (default)`)
          : option(m.model_id, m.model_name),
      ),
    );
    const tierKnown = f.effort === "" ? defTier !== "" : tiers.includes(f.effort);
    r.effort.replaceChildren(
      ...(tierKnown
        ? []
        : [option(f.effort, f.effort === "" ? "Default" : effortLabel({ id: f.effort }))]),
      ...tiers.map((t) =>
        t === defTier
          ? option(pick(t, f.effort), `${effortLabel({ id: t })} (default)`)
          : option(t, effortLabel({ id: t })),
      ),
    );
  }
  r.model.value = f.model;
  r.effort.value = f.effort;
  r.effortRow.hidden = tiers.length === 0;
}

const BLANK: Form = {
  name: "",
  goal: "",
  steering: "",
  memory: false,
  supervised: false,
  model: "",
  effort: "",
  rules: [],
};

function markConflict(control: HTMLElement, on: boolean): void {
  if (on) {
    control.setAttribute("aria-invalid", "true");
  } else {
    control.removeAttribute("aria-invalid");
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
    closeBotSetup();
    dropPage(id);
    replaceRoute({ kind: "chat", id });
    if (v.draft) {
      leaveDraft(id);
    }
    return;
  }
  const e = shownEditor();
  if (e === null) {
    return;
  }
  const shown = view(e);
  const waiting = shown === null;
  const f = shown ?? BLANK;
  const catalog = watchRuleCatalog();
  const busy = e.save.kind === "sending" || e.save.kind === "unknown";
  const held = e.conflicts.size > 0 || e.invalid.size > 0;
  const n = v.draft ? 0 : unsavedCount(e);
  const approvable =
    !v.draft &&
    e.setup?.bot?.changed_by !== undefined &&
    shownSettingsSignal.value?.bot_auto_approve === true;
  r.back.href = buildPath({ kind: "chat", id: v.id });
  r.save.hidden = v.draft;
  r.save.disabled = waiting || busy || held || (n === 0 && !approvable);
  r.unsaved.textContent = n === 0 ? "" : `${String(n)} unsaved ${n === 1 ? "change" : "changes"}`;
  r.create.hidden = !v.draft;
  const typed = f.goal.trim() !== "";
  r.create.disabled = !typed || waiting || busy || held;
  r.createHint.hidden = !v.draft || typed;
  const line = lineOf(e, v.draft);
  if (r.changed.dataset["shows"] !== line.key) {
    r.changed.dataset["shows"] = line.key;
    r.changed.replaceChildren(...line.parts);
  }
  if (e.saved > (heard.get(e) ?? 0)) {
    announce("Saved");
    r.rules.settled(e.chatID);
  }
  heard.set(e, e.saved);
  r.root.setAttribute("aria-busy", String(waiting || catalog === null));
  for (const c of [r.name, r.goal, r.steering, r.memory, r.model, r.effort, r.supervised]) {
    c.disabled = waiting;
  }
  const base = e.base;
  setValue(r.name, v.draft && f.name === base?.name ? "" : f.name);
  r.name.placeholder = v.draft ? createName(e) || "New Bot" : "";
  setValue(r.goal, f.goal);
  setValue(r.steering, f.steering);
  r.memory.checked = f.memory;
  r.supervised.checked = f.supervised;
  for (const [control, field] of [
    [r.name, "name"],
    [r.goal, "goal"],
    [r.steering, "steering"],
    [r.memory, "memory"],
    [r.supervised, "supervised"],
    [r.model, "model"],
  ] as const) {
    markConflict(control, e.conflicts.has(field));
  }
  const saved = new Map((base?.rules ?? []).map((x) => [x.id, canon(x.spec)]));
  r.rules.paint({
    chatID: v.id,
    draft: v.draft,
    catalog: waiting ? null : catalog,
    accounts: gitAccounts(f),
    rules: f.rules.map((x) => ({ ...x, status: e.statuses.get(x.id) ?? {} })),
    changed: new Set(f.rules.filter((x) => saved.get(x.id) !== canon(x.spec)).map((x) => x.id)),
    conflicted: new Set(f.rules.filter((x) => e.conflicts.has(`rule:${x.id}`)).map((x) => x.id)),
    edit: (rules) => {
      edit((x) => ({ ...x, rules: rules.map(({ id, spec }) => ({ id, spec })) }));
    },
    run: (ruleID) => {
      runNow(e, ruleID);
    },
    invalid: (path, message) => {
      setInvalid(e, path, message);
    },
    notices: ruleNotices(e),
  });
  const rest = drawFieldErrors(e);
  const lost = e.save.kind === "failed" && e.save.reason === "lost" ? e.save : null;
  const notice =
    rest !== "" ? rest : lost === null ? "" : lost.error || (v.draft ? NOT_CREATED : "");
  r.notice.textContent = notice;
  r.notice.hidden = notice === "";
  drawImport(r, e, v.draft);
  const made = e.setup?.bot?.made_by;
  const last = e.setup?.bot?.changed_by;
  drawAgent(r.madeBy, "Made", made);
  drawAgent(r.changedBy, "Changed", last?.at === made?.at ? undefined : last);
  r.agentSaved.hidden = !approvable;
  if (v.draft) {
    r.fileRow.remove();
  } else if (r.thisBot.lastElementChild !== r.fileRow) {
    r.thisBot.append(r.fileRow);
  }
  r.fileUnsaved.textContent = n === 0 ? "" : EXPORT_UNSAVED;
  r.fileUnsaved.hidden = n === 0;
  r.fileExport.setAttribute(
    "aria-describedby",
    n === 0 ? "bot-adv-file-help" : "bot-adv-file-help bot-adv-file-unsaved",
  );
  const file = waiting ? undefined : e.setup?.memory_file;
  const text = memoryTexts.get(v.id);
  r.memorySize.textContent = file === undefined ? "" : formatSize(file.bytes);
  r.memorySize.hidden = file === undefined;
  r.view.hidden = file === undefined;
  r.view.setAttribute("aria-expanded", String(text !== undefined));
  r.clear.hidden = file === undefined;
  r.memoryText.textContent = text ?? "";
  r.memoryText.hidden = text === undefined;
  drawModel(r, f);
  r.workflowsOff.hidden = shownSettingsSignal.value?.workflows_enabled !== false;
}

/** The connected git accounts, read once a rule of `f` watches them, else null; tracked. */
function gitAccounts(f: Form): GitAccounts {
  const watched = f.rules.some((x) => x.spec.triggers.some((t) => t.git !== undefined));
  return watched ? (forgeRows()?.forges ?? null) : null;
}

/** Each rule's notices by its id: an import's, and the looks at a git site that fail. */
function ruleNotices(e: Editor): Map<string, string[]> {
  const out = new Map<string, string[]>();
  const add = (ruleID: string, text: string): void => {
    out.set(ruleID, [...(out.get(ruleID) ?? []), text]);
  };
  for (const n of e.importNotices) {
    if (n.ruleID !== undefined) {
      add(n.ruleID, n.text);
    }
  }
  for (const l of e.setup?.engine.looks ?? []) {
    // The saved rule's account, since the looks are made by it and not by an unsaved edit.
    const account = e.base?.rules
      .find((r) => r.id === l.rule)
      ?.spec.triggers.find((t) => t.id === l.trigger)?.git?.connection;
    if (account !== undefined) {
      const since = ruleTime(l.since, Date.now());
      const reason = l.reason.replace(/\.$/, "");
      add(
        l.rule,
        `The looks at ${accountSite(account)} fail since ${since}: ${reason}. What happens there meanwhile is told once they work again.`,
      );
    }
  }
  return out;
}

/** The import's line at the page's top and its notices beside their fields. */
function drawImport(r: Refs, e: Editor, draft: boolean): void {
  const notices = draft ? e.importNotices : [];
  const top = notices.filter(
    (n) => n.ruleID === undefined && !(NOTED as readonly string[]).includes(n.field),
  );
  const lead = draft && e.importedFrom !== "" ? [importedFrom(e.importedFrom)] : [];
  const said = [...lead, ...top.map((n) => n.text)].join(" ");
  r.imported.textContent = said;
  r.imported.hidden = said === "";
  for (const f of NOTED) {
    const text = notices
      .filter((n) => n.field === f)
      .map((n) => n.text)
      .join(" ");
    r.notes[f].textContent = text;
    r.notes[f].hidden = text === "";
  }
}

/** Say which agent `did` something to this Bot, in which chat and when. */
function drawAgent(p: HTMLElement, did: string, by: BotAgent | undefined): void {
  p.hidden = by === undefined;
  p.textContent =
    by === undefined ? "" : `${did} by an agent in “${by.name}”, ${formatDateClock(by.at)}`;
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

function smallButton(label: string, onPress: () => void): HTMLElement {
  return el("button", { type: "button", className: "btn-small", onclick: onPress }, label);
}

/** Run `fn` on the painted store, if the page still shows it. */
function onShown(fn: (e: Editor) => void): () => void {
  return () => {
    const e = shownEditor();
    if (e !== null) {
      fn(e);
    }
  };
}

/** A label, its control and an optional help line under them, the help naming the control. */
function fieldRow(id: string, label: string, control: HTMLElement, help = ""): HTMLElement {
  if (help !== "") {
    control.setAttribute("aria-describedby", `${id}-help`);
  }
  control.id = id;
  return el(
    "div",
    { className: "bot-adv-field" },
    el("label", { htmlFor: id, className: "bot-adv-label" }, label),
    control,
    help === "" ? null : el("p", { id: `${id}-help`, className: "section-hint" }, help),
  );
}

/** A switch row as Settings draws one: the toggle, then its label and help. */
function switchRow(
  input: HTMLInputElement,
  label: string,
  help: string,
  ...after: (Node | string)[]
): HTMLElement {
  return el(
    "div",
    { className: "section-option" },
    el("label", { className: "toggle" }, input, el("span", { className: "toggle-slider" })),
    el(
      "div",
      null,
      el("span", { className: "section-option-label" }, label),
      el("p", { className: "section-hint" }, help, ...after),
    ),
  );
}

function settingsLink(tab: "general" | "permissions", control: string): HTMLButtonElement {
  return el(
    "button",
    {
      type: "button",
      className: "bot-adv-link",
      onclick: () => {
        openSetting(tab, control);
      },
    },
    "Open Settings",
  ) as HTMLButtonElement;
}

function build(root: HTMLElement): Refs {
  const switchInput = (label: string, onChange: (on: boolean) => void): HTMLInputElement =>
    el("input", {
      type: "checkbox",
      role: "switch",
      "aria-label": label,
      onchange: (e: Event) => {
        onChange((e.currentTarget as HTMLInputElement).checked);
      },
    }) as HTMLInputElement;
  const r: Refs = {
    root,
    back: el(
      "a",
      { className: "bot-adv-back" },
      iconEl(ICON_CHEVRON_LEFT),
      "Simple setup",
    ) as HTMLAnchorElement,
    name: el("input", {
      type: "text",
      className: "bot-adv-name",
      "aria-label": "Name",
      oninput: (e: Event) => {
        const typed = (e.currentTarget as HTMLInputElement).value;
        const draftDefault = current()?.draft === true && typed.trim() === "";
        edit((f) => ({ ...f, name: draftDefault ? (bound?.base?.name ?? typed) : typed }));
      },
    }) as HTMLInputElement,
    unsaved: el("span", { className: "bot-adv-unsaved" }),
    save: el(
      "button",
      {
        type: "button",
        className: "btn-small btn-primary",
        onclick: onShown(onSave),
      },
      "Save changes",
    ) as HTMLButtonElement,
    create: el(
      "button",
      {
        type: "button",
        className: "btn-small btn-primary",
        "aria-describedby": "bot-adv-create-hint",
        onclick: onShown(onCreate),
      },
      "Create Bot",
    ) as HTMLButtonElement,
    createHint: el(
      "span",
      { id: "bot-adv-create-hint", className: "bot-adv-hint" },
      "Say what it should do",
    ),
    notice: el("p", { className: "bot-adv-notice", role: "alert", hidden: true }),
    errors: el("div", { className: "bot-adv-errors", tabIndex: -1, hidden: true }),
    changed: el("div", { className: "bot-adv-changed" }),
    goal: el("textarea", {
      className: "page-textarea",
      rows: 3,
      oninput: (e: Event) => {
        const goal = (e.currentTarget as HTMLTextAreaElement).value;
        edit((f) => ({ ...f, goal }));
      },
    }) as HTMLTextAreaElement,
    rules: buildRulesBlock(),
    memory: switchInput("Keep a memory file", (memory) => {
      edit((f) => ({ ...f, memory }));
    }),
    memorySize: el("span", { className: "bot-adv-memory-size" }),
    view: el(
      "button",
      {
        type: "button",
        className: "btn-small",
        onclick: onShown((e) => void viewMemory(e)),
      },
      "View",
    ) as HTMLButtonElement,
    clear: el(
      "button",
      {
        type: "button",
        className: "btn-small",
        onclick: onShown((e) => void clearMemory(e)),
      },
      "Clear memory",
    ) as HTMLButtonElement,
    memoryText: el("pre", { className: "bot-adv-memory-text", hidden: true }),
    steering: el("textarea", {
      className: "page-textarea",
      rows: 3,
      oninput: (e: Event) => {
        const steering = (e.currentTarget as HTMLTextAreaElement).value;
        edit((f) => ({ ...f, steering }));
      },
    }) as HTMLTextAreaElement,
    modelRow: el("div", { className: "bot-adv-model" }),
    modelNotice: el("p", { className: "bot-adv-model-notice", hidden: true }),
    model: el("select", {
      className: "page-select",
      onchange: (e: Event) => {
        const model = (e.currentTarget as HTMLSelectElement).value;
        edit((f) => ({ ...f, model, effort: effortFor(model, f.effort) }));
      },
    }) as HTMLSelectElement,
    effortRow: el("div", { className: "bot-adv-effort" }),
    effort: el("select", {
      className: "page-select",
      onchange: (e: Event) => {
        const effort = (e.currentTarget as HTMLSelectElement).value;
        edit((f) => ({ ...f, effort }));
      },
    }) as HTMLSelectElement,
    supervised: switchInput("Supervised", (supervised) => {
      edit((f) => ({ ...f, supervised }));
    }),
    workflowsOff: el(
      "p",
      { className: "bot-adv-workflows-off section-hint", hidden: true },
      `${WORKFLOWS_OFF} `,
      settingsLink("general", "flag-workflows"),
    ),
    imported: el("p", { className: "bot-adv-import", hidden: true }),
    notes: {
      model: el("p", {
        id: "bot-adv-model-note",
        className: "section-hint bot-adv-note",
        hidden: true,
      }),
      effort: el("p", {
        id: "bot-adv-effort-note",
        className: "section-hint bot-adv-note",
        hidden: true,
      }),
      supervised: el("p", {
        id: "bot-adv-supervised-note",
        className: "section-hint bot-adv-note",
        hidden: true,
      }),
    },
    thisBot: el("section", { className: "bot-adv-this", "aria-labelledby": "bot-adv-this-h" }),
    madeBy: el("p", { className: "section-hint", hidden: true }),
    changedBy: el("p", { className: "section-hint", hidden: true }),
    agentSaved: el("p", { className: "section-hint", hidden: true }, AGENT_SAVED),
    fileRow: el("div", { className: "bot-adv-field bot-adv-file" }),
    fileUnsaved: el("p", { id: "bot-adv-file-unsaved", className: "section-hint", hidden: true }),
    fileExport: el(
      "button",
      {
        type: "button",
        className: "btn-small",
        onclick: onShown((e) => {
          void exportBot.dispatch({ chatID: e.chatID, name: e.base?.name ?? "" });
        }),
      },
      "Export Bot file",
    ) as HTMLButtonElement,
  };
  r.fileRow.append(
    el("span", { className: "bot-adv-label" }, "Bot file"),
    el("div", null, r.fileExport),
    el("p", { id: "bot-adv-file-help", className: "section-hint" }, EXPORT_HELP),
    r.fileUnsaved,
  );
  r.supervised.setAttribute("aria-describedby", r.notes.supervised.id);
  r.back.onclick = (e: MouseEvent) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) {
      return;
    }
    e.preventDefault();
    void toSimple();
  };
  r.modelRow.append(fieldRow("bot-adv-model", "Model", r.model));
  r.effortRow.append(fieldRow("bot-adv-effort", "Effort", r.effort));
  r.model.setAttribute("aria-describedby", r.notes.model.id);
  r.effort.setAttribute("aria-describedby", r.notes.effort.id);
  r.thisBot.append(
    el("h2", { className: "bot-adv-h", id: "bot-adv-this-h" }, "This Bot"),
    r.madeBy,
    r.changedBy,
    r.agentSaved,
    switchRow(
      r.memory,
      "Keep a memory file",
      "The Bot writes notes to a file it reads at every turn",
      " ",
      r.memorySize,
    ),
    el("div", { className: "bot-adv-memory-actions" }, r.view, r.clear),
    r.memoryText,
    fieldRow(
      "bot-adv-steering",
      "Custom steering",
      r.steering,
      "Rules this Bot follows on top of your workspace steering",
    ),
    r.modelNotice,
    r.modelRow,
    r.notes.model,
    r.effortRow,
    r.notes.effort,
    switchRow(r.supervised, "Supervised", "Review each change before it is kept"),
    r.notes.supervised,
    el(
      "p",
      { className: "section-hint" },
      `${UNATTENDED} `,
      settingsLink("permissions", "bot-auto-approve-checkbox"),
    ),
    r.workflowsOff,
  );
  root.replaceChildren(
    el(
      "div",
      { className: "bot-adv-top" },
      el(
        "div",
        { className: "bot-adv-bar" },
        r.back,
        r.name,
        r.unsaved,
        r.createHint,
        r.save,
        r.create,
      ),
      r.imported,
      r.notice,
      r.errors,
      r.changed,
    ),
    el(
      "div",
      { className: "bot-adv-col" },
      fieldRow("bot-adv-goal", "Goal", r.goal),
      r.rules.root,
      r.thisBot,
    ),
  );
  root.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && !e.defaultPrevented && current() !== null) {
      e.preventDefault();
      void toSimple();
    }
  });
  return r;
}

/** Show the page as the painted chat and the open pages decide. `reread` is the model catalog's Retry. Called once,
 *  from app.ts. */
export function initBotAdvanced(reread: () => Promise<void> = () => Promise.resolve()): void {
  rereadCatalog = reread;
  const root = byId("bot-advanced");
  refs = build(root);
  holdUnsaved("a Bot's Advanced page", () => anyDirty(watchBotPage));
  let shownKey = "";
  effect(() => {
    const key = viewKey.value;
    untracked(() => {
      const v = current();
      root.classList.toggle("hidden", v === null);
      syncBotCovers();
      if (key === shownKey) {
        return;
      }
      const was = shownKey.slice(0, shownKey.lastIndexOf("|"));
      shownKey = key;
      if (v === null) {
        return;
      }
      const e = editorFor(v.id);
      if (e !== bound) {
        bound = e;
        heard.set(e, e.saved);
        drawnErrors = { of: null, rest: "" };
        refs?.rules.reset();
      }
      ensureRuleCatalog();
      if (e.base === null && !e.reading) {
        read(e);
      }
      // Before the paint, which may focus a field an error is under; focusing after it would blur that field,
      // whose blur check clears the error.
      if (v.id !== was) {
        loadDefaultModel();
        refs?.back.focus();
      }
      paint();
      if (v.id !== was) {
        queueMicrotask(() => {
          if (current()?.id === v.id) {
            replaceRoute(pageRoute(v.id));
          }
        });
      }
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
    touch(revision);
    touch(shownSettingsSignal);
    touch(savedDefaultModel);
    watchCatalog();
    watchRuleCatalog();
    watchEditors();
    const v = current();
    if (v !== null) {
      watchSession(v.id);
    }
    const shown = shownEditor();
    gitAccounts((shown === null ? null : view(shown)) ?? BLANK);
    untracked(paint);
  });
}

/** Open `chatID`'s page; shown while its tab is. */
export function openBotAdvanced(chatID: string): void {
  setBotPageOpen(chatID, true);
}

/** Close `chatID`'s page, or the shown one, or every open one, asking first for unsaved edits; false when the user
 *  stays, with the page's location put back. */
export async function closeBotAdvanced(chatID?: string): Promise<boolean> {
  const shown = current()?.id;
  const ids = chatID !== undefined ? [chatID] : shown !== undefined ? [shown] : openBotPages();
  for (const id of ids) {
    if (!botPageOpen(id)) {
      continue;
    }
    if (!(await mayLeave(id))) {
      pushRoute(pageRoute(id));
      return false;
    }
    dropPage(id);
  }
  return true;
}

// deadset:ignore DS1102 -- test seam: the memory texts, the bound store, the drawn model list and the rule catalogue
export function _resetBotAdvancedForTest(): void {
  memoryTexts.clear();
  bound = null;
  refs?.rules.reset();
  drawnModels = "";
  drawnErrors = { of: null, rest: "" };
  _resetRuleCatalogForTest();
  _resetBotViewForTest();
  bump();
}
