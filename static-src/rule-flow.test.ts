// One rule's flow: event items and state items joined by AND and OR on the sortable
// list, the joiner switched on a press, Add and Add group with their refusals at the point of the edit, every move by
// menu and key, and each change written back to the rule. Real list, menus and stylesheet; the confirm dialog is
// faked.
import { describe, it, expect, vi, beforeAll, afterAll, beforeEach, afterEach } from "vitest";
import type * as Confirm from "./confirm.js";
import type { Confirmation } from "./confirm.js";

const mockConfirm = vi.hoisted(() => vi.fn(async (_q: Confirmation) => false));
vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Confirm>()),
  confirm: mockConfirm,
}));

import { mountRuleFlow, type GitAccounts, type RuleFlow } from "./rule-flow.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { CATALOG } from "./__test-helpers__/rule-phrases.js";
import { _resetForTest as resetAnnounce, mountLiveRegions } from "./legacy-ui/announce.js";
import {
  announced,
  blur,
  chooseMenuItem,
  described,
  menuItems,
  nameOf,
  pick,
  type,
} from "./__test-helpers__/bot-page.js";
import { forgeRow } from "./__test-helpers__/forge-rows.js";
import { checkIn, every } from "./__test-helpers__/bot-server.js";
import type { FieldOp, RuleCond, RuleSpec, RuleTrigger } from "./wire/types.gen.js";

const CAT = { ...CATALOG, zone: "Europe/Paris" };

const TWO =
  "These two never happen at the same moment. Join them with OR, or replace one with a check from Add → Something is true.";

const busy: RuleCond = { leaf: { kind: "bot_busy", not: true } };
const waiting: RuleCond = { leaf: { kind: "bot_waiting" } };
const all = (...children: RuleCond[]): RuleCond => ({ op: "all", children });
const any = (...children: RuleCond[]): RuleCond => ({ op: "any", children });
const at = (id: string): RuleTrigger => ({
  at: { days: "weekdays", time: "09:00", weekdays: [1, 2, 3, 4, 5] },
  id,
  kind: "at",
});

let style: HTMLStyleElement;
let host: HTMLElement;
let flow: RuleFlow | null = null;
let releaseRegions: () => void = () => undefined;
const onChange = vi.fn<(spec: RuleSpec) => void>();
const onInvalid = vi.fn<(path: string, message: string | null) => void>();

function mount(spec: RuleSpec, accounts: GitAccounts = null): void {
  flow = mountRuleFlow(host, { spec, catalog: CAT, accounts, onChange, onInvalid });
}

const last = (): RuleSpec => {
  const spec = onChange.mock.lastCall?.[0];
  if (spec === undefined) {
    throw new Error("the flow wrote nothing");
  }
  return spec;
};

const events = (): HTMLElement[] => [...host.querySelectorAll<HTMLElement>(".rule-flow-event")];
const states = (): HTMLElement[] => [...host.querySelectorAll<HTMLElement>(".rule-flow-state")];
const joiners = (): HTMLButtonElement[] => [
  ...host.querySelectorAll<HTMLButtonElement>(".rule-flow-joiner"),
];

/** The group elements of the flow, the root first, then by depth. */
function groups(): HTMLElement[] {
  const depth = (el: Element): number => {
    let n = 0;
    for (let at = el.parentElement; at !== null && at !== host; at = at.parentElement) {
      if (at.hasAttribute("data-sortable-group")) {
        n++;
      }
    }
    return n;
  };
  return [...host.querySelectorAll<HTMLElement>("[data-sortable-group]")].sort(
    (a, b) => depth(a) - depth(b),
  );
}

/** The row that ends `group`, outside its members: its Add and Add group. */
function endOf(group: HTMLElement): HTMLElement {
  const end = [...group.querySelectorAll<HTMLElement>(".rule-flow-end")].find(
    (e) => e.closest("[data-sortable-group]") === group,
  );
  if (end === undefined) {
    throw new Error("the group has no end row");
  }
  return end;
}

