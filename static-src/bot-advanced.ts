// The Advanced page (design.md §9.3): a Bot's whole setup at /chat/{id}/bot, one form with one Save. A started Bot's
// edits are staged here until Save changes; a draft's go straight into the draft the simple setup shares, so
// Create bot on either screen sends the same command.
import { computed, effect, signal, untracked } from "@cplieger/reactive";
import { el } from "@cplieger/reactive/dom";
import {
  clearBotMemory,
  loadBotMemory,
  loadBotSetup,
  saveBot,
  type BotSaveResult,
} from "./actions/bots.js";
import {
  draftFor,
  draftName,
  draftStart,
  forgetDraft,
  mintRuleKey,
  setDraft,
  type BotDraft,
} from "./bot-draft.js";
import { buildRulesBlock, type PageRule, type RuleError, type RulesBlock } from "./bot-rules.js";
import { openBotSetup, watchBotSetupOpen } from "./bot-setup.js";
import {
  _resetBotViewForTest,
  botPageDirty,
  botPageOpen,
  LEAVE_PAGE,
  openBotPages,
  setBotPageDirty,
  setBotPageOpen,
  syncBotCovers,
  watchAnyBotPageDirty,
  watchBotPage,
} from "./bot-view.js";
import { confirm } from "./confirm.js";
import { byId, maybeEl } from "./dom.js";
import { effortLabel } from "./effort.js";
import { formatSize } from "./files-shared.js";
import { iconEl } from "./icon-el.js";
import { ICON_CHEVRON_LEFT } from "./icons.js";
import { announce } from "./legacy-ui/announce.js";
import {
  catalogNotice,
  getCachedModels,
  RETRY_LABEL,
  retryCatalog,
  watchCatalog,
} from "./model-list.js";
import { shownSettingsSignal } from "./persist.js";
import { buildPath, type Route } from "./route-path.js";
import { _resetRuleCatalogForTest, ensureRuleCatalog, watchRuleCatalog } from "./rule-catalog.js";
import { pushRoute, replaceRoute } from "./router.js";
import { getEffortDefaultFor } from "./session-context.js";
import { openSetting } from "./settings-highlight.js";
import { get, watchPaintedId, watchSession } from "./store.js";
import { error as toastError } from "./toast.js";
import { newOpID, type BotSavePayload } from "./transport.js";
import { holdUnsaved } from "./unsaved.js";
import type { BotSetup } from "./wire/types.gen.js";

const CHANGED =
  "This Bot was changed on another device. Reload to see the changes; your unsaved edits on this page will be replaced.";
const UNATTENDED =
  "Settings → Permissions → Unattended Bot turns decides what an automatic turn may approve.";
const WORKFLOWS_OFF = "Workflows are off in Settings, so this Bot can't hand work to a workflow.";
const UNREAD = "Could not read this Bot.";

type ReadMode = "seed" | "rebase" | "refresh" | "catch-up";

/** Everything the page edits, as one value: what a save sends, and what the unsaved count compares. */
interface Form {
  readonly name: string;
  readonly goal: string;
  readonly steering: string;
  readonly memory: boolean;
  readonly model: string;
  readonly effort: string;
  readonly supervised: boolean;
  readonly rules: readonly PageRule[];
}

interface Page {
  setup: BotSetup | null;
  version: number;
  /** The header's rules_version the last read answered for; a move refetches. */
  rulesVersion: number | undefined;
  /** The highest header spec_version a catch-up read was sent for. */
  asked: number;
  /** The form as last read or saved, and as edited; a draft's edits live in `bot-draft.ts`. */
  base: Form | null;
  form: Form | null;
  saving: boolean;
  refetchAfterSave: boolean;
  /** The read that failed twice, which Retry sends again; null while none has. */
  unread: ReadMode | null;
  notice: string;
  changed: boolean;
  /** The memory file's text while View shows it. */
  memoryText: string | null;
}

const pages = new Map<string, Page>();
const revision = signal(0);
const bump = (): void => {
  revision.value++;
};
let rereadCatalog: () => Promise<void> = () => Promise.resolve();

