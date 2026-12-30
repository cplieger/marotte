// The Bot editor store: one per Bot, shared by the simple setup and the Advanced page. Real actions and store; the
// transport and the network seam are faked by the fake server, which checks every save's base_version, keeps the ids
// a save sends and replays a repeated Idempotency-Key's answer as the real one does.
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";

vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  ...(await import("./__test-helpers__/toast-mock.js").then((m) => m.toastMock())),
}));
vi.mock("./transport.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  send: vi.fn(),
  newOpID: vi.fn(() => "op-test"),
}));

import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import {
  _resetEditorsForTest,
  anyDirty,
  botNameFrom,
  conflictLabels,
  createName,
  dirty,
  discard,
  edit,
  editorFor,
  importFile,
  keepMine,
  mintRuleID,
  mintTriggerID,
  onHeader,
  read,
  retry,
  saveChanges,
  setInvalid,
  settle,
  startBot,
  unsavedCount,
  useTheirs,
  view,
  type Editor,
  type Form,
} from "./bot-editor.js";
import type { BotSetup, RuleSpec, RuleTrigger } from "./wire/types.gen.js";
import {
  STARTER,
  checkIn,
  deferred,
  every,
  installServer,
  resetServer,
  rule,
  saveKeys,
  saves,
  server,
  setupOf,
} from "./__test-helpers__/bot-server.js";

const ID = "c-bot";
const RULE_ID = /^[a-z2-7]{26}$/;
const TRIGGER_ID = /^[a-z2-7]{13}$/;
const AT_NINE: RuleTrigger = {
  at: { days: "daily", time: "09:00", weekdays: [] },
  id: "T9",
  kind: "at",
};

beforeEach(() => {
  resetActionFramework();
  vi.clearAllMocks();
  resetServer();
  installServer();
});

afterEach(() => {
  _resetEditorsForTest();
});

/** Resolves once the store has had no read or save on the wire for two polls in a row. */
async function quiet(e: Editor): Promise<void> {
  for (let still = 0; still < 2;) {
    await new Promise((r) => setTimeout(r, 10));
    still = !e.reading && e.save.kind !== "sending" ? still + 1 : 0;
  }
}

/** The store for a Bot the server holds as `setup`, after its first read. */
async function opened(
  setup: BotSetup = setupOf("active", [rule("R1", checkIn())]),
): Promise<Editor> {
  server.setup = setup;
  const e = editorFor(ID);
  read(e);
  await quiet(e);
  return e;
}

const draft = (): Promise<Editor> => opened(setupOf("draft", [STARTER]));

/** An edit on the simple setup: it turns autosave on and is a settle point at once. */
function pick(e: Editor, fn: (f: Form) => Form): void {
  edit(e, fn, "simple");
  settle(e);
}

/** An edit on the Advanced page, which saves only on Save changes. */
const type = (e: Editor, fn: (f: Form) => Form): void => {
  edit(e, fn, "advanced");
};

const formOf = (e: Editor): Form => {
  const f = view(e);
  if (f === null) {
    throw new Error("the store holds no read");
  }
  return f;
};

const bot = (): NonNullable<BotSetup["bot"]> => {
  const b = server.setup.bot;
  if (b === null) {
    throw new Error("the fake server holds no Bot");
  }
  return b;
};

/** A write from another device: `fn` applied to the server's setup and its version moved by one. */
function elsewhere(fn: (s: BotSetup) => void): number {
  const s = structuredClone(server.setup);
  fn(s);
  const b = s.bot as NonNullable<BotSetup["bot"]>;
  b.spec_version = bot().spec_version + 1;
  server.setup = s;
  return b.spec_version;
}

const specOf = (e: Editor, id: string): RuleSpec | undefined =>
  formOf(e).rules.find((r) => r.id === id)?.spec;

const withRule = (f: Form, id: string, fn: (s: RuleSpec) => RuleSpec): Form => ({
  ...f,
  rules: f.rules.map((r) => (r.id === id ? { id, spec: fn(r.spec) } : r)),
});