function control<T extends HTMLElement>(root: Element, name: string): T {
  const found = [...root.querySelectorAll<HTMLElement>("input, select, button, textarea")].find(
    (c) => {
      const labelled = (c as HTMLInputElement).labels?.[0]?.textContent.trim();
      return labelled === name || nameOf(c) === name;
    },
  );
  if (found === undefined) {
    throw new Error(`no control "${name}"`);
  }
  return found as T;
}

const handleOf = (item: HTMLElement): HTMLButtonElement =>
  item.querySelector(".uip-sortable-handle") as HTMLButtonElement;

function moreOf(item: HTMLElement): HTMLButtonElement {
  const more = item.querySelector<HTMLButtonElement>(".rule-flow-more");
  if (more === null) {
    throw new Error("the item has no ⋯ button");
  }
  return more;
}

function closeMenus(): void {
  document.querySelectorAll('[role="menu"]').forEach((m) => {
    m.remove();
  });
}

beforeAll(() => {
  style = mountAppCSS();
});

afterAll(() => {
  style.remove();
});

beforeEach(() => {
  releaseRegions = mountLiveRegions(document.body);
  host = document.createElement("div");
  host.className = "rule-flow";
  document.body.append(host);
  onChange.mockReset();
  mockConfirm.mockReset();
  mockConfirm.mockResolvedValue(false);
});

afterEach(() => {
  flow?.dispose();
  flow = null;
  host.remove();
  closeMenus();
  releaseRegions();
  resetAnnounce();
});

// ---- drawing ------------------------------------------------------------------------------------

describe("the flow of a rule", () => {
  it("draws one branch as its event and its states, joined by AND", () => {
    mount(checkIn({ condition: busy }));
    expect(events()).toHaveLength(1);
    expect(states()).toHaveLength(1);
    expect(joiners().map((j) => j.textContent.trim())).toEqual(["AND"]);
    expect(nameOf(handleOf(states()[0] as HTMLElement))).toBe("Move This Bot is not working");
  });

  it("draws several things that happen as a top-level OR", () => {
    mount(checkIn({ triggers: [every(120, "T1"), at("T2")] }));
    expect(events()).toHaveLength(2);
    expect(joiners().map((j) => j.textContent.trim())).toEqual(["OR"]);
  });

  it("names no Only if, no NOT and no preview of what the Bot receives", () => {
    mount({
      ...checkIn({ triggers: [every(120, "T1"), at("T2")] }),
      condition: any(
        all({ leaf: { by: { triggers: ["T1"] }, kind: "triggered_by" } }, busy),
        all({ leaf: { by: { triggers: ["T2"] }, kind: "triggered_by" } }, waiting),
      ),
    });
    const text = host.textContent;
    for (const word of ["Only if", "NOT", "What the Bot receives", "Triggered by"]) {
      expect(text.includes(word), word).toBe(false);
    }
  });
});

// ---- event items --------------------------------------------------------------------------------