/** "<id>|draft", "<id>|bot" or "" for the painted chat. */
const viewKey = computed(() => {
  const id = watchPaintedId();
  const bot = id === "" ? undefined : watchSession(id)?.bot;
  if (bot === undefined || !watchBotPage(id)) {
    return "";
  }
  return `${id}|${bot.state === "draft" ? "draft" : "bot"}`;
});

function current(): { id: string; draft: boolean } | null {
  const key = viewKey.value;
  if (key === "") {
    return null;
  }
  const at = key.lastIndexOf("|");
  return { id: key.slice(0, at), draft: key.slice(at + 1) === "draft" };
}

function pageFor(id: string): Page {
  let p = pages.get(id);
  if (p === undefined) {
    p = {
      setup: null,
      version: 0,
      rulesVersion: undefined,
      asked: 0,
      base: null,
      form: null,
      saving: false,
      refetchAfterSave: false,
      unread: null,
      notice: "",
      changed: false,
      memoryText: null,
    };
    pages.set(id, p);
  }
  return p;
}

const pageRoute = (id: string): Route => ({ kind: "chat", id, bot: true });

// ---- the form ------------------------------------------------------------------------------------

/** The form a read describes, each rule keyed by the key `keep` gave its id, else a new one. */
function formOf(s: BotSetup, keep: readonly PageRule[] = []): Form {
  const keyOf = new Map(keep.filter((r) => r.id !== "").map((r) => [r.id, r.key]));
  return {
    name: s.name,
    goal: s.bot?.goal ?? "",
    steering: s.bot?.steering ?? "",
    memory: s.bot?.memory ?? true,
    model: s.model,
    effort: s.effort,
    supervised: s.supervised,
    rules: (s.bot?.rules ?? []).map((r) => ({
      key: keyOf.get(r.id) ?? mintRuleKey(),
      id: r.id,
      spec: r.spec,
      status: r.status,
    })),
  };
}

function draftForm(d: BotDraft, s: BotSetup | null): Form {
  return {
    name: d.name,
    goal: d.goal,
    steering: d.steering,
    memory: d.memory,
    model: d.model ?? s?.model ?? "",
    effort: d.effort ?? s?.effort ?? "",
    supervised: d.supervised ?? s?.supervised ?? false,
    rules: d.rules.map((r) => ({ key: r.key, id: "", spec: r.spec, status: {} })),
  };
}

/** The form the page shows for `id`, or null before the Bot's first read. */
function formFor(id: string, draft: boolean, p: Page): Form | null {
  return draft ? draftForm(draftFor(id), p.setup) : p.form;
}

/** Objects compared with their keys sorted: a decoded rule and an edited copy order them differently. */
function canon(v: unknown): string {
  return JSON.stringify(v, (_k, x: unknown) =>
    x !== null && typeof x === "object" && !Array.isArray(x)
      ? Object.fromEntries(Object.entries(x).sort(([a], [b]) => (a < b ? -1 : 1)))
      : x,
  );
}

/** How many things differ: each field, model and effort as one, each rule added, removed or changed, and the order. */
function changesOf(base: Form, form: Form): number {
  let n = (["name", "goal", "steering", "memory", "supervised"] as const).filter(
    (k) => base[k] !== form[k],
  ).length;
  if (base.model !== form.model || base.effort !== form.effort) {
    n++;
  }
  const was = new Map(base.rules.map((r) => [r.key, r.spec]));
  const kept = form.rules.filter((r) => was.has(r.key));
  n += form.rules.length - kept.length + (base.rules.length - kept.length);
  n += kept.filter((r) => canon(r.spec) !== canon(was.get(r.key))).length;
  const now = new Set(form.rules.map((r) => r.key));
  const order = base.rules.filter((r) => now.has(r.key)).map((r) => r.key);
  if (canon(order) !== canon(kept.map((r) => r.key))) {
    n++;
  }
  return n;
}

function unsavedOf(p: Page): number {
  return p.base === null || p.form === null ? 0 : changesOf(p.base, p.form);
}