describe("a read", () => {
  it("keeps the fields this page changed and lets the others follow the server", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Watch the release branch." }));
    const v = elsewhere((s) => {
      s.name = "Release watch";
      (s.bot as NonNullable<BotSetup["bot"]>).steering = "Answer in English.";
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(formOf(e)).toMatchObject({
      goal: "Watch the release branch.",
      name: "Release watch",
      steering: "Answer in English.",
    });
    expect(e.version).toBe(v);
    expect(unsavedCount(e)).toBe(1);
    expect(e.conflicts.size).toBe(0);
  });

  it("marks a field both sides changed as a conflict and keeps this page's value", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Mine." }));
    const v = elsewhere((s) => {
      (s.bot as NonNullable<BotSetup["bot"]>).goal = "Theirs.";
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(formOf(e).goal).toBe("Mine.");
    expect(conflictLabels(e)).toEqual(["Goal"]);
  });

  it("drops a change the other device made the same way", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Same." }));
    const v = elsewhere((s) => {
      (s.bot as NonNullable<BotSetup["bot"]>).goal = "Same.";
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(dirty(e)).toBe(false);
    expect(e.conflicts.size).toBe(0);
  });

  it("shows a rule the other device added in its place among this page's rules", async () => {
    const e = await opened(
      setupOf("active", [rule("R1", checkIn()), rule("R2", checkIn({ name: "Second" }))]),
    );
    const mine = mintRuleID();
    type(e, (f) => ({
      ...f,
      rules: [
        ...f.rules,
        { id: mine, spec: checkIn({ name: "Mine" }, every(30, mintTriggerID())) },
      ],
    }));
    const v = elsewhere((s) => {
      const rules = s.bot?.rules ?? [];
      rules.splice(1, 0, rule("R4", checkIn({ name: "Theirs" }, every(45, "T4"))));
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(formOf(e).rules.map((r) => r.id)).toEqual(["R1", "R4", "R2", mine]);
    expect(e.conflicts.size).toBe(0);
  });

  it("drops a rule the other device removed unless this page changed it, which it keeps as a conflict", async () => {
    const e = await opened(
      setupOf("active", [
        rule("R1", checkIn()),
        rule("R2", checkIn({ name: "Daily check" }, every(60, "T2"))),
        rule("R3", checkIn({ name: "Third" }, every(90, "T3"))),
      ]),
    );
    type(e, (f) => withRule(f, "R2", (s) => ({ ...s, prompt: "Look at the inbox." })));
    const v = elsewhere((s) => {
      const b = s.bot as NonNullable<BotSetup["bot"]>;
      b.rules = (b.rules ?? []).filter((r) => r.id === "R1");
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(formOf(e).rules.map((r) => r.id)).toEqual(["R1", "R2"]);
    expect(specOf(e, "R2")?.prompt).toBe("Look at the inbox.");
    expect(conflictLabels(e)).toEqual(["rule “Daily check”"]);
  });

  it("keeps a rule this page removed removed while the other device edits another", async () => {
    const e = await opened(
      setupOf("active", [
        rule("R1", checkIn()),
        rule("R2", checkIn({ name: "Second" }, every(60, "T2"))),
      ]),
    );
    type(e, (f) => ({ ...f, rules: f.rules.filter((r) => r.id !== "R2") }));
    const v = elsewhere((s) => {
      const r1 = s.bot?.rules?.[0];
      if (r1 !== undefined) {
        r1.spec.name = "Renamed elsewhere";
      }
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(formOf(e).rules.map((r) => r.id)).toEqual(["R1"]);
    expect(specOf(e, "R1")?.name).toBe("Renamed elsewhere");
    expect(e.conflicts.size).toBe(0);
  });

  it("drops a removal the other device made too", async () => {
    const e = await opened(
      setupOf("active", [
        rule("R1", checkIn()),
        rule("R2", checkIn({ name: "Second" }, every(60, "T2"))),
      ]),
    );
    type(e, (f) => ({ ...f, rules: f.rules.filter((r) => r.id !== "R2") }));
    const v = elsewhere((s) => {
      const b = s.bot as NonNullable<BotSetup["bot"]>;
      b.rules = (b.rules ?? []).filter((r) => r.id !== "R2");
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(formOf(e).rules.map((r) => r.id)).toEqual(["R1"]);
    expect(dirty(e)).toBe(false);
  });

  it("marks a rule whose one trigger both sides changed differently, keeping this page's", async () => {
    const e = await opened();
    type(e, (f) => withRule(f, "R1", (s) => ({ ...s, triggers: [every(30)] })));
    const v = elsewhere((s) => {
      const spec = s.bot?.rules?.[0]?.spec;
      if (spec !== undefined) {
        spec.triggers = [every(45)];
      }
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(specOf(e, "R1")?.triggers).toEqual([every(30)]);
    expect(conflictLabels(e)).toEqual(["rule “Check in on the goal”"]);
  });

  it("puts a rule the other device added first ahead of this page's reordered rules", async () => {
    const e = await opened(
      setupOf("active", [
        rule("R1", checkIn()),
        rule("R2", checkIn({ name: "Second" }, every(60, "T2"))),
      ]),
    );
    type(e, (f) => ({ ...f, rules: [...f.rules].reverse() }));
    const v = elsewhere((s) => {
      const b = s.bot as NonNullable<BotSetup["bot"]>;
      b.rules = [rule("R4", checkIn({ name: "Theirs" }, every(45, "T4"))), ...(b.rules ?? [])];
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(formOf(e).rules.map((r) => r.id)).toEqual(["R4", "R2", "R1"]);
  });

  it("lets an edit to a conflicted field settle the conflict on it", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Mine." }));
    const v = elsewhere((s) => {
      (s.bot as NonNullable<BotSetup["bot"]>).goal = "Theirs.";
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(conflictLabels(e)).toEqual(["Goal"]);
    type(e, (f) => ({ ...f, goal: "Mine, again." }));
    expect(conflictLabels(e)).toEqual([]);
    saveChanges(e);
    await quiet(e);
    expect(bot().goal).toBe("Mine, again.");
  });

  it("merges one rule's parts and its triggers by id when each side changed a different one", async () => {
    const e = await opened();
    const added = { ...AT_NINE, id: mintTriggerID() };
    type(e, (f) =>
      withRule(f, "R1", (s) => ({ ...s, prompt: "Mine.", triggers: [...s.triggers, added] })),
    );
    const v = elsewhere((s) => {
      const spec = s.bot?.rules?.[0]?.spec;
      if (spec !== undefined) {
        spec.name = "Theirs";
        spec.triggers = [every(60)];
      }
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    const spec = specOf(e, "R1");
    expect(spec?.name).toBe("Theirs");
    expect(spec?.prompt).toBe("Mine.");
    expect(spec?.triggers).toEqual([every(60), added]);
    expect(e.conflicts.size).toBe(0);
  });

  it("marks a rule whose merged condition names a trigger the merge removed", async () => {
    const e = await opened(
      setupOf("active", [
        rule("R1", checkIn({ triggers: [every(120), { ...AT_NINE, id: "T2" }] })),
      ]),
    );
    type(e, (f) =>
      withRule(f, "R1", (s) => ({
        ...s,
        condition: { leaf: { by: { triggers: ["T2"] }, kind: "triggered_by" } },
      })),
    );
    const v = elsewhere((s) => {
      const spec = s.bot?.rules?.[0]?.spec;
      if (spec !== undefined) {
        spec.triggers = spec.triggers.filter((t) => t.id !== "T2");
      }
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(specOf(e, "R1")?.triggers.map((t) => t.id)).toEqual(["T1", "T2"]);
    expect(conflictLabels(e)).toEqual(["rule “Check in on the goal”"]);
  });

  it("changes nothing when it answers the version the store holds", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Mine." }));
    const before = structuredClone(formOf(e));
    read(e);
    await quiet(e);
    expect(formOf(e)).toEqual(before);
    expect(unsavedCount(e)).toBe(1);
    expect(e.conflicts.size).toBe(0);
  });

  it("is dropped whole when it answers a version below the store's", async () => {
    const e = await opened();
    const held = deferred();
    server.holdSetup = held;
    read(e);
    type(e, (f) => ({ ...f, goal: "Saved meanwhile." }));
    saveChanges(e);
    await until(() => e.save.kind === "idle" && e.version === 4);
    held.resolve();
    await quiet(e);
    expect(e.version).toBe(4);
    expect(formOf(e).goal).toBe("Saved meanwhile.");
    expect(dirty(e)).toBe(false);
  });

  it("refreshes the rules' status lines when rules_version moves, with an edit pending", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Mine." }));
    const b = bot();
    b.rules_version = 2;
    const r1 = b.rules?.[0];
    if (r1 !== undefined) {
      r1.status = {
        last_fire: { trigger: "T1", event_id: "ev-1", summary: "Every 2 hours", at: 5 },
      };
    }
    onHeader(e, { spec_version: b.spec_version, rules_version: 2 });
    await quiet(e);
    expect(e.statuses.get("R1")?.last_fire).toBeDefined();
    expect(formOf(e).goal).toBe("Mine.");
  });

  it("sends no read for a header that has not moved", async () => {
    const e = await opened();
    const reads = server.setupReads;
    onHeader(e, { spec_version: e.version, rules_version: e.rulesVersion });
    await quiet(e);
    expect(server.setupReads).toBe(reads);
  });

  it("keeps one read on the wire and sends one more for every trigger that came while it was out", async () => {
    server.setup = setupOf("active", [rule("R1", checkIn())]);
    const e = editorFor(ID);
    const held = deferred();
    server.holdSetup = held;
    read(e);
    read(e);
    read(e);
    held.resolve();
    await quiet(e);
    expect(server.setupReads).toBe(2);
  });

  it("retries a failed read once, then offers Retry, which reads again", async () => {
    server.setup = setupOf("active", [rule("R1", checkIn())]);
    server.failSetup = 2;
    const e = editorFor(ID);
    read(e);
    await quiet(e);
    expect(server.setupReads).toBe(2);
    expect(e.unread).toBe(true);
    expect(e.base).toBeNull();
    retry(e);
    await quiet(e);
    expect(e.unread).toBe(false);
    expect(formOf(e).goal).toBe(bot().goal);
  });
});

describe("a save", () => {
  it("adopts the saved Bot and keeps only the edits made while it was out", async () => {
    const e = await opened();
    const held = deferred();
    server.holdReply = held;
    type(e, (f) => ({ ...f, goal: "Sent." }));
    saveChanges(e);
    type(e, (f) => ({ ...f, steering: "Typed meanwhile." }));
    held.resolve();
    await quiet(e);
    expect(e.version).toBe(4);
    expect(e.base?.goal).toBe("Sent.");
    expect(formOf(e).steering).toBe("Typed meanwhile.");
    expect(unsavedCount(e)).toBe(1);
    expect(saves()).toHaveLength(1);
  });

  it("sends one edit once, however often Save changes is pressed while it is out", async () => {
    const e = await opened();
    const held = deferred();
    server.holdReply = held;
    type(e, (f) => withRule(f, "R1", (s) => ({ ...s, enabled: false })));
    saveChanges(e);
    saveChanges(e);
    held.resolve();
    await quiet(e);
    expect(dirty(e)).toBe(false);
    expect(saves()).toHaveLength(1);
  });

  it("keeps a newer base when its answer arrives after a read at a later version", async () => {
    const e = await opened();
    const held = deferred();
    server.holdReply = held;
    type(e, (f) => ({ ...f, goal: "Sent." }));
    saveChanges(e);
    await until(() => bot().spec_version === 4);
    const v = elsewhere((s) => {
      (s.bot as NonNullable<BotSetup["bot"]>).steering = "Theirs.";
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await until(() => e.version === v);
    held.resolve();
    await quiet(e);
    expect(e.version).toBe(v);
    expect(formOf(e)).toMatchObject({ goal: "Sent.", steering: "Theirs." });
    expect(dirty(e)).toBe(false);
  });

  it("leaves nothing unsaved when the server trims the name it was sent", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, name: "Inbox triage 2 " }));
    saveChanges(e);
    await quiet(e);
    expect(server.setup.name).toBe("Inbox triage 2");
    expect(dirty(e)).toBe(false);
    read(e);
    await quiet(e);
    expect(dirty(e)).toBe(false);
    expect(e.conflicts.size).toBe(0);
  });

  it("is settled by its reconciling read when every answer was lost but the save landed", async () => {
    const e = await opened();
    server.dropReplies = 99;
    type(e, (f) => ({ ...f, goal: "Landed." }));
    saveChanges(e);
    await quiet(e);
    expect(saves().length).toBeGreaterThan(1);
    expect(new Set(saves().map((p) => JSON.stringify(p))).size).toBe(1);
    expect(new Set(saveKeys()).size).toBe(1);
    expect(e.save.kind).toBe("idle");
    expect(dirty(e)).toBe(false);
    expect(bot().goal).toBe("Landed.");
  });

  it("rebases on the 409 a retry gets once its key's answer is gone, and saves nothing twice", async () => {
    const e = await opened();
    const was = bot().spec_version;
    server.dropReplies = 1;
    server.forgetKeys = true;
    type(e, (f) => ({ ...f, goal: "Landed once." }));
    saveChanges(e);
    await quiet(e);
    expect(saveKeys()).toHaveLength(2);
    expect(new Set(saveKeys()).size).toBe(1);
    expect(bot().spec_version).toBe(was + 1);
    expect(bot().goal).toBe("Landed once.");
    expect(e.save.kind).toBe("idle");
    expect(dirty(e)).toBe(false);
    expect(e.conflicts.size).toBe(0);
  });

  it("turns failed when its read shows it did not land, and Retry resends the same request under the same key", async () => {
    const e = await opened();
    server.loseSaves = 99;
    type(e, (f) => ({ ...f, goal: "Lost." }));
    saveChanges(e);
    await quiet(e);
    expect(e.save).toMatchObject({ kind: "failed", reason: "lost" });
    expect(dirty(e)).toBe(true);
    server.loseSaves = 0;
    const tried = saves().length;
    retry(e);
    await quiet(e);
    const sent = saves();
    expect(sent).toHaveLength(tried + 1);
    expect(sent.at(-1)).toEqual(sent[0]);
    expect(saveKeys().at(-1)).toBe(saveKeys()[0]);
    expect(bot().goal).toBe("Lost.");
    expect(dirty(e)).toBe(false);
  });

  it("sends the second pick made while a save whose answers were lost was out", async () => {
    const e = await opened();
    server.dropReplies = 99;
    pick(e, (f) => withRule(f, "R1", (s) => ({ ...s, triggers: [every(60)] })));
    pick(e, (f) => withRule(f, "R1", (s) => ({ ...s, triggers: [every(30)] })));
    await quiet(e);
    expect(bot().rules?.[0]?.spec.triggers).toEqual([every(30)]);
    expect(dirty(e)).toBe(false);
  });

  it("is unknown on a 5xx and turns failed when its read shows it did not land", async () => {
    const e = await opened();
    server.refusals.push({ ok: false, status: 503, error: "Could not reach marotte." });
    type(e, (f) => ({ ...f, goal: "Mine." }));
    saveChanges(e);
    await quiet(e);
    expect(e.save).toMatchObject({ kind: "failed", reason: "lost" });
    expect(saves()).toHaveLength(1);
  });

  it("sends a press made while a lost save was out, once its read shows that save did not land", async () => {
    const e = await opened();
    server.loseSaves = 3;
    type(e, (f) => ({ ...f, goal: "Pressed twice." }));
    saveChanges(e);
    saveChanges(e);
    await quiet(e);
    expect(e.save.kind).toBe("idle");
    expect(bot().goal).toBe("Pressed twice.");
    expect(dirty(e)).toBe(false);
  });

  it("sends one follow-up for any number of presses made while it was out", async () => {
    const e = await opened();
    const held = deferred();
    server.holdNext = held;
    type(e, (f) => ({ ...f, goal: "First." }));
    saveChanges(e);
    type(e, (f) => ({ ...f, goal: "Second." }));
    saveChanges(e);
    saveChanges(e);
    held.resolve();
    await quiet(e);
    expect(saves().map((p) => [p.goal, p.base_version])).toEqual([
      ["First.", 3],
      ["Second.", 4],
    ]);
    expect(dirty(e)).toBe(false);
  });

  it("sends every rule and trigger with the id the store minted, and the next save the same ids", async () => {
    const e = await opened();
    const ruleID = mintRuleID();
    const triggerID = mintTriggerID();
    expect(ruleID).toMatch(RULE_ID);
    expect(triggerID).toMatch(TRIGGER_ID);
    type(e, (f) => ({
      ...f,
      rules: [...f.rules, { id: ruleID, spec: checkIn({ name: "Second" }, every(60, triggerID)) }],
    }));
    saveChanges(e);
    await quiet(e);
    expect(saves()[0]?.rules?.map((r) => [r.rule_id, r.spec.triggers.map((t) => t.id)])).toEqual([
      ["R1", ["T1"]],
      [ruleID, [triggerID]],
    ]);
    expect(formOf(e).rules.map((r) => r.id)).toEqual(["R1", ruleID]);
    expect(dirty(e)).toBe(false);
    type(e, (f) => withRule(f, ruleID, (s) => ({ ...s, prompt: "Again." })));
    saveChanges(e);
    await quiet(e);
    expect(saves()[1]?.rules?.map((r) => r.rule_id)).toEqual(["R1", ruleID]);
    expect(bot().rules?.map((r) => r.id)).toEqual(["R1", ruleID]);
  });

  it("mints a new id every time", () => {
    const ids = new Set(Array.from({ length: 50 }, mintRuleID));
    const triggers = new Set(Array.from({ length: 50 }, mintTriggerID));
    expect(ids.size).toBe(50);
    expect(triggers.size).toBe(50);
  });

  it("leaves out the rules when none changed", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Only the goal." }));
    saveChanges(e);
    await quiet(e);
    expect(saves()[0]?.rules).toBeUndefined();
  });
});

describe("a 409", () => {
  it("sends nothing more when the other device's change matches this page's", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Same." }));
    elsewhere((s) => {
      (s.bot as NonNullable<BotSetup["bot"]>).goal = "Same.";
    });
    saveChanges(e);
    await quiet(e);
    expect(saves()).toHaveLength(1);
    expect(dirty(e)).toBe(false);
    expect(e.version).toBe(4);
  });

  it("resends once on the new base under a new key when nothing conflicts", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Mine." }));
    elsewhere((s) => {
      (s.bot as NonNullable<BotSetup["bot"]>).steering = "Theirs.";
    });
    saveChanges(e);
    await quiet(e);
    expect(saves().map((p) => p.base_version)).toEqual([3, 4]);
    expect(saveKeys()[1]).not.toBe(saveKeys()[0]);
    expect(bot()).toMatchObject({ goal: "Mine.", steering: "Theirs." });
    expect(dirty(e)).toBe(false);
  });

  it("stops at the conflict line when both sides changed a field", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Mine." }));
    elsewhere((s) => {
      (s.bot as NonNullable<BotSetup["bot"]>).goal = "Theirs.";
    });
    saveChanges(e);
    await quiet(e);
    expect(saves()).toHaveLength(1);
    expect(conflictLabels(e)).toEqual(["Goal"]);
    saveChanges(e);
    await quiet(e);
    expect(saves()).toHaveLength(1);
  });

  it("stops after a second one, keeps the edit, and Retry sends under a new key", async () => {
    const e = await opened();
    const changed = { ok: false, status: 409, reason: "bot_changed", error: "changed" } as const;
    server.refusals.push(changed, changed);
    type(e, (f) => ({ ...f, goal: "Mine." }));
    saveChanges(e);
    await quiet(e);
    expect(saves()).toHaveLength(2);
    expect(e.save).toMatchObject({ kind: "failed", reason: "changed" });
    expect(formOf(e).goal).toBe("Mine.");
    retry(e);
    await quiet(e);
    expect(saves()).toHaveLength(3);
    expect(new Set(saveKeys()).size).toBe(3);
    expect(bot().goal).toBe("Mine.");
  });

  it("sends nothing on a later read once its resend saved, while an Advanced edit waits for Save changes", async () => {
    const e = await opened();
    server.refusals.push({ ok: false, status: 409, reason: "bot_changed", error: "changed" });
    type(e, (f) => ({ ...f, goal: "Mine." }));
    saveChanges(e);
    await quiet(e);
    expect(saves()).toHaveLength(2);
    type(e, (f) => ({ ...f, steering: "Typed after." }));
    const v = elsewhere((s) => {
      s.name = "Renamed elsewhere";
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(saves()).toHaveLength(2);
    expect(formOf(e)).toMatchObject({ name: "Renamed elsewhere", steering: "Typed after." });
  });

  it("with no reason is the in-flight answer, settled by a read like a lost one", async () => {
    const e = await opened();
    server.refusals.push({ ok: false, status: 409, error: "in flight" });
    type(e, (f) => ({ ...f, goal: "Mine." }));
    saveChanges(e);
    await quiet(e);
    expect(e.save).toMatchObject({ kind: "failed", reason: "lost" });
    expect(e.conflicts.size).toBe(0);
  });
});

describe("autosave", () => {
  it("holds after a 400 until the next edit, which clears its field errors and saves", async () => {
    const e = await opened();
    const fields = [{ field: "goal", error: "needs a goal" }];
    server.refusals.push({
      ok: false,
      status: 400,
      reason: "bot_invalid",
      error: "invalid",
      body: { error: "invalid", reason: "bot_invalid", fields },
    });
    pick(e, (f) => ({ ...f, goal: "" }));
    await quiet(e);
    expect(e.fieldErrors).toEqual(fields);
    expect(e.save.kind).toBe("idle");
    settle(e);
    await quiet(e);
    expect(saves()).toHaveLength(1);
    pick(e, (f) => ({ ...f, goal: "A goal." }));
    await quiet(e);
    expect(e.fieldErrors).toEqual([]);
    expect(saves()).toHaveLength(2);
    expect(bot().goal).toBe("A goal.");
  });

  it("holds after a 502 bot_supervised and reads the Bot so the server's pick becomes base", async () => {
    const e = await opened();
    const fields = [{ field: "supervised", error: "the agent refused Supervised" }];
    server.refusals.push({
      ok: false,
      status: 502,
      reason: "bot_supervised",
      error: "refused",
      body: { error: "refused", reason: "bot_supervised", fields },
    });
    const reads = server.setupReads;
    pick(e, (f) => ({ ...f, supervised: true }));
    await quiet(e);
    expect(saves()).toHaveLength(1);
    expect(e.fieldErrors).toEqual(fields);
    expect(server.setupReads).toBe(reads + 1);
    settle(e);
    await quiet(e);
    expect(saves()).toHaveLength(1);
  });

  it("resumes after Keep mine and writes this page's value", async () => {
    const e = await opened();
    elsewhere((s) => {
      (s.bot as NonNullable<BotSetup["bot"]>).goal = "Theirs.";
    });
    pick(e, (f) => ({ ...f, goal: "Mine." }));
    await quiet(e);
    expect(conflictLabels(e)).toEqual(["Goal"]);
    keepMine(e);
    await quiet(e);
    expect(e.conflicts.size).toBe(0);
    expect(bot().goal).toBe("Mine.");
    expect(dirty(e)).toBe(false);
  });

  it("resumes after Use theirs and saves the changes that did not conflict", async () => {
    const e = await opened();
    elsewhere((s) => {
      (s.bot as NonNullable<BotSetup["bot"]>).goal = "Theirs.";
    });
    pick(e, (f) => ({ ...f, goal: "Mine.", steering: "Mine too." }));
    await quiet(e);
    useTheirs(e);
    await quiet(e);
    expect(formOf(e).goal).toBe("Theirs.");
    expect(bot()).toMatchObject({ goal: "Theirs.", steering: "Mine too." });
    expect(dirty(e)).toBe(false);
  });

  it("never saves a draft", async () => {
    const e = await draft();
    pick(e, (f) => ({ ...f, goal: "Tidy the inbox." }));
    await quiet(e);
    expect(saves()).toHaveLength(0);
    expect(dirty(e)).toBe(true);
  });

  it("never runs for an Advanced edit", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Mine." }));
    settle(e);
    await quiet(e);
    expect(saves()).toHaveLength(0);
  });
});

describe("Use theirs", () => {
  it("drops the conflicted change so the field shows the other device's value", async () => {
    const e = await opened();
    type(e, (f) => ({ ...f, goal: "Mine." }));
    const v = elsewhere((s) => {
      (s.bot as NonNullable<BotSetup["bot"]>).goal = "Theirs.";
    });
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    saveChanges(e);
    await quiet(e);
    expect(saves()).toHaveLength(0);
    useTheirs(e);
    expect(formOf(e).goal).toBe("Theirs.");
    expect(e.conflicts.size).toBe(0);
    expect(dirty(e)).toBe(false);
  });
});

describe("Create Bot", () => {
  it("starts the draft with its whole form, named from the goal", async () => {
    const e = await draft();
    pick(e, (f) => ({
      ...f,
      goal: "Check the release notes every morning and tell me what changed.",
    }));
    startBot(e);
    await quiet(e);
    expect(saves()).toHaveLength(1);
    expect(saves()[0]).toMatchObject({
      name: "Check the release notes every morning",
      start: true,
      base_version: 3,
      rules: [{ rule_id: STARTER.id, spec: STARTER.spec }],
    });
    expect(bot().started_at).toBe(1);
    expect(dirty(e)).toBe(false);
  });

  it("keeps an edit made while it was out over the started Bot and autosaves it on the simple setup", async () => {
    const e = await draft();
    pick(e, (f) => ({ ...f, goal: "Tidy the inbox." }));
    const held = deferred();
    server.holdReply = held;
    startBot(e);
    pick(e, (f) => ({ ...f, steering: "Answer in French." }));
    held.resolve();
    await quiet(e);
    expect(bot()).toMatchObject({ goal: "Tidy the inbox.", steering: "Answer in French." });
    expect(saves()).toHaveLength(2);
    expect(dirty(e)).toBe(false);
  });

  it("keeps an Advanced edit made while it was out as unsaved", async () => {
    const e = await draft();
    type(e, (f) => ({ ...f, goal: "Tidy the inbox." }));
    const held = deferred();
    server.holdReply = held;
    startBot(e);
    type(e, (f) => ({ ...f, steering: "Answer in French." }));
    held.resolve();
    await quiet(e);
    expect(saves()).toHaveLength(1);
    expect(bot().started_at).toBe(1);
    expect(unsavedCount(e)).toBe(1);
  });

  it("starts the Bot when a lost Create is retried", async () => {
    const e = await draft();
    pick(e, (f) => ({ ...f, goal: "Tidy the inbox." }));
    server.loseSaves = 99;
    startBot(e);
    await quiet(e);
    expect(e.save.kind).toBe("failed");
    expect(bot().started_at).toBeUndefined();
    server.loseSaves = 0;
    retry(e);
    await quiet(e);
    expect(saves().at(-1)?.start).toBe(true);
    expect(bot()).toMatchObject({ goal: "Tidy the inbox.", started_at: 1 });
  });
});

describe("the name Create Bot sends", () => {
  it("is the typed name, else the record's unless it is the default, else the goal's", async () => {
    const e = await draft();
    type(e, (f) => ({ ...f, goal: "Tidy the inbox" }));
    expect(createName(e)).toBe("Tidy the inbox");
    server.setup = { ...server.setup, name: "Inbox" };
    const v = elsewhere(() => undefined);
    onHeader(e, { spec_version: v, rules_version: 0 });
    await quiet(e);
    expect(createName(e)).toBe("Inbox");
    type(e, (f) => ({ ...f, name: "  Typed  " }));
    expect(createName(e)).toBe("Typed");
  });

  it("is the goal's first line cut on a word at 40 characters with a joining word dropped", () => {
    expect(botNameFrom("\n  Check the release notes every morning and tell me")).toBe(
      "Check the release notes every morning",
    );
    expect(botNameFrom("a".repeat(50))).toBe("a".repeat(40));
    expect(botNameFrom("Short goal\nsecond line")).toBe("Short goal");
  });
});

describe("dirty", () => {
  it("compares a draft whole, so a rule prompt alone holds it, and an edit back lets go", async () => {
    const e = await draft();
    type(e, (f) => withRule(f, STARTER.id, (s) => ({ ...s, prompt: "Look." })));
    expect(dirty(e)).toBe(true);
    type(e, (f) => withRule(f, STARTER.id, (s) => ({ ...s, prompt: STARTER.spec.prompt })));
    expect(dirty(e)).toBe(false);
  });

  it("holds while a save is out, even with the page's edit put back", async () => {
    const e = await opened();
    const held = deferred();
    server.holdReply = held;
    const goal = formOf(e).goal;
    type(e, (f) => ({ ...f, goal: "Sent." }));
    saveChanges(e);
    type(e, (f) => ({ ...f, goal }));
    expect(unsavedCount(e)).toBe(0);
    expect(dirty(e)).toBe(true);
    held.resolve();
    await quiet(e);
  });

  it("covers every store through anyDirty, shown or not", async () => {
    const a = await opened();
    const b = editorFor("c-other");
    expect(anyDirty()).toBe(false);
    type(a, (f) => ({ ...f, goal: "Mine." }));
    expect(dirty(b)).toBe(false);
    expect(anyDirty()).toBe(true);
    discard(a);
    expect(anyDirty()).toBe(false);
  });

  it("counts each field, model and effort as one, each rule and the order", async () => {
    const e = await opened(
      setupOf("active", [
        rule("R1", checkIn()),
        rule("R2", checkIn({ name: "Second" }, every(60, "T2"))),
      ]),
    );
    type(e, (f) => ({
      ...f,
      goal: "Mine.",
      model: "claude-opus-4.5",
      effort: "low",
      rules: [
        ...f.rules,
        { id: mintRuleID(), spec: checkIn({ name: "Third" }, every(90, mintTriggerID())) },
      ],
    }));
    expect(unsavedCount(e)).toBe(3);
    type(e, (f) => ({
      ...f,
      rules: [f.rules[1], f.rules[0], f.rules[2]].filter((r) => r !== undefined),
    }));
    expect(unsavedCount(e)).toBe(4);
  });
});

describe("displayed input the form cannot hold", () => {
  it("blocks Save changes and Create Bot until it clears, and its clearing is a settle point", async () => {
    const e = await opened();
    setInvalid(e, "rule:R1/trigger:T1/every.minutes", "Enter a number of minutes");
    expect(dirty(e)).toBe(true);
    saveChanges(e);
    pick(e, (f) => ({ ...f, goal: "Mine." }));
    await quiet(e);
    expect(saves()).toHaveLength(0);
    setInvalid(e, "rule:R1/trigger:T1/every.minutes", null);
    await quiet(e);
    expect(saves()).toHaveLength(1);
    expect(dirty(e)).toBe(false);
  });

  it("blocks Create Bot on a draft", async () => {
    const e = await draft();
    setInvalid(e, `rule:${STARTER.id}/trigger:startertrig23/every.minutes`, "Enter a number");
    startBot(e);
    await quiet(e);
    expect(saves()).toHaveLength(0);
  });
});

/** Resolves once `cond` holds, polled every 5 ms for up to 3 s. */
async function until(cond: () => boolean): Promise<void> {
  const deadline = performance.now() + 3_000;
  while (!cond()) {
    if (performance.now() > deadline) {
      throw new Error("gave up waiting");
    }
    await new Promise((r) => setTimeout(r, 5));
  }
}

// ---- an imported Bot file -------------------------------------------------------------------------

/** A form as remintFile gives one: two rules under ids minted on this page. */
const IMPORTED: Form = {
  name: "CI watcher",
  goal: "Keep CI green on the main branch.",
  steering: "Answer in English.",
  memory: true,
  supervised: false,
  model: "claude-sonnet-4.5",
  effort: "high",
  rules: [
    {
      id: "importedrulea2345678901234",
      spec: checkIn({ name: "Mornings", enabled: false }, AT_NINE),
    },
    { id: "importedruleb2345678901234", spec: checkIn({ name: "Hourly" }, every(60, "T60")) },
  ],
};

const TOO_BIG =
  "This Bot's setup is more than the 1 MB one save holds. Remove a rule or shorten a prompt.";

describe("importFile", () => {
  it("makes the imported form the draft's view, the starter gone, saving nothing", async () => {
    const e = await draft();
    importFile(e, IMPORTED, [], [], "ci-watcher.marotte-bot.json");
    expect(formOf(e)).toEqual(IMPORTED);
    expect(dirty(e)).toBe(true);
    expect(e.importedFrom).toBe("ci-watcher.marotte-bot.json");
    await quiet(e);
    expect(saves()).toEqual([]);
  });

  it("puts each error under the imported rule its rules[n] path names", async () => {
    const e = await draft();
    importFile(
      e,
      IMPORTED,
      [],
      [
        { field: "rules[1].triggers[0].every.minutes", error: "Use at least 5 minutes" },
        { field: "goal", error: "Use at most 8 KiB" },
        { field: "", error: "This Bot's setup is more than the 1 MB one save holds." },
      ],
      "f.json",
    );
    expect(e.fieldErrors).toEqual([
      {
        field: "rules[1].triggers[0].every.minutes",
        error: "Use at least 5 minutes",
        ruleID: "importedruleb2345678901234",
      },
      { field: "goal", error: "Use at most 8 KiB" },
      { field: "", error: "This Bot's setup is more than the 1 MB one save holds." },
    ]);
  });

  it("keeps each notice, a rule's naming its rule, until its own field is edited", async () => {
    const e = await draft();
    const off = {
      field: "rules[0].enabled",
      code: "imported_off",
      text: "Imported turned off: x",
    } as const;
    const model = { field: "model", code: "model_not_offered", text: "Not on your plan" } as const;
    const kept = { field: "supervised", code: "supervised_kept", text: "It stays on" } as const;
    importFile(e, IMPORTED, [off, model, kept], [], "f.json");
    expect(e.importNotices).toEqual([
      { ...off, ruleID: "importedrulea2345678901234" },
      model,
      kept,
    ]);
    type(e, (f) => ({ ...f, name: "Renamed", goal: "Another goal" }));
    expect(e.importNotices.map((n) => n.field)).toEqual([
      "rules[0].enabled",
      "model",
      "supervised",
    ]);
    type(e, (f) => ({ ...f, model: "claude-haiku-4.5" }));
    expect(e.importNotices.map((n) => n.field)).toEqual(["rules[0].enabled", "supervised"]);
    type(e, (f) => withRule(f, "importedruleb2345678901234", (r) => ({ ...r, enabled: false })));
    expect(e.importNotices.map((n) => n.field)).toEqual(["rules[0].enabled", "supervised"]);
    type(e, (f) => withRule(f, "importedrulea2345678901234", (r) => ({ ...r, enabled: true })));
    expect(e.importNotices.map((n) => n.field)).toEqual(["supervised"]);
    type(e, (f) => ({ ...f, supervised: true }));
    expect(e.importNotices).toEqual([]);
  });

  it("starts the Bot with the imported setup and no memory text, and forgets the import once it runs", async () => {
    const e = await draft();
    importFile(
      e,
      IMPORTED,
      [{ field: "model", code: "model_not_offered", text: "Not on your plan" }],
      [],
      "f.json",
    );
    startBot(e);
    await quiet(e);
    expect(saves()).toHaveLength(1);
    const sent = saves()[0];
    expect(sent).toMatchObject({
      name: "CI watcher",
      goal: IMPORTED.goal,
      steering: IMPORTED.steering,
      memory: true,
      start: true,
      rules: IMPORTED.rules.map((r) => ({ rule_id: r.id, spec: r.spec })),
    });
    expect(Object.keys(sent ?? {}).sort()).toEqual(
      [
        "base_version",
        "effort",
        "goal",
        "memory",
        "model",
        "name",
        "rules",
        "start",
        "steering",
      ].sort(),
    );
    expect(e.importNotices).toEqual([]);
    expect(e.importedFrom).toBe("");
  });

  it("replaces only a draft: a started Bot's view stays as it was", async () => {
    const e = await opened();
    const before = formOf(e);
    importFile(e, IMPORTED, [], [], "f.json");
    expect(formOf(e)).toEqual(before);
    expect(e.importedFrom).toBe("");
  });
});

describe("a save past one command's 1 MiB", () => {
  it("sends nothing and says so at the page's top", async () => {
    const e = await draft();
    type(e, (f) => ({ ...f, goal: "Watch", steering: "x".repeat(1 << 20) }));
    startBot(e);
    await quiet(e);
    expect(saves()).toEqual([]);
    expect(e.fieldErrors).toEqual([{ field: "", error: TOO_BIG }]);
  });

  it("counts the body as UTF-8 bytes, so a setup under 1 MiB in characters can still pass it", async () => {
    const e = await draft();
    type(e, (f) => ({ ...f, goal: "Watch", steering: "\u00e9".repeat(600 * 1024) }));
    startBot(e);
    await quiet(e);
    expect(saves()).toEqual([]);
    expect(e.fieldErrors).toEqual([{ field: "", error: TOO_BIG }]);
  });

  it("sends a setup well under it", async () => {
    const e = await draft();
    type(e, (f) => ({ ...f, goal: "Watch", steering: "x".repeat(900 * 1024) }));
    startBot(e);
    await quiet(e);
    expect(saves()).toHaveLength(1);
  });
});