describe("an event item", () => {
  it("picks its kind from one native select grouped by family, in the catalogue's words", () => {
    mount(checkIn());
    const kind = control<HTMLSelectElement>(events()[0] as HTMLElement, "What happens");
    const groupsOf = [...kind.querySelectorAll("optgroup")].map((g) => ({
      label: g.label,
      options: [...g.querySelectorAll("option")].map((o) => o.text),
    }));
    expect(groupsOf).toEqual([
      { label: "Time", options: ["Every few minutes or hours", "At a time of day"] },
      { label: "Git", options: ["An account has to sign in again"] },
    ]);
    expect(kind.value).toBe("every");
  });

  it("reads an every trigger as its number, its unit and where it counts from", () => {
    mount(checkIn());
    const item = events()[0] as HTMLElement;
    expect(control<HTMLInputElement>(item, "Every").value).toBe("2");
    expect(control<HTMLSelectElement>(item, "Unit").value).toBe("hours");
    expect(control<HTMLInputElement>(item, "This Bot's last turn").checked).toBe(true);
    expect(control<HTMLInputElement>(item, "The last time this trigger came up").checked).toBe(
      false,
    );
    expect(item.textContent).toContain(
      "Waits until the Bot has been quiet this long, so it never interrupts work",
    );
    expect(item.textContent).toContain("A schedule paces itself");
  });

  it("writes a changed number, unit and count into the rule", () => {
    mount(checkIn());
    const item = events()[0] as HTMLElement;
    type(control<HTMLInputElement>(item, "Every"), "3");
    expect(last().triggers).toEqual([
      { every: { anchor: "idle", minutes: 180 }, id: "T1", kind: "every" },
    ]);
    pick(control<HTMLSelectElement>(item, "Unit"), "days");
    expect(last().triggers[0]?.every?.minutes).toBe(3 * 24 * 60);
    control<HTMLInputElement>(item, "The last time this trigger came up").click();
    expect(last().triggers[0]?.every?.anchor).toBe("last");
  });

  it("asks for 5 minutes or more on blur", () => {
    mount(checkIn());
    const item = events()[0] as HTMLElement;
    pick(control<HTMLSelectElement>(item, "Unit"), "minutes");
    const n = control<HTMLInputElement>(item, "Every");
    type(n, "3");
    expect(n.getAttribute("aria-invalid")).not.toBe("true");
    blur(n);
    expect(described(n)).toContain("Enter 5 minutes or more");
    expect(n.getAttribute("aria-invalid")).toBe("true");
  });

  it("asks for 7 days or less on blur, and is content with 7", () => {
    mount(checkIn());
    const item = events()[0] as HTMLElement;
    pick(control<HTMLSelectElement>(item, "Unit"), "days");
    const n = control<HTMLInputElement>(item, "Every");
    type(n, "8");
    blur(n);
    expect(described(n)).toContain("Enter 7 days or less");
    expect(n.getAttribute("aria-invalid")).toBe("true");
    type(n, "7");
    blur(n);
    expect(n.getAttribute("aria-invalid")).not.toBe("true");
  });

  it("takes the message away when another unit makes the interval good", () => {
    mount(checkIn());
    const item = events()[0] as HTMLElement;
    const n = control<HTMLInputElement>(item, "Every");
    pick(control<HTMLSelectElement>(item, "Unit"), "days");
    type(n, "8");
    blur(n);
    expect(described(n)).toContain("Enter 7 days or less");
    pick(control<HTMLSelectElement>(item, "Unit"), "hours");
    expect(n.getAttribute("aria-invalid")).not.toBe("true");
    expect(described(n)).not.toContain("Enter 7 days or less");
  });

  it("turns into a time of day, keeping its id", () => {
    mount(checkIn());
    pick(control<HTMLSelectElement>(events()[0] as HTMLElement, "What happens"), "at");
    const [t] = last().triggers;
    expect(t?.id).toBe("T1");
    expect(t?.kind).toBe("at");
    expect(t?.every).toBeUndefined();
    expect(t?.at?.time).toMatch(/^\d\d:\d\d$/);
  });

  it("reads a time of day as its days, its time and the server's zone", () => {
    mount(checkIn({ triggers: [at("T1")] }));
    const item = events()[0] as HTMLElement;
    expect(control<HTMLInputElement>(item, "Some weekdays").checked).toBe(true);
    const days = ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"].map(
      (d) => control<HTMLButtonElement>(item, d),
    );
    expect(days.map((b) => b.textContent.trim())).toEqual([
      "Mon",
      "Tue",
      "Wed",
      "Thu",
      "Fri",
      "Sat",
      "Sun",
    ]);
    expect(days.map((b) => b.getAttribute("aria-pressed"))).toEqual([
      "true",
      "true",
      "true",
      "true",
      "true",
      "false",
      "false",
    ]);
    expect(control<HTMLInputElement>(item, "Time").value).toBe("09:00");
    expect(item.textContent).toContain("Europe/Paris, this server's time zone");
    expect(item.textContent).toContain("A schedule paces itself");
  });

  it("writes a pressed weekday, Sunday as 0, in the week's order", () => {
    mount(checkIn({ triggers: [at("T1")] }));
    const item = events()[0] as HTMLElement;
    control<HTMLButtonElement>(item, "Sunday").click();
    control<HTMLButtonElement>(item, "Wednesday").click();
    expect(last().triggers[0]?.at).toEqual({
      days: "weekdays",
      time: "09:00",
      weekdays: [0, 1, 2, 4, 5],
    });
  });

  it("keeps the last weekday pressed", () => {
    const wednesday = { days: "weekdays" as const, time: "09:00", weekdays: [3] };
    mount(checkIn({ triggers: [{ at: wednesday, id: "T1", kind: "at" }] }));
    control<HTMLButtonElement>(events()[0] as HTMLElement, "Wednesday").click();
    const day = control<HTMLButtonElement>(events()[0] as HTMLElement, "Wednesday");
    expect(day.getAttribute("aria-pressed")).toBe("true");
    expect(onChange).not.toHaveBeenCalled();
  });

  it("offers a day of the month, 1 to 31 and the last day", () => {
    mount(checkIn({ triggers: [at("T1")] }));
    const item = events()[0] as HTMLElement;
    control<HTMLInputElement>(item, "A day of the month").click();
    const day = control<HTMLSelectElement>(events()[0] as HTMLElement, "Day");
    const texts = [...day.options].map((o) => o.text);
    expect(texts).toHaveLength(32);
    expect(texts[0]).toBe("1");
    expect(texts[31]).toBe("Last day");
    expect(last().triggers[0]?.at?.days).toBe("monthly");
    expect(last().triggers[0]?.at?.weekdays).toBeUndefined();
  });

  it("says a cleared time needs a time, under the field, until it holds one", () => {
    mount(checkIn({ triggers: [at("T1")] }));
    const time = control<HTMLInputElement>(events()[0] as HTMLElement, "Time");
    time.value = "";
    time.dispatchEvent(new Event("change", { bubbles: true }));
    const cleared = control<HTMLInputElement>(events()[0] as HTMLElement, "Time");
    expect(described(cleared)).toContain("Enter a time");
    expect(cleared.getAttribute("aria-invalid")).toBe("true");
    cleared.value = "10:30";
    cleared.dispatchEvent(new Event("change", { bubbles: true }));
    const filled = control<HTMLInputElement>(events()[0] as HTMLElement, "Time");
    expect(described(filled).filter((t) => t !== "")).toEqual([]);
    expect(filled.getAttribute("aria-invalid")).not.toBe("true");
    expect(last().triggers[0]?.at?.time).toBe("10:30");
  });
});