/** Apply `fn` to the shown form: a draft's straight into its draft, a started Bot's staged. */
function edit(fn: (f: Form) => Form): void {
  const v = current();
  if (v === null) {
    return;
  }
  const p = pageFor(v.id);
  if (v.draft) {
    const d = draftFor(v.id);
    const was = draftForm(d, p.setup);
    const next = fn(was);
    setDraft(v.id, {
      goal: next.goal,
      name: next.name,
      steering: next.steering,
      memory: next.memory,
      model: next.model === was.model ? d.model : next.model,
      effort: next.effort === was.effort ? d.effort : next.effort,
      supervised: next.supervised === was.supervised ? d.supervised : next.supervised,
      rules: next.rules.map((r) => ({ key: r.key, spec: r.spec })),
    });
  } else if (p.form !== null) {
    p.form = fn(p.form);
    setBotPageDirty(v.id, unsavedOf(p) > 0);
  }
  bump();
}

// ---- reads ---------------------------------------------------------------------------------------

/** Read the setup, once more if the read fails. "seed" takes it as the form; "rebase" takes it as what is saved, keeping the edits; "refresh"
 *  takes only the statuses and the memory file's size, and flags a version moved by another device; "catch-up" is
 *  "seed" unless the page holds an edit by the time it lands, then "refresh". A read older than a save's
 *  answer is dropped. */
async function readSetup(id: string, p: Page, asked: ReadMode): Promise<void> {
  const rulesVersion = get(id)?.bot?.rules_version;
  let s = await loadBotSetup.dispatch(id);
  if (s === null && pages.get(id) === p) {
    s = await loadBotSetup.dispatch(id);
  }
  if (pages.get(id) !== p) {
    return;
  }
  p.unread = s === null ? asked : null;
  const version = s?.bot?.spec_version ?? 0;
  if (s === null || version < p.version) {
    bump();
    return;
  }
  const how = asked !== "catch-up" ? asked : unsavedOf(p) > 0 ? "refresh" : "seed";
  p.setup = s;
  p.rulesVersion = rulesVersion;
  if (how === "seed" || p.form === null || p.base === null) {
    p.version = version;
    p.base = formOf(s);
    p.form = p.base;
  } else if (how === "rebase") {
    const was = p.base;
    p.version = version;
    p.base = formOf(s, was.rules);
    p.form = {
      ...p.form,
      ...rebaseSettings(was, p.form, p.base),
      rules: withStatuses(p.form.rules, p.base.rules),
    };
  } else if (version > p.version) {
    p.changed = true;
  } else {
    const read = formOf(s, p.base.rules).rules;
    p.base = { ...p.base, rules: withStatuses(p.base.rules, read) };
    p.form = { ...p.form, rules: withStatuses(p.form.rules, read) };
  }
  setBotPageDirty(id, unsavedOf(p) > 0);
  bump();
}

/** The form's model, effort and Supervised rebased on `read`: each is the read's wherever the form still holds what
 *  was saved. */
function rebaseSettings(
  was: Form,
  form: Form,
  read: Form,
): Pick<Form, "model" | "effort" | "supervised"> {
  return {
    model: form.model === was.model ? read.model : form.model,
    effort: form.effort === was.effort ? read.effort : form.effort,
    supervised: form.supervised === was.supervised ? read.supervised : form.supervised,
  };
}

function withStatuses(rules: readonly PageRule[], read: readonly PageRule[]): PageRule[] {
  const byID = new Map(read.map((r) => [r.id, r.status]));
  return rules.map((r) => {
    const status = r.id === "" ? undefined : byID.get(r.id);
    return status === undefined ? r : { ...r, status };
  });
}

// ---- saving --------------------------------------------------------------------------------------

function payloadOf(f: Form, version: number): BotSavePayload {
  return {
    name: f.name,
    goal: f.goal,
    steering: f.steering,
    memory: f.memory,
    model: f.model,
    effort: f.effort,
    supervised: f.supervised,
    op_id: newOpID(),
    rules: f.rules.map((r) => (r.id === "" ? { spec: r.spec } : { rule_id: r.id, spec: r.spec })),
    base_version: version,
  };
}

