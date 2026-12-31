// The Rules block of the Advanced page: the Bot's rules as cards in the user's
// order, and Add rule. It draws what the page hands it and gives every edit back as the whole new list; the page
// stages and saves it. A card is keyed by its rule's id, which the rule holds from the moment it is added.
import { el } from "@cplieger/reactive/dom";
import type { BotFieldError } from "./actions/bots.js";
import { mintRuleID, mintTriggerID } from "./bot-editor.js";
import { chevronEl } from "./chevron.js";
import { carriesContextMention } from "./context-mentions.js";
import { showContextMenu } from "./context-menu.js";
import { isSliding, slideBox } from "./disclosure-row.js";
import { iconEl } from "./icon-el.js";
import { ICON_CIRCLE_X_UI, ICON_MORE } from "./icons.js";
import { announce } from "./legacy-ui/announce.js";
import {
  everyBounds,
  minutesError,
  mountRuleFlow,
  type GitAccounts,
  type RuleFlow,
} from "./rule-flow.js";
import { ruleNext, ruleStatus, type StatusLine } from "./rule-status.js";
import { ruleSummary, ruleSummaryParts } from "./rule-summary.js";
import { buildRuleTest, type RuleTest } from "./rule-test.js";
import { get, turnLive } from "./store.js";
import type { Rule, RuleCatalog, RuleSpec } from "./wire/types.gen.js";

/** What the page hands the block on each paint. */
interface RulesHost {
  readonly chatID: string;
  readonly draft: boolean;
  readonly catalog: RuleCatalog | null;
  /** The git accounts a rule may watch. */
  readonly accounts: GitAccounts;
  readonly rules: readonly Rule[];
  /** The ids of the rules that differ from what is saved, a new rule's among them. */
  readonly changed: ReadonlySet<string>;
  /** The ids of the rules another device changed too. */
  readonly conflicted: ReadonlySet<string>;
  /** The block's one way to change the rules. */
  edit(next: readonly Rule[]): void;
  /** Run now on the saved rule `ruleID`, if the page still shows this Bot. */
  run(ruleID: string): void;
  /** A control at `path` ("rule:<id>/trigger:<id>/at.time") shows a value its rule cannot hold, or null once it
   *  holds one again. */
  invalid(path: string, message: string | null): void;
  /** What each rule's card says under its header, a line each, by rule id. */
  readonly notices: ReadonlyMap<string, readonly string[]>;
}

export interface RulesBlock {
  readonly root: HTMLElement;
  paint(host: RulesHost): void;
  /** Check every card's fields as Save does: false with the first refused field focused, its card open. */
  validate(): boolean;
  /** Drop every card and what it held (open, errors, test panels, Undo rows); the next paint draws afresh. */
  reset(): void;
  /** A save or a reload of `chatID` landed: the Undo rows of its deleted rules go. */
  settled(chatID: string): void;
  /** Shows a refused save's errors, each under its card's field by rule-relative path, opening the card; answers
   *  each error's control, its card's header when no field holds it, or null when no card has its rule. */
  showErrors(errors: readonly RuleError[]): (HTMLElement | null)[];
}

/** A server error on one rule: its rule's id and the path inside the rule ("prompt", "triggers[0].every.minutes"). */
export interface RuleError extends BotFieldError {
  readonly ruleID: string;
}

const HINT =
  "Each rule sends this Bot a prompt when something happens. Rules run only while the Bot is created, open and not paused.";
const PROMPT_HELP =
  "What should the Bot do when this happens? To start a workflow, say so: Start workflow animap-weekly-questions now with the run_id from what happened.";
const MENTION_PROMPT = "Context mentions are not supported in rule prompts; name the file in words";
const RUN_SAVED = "Save changes first: Run now runs the saved rule";

type Field = "name" | "prompt";

function blankRule(): Rule {
  return {
    id: mintRuleID(),
    spec: {
      name: "",
      prompt: "",
      triggers: [{ id: mintTriggerID(), kind: "every", every: { anchor: "last", minutes: 60 } }],
      enabled: true,
    },
    status: {},
  };
}

const byteLength = (s: string): number => new TextEncoder().encode(s).length;
const count = (n: number): string => n.toLocaleString(navigator.languages);
const labelOf = (spec: RuleSpec): string => spec.name.trim() || "New rule";