describe("an event of a git account", () => {
  const HUB = forgeRow({ username: "octocat" });
  const TEA = forgeRow({ id: "gitea:git.example.com", kind: "gitea", host: "git.example.com" });
  const reconnect = (connection?: string): RuleTrigger => ({
    git: connection === undefined ? {} : { connection },
    id: "T1",
    kind: "forge_reconnect",
    limits: { hold: "fifo", hold_cap: 10, max_per_hour: 12 },
  });
  const item = (): HTMLElement => events()[0] as HTMLElement;
  const account = (): HTMLSelectElement => control<HTMLSelectElement>(item(), "Account");
  const perHour = (): HTMLInputElement =>
    control<HTMLInputElement>(item(), "At most this many an hour");

  it("starts on any account with the catalogue's limits, and paces no schedule", () => {
    mount(checkIn(), [HUB]);
    pick(control<HTMLSelectElement>(item(), "What happens"), "forge_reconnect");
    expect(last().triggers).toEqual([reconnect()]);
    expect(account().value).toBe("");
    expect(item().textContent).not.toContain("A schedule paces itself");
  });

  it("offers each account by name and site, and writes the picked one and any again", () => {
    mount(checkIn({ triggers: [reconnect()] }), [HUB, TEA]);
    expect([...account().options].map((o) => o.text)).toEqual([
      "Any account",
      "octocat at github.com",
      "git.example.com",
    ]);
    pick(account(), TEA.id);
    expect(last().triggers).toEqual([reconnect(TEA.id)]);
    pick(account(), "");
    expect(last().triggers).toEqual([reconnect()]);
  });

  it("keeps an account that is not connected any more, saying so once the accounts are read", () => {
    const spec = checkIn({ triggers: [reconnect(TEA.id)] });
    mount(spec);
    const shown = (): string | undefined => account().selectedOptions[0]?.text;
    expect(shown()).toBe("git.example.com");
    flow?.update(spec, [HUB]);
    expect(shown()).toBe("git.example.com (not connected)");
    expect(account().value).toBe(TEA.id);
    flow?.update(spec, [HUB, { ...TEA, username: "ada" }]);
    expect(shown()).toBe("ada at git.example.com");
    expect(onChange).not.toHaveBeenCalled();
  });

  it("keeps the focus on the account while the accounts arrive, and says when there are none", () => {
    const spec = checkIn({ triggers: [reconnect()] });
    mount(spec);
    const hint = (): string => host.querySelector(".rule-flow-fields")?.textContent ?? "";
    expect(hint()).toContain("The accounts are not read yet");
    account().focus();
    flow?.update(spec, []);
    expect(document.activeElement).toBe(account());
    expect(hint()).toContain("No account is connected. Connect one under Integrations in Settings");
    flow?.update(spec, [HUB]);
    expect(document.activeElement).toBe(account());
    expect(hint()).not.toContain("account is connected");
  });

  it("writes how often it may send, and holds a number the server refuses", () => {
    mount(checkIn({ triggers: [reconnect()] }));
    type(perHour(), "3");
    expect(last().triggers[0]?.limits).toEqual({ hold: "fifo", hold_cap: 10, max_per_hour: 3 });
    onChange.mockClear();
    for (const text of ["0", "61", "1.5", ""]) {
      type(perHour(), text);
      expect(described(perHour()), text).toContain("Use 1 to 60 an hour");
    }
    expect(onChange).not.toHaveBeenCalled();
    expect(onInvalid).toHaveBeenLastCalledWith(
      "trigger:T1/limits.max_per_hour",
      "Use 1 to 60 an hour",
    );
    type(perHour(), "60");
    expect(onInvalid).toHaveBeenLastCalledWith("trigger:T1/limits.max_per_hour", null);
    expect(last().triggers[0]?.limits?.max_per_hour).toBe(60);
  });

  it("shows a server's refusal at the field it names", () => {
    mount(checkIn({ triggers: [reconnect("x")] }), []);
    expect(flow?.showError("triggers[0].git.connection", "Pick an account")).toBe(account());
    expect(described(account())).toContain("Pick an account");
    expect(flow?.showError("triggers[0].limits.max_per_hour", "Too many")).toBe(perHour());
    expect(flow?.showError("triggers[0].limits.hold", "No")).toBeNull();
  });
});