/** The sent rules named by the ids the save minted, index for index, and every rule of `into` sharing a key. */
function adoptIDs(
  sent: Form,
  into: Form,
  r: BotSaveResult & { ok: true },
): { saved: Form; form: Form } {
  const named = new Map<string, PageRule>();
  const rules = sent.rules.map((local, i) => {
    const minted = r.triggerIDs[i] ?? [];
    const triggers = local.spec.triggers.map((t, j) =>
      t.id === "" || t.id.startsWith("new:") ? { ...t, id: minted[j] ?? t.id } : t,
    );
    const rule = {
      ...local,
      id: local.id === "" ? (r.ruleIDs[i] ?? "") : local.id,
      spec: { ...local.spec, triggers },
    };
    named.set(local.key, rule);
    return rule;
  });
  return {
    saved: { ...sent, rules },
    form: {
      ...into,
      rules: into.rules.map((x) => {
        const n = named.get(x.key);
        return n === undefined || canon(n.spec) === canon(x.spec) ? (n ?? x) : { ...x, id: n.id };
      }),
    },
  };
}

async function save(id: string, p: Page): Promise<void> {
  const sent = p.form;
  if (p.saving || sent === null || p.base === null) {
    return;
  }
  if (refs?.rules.validate() === false) {
    return;
  }
  p.saving = true;
  p.notice = "";
  clearFieldErrors();
  bump();
  const r = await saveBot.dispatch({ chatID: id, payload: payloadOf(sent, p.version) });
  if (pages.get(id) !== p) {
    return;
  }
  p.saving = false;
  settle(id, p, sent, r);
  if (pages.get(id) === p && p.refetchAfterSave) {
    p.refetchAfterSave = false;
    void readSetup(id, p, "refresh");
  }
  bump();
}

function refusal(r: BotSaveResult | null, fallback: string): string {
  if (r === null || r.ok) {
    return fallback;
  }
  return r.error === "" ? fallback : r.error;
}

function clearFieldErrors(): void {
  refs?.errors.replaceChildren();
  if (refs !== null) {
    refs.errors.hidden = true;
  }
}

/** A 400's errors under their fields, `keys` naming the sent rules in order; one error takes focus, two or more
 *  list in the focused summary at the top. Answers the sentence of the errors no field shows. */