/** The client's share of the server's name and prompt checks (internal/rule/validate.go), "" when it passes. */
function check(field: Field, spec: RuleSpec, cat: RuleCatalog): string {
  if (field === "name") {
    if (spec.name.trim() === "") {
      return "Give the rule a name";
    }
    // eslint-disable-next-line @typescript-eslint/no-misused-spread -- code points, as utf8.RuneCountInString counts
    if ([...spec.name].length > cat.rule.max_name_runes) {
      return `Use at most ${String(cat.rule.max_name_runes)} characters`;
    }
    return carriesContextMention(spec.name) ? "Context mentions are not supported here" : "";
  }
  if (spec.prompt.trim() === "") {
    return "Write what the Bot should do";
  }
  if (byteLength(spec.prompt) > cat.rule.max_prompt_bytes) {
    return `Use at most ${String(cat.rule.max_prompt_bytes >> 10)} KiB`;
  }
  return carriesContextMention(spec.prompt) ? MENTION_PROMPT : "";
}

function setValue(c: HTMLInputElement | HTMLTextAreaElement, value: string): void {
  if (c.value !== value) {
    c.value = value;
  }
}

function showError(control: HTMLElement, line: HTMLElement, error: string): void {
  line.replaceChildren(
    ...(error === "" ? [] : [iconEl(ICON_CIRCLE_X_UI), el("span", null, error)]),
  );
  line.hidden = error === "";
  if (error === "") {
    control.removeAttribute("aria-invalid");
  } else {
    control.setAttribute("aria-invalid", "true");
  }
}

function drawLines(into: HTMLElement, lines: readonly StatusLine[], tag: "span" | "p"): void {
  const parts: (Node | string)[] = [];
  lines.forEach((l, i) => {
    if (tag === "span" && i > 0) {
      parts.push(" · ");
    }
    parts.push(el(tag, { className: l.warn ? "warn" : null }, l.text));
  });
  into.replaceChildren(...parts);
}

interface Card {
  readonly key: string;
  readonly root: HTMLElement;
  readonly head: HTMLButtonElement;
  readonly title: HTMLElement;
  readonly say: HTMLElement;
  readonly status: HTMLElement;
  readonly enabled: HTMLInputElement;
  readonly notice: HTMLElement;
  readonly more: HTMLButtonElement;
  readonly body: HTMLElement;
  readonly name: HTMLInputElement;
  readonly nameError: HTMLElement;
  readonly prompt: HTMLTextAreaElement;
  readonly bytes: HTMLElement;
  readonly promptError: HTMLElement;
  readonly flow: HTMLElement;
  readonly flowError: HTMLElement;
  readonly test: HTMLButtonElement;
  readonly testPanel: RuleTest;
  readonly run: HTMLButtonElement;
  readonly statusBlock: HTMLElement;
  drawnSay: string;
  ruleFlow: RuleFlow | null;
}

interface Deleted {
  readonly key: string;
  readonly rule: Rule;
  readonly index: number;
  readonly row: HTMLElement;
  readonly undo: HTMLButtonElement;
}