// ---- state items --------------------------------------------------------------------------------

describe("a state item", () => {
  it("carries its positive and negative as its operator", () => {
    mount(checkIn({ condition: busy }));
    const op = control<HTMLSelectElement>(states()[0] as HTMLElement, "Operator");
    expect([...op.options].map((o) => o.text)).toEqual(["is", "is not"]);
    expect(op.value).toBe("not");
    pick(op, "is");
    expect(last().condition).toEqual({ leaf: { kind: "bot_busy" } });
  });

  it("offers only the operators that can compare its field's type", () => {
    const field = (name: string, op: FieldOp): RuleCond => ({
      leaf: { kind: "event_field", event: { field: name, op, value: "5" } },
    });
    mount(checkIn({ condition: all(field("late_by", "above"), field("trigger_name", "matches")) }));
    const opsOf = (item: HTMLElement): string[] =>
      [...control<HTMLSelectElement>(item, "Operator").options].map((o) => o.value);
    const [number, text] = states() as [HTMLElement, HTMLElement];
    expect(opsOf(number)).toEqual(
      ["is", "one_of", "above", "below", "is_set"].flatMap((o) => [o, `not:${o}`]),
    );
    expect(opsOf(text)).toEqual(
      ["is", "one_of", "contains", "starts_with", "matches", "is_set"].flatMap((o) => [
        o,
        `not:${o}`,
      ]),
    );
  });

  it("picks the first operator that can compare a field it is changed to", () => {
    mount(
      checkIn({
        condition: {
          leaf: {
            kind: "event_field",
            event: { field: "trigger_name", op: "matches", value: "5" },
          },
        },
      }),
    );
    type(control<HTMLInputElement>(states()[0] as HTMLElement, "Field"), "late_by");
    expect(last().condition).toEqual({
      leaf: { kind: "event_field", event: { field: "late_by", op: "is", value: "5" } },
    });
    expect(control<HTMLSelectElement>(states()[0] as HTMLElement, "Operator").value).toBe("is");
  });

  it("names the one trigger a check of the event is scoped to", () => {
    mount(
      checkIn({
        condition: {
          leaf: {
            kind: "event_field",
            event: { field: "late_by", op: "above", value: "5", trigger: "T1" },
            not: true,
          },
        },
      }),
    );
    expect(nameOf(handleOf(states()[0] as HTMLElement))).toBe(
      "Move The event's late_by is at most 5, when it comes from 2 h after the Bot's last turn",
    );
  });

  it("draws a branch led by a negated event as one part it cannot edit, and writes it back as stored", () => {
    const lead: RuleCond = { leaf: { by: { triggers: ["T1"] }, kind: "triggered_by", not: true } };
    const stored = (state: RuleCond): RuleCond =>
      any(
        all(lead, state),
        all({ leaf: { by: { triggers: ["T2"] }, kind: "triggered_by" } }, waiting),
      );
    mount({ ...checkIn({ triggers: [every(120, "T1"), at("T2")] }), condition: stored(busy) });
    const part = states().find((s) => s.textContent.includes("This part can't be edited here"));
    if (part === undefined) {
      throw new Error("no part is drawn as one it cannot edit");
    }
    expect(nameOf(handleOf(part))).toBe("Move Unless it comes from 2 h after the Bot's last turn");
    expect(part.querySelector("select, input")).toBeNull();
    moreOf(part).click();
    expect(menuItems().map((i) => i.label)).toContain("Remove");
    closeMenus();
    const working = states().find((s) => nameOf(handleOf(s)) === "Move This Bot is not working");
    pick(control<HTMLSelectElement>(working as HTMLElement, "Operator"), "is");
    expect(last().condition).toEqual(stored({ leaf: { kind: "bot_busy" } }));
  });
});