function showFieldErrors(r: BotSaveResult & { ok: false }, keys: readonly string[]): string {
  const x = refs;
  if (x === null) {
    return "";
  }
  const shown = r.fields.map((f) => {
    const m = /^rules\[(\d+)\]\.(.+)$/.exec(f.field);
    const key = m === null ? undefined : keys[Number(m[1])];
    if (m !== null && key !== undefined) {
      const e: RuleError = { key, field: m[2] ?? "", error: f.error };
      return { error: f.error, control: x.rules.showErrors([e])[0] ?? null, inline: true };
    }
    const control = f.field === "goal" ? x.goal : f.field === "name" ? x.name : null;
    return { error: f.error, control, inline: false };
  });
  if (shown.length === 1) {
    shown[0]?.control?.focus();
  } else {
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
  return shown
    .filter((e) => !e.inline)
    .map((e) => e.error)
    .join(" ");
}

function settle(id: string, p: Page, sent: Form, r: BotSaveResult | null): void {
  if (r?.ok === true) {
    p.version = r.version;
    const { saved, form } = adoptIDs(sent, p.form ?? sent, r);
    p.base = saved;
    p.form = form;
    setBotPageDirty(id, unsavedOf(p) > 0);
    refs?.rules.settled(id);
    announce("Saved");
    return;
  }
  if (r !== null && r.status === 409 && r.reason === "bot_changed") {
    p.changed = true;
    return;
  }
  if (r !== null && r.status === 404 && r.reason === "bot_not_found") {
    toastError("This Bot was deleted");
    dropPage(id);
    replaceRoute({ kind: "chat", id });
    return;
  }
  if (r?.status === 400 && r.fields.length > 0) {
    p.notice = showFieldErrors(
      r,
      sent.rules.map((x) => x.key),
    );
    return;
  }
  p.notice = refusal(r, "Could not save this Bot. Try again.");
  if (r?.status !== 400) {
    void readSetup(id, p, "rebase");
  }
}

async function create(id: string, p: Page): Promise<void> {
  const s = p.setup;
  const d = draftFor(id);
  if (s === null || d.goal.trim() === "" || refs?.rules.validate() === false) {
    return;
  }
  p.saving = true;
  p.notice = "";
  clearFieldErrors();
  bump();
  const keys = d.rules.map((x) => x.key);
  const r = await saveBot.dispatch({ chatID: id, payload: draftStart(d, s, newOpID(), p.version) });
  if (pages.get(id) !== p) {
    return;
  }
  p.saving = false;
  if (r?.ok === true) {
    p.version = r.version;
    forgetDraft(id);
    if (r.kickoffError !== "") {
      toastError(r.kickoffError);
    }
    bump();
    return;
  }
  if (r !== null && r.status === 409 && r.reason === "bot_changed") {
    p.changed = true;
  } else if (r?.ok === false && r.status === 400 && r.fields.length > 0) {
    p.notice = showFieldErrors(r, keys);
  } else {
    p.notice = refusal(r, "Could not create the Bot. Try again.");
    if (r?.status !== 400) {
      void readSetup(id, p, "refresh");
    }
  }
  bump();
}

async function reload(id: string, p: Page): Promise<void> {
  p.changed = false;
  p.notice = "";
  await readSetup(id, p, "seed");
  refs?.rules.settled(id);
}

// ---- memory --------------------------------------------------------------------------------------

async function viewMemory(id: string, p: Page): Promise<void> {
  if (p.memoryText !== null) {
    p.memoryText = null;
    bump();
    return;
  }
  const m = await loadBotMemory.dispatch(id);
  if (m !== null && pages.get(id) === p) {
    p.memoryText = m.text;
    bump();
  }
}

async function clearMemory(id: string, p: Page): Promise<void> {
  const yes = await confirm({
    title: "Clear this Bot's memory?",
    body: "Its notes go back to the starting note. This can't be undone.",
    confirmLabel: "Clear memory",
    variant: "destructive",
  });
  if (!yes || (await clearBotMemory.dispatch(id)) !== true || pages.get(id) !== p) {
    return;
  }
  const shown = p.memoryText !== null;
  p.memoryText = null;
  await readSetup(id, p, "refresh");
  if (shown) {
    await viewMemory(id, p);
  }
}

// ---- leaving -------------------------------------------------------------------------------------

function dropPage(id: string): void {
  pages.delete(id);
  setBotPageOpen(id, false);
}

/** Whether `id`'s page may go: nothing unsaved, or the user chose Leave. */
async function mayLeave(id: string): Promise<boolean> {
  return !botPageDirty(id) || confirm(LEAVE_PAGE);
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
}

let refs: Refs | null = null;
let drawnModels = "";

function setValue(c: HTMLInputElement | HTMLTextAreaElement, value: string): void {
  if (c.value !== value) {
    c.value = value;
  }
}

/** The effort a model change keeps: the old one when the new model offers it, else that model's default. */
function effortFor(model: string, effort: string): string {
  const info = getCachedModels().find((m) => m.model_id === model);
  const tiers = info?.effort_tiers ?? [];
  if (tiers.length === 0 || tiers.includes(effort)) {
    return tiers.length === 0 ? "" : effort;
  }
  return (
    [getEffortDefaultFor(model), info?.default_effort_level ?? ""].find((t) => tiers.includes(t)) ??
    ""
  );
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
  const tiers = models.find((m) => m.model_id === f.model)?.effort_tiers ?? [];
  const key = canon([models.map((m) => [m.model_id, m.model_name]), f.model, tiers, f.effort]);
  if (key !== drawnModels) {
    drawnModels = key;
    const known = models.some((m) => m.model_id === f.model);
    r.model.replaceChildren(
      ...(known ? [] : [option(f.model, f.model === "" ? "The default model" : f.model)]),
      ...models.map((m) => option(m.model_id, m.model_name)),
    );
    r.effort.replaceChildren(
      ...(tiers.includes(f.effort) ? [] : [option(f.effort, "The model's default")]),
      ...tiers.map((t) => option(t, effortLabel({ id: t }))),
    );
  }
  r.model.value = f.model;
  r.effort.value = f.effort;
  r.effortRow.hidden = tiers.length === 0;
}

function paint(): void {
  const r = refs;
  const v = current();
  if (r === null || v === null) {
    return;
  }
  const p = pageFor(v.id);
  const f = formFor(v.id, v.draft, p);
  const n = v.draft ? 0 : unsavedOf(p);
  r.back.href = buildPath({ kind: "chat", id: v.id });
  r.save.hidden = v.draft;
  r.save.disabled = p.saving || n === 0;
  r.unsaved.textContent = n === 0 ? "" : `${String(n)} unsaved ${n === 1 ? "change" : "changes"}`;
  r.create.hidden = !v.draft;
  const goal = f?.goal ?? "";
  const typed = goal.trim() !== "";
  r.create.disabled = !typed || p.saving || p.setup === null;
  r.createHint.hidden = !v.draft || typed;
  r.notice.textContent = p.notice;
  r.notice.hidden = p.notice === "";
  const shows = p.changed ? "changed" : p.unread === null ? "" : "unread";
  if (r.changed.dataset["shows"] !== shows) {
    r.changed.dataset["shows"] = shows;
    r.changed.replaceChildren(...lineFor(shows, v.id, p));
  }
  const catalog = watchRuleCatalog();
  r.root.setAttribute("aria-busy", String(f === null || p.setup === null || catalog === null));
  if (f === null) {
    return;
  }
  setValue(r.name, f.name);
  r.name.placeholder = v.draft ? draftName(draftFor(v.id), p.setup) || "New Bot" : "";
  setValue(r.goal, f.goal);
  setValue(r.steering, f.steering);
  r.memory.checked = f.memory;
  r.supervised.checked = f.supervised;
  const saved = new Map((p.base?.rules ?? []).map((x) => [x.key, x.spec]));
  r.rules.paint({
    chatID: v.id,
    draft: v.draft,
    catalog,
    rules: f.rules,
    changed: new Set(
      f.rules.filter((x) => canon(x.spec) !== canon(saved.get(x.key))).map((x) => x.key),
    ),
    edit: (rules) => {
      edit((x) => ({ ...x, rules }));
    },
  });
  const file = p.setup?.memory_file;
  r.memorySize.textContent = file === undefined ? "" : formatSize(file.bytes);
  r.memorySize.hidden = file === undefined;
  r.view.hidden = file === undefined;
  r.view.setAttribute("aria-expanded", String(p.memoryText !== null));
  r.clear.hidden = file === undefined;
  r.memoryText.textContent = p.memoryText ?? "";
  r.memoryText.hidden = p.memoryText === null;
  drawModel(r, f);
  r.workflowsOff.hidden = shownSettingsSignal.value?.workflows_enabled !== false;
}

/** The changed notice with Reload, or the failed read's line with Retry. */
function lineFor(shows: string, id: string, p: Page): HTMLElement[] {
  if (shows === "") {
    return [];
  }
  const changed = shows === "changed";
  return [
    el("span", null, changed ? CHANGED : UNREAD),
    el(
      "button",
      {
        type: "button",
        className: "btn-small",
        onclick: () => {
          const mode = p.unread;
          if (changed) {
            void reload(id, p);
          } else if (mode !== null) {
            p.unread = null;
            bump();
            void readSetup(id, p, mode);
          }
        },
      },
      changed ? "Reload" : "Retry",
    ),
  ];
}

function onShown(run: (id: string, p: Page) => void): () => void {
  return () => {
    const v = current();
    if (v !== null) {
      run(v.id, pageFor(v.id));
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
        const name = (e.currentTarget as HTMLInputElement).value;
        edit((f) => ({ ...f, name }));
      },
    }) as HTMLInputElement,
    unsaved: el("span", { className: "bot-adv-unsaved" }),
    save: el(
      "button",
      {
        type: "button",
        className: "btn-small btn-primary",
        onclick: onShown((id, p) => void save(id, p)),
      },
      "Save changes",
    ) as HTMLButtonElement,
    create: el(
      "button",
      {
        type: "button",
        className: "btn-small btn-primary",
        "aria-describedby": "bot-adv-create-hint",
        onclick: onShown((id, p) => void create(id, p)),
      },
      "Create bot",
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
        onclick: onShown((id, p) => void viewMemory(id, p)),
      },
      "View",
    ) as HTMLButtonElement,
    clear: el(
      "button",
      {
        type: "button",
        className: "btn-small",
        onclick: onShown((id, p) => void clearMemory(id, p)),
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
  };
  r.back.onclick = (e: MouseEvent) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) {
      return;
    }
    e.preventDefault();
    void toSimple();
  };
  r.modelRow.append(fieldRow("bot-adv-model", "Model", r.model));
  r.effortRow.append(fieldRow("bot-adv-effort", "Effort", r.effort));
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
      r.notice,
      r.errors,
      r.changed,
    ),
    el(
      "div",
      { className: "bot-adv-col" },
      fieldRow("bot-adv-goal", "Goal", r.goal),
      r.rules.root,
      el(
        "section",
        { className: "bot-adv-this", "aria-labelledby": "bot-adv-this-h" },
        el("h2", { className: "bot-adv-h", id: "bot-adv-this-h" }, "This Bot"),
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
        r.effortRow,
        switchRow(r.supervised, "Supervised", "Review each change before it is kept"),
        el(
          "p",
          { className: "section-hint" },
          `${UNATTENDED} `,
          settingsLink("permissions", "bot-auto-approve-checkbox"),
        ),
        r.workflowsOff,
      ),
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
  holdUnsaved("a Bot's Advanced page", watchAnyBotPageDirty);
  let shownKey = "";
  effect(() => {
    const key = viewKey.value;
    untracked(() => {
      const v = current();
      root.classList.toggle("hidden", v === null);
      syncBotCovers();
      const was = shownKey.slice(0, shownKey.lastIndexOf("|"));
      const started = shownKey === `${was}|draft` && key === `${was}|bot`;
      if (key === shownKey) {
        return;
      }
      shownKey = key;
      clearFieldErrors();
      if (v === null) {
        return;
      }
      ensureRuleCatalog();
      const p = pageFor(v.id);
      if (started) {
        // The form still holds the draft's record; its edits would save over the Bot just created.
        p.base = null;
        p.form = null;
      }
      if (p.setup === null || (!v.draft && p.form === null)) {
        void readSetup(v.id, p, "seed");
      } else if (!v.draft && v.id !== was) {
        void readSetup(v.id, p, botPageDirty(v.id) ? "refresh" : "seed");
      }
      paint();
      if (v.id !== was) {
        refs?.back.focus();
        queueMicrotask(() => {
          if (current()?.id === v.id) {
            replaceRoute(pageRoute(v.id));
          }
        });
      }
    });
  });
  effect(() => {
    // eslint-disable-next-line @typescript-eslint/no-unused-expressions
    revision.value;
    // eslint-disable-next-line @typescript-eslint/no-unused-expressions
    shownSettingsSignal.value;
    watchCatalog();
    watchRuleCatalog();
    const v = current();
    const bot = v === null ? undefined : watchSession(v.id)?.bot;
    const rulesVersion = bot?.rules_version;
    const specVersion = bot?.spec_version ?? 0;
    untracked(() => {
      const p = v === null ? undefined : pages.get(v.id);
      const behind = p?.setup != null && specVersion > Math.max(p.version, p.asked);
      if (v !== null && p !== undefined && behind && !p.saving && unsavedOf(p) === 0) {
        p.asked = specVersion;
        void readSetup(v.id, p, "catch-up");
      } else if (v !== null && !v.draft && p?.base != null && rulesVersion !== p.rulesVersion) {
        p.rulesVersion = rulesVersion;
        if (p.saving) {
          p.refetchAfterSave = true;
        } else {
          void readSetup(v.id, p, "refresh");
        }
      }
      paint();
    });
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

// deadset:ignore DS1102 -- test seam: the pages, the open set, the drawn model list and the rule catalogue
export function _resetBotAdvancedForTest(): void {
  pages.clear();
  drawnModels = "";
  _resetRuleCatalogForTest();
  _resetBotViewForTest();
  bump();
}
