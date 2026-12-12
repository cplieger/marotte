// A rule card's Test this rule panel (triggers/design.md §13.6): a dry run of the card as it is on screen, with the
// trigger's last real event or the catalogue's sample, drawn as the outcome, each state's value, what would hold the
// prompt back, and the exact text the Bot would receive.
import { el } from "@cplieger/reactive/dom";
import { testRule, type BotFieldError } from "./actions/bots.js";
import { iconEl } from "./icon-el.js";
import { ICON_CIRCLE_CHECK_UI, ICON_CIRCLE_HELP_UI, ICON_CIRCLE_X_UI } from "./icons.js";
import { announce } from "./legacy-ui/announce.js";
import { formatClock } from "./locale-time.js";
import { leafPhrase, triggerPhrase } from "./rule-phrase.js";
import { ruleTime } from "./rule-status.js";
import type {
  RuleCatalog,
  RuleCond,
  RuleSpec,
  RuleStatus,
  RuleTestAnswer,
  RuleTestValue,
  RuleTrigger,
} from "./wire/types.gen.js";

interface RuleTestHost {
  readonly chatID: string;
  readonly ruleID: string;
  readonly spec: RuleSpec;
  readonly status: RuleStatus;
  readonly catalog: RuleCatalog;
  /** The refused fields of the tested spec, by rule-relative path ("prompt", "triggers[0].every.minutes"). */
  showFields(fields: readonly BotFieldError[]): void;
}

export interface RuleTest {
  readonly root: HTMLElement;
  /** Opens or closes the panel; true once open. */
  toggle(): boolean;
  paint(): void;
}

/** A sample field's value as its text box shows it. */
const shown = (v: unknown): string =>
  typeof v === "string" || typeof v === "number" || typeof v === "boolean"
    ? String(v)
    : v === undefined
      ? ""
      : JSON.stringify(v);

const capitalize = (s: string): string => s.charAt(0).toUpperCase() + s.slice(1);

const MARK: Readonly<Record<RuleTestValue, string>> = {
  true: ICON_CIRCLE_CHECK_UI,
  false: ICON_CIRCLE_X_UI,
  unknown: ICON_CIRCLE_HELP_UI,
};

/** The condition item at a dry run's path ("condition.children[0].children[1]"), or null. */
function condAt(spec: RuleSpec, path: string): RuleCond | null {
  if (!path.startsWith("condition")) {
    return null;
  }
  let c: RuleCond | undefined = spec.condition;
  for (const m of path.slice("condition".length).matchAll(/\.children\[(\d+)\]/g)) {
    c = c?.children?.[Number(m[1])];
  }
  return c ?? null;
}

function waitLine(a: RuleTestAnswer, t: RuleTrigger | undefined, cat: RuleCatalog): string {
  const until =
    a.wait.until === undefined ? "" : `; it would wait until ${ruleTime(a.wait.until, Date.now())}`;
  const reason = a.wait.reason;
  if (reason === undefined) {
    return "";
  }
  switch (reason) {
    case "bot_busy":
      return "The Bot is working now; the prompt would wait until its turn ends";
    case "gap":
      return `A rule sends at most one prompt a minute${until}`;
    case "hour":
      return `The limit of ${String(t?.limits?.max_per_hour ?? 0)} an hour is reached${until}`;
    case "day":
      return `The limit of ${String(t?.limits?.max_per_day ?? 0)} a day is reached${until}`;
    case "bot":
      return `This Bot reached ${String(cat.limits.bot_max_per_hour)} automatic prompts this hour${until}`;
    case "not_ready":
      return "Waiting for the agent engine to start";
  }
}