// ---- the joiner ---------------------------------------------------------------------------------

describe("the joiner", () => {
  it("names what a press does, switches the group and says so", async () => {
    mount(checkIn({ condition: any(busy, waiting) }));
    const inner = joiners()[1] as HTMLButtonElement;
    expect(inner.textContent.trim()).toBe("OR");
    expect(nameOf(inner)).toBe("OR. Switch this group to AND");
    inner.click();
    expect(last().condition).toEqual(all(busy, waiting));
    await vi.waitFor(() => {
      expect(announced()).toMatch(/now joins with AND/);
    });
  });

  it("refuses a switch the flow's shape cannot hold, with the reason at the button", () => {
    mount(checkIn({ triggers: [every(120, "T1"), at("T2")] }));
    const root = joiners()[0] as HTMLButtonElement;
    root.click();
    expect(onChange).not.toHaveBeenCalled();
    expect(root.textContent.trim()).toBe("OR");
    expect(described(root)).toContain(TWO);
  });
});

// ---- adding -------------------------------------------------------------------------------------

describe("Add and Add group", () => {
  it("offers something that happens and something that is true", () => {
    mount(checkIn());
    control<HTMLButtonElement>(endOf(groups()[0] as HTMLElement), "Add").click();
    expect(menuItems().map((i) => i.label)).toEqual(["Something happens", "Something is true"]);
  });

  it("refuses a second thing that happens in an AND that holds one", () => {
    mount(checkIn({ condition: busy }));
    control<HTMLButtonElement>(endOf(groups()[0] as HTMLElement), "Add").click();
    const happens = menuItems().find((i) => i.label === "Something happens");
    expect(happens?.disabled).toBe(true);
    expect(happens?.description).toBe(TWO);
  });

  it("adds a state, written into the rule, with focus on its kind", () => {
    mount(checkIn());
    control<HTMLButtonElement>(endOf(groups()[0] as HTMLElement), "Add").click();
    chooseMenuItem("Something is true");
    expect(states()).toHaveLength(1);
    expect(last().condition).toEqual({ leaf: { kind: "bot_busy" } });
    expect(document.activeElement).toBe(control(states()[0] as HTMLElement, "What is true"));
  });

  it("adds a thing that happens to an OR under a trigger id of its own", () => {
    mount(checkIn({ triggers: [every(120, "T1"), at("T2")] }));
    control<HTMLButtonElement>(endOf(groups()[0] as HTMLElement), "Add").click();
    chooseMenuItem("Something happens");
    const ids = last().triggers.map((t) => t.id);
    expect(ids.slice(0, 2)).toEqual(["T1", "T2"]);
    expect(ids[2]).toMatch(/^[a-z2-7]{13}$/);
  });

  it("adds a group holding one state", () => {
    mount(checkIn({ condition: busy }));
    control<HTMLButtonElement>(endOf(groups()[0] as HTMLElement), "Add group").click();
    expect(groups()).toHaveLength(2);
    expect(last().condition).toEqual(all(busy, all({ leaf: { kind: "bot_busy" } })));
  });

  it("refuses an 8th thing that happens past the rule's limit", () => {
    mount(
      checkIn({ triggers: Array.from({ length: 8 }, (_, i) => every(60 + i, `T${String(i)}`)) }),
    );
    control<HTMLButtonElement>(endOf(groups()[0] as HTMLElement), "Add").click();
    const happens = menuItems().find((i) => i.label === "Something happens");
    expect(happens?.disabled).toBe(true);
    expect(happens?.description).toBe("A rule has at most 8 things that happen");
  });

  it("refuses a 13th item in a group", () => {
    mount(checkIn({ condition: all(...Array.from({ length: 12 }, () => busy)) }));
    const end = endOf(groups()[0] as HTMLElement);
    for (const name of ["Add", "Add group"]) {
      const b = control<HTMLButtonElement>(end, name);
      expect(b.disabled, name).toBe(true);
      expect(b.dataset["tooltip"], name).toBe("A group holds at most 12 items");
    }
  });

  it("refuses a group below depth 4", () => {
    const four = all(busy, waiting);
    mount(checkIn({ condition: all(busy, any(busy, all(busy, any(busy, four)))) }));
    const deepest = groups().at(-1) as HTMLElement;
    const add = control<HTMLButtonElement>(endOf(deepest), "Add group");
    expect(add.disabled).toBe(true);
    expect(add.dataset["tooltip"]).toBe("Groups go 4 levels deep at most");
    expect(control<HTMLButtonElement>(endOf(deepest), "Add").disabled).toBe(false);
  });
});

