// One rule's flow (triggers/design.md §13.2, §13.3): event items and state items joined by AND and OR on the sortable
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

import { mountRuleFlow, type RuleFlow } from "./rule-flow.js";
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
import { checkIn, every } from "./__test-helpers__/bot-server.js";
import type { RuleCond, RuleSpec, RuleTrigger } from "./wire/types.gen.js";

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

function mount(spec: RuleSpec): void {
  flow = mountRuleFlow(host, { spec, catalog: CAT, onChange });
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
    expect(groupsOf).toEqual([{ label: "Time", options: CAT.kinds.map((k) => k.label) }]);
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

  it("moves down from the menu and on Alt+ArrowDown, keeping focus on the handle and saying where", async () => {
    mount(checkIn({ condition: all(busy, waiting) }));
    const first = states()[0] as HTMLElement;
    const handle = handleOf(first);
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
    await vi.waitFor(() => {
      expect(announced()).toMatch(/^This Bot is not working moved/);
    });
    moreOf(states()[1] as HTMLElement).click();
    chooseMenuItem("Move up");
    expect(last().condition).toEqual(all(busy, waiting));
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
    flow?.update(checkIn({ condition: all(busy, waiting, busy) }));
    expect(states()).toHaveLength(3);
    expect(document.activeElement).toBe(h);
  });
});