export function buildRulesBlock(): RulesBlock {
  let host: RulesHost | null = null;
  let shownChat = "";
  let paints = 0;
  let focusNext: (() => HTMLElement | undefined) | null = null;
  const cards = new Map<string, Card>();
  const open = new Set<string>();
  const errors = new Map<string, Map<Field, string>>();
  let deleted: Deleted[] = [];

  const list = el("div", { className: "bot-rules-cards" });
  const add = el(
    "button",
    {
      type: "button",
      className: "btn-small bot-rules-add",
      onclick: () => {
        const h = host;
        if (h?.catalog == null || h.rules.length >= h.catalog.rule.max_rules) {
          return;
        }
        const blank = blankRule();
        open.add(blank.id);
        edit([...h.rules, blank], () => cards.get(blank.id)?.name);
      },
    },
    "Add rule",
  ) as HTMLButtonElement;
  const root = el(
    "section",
    { className: "bot-rules", "aria-labelledby": "bot-rules-h" },
    el("h2", { className: "bot-adv-h", id: "bot-rules-h" }, "Rules"),
    el("p", { className: "section-hint" }, HINT),
    list,
    el("div", null, add),
  );

  const ruleOf = (key: string): Rule | undefined => host?.rules.find((r) => r.id === key);

  function flushFocus(): void {
    const target = focusNext?.();
    focusNext = null;
    if (target?.isConnected === true) {
      target.focus();
    }
  }

  /** Hand `next` to the page; `focus` names what takes focus once the cards are drawn in their new places. */
  function edit(next: readonly Rule[], focus?: () => HTMLElement | undefined): void {
    if (focus !== undefined) {
      focusNext = focus;
    }
    const before = paints;
    host?.edit(next);
    if (paints !== before) {
      flushFocus();
    }
  }

  function editSpec(key: string, fn: (s: RuleSpec) => RuleSpec): void {
    const h = host;
    const c = cards.get(key);
    if (c !== undefined) {
      showError(c.flow, c.flowError, "");
    }
    if (h !== null) {
      edit(h.rules.map((r) => (r.id === key ? { ...r, spec: fn(r.spec) } : r)));
    }
  }

  function setError(key: string, field: Field, error: string): void {
    const mine = errors.get(key) ?? new Map<Field, string>();
    if (error === "") {
      mine.delete(field);
    } else {
      mine.set(field, error);
    }
    errors.set(key, mine);
    const c = cards.get(key);
    if (c !== undefined) {
      drawErrors(c);
    }
  }

  function drawErrors(c: Card): void {
    const mine = errors.get(c.key);
    showError(c.name, c.nameError, mine?.get("name") ?? "");
    showError(c.prompt, c.promptError, mine?.get("prompt") ?? "");
  }

  /** On blur: the field's check, shown under it. */
  function checkField(key: string, field: Field): void {
    const r = ruleOf(key);
    const cat = host?.catalog;
    if (r !== undefined && cat != null) {
      setError(key, field, check(field, r.spec, cat));
    }
  }

  /** While typing: a shown error goes once the field passes, and none appears. */
  function recheck(key: string, field: Field, spec: RuleSpec): void {
    const cat = host?.catalog;
    if (cat != null && errors.get(key)?.has(field) === true && check(field, spec, cat) === "") {
      setError(key, field, "");
    }
  }

  /** Puts `error` at `path` in `key`'s card, opened; answers the control showing it. */
  function placeError(key: string, path: string, error: string): HTMLElement | null {
    const c = cards.get(key);
    if (c === undefined) {
      return null;
    }
    setOpen(c, true);
    if (path === "name" || path === "prompt") {
      setError(key, path, error);
      return path === "name" ? c.name : c.prompt;
    }
    const at = c.ruleFlow?.showError(path, error) ?? null;
    if (at !== null) {
      return at;
    }
    showError(c.flow, c.flowError, error);
    c.flow.removeAttribute("aria-invalid");
    return c.head;
  }

  function setOpen(c: Card, on: boolean): void {
    if (on === open.has(c.key)) {
      return;
    }
    if (on) {
      open.add(c.key);
    } else {
      open.delete(c.key);
    }
    c.head.setAttribute("aria-expanded", String(on));
    slideBox(c.root, on, (o) => {
      c.body.hidden = !o;
    });
  }

  function move(key: string, by: -1 | 1): void {
    const h = host;
    const i = h?.rules.findIndex((r) => r.id === key) ?? -1;
    const j = i + by;
    if (h === null || i < 0 || j < 0 || j >= h.rules.length) {
      return;
    }
    const next = [...h.rules];
    const moved = next[i];
    const other = next[j];
    if (moved === undefined || other === undefined) {
      return;
    }
    next[i] = other;
    next[j] = moved;
    edit(next, () => cards.get(key)?.head);
    announce(`${labelOf(moved.spec)} moved to position ${String(j + 1)} of ${String(next.length)}`);
  }

  function remove(key: string): void {
    const h = host;
    const index = h?.rules.findIndex((r) => r.id === key) ?? -1;
    const rule = h?.rules[index];
    if (h === null || rule === undefined) {
      return;
    }
    const undo = el(
      "button",
      {
        type: "button",
        className: "btn-small",
        onclick: () => {
          restore(key);
        },
      },
      "Undo",
    ) as HTMLButtonElement;
    const row = el(
      "div",
      { className: "bot-rule-deleted" },
      el("span", null, "Rule deleted."),
      undo,
    );
    deleted.push({ key, rule, index, row, undo });
    edit(
      h.rules.filter((r) => r.id !== key),
      () => undo,
    );
  }

  function restore(key: string): void {
    const h = host;
    const d = deleted.find((x) => x.key === key);
    if (h === null || d === undefined) {
      return;
    }
    deleted = deleted.filter((x) => x !== d);
    const next = [...h.rules];
    next.splice(Math.min(d.index, next.length), 0, d.rule);
    edit(next, () => cards.get(key)?.head);
  }

  function openMenu(key: string): void {
    const h = host;
    const c = cards.get(key);
    const i = h?.rules.findIndex((r) => r.id === key) ?? -1;
    if (h === null || c === undefined || i < 0) {
      return;
    }
    const rect = c.more.getBoundingClientRect();
    showContextMenu(
      [
        {
          label: "Move up",
          disabled: i === 0,
          action: () => {
            move(key, -1);
          },
        },
        {
          label: "Move down",
          disabled: i === h.rules.length - 1,
          action: () => {
            move(key, 1);
          },
        },
        {
          label: "Delete rule",
          action: () => {
            remove(key);
          },
        },
      ],
      { x: rect.left, y: rect.bottom },
      { returnFocus: c.more, label: c.more.getAttribute("aria-label") ?? "" },
    );
  }

  function runNow(key: string): void {
    const h = host;
    const r = ruleOf(key);
    if (h !== null && r !== undefined && !h.draft && !h.changed.has(key)) {
      h.run(r.id);
    }
  }

  function buildCard(key: string): Card {
    const id = (part: string): string => `bot-rule-${key}-${part}`;
    const field = (control: HTMLElement, label: string, ...under: HTMLElement[]): HTMLElement => {
      control.id = id(label.toLowerCase());
      control.setAttribute("aria-describedby", under.map((u) => u.id).join(" "));
      return el(
        "div",
        { className: "bot-adv-field" },
        el("label", { htmlFor: control.id, className: "bot-adv-label" }, label),
        control,
        ...under,
      );
    };
    const errorLine = (part: string): HTMLElement =>
      el("p", { id: id(part), className: "section-hint field-error", hidden: true });
    const c: Card = {
      key,
      root: el("section", { className: "bot-rule", role: "region" }),
      head: el("button", {
        type: "button",
        className: "bot-rule-head",
        "aria-expanded": "false",
        "aria-controls": id("body"),
        "aria-labelledby": id("title"),
        "aria-describedby": `${id("say")} ${id("status")}`,
      }) as HTMLButtonElement,
      title: el("span", { className: "bot-rule-title", id: id("title") }),
      say: el("span", { className: "bot-rule-say", id: id("say") }),
      status: el("span", { className: "bot-rule-status", id: id("status") }),
      enabled: el("input", {
        type: "checkbox",
        "aria-describedby": id("notice"),
        onchange: (e: Event) => {
          const enabled = (e.currentTarget as HTMLInputElement).checked;
          editSpec(key, (s) => ({ ...s, enabled }));
        },
      }) as HTMLInputElement,
      notice: el("p", {
        id: id("notice"),
        className: "section-hint bot-rule-notice",
        hidden: true,
      }),
      more: el(
        "button",
        {
          type: "button",
          className: "btn-small bot-rule-more",
          "aria-haspopup": "menu",
          onclick: () => {
            openMenu(key);
          },
        },
        iconEl(ICON_MORE),
      ) as HTMLButtonElement,
      body: el("div", { className: "bot-rule-body", id: id("body"), hidden: true }),
      name: el("input", {
        type: "text",
        className: "rf-input",
        autocomplete: "off",
        oninput: (e: Event) => {
          const name = (e.currentTarget as HTMLInputElement).value;
          editSpec(key, (s) => {
            const next = { ...s, name };
            recheck(key, "name", next);
            return next;
          });
        },
        onblur: () => {
          checkField(key, "name");
        },
      }) as HTMLInputElement,
      nameError: errorLine("name-error"),
      prompt: el("textarea", {
        className: "page-textarea bot-rule-prompt",
        rows: 3,
        required: true,
        oninput: (e: Event) => {
          const prompt = (e.currentTarget as HTMLTextAreaElement).value;
          editSpec(key, (s) => {
            const next = { ...s, prompt };
            recheck(key, "prompt", next);
            return next;
          });
        },
        onblur: () => {
          checkField(key, "prompt");
        },
      }) as HTMLTextAreaElement,
      bytes: el("p", { id: id("bytes"), className: "section-hint bot-rule-bytes", hidden: true }),
      promptError: errorLine("prompt-error"),
      flow: el("div", { className: "rule-flow" }),
      flowError: errorLine("flow-error"),
      test: el(
        "button",
        { type: "button", className: "btn-small", "aria-expanded": "false" },
        "Test this rule",
      ) as HTMLButtonElement,
      testPanel: buildRuleTest(id("t"), () => {
        const h = host;
        const r = ruleOf(key);
        return h?.catalog == null || r === undefined
          ? null
          : {
              chatID: h.chatID,
              ruleID: r.id,
              spec: r.spec,
              status: r.status,
              catalog: h.catalog,
              showFields: (fields) => {
                fields.forEach((f) => placeError(key, f.field, f.error));
              },
            };
      }),
      run: el(
        "button",
        {
          type: "button",
          className: "btn-small",
          onclick: () => {
            runNow(key);
          },
        },
        "Run now",
      ) as HTMLButtonElement,
      statusBlock: el("div", { className: "bot-rule-status-block" }),
      drawnSay: "",
      ruleFlow: null,
    };
    c.head.append(
      chevronEl(),
      el("span", { className: "bot-rule-text" }, c.title, c.say, c.status),
    );
    c.head.onclick = () => {
      setOpen(c, !open.has(key));
    };
    c.test.onclick = () => {
      c.test.setAttribute("aria-expanded", String(c.testPanel.toggle()));
    };
    c.body.append(
      field(c.name, "Name", c.nameError),
      el(
        "div",
        { className: "bot-rule-prompt-card" },
        field(
          c.prompt,
          "Prompt",
          el("p", { id: id("prompt-help"), className: "section-hint" }, PROMPT_HELP),
          c.bytes,
          c.promptError,
        ),
      ),
      c.flow,
      c.flowError,
      el("div", { className: "bot-rule-actions" }, c.test, c.run),
      c.testPanel.root,
      c.statusBlock,
    );
    c.root.append(
      el(
        "div",
        { className: "bot-rule-row" },
        c.head,
        el("label", { className: "bot-rule-enabled" }, c.enabled, "Enabled"),
        c.more,
      ),
      c.notice,
      c.body,
    );
    return c;
  }

  function paintCard(c: Card, r: Rule, h: RulesHost, now: number): void {
    const label = labelOf(r.spec);
    c.root.setAttribute("aria-label", label);
    if (h.conflicted.has(r.id)) {
      c.head.setAttribute("aria-invalid", "true");
    } else {
      c.head.removeAttribute("aria-invalid");
    }
    c.title.textContent = label;
    c.more.setAttribute("aria-label", `More for ${label}`);
    c.enabled.checked = r.spec.enabled;
    const notices = h.notices.get(r.id) ?? [];
    c.notice.replaceChildren(...notices.flatMap((n, i) => (i === 0 ? [n] : [el("br"), n])));
    c.notice.hidden = notices.length === 0;
    const on = open.has(c.key);
    c.head.setAttribute("aria-expanded", String(on));
    if (!isSliding(c.root)) {
      c.body.hidden = !on;
    }
    if (h.catalog !== null) {
      if (c.ruleFlow === null) {
        c.ruleFlow = mountRuleFlow(c.flow, {
          spec: r.spec,
          catalog: h.catalog,
          accounts: h.accounts,
          onChange: (spec) => {
            editSpec(c.key, () => spec);
          },
          onInvalid: (path, message) => {
            host?.invalid(`rule:${c.key}/${path}`, message);
          },
        });
      } else {
        c.ruleFlow.update(r.spec, h.accounts);
      }
      const summary = ruleSummary(r.spec, h.catalog);
      if (summary !== c.drawnSay) {
        c.drawnSay = summary;
        const { prompt, flow } = ruleSummaryParts(r.spec, h.catalog);
        c.say.replaceChildren("Prompt: “", el("bdi", null, prompt), `” · when ${flow}`);
        c.say.dataset["tooltip"] = summary;
      }
      const bytes = byteLength(r.spec.prompt);
      const cap = h.catalog.rule.max_prompt_bytes;
      c.bytes.hidden = bytes < cap - 1024;
      c.bytes.textContent = c.bytes.hidden ? "" : `${count(bytes)} of ${count(cap)} bytes`;
    }
    const session = get(h.chatID);
    const working = session !== undefined && turnLive(session);
    const next =
      h.draft || session?.bot === undefined
        ? null
        : ruleNext(r.spec.name, session.bot, working, now);
    const lines = ruleStatus(r, { draft: h.draft, next, working, now });
    drawLines(c.status, lines.folded, "span");
    drawLines(c.statusBlock, lines.open, "p");
    setValue(c.name, r.spec.name);
    setValue(c.prompt, r.spec.prompt);
    drawErrors(c);
    c.testPanel.paint();
    const why = h.draft ? "Start the Bot first" : h.changed.has(c.key) ? RUN_SAVED : "";
    c.run.disabled = why !== "";
    if (why === "") {
      delete c.run.dataset["tooltip"];
    } else {
      c.run.dataset["tooltip"] = why;
    }
  }

  /** Put `seq` in the list in order, moving only when the order changed and keeping focus where it was. */
  function place(seq: readonly HTMLElement[]): void {
    const now = [...list.children];
    if (now.length === seq.length && now.every((e, i) => e === seq[i])) {
      return;
    }
    const active = document.activeElement;
    list.replaceChildren(...seq);
    if (
      active instanceof HTMLElement &&
      active !== document.activeElement &&
      list.contains(active)
    ) {
      active.focus();
    }
  }

  function reset(): void {
    shownChat = "";
    for (const c of cards.values()) {
      c.ruleFlow?.dispose();
    }
    cards.clear();
    open.clear();
    errors.clear();
    deleted = [];
    list.replaceChildren();
  }

  return {
    root,
    reset,
    paint(next: RulesHost): void {
      if (next.chatID !== shownChat) {
        reset();
        shownChat = next.chatID;
      }
      host = next;
      paints++;
      const keys = new Set(next.rules.map((r) => r.id));
      deleted = deleted.filter((d) => !keys.has(d.key));
      for (const k of [...cards.keys()]) {
        if (!keys.has(k)) {
          cards.get(k)?.ruleFlow?.dispose();
          cards.delete(k);
          open.delete(k);
          errors.delete(k);
        }
      }
      const now = Date.now();
      const seq = next.rules.map((r) => {
        let c = cards.get(r.id);
        if (c === undefined) {
          c = buildCard(r.id);
          cards.set(r.id, c);
        }
        paintCard(c, r, next, now);
        return c.root;
      });
      for (const d of [...deleted].sort((a, b) => a.index - b.index)) {
        seq.splice(Math.min(d.index, seq.length), 0, d.row);
      }
      place(seq);
      const max = next.catalog?.rule.max_rules;
      const full = max === undefined || next.rules.length >= max;
      add.disabled = full;
      if (full && max !== undefined) {
        add.dataset["tooltip"] = `A Bot has at most ${String(max)} rules`;
      } else {
        delete add.dataset["tooltip"];
      }
      flushFocus();
    },
    validate(): boolean {
      const h = host;
      if (h?.catalog == null) {
        return true;
      }
      let first: HTMLElement | null = null;
      const bounds = everyBounds(h.catalog);
      for (const r of h.rules) {
        for (const f of ["name", "prompt"] as const) {
          const error = check(f, r.spec, h.catalog);
          setError(r.id, f, error);
          const c = cards.get(r.id);
          if (error !== "" && first === null && c !== undefined) {
            setOpen(c, true);
            first = f === "name" ? c.name : c.prompt;
          }
        }
        r.spec.triggers.forEach((t, j) => {
          const error = t.every === undefined ? "" : minutesError(t.every.minutes, bounds);
          if (error !== "") {
            const at = placeError(r.id, `triggers[${String(j)}].every.minutes`, error);
            first ??= at;
          }
        });
      }
      first?.focus();
      return first === null;
    },
    showErrors(list: readonly RuleError[]): (HTMLElement | null)[] {
      return list.map((e) => placeError(e.ruleID, e.field, e.error));
    },
    settled(chatID: string): void {
      if (chatID === shownChat && deleted.length > 0) {
        deleted = [];
        for (const r of [...list.children]) {
          if (r.classList.contains("bot-rule-deleted")) {
            r.remove();
          }
        }
      }
    },
  };
}