// ---- moving and removing ------------------------------------------------------------------------

describe("moving an item", () => {
  it("holds every move by name in the item's menu", () => {
    mount(checkIn({ condition: all(busy, waiting) }));
    moreOf(states()[0] as HTMLElement).click();
    expect(menuItems().map((i) => i.label)).toEqual([
      "Move up",
      "Move down",
      "Indent",
      "Outdent",
      "Move to…",
      "Make a group",
      "Remove",
    ]);
  });

  it("moves down and up by the menu's named items, keeping focus on the handle and saying where", async () => {
    mount(checkIn({ condition: all(busy, waiting) }));
    moreOf(states()[0] as HTMLElement).click();
    chooseMenuItem("Move down");
    expect(last().condition).toEqual(all(waiting, busy));
    expect(document.activeElement).toBe(handleOf(states()[1] as HTMLElement));
    await vi.waitFor(() => {
      expect(announced()).toMatch(/^This Bot is not working moved/);
    });
    moreOf(states()[1] as HTMLElement).click();
    chooseMenuItem("Move up");
    expect(last().condition).toEqual(all(busy, waiting));
    expect(document.activeElement).toBe(handleOf(states()[0] as HTMLElement));
  });

  it("moves down on Alt+ArrowDown, keeping focus on the handle", () => {
    mount(checkIn({ condition: all(busy, waiting) }));
    const handle = handleOf(states()[0] as HTMLElement);
    handle.focus();
    handle.dispatchEvent(
      new KeyboardEvent("keydown", {
        key: "ArrowDown",
        altKey: true,
        bubbles: true,
        cancelable: true,
      }),
    );
    expect(last().condition).toEqual(all(waiting, busy));
    expect(document.activeElement).toBe(handleOf(states()[1] as HTMLElement));
  });

  it("opens the list of every slot on Move to…", () => {
    mount(checkIn({ condition: all(busy, waiting) }));
    moreOf(states()[0] as HTMLElement).click();
    chooseMenuItem("Move to…");
    expect(document.querySelector('[role="menu"]')?.getAttribute("aria-label")).toBe(
      "Move This Bot is not working to",
    );
  });
});