export function buildRuleTest(id: string, host: () => RuleTestHost | null): RuleTest {
  let open = false;
  let source: "last" | "sample" = "sample";
  let chosen = 0;
  let drawnChoices = "";
  /** The input the drawn result ran on; the result shows only while the card still holds that input. */
  let ranOn = "";
  const edited = new Map<string, string>();

  const choices = el("div", { className: "bot-rule-test-choices" });
  const sampleFields = el("div", { className: "bot-rule-test-sample" });
  const result = el("div", { className: "bot-rule-test-result" });
  const run = el(
    "button",
    {
      type: "button",
      className: "btn-small",
      onclick: () => {
        void runTest();
      },
    },
    "Run test",
  ) as HTMLButtonElement;
  const root = el(
    "div",
    { className: "bot-rule-test", hidden: true },
    choices,
    sampleFields,
    el("div", null, run),
    result,
  );

  const triggerOf = (h: RuleTestHost): RuleTrigger | undefined =>
    h.spec.triggers[Math.min(chosen, h.spec.triggers.length - 1)];
  const lastOf = (h: RuleTestHost, t: RuleTrigger | undefined) =>
    t === undefined ? undefined : h.status.triggers?.[t.id];
  const sampleOf = (h: RuleTestHost, t: RuleTrigger | undefined): Record<string, unknown> => {
    const s = h.catalog.kinds.find((k) => k.kind === t?.kind)?.sample;
    return typeof s === "object" && s !== null && !Array.isArray(s)
      ? { ...(s as Record<string, unknown>) }
      : {};
  };

  /** The sample with the user's field edits, each read back as the sample's own type. */
  function sample(h: RuleTestHost, t: RuleTrigger | undefined): Record<string, unknown> {
    const out = sampleOf(h, t);
    for (const [k, v] of edited) {
      const was = out[k];
      out[k] =
        typeof was === "number" && Number.isFinite(Number(v))
          ? Number(v)
          : typeof was === "boolean"
            ? v === "true"
            : v;
    }
    return out;
  }

  function drawChoices(h: RuleTestHost): void {
    const t = triggerOf(h);
    const last = lastOf(h, t);
    const hasLast = last?.last_event !== undefined;
    if (!hasLast) {
      source = "sample";
    }
    const key = JSON.stringify([
      h.spec.triggers.map((x) => [x.id, x.kind, triggerPhrase(x, h.catalog)]),
      chosen,
      hasLast,
      source,
      last?.last_at,
    ]);
    if (key === drawnChoices) {
      return;
    }
    drawnChoices = key;
    const radio = (value: "last" | "sample", text: string): HTMLElement => {
      const input = el("input", {
        type: "radio",
        name: `${id}-test-source`,
        id: `${id}-test-${value}`,
        value,
        checked: source === value,
        onchange: () => {
          source = value;
          paintPanel();
        },
      });
      return el(
        "span",
        { className: "bot-rule-test-source" },
        input,
        el("label", { htmlFor: `${id}-test-${value}` }, text),
      );
    };
    const lastText =
      last?.last_at === undefined
        ? "The last real event"
        : `The last real event, ${ruleTime(last.last_at, Date.now())}`;
    const which =
      h.spec.triggers.length < 2
        ? null
        : el(
            "span",
            { className: "bot-adv-field" },
            el(
              "label",
              { htmlFor: `${id}-test-which`, className: "bot-adv-label" },
              "What happened",
            ),
            el(
              "select",
              {
                id: `${id}-test-which`,
                className: "page-select",
                onchange: (e: Event) => {
                  chosen = (e.currentTarget as HTMLSelectElement).selectedIndex;
                  edited.clear();
                  paintPanel();
                },
              },
              ...h.spec.triggers.map((x, i) =>
                el(
                  "option",
                  { value: x.id, selected: i === chosen },
                  capitalize(triggerPhrase(x, h.catalog)),
                ),
              ),
            ),
          );
    choices.replaceChildren(
      el(
        "div",
        { role: "radiogroup", "aria-label": "Test with", className: "bot-rule-test-with" },
        ...(hasLast ? [radio("last", lastText)] : []),
        radio("sample", "A sample event"),
      ),
      ...(which === null ? [] : [which]),
    );
    const fields = h.catalog.kinds.find((k) => k.kind === t?.kind)?.fields ?? [];
    const base = sampleOf(h, t);
    sampleFields.replaceChildren(
      ...fields.map((f) => {
        const input = el("input", {
          type: "text",
          className: "rf-input",
          id: `${id}-test-f-${f}`,
          value: edited.get(f) ?? shown(base[f]),
          oninput: (e: Event) => {
            edited.set(f, (e.currentTarget as HTMLInputElement).value);
            paintPanel();
          },
        });
        return el(
          "span",
          { className: "bot-adv-field" },
          el("label", { htmlFor: input.id, className: "bot-adv-label" }, f),
          input,
        );
      }),
    );
  }

  /** What a dry run sends for the card as it is now. */
  function inputOf(h: RuleTestHost): string {
    const t = triggerOf(h);
    return JSON.stringify([
      h.chatID,
      h.ruleID,
      h.spec,
      t?.id,
      source === "sample" ? sample(h, t) : lastOf(h, t)?.last_at,
    ]);
  }

  function paintPanel(): void {
    const h = host();
    root.hidden = !open;
    if (!open || h === null) {
      return;
    }
    drawChoices(h);
    sampleFields.hidden = source !== "sample";
    result.hidden = ranOn !== inputOf(h);
  }

  function drawAnswer(
    h: RuleTestHost,
    spec: RuleSpec,
    t: RuleTrigger | undefined,
    a: RuleTestAnswer,
  ): void {
    const outcome =
      a.outcome === "fire" ? "Would send the prompt" : `Would skip: ${a.reason ?? ""}`;
    const leaves = a.leaves.flatMap((l) => {
      const leaf = condAt(spec, l.path)?.leaf;
      const phrase =
        leaf === undefined || leaf.kind === "triggered_by"
          ? ""
          : leafPhrase(leaf, h.catalog, spec.triggers);
      return phrase === ""
        ? []
        : [
            el(
              "li",
              { className: `bot-rule-test-leaf is-${l.value}` },
              iconEl(MARK[l.value]),
              el("span", null, `${capitalize(phrase)}: ${l.value}`),
            ),
          ];
    });
    const wait = waitLine(a, t, h.catalog);
    result.replaceChildren(
      el("p", { className: "bot-rule-test-outcome" }, outcome),
      ...(leaves.length === 0 ? [] : [el("ul", { className: "bot-rule-test-leaves" }, ...leaves)]),
      ...(wait === "" ? [] : [el("p", { className: "bot-rule-test-wait" }, wait)]),
      ...(a.text === "" ? [] : [el("pre", { className: "bot-rule-test-text" }, a.text)]),
    );
    announce(outcome);
  }

  async function runTest(): Promise<void> {
    const h = host();
    if (h === null || run.disabled) {
      return;
    }
    const spec = h.spec;
    const t = spec.triggers[Math.min(chosen, spec.triggers.length - 1)];
    const input = inputOf(h);
    run.disabled = true;
    const r = await testRule.dispatch({
      chatID: h.chatID,
      ruleID: h.ruleID,
      spec,
      triggerID: t?.id ?? "",
      ...(source === "sample" ? { sample: sample(h, triggerOf(h)) } : {}),
    });
    run.disabled = false;
    const now = host();
    if (now === null || inputOf(now) !== input) {
      return;
    }
    ranOn = input;
    paintPanel();
    if (r === null) {
      result.replaceChildren(
        el("p", { className: "bot-rule-test-error" }, "Could not test the rule. Try again."),
      );
      return;
    }
    if (r.ok) {
      drawAnswer(h, spec, t, r.answer);
      return;
    }
    const own = r.fields.filter((f) => f.field.startsWith("spec."));
    h.showFields(own.map((f) => ({ field: f.field.slice("spec.".length), error: f.error })));
    const rest = r.fields.filter((f) => !own.includes(f)).map((f) => f.error);
    const again =
      r.retryAfterMs > 0 ? ` Try again at ${formatClock(Date.now() + r.retryAfterMs)}.` : "";
    result.replaceChildren(
      el(
        "p",
        { className: "bot-rule-test-error", role: "alert" },
        [r.error + again, ...rest].join(" "),
      ),
    );
  }

  return {
    root,
    toggle(): boolean {
      open = !open;
      if (!open) {
        result.replaceChildren();
      }
      paintPanel();
      return open;
    },
    paint: paintPanel,
  };
}