describe("removing", () => {
  const by = (id: string): RuleCond => ({ leaf: { by: { triggers: [id] }, kind: "triggered_by" } });
  const branches = (second: RuleCond): RuleSpec => ({
    ...checkIn({ triggers: [every(120, "T1"), at("T2")] }),
    condition: any(all(by("T1"), busy), second),
  });

  it("removes a branch with the only item it holds", () => {
    mount(branches(all(by("T2"))));
    const second = events()[1] as HTMLElement;
    moreOf(second).click();
    chooseMenuItem("Remove");
    expect(last().triggers.map((t) => t.id)).toEqual(["T1"]);
    expect(last().condition).toEqual(busy);
    expect(JSON.stringify(last())).not.toContain('"triggers":[]');
  });

  it("refuses to remove the event a branch still needs, saying so at the item", () => {
    mount(branches(all(by("T2"), waiting)));
    moreOf(events()[1] as HTMLElement).click();
    const remove = menuItems().find((i) => i.label === "Remove");
    expect(remove?.disabled).toBe(true);
    expect(remove?.description).toBe("A branch needs one event. Remove the branch instead.");
  });

  it("removes an item, moving focus to the previous item's handle", () => {
    mount(checkIn({ condition: all(busy, waiting) }));
    moreOf(states()[1] as HTMLElement).click();
    chooseMenuItem("Remove");
    expect(last().condition).toEqual(busy);
    expect(document.activeElement).toBe(handleOf(states()[0] as HTMLElement));
  });

  it("asks before removing a group with its items, naming the count", async () => {
    mount(checkIn({ condition: all(busy, any(busy, waiting, busy)) }));
    const inner = groups()[1] as HTMLElement;
    moreOf(inner).click();
    chooseMenuItem("Remove");
    await vi.waitFor(() => {
      expect(mockConfirm).toHaveBeenCalledWith(
        expect.objectContaining({
          title: "Remove this group and its 3 items?",
          confirmLabel: "Remove",
          variant: "destructive",
        }),
      );
    });
    expect(groups()).toHaveLength(2);
    expect(onChange).not.toHaveBeenCalled();
  });

  it("removes the group on yes and says so", async () => {
    mount(checkIn({ condition: all(busy, any(busy, waiting, busy)) }));
    mockConfirm.mockResolvedValueOnce(true);
    moreOf(groups()[1] as HTMLElement).click();
    chooseMenuItem("Remove");
    await vi.waitFor(() => {
      expect(last().condition).toEqual(busy);
    });
    await vi.waitFor(() => {
      expect(announced()).toBe("Group removed with its 3 items");
    });
  });
});

describe("a change made outside the flow", () => {
  it("draws the new rule and keeps focus on the focused handle", () => {
    mount(checkIn({ condition: all(busy, waiting) }));
    const h = handleOf(states()[0] as HTMLElement);
    h.focus();
    flow?.update(checkIn({ condition: all(busy, waiting, busy) }), null);
    expect(states()).toHaveLength(3);
    expect(document.activeElement).toBe(h);
  });
});
