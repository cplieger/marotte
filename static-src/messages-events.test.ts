// What each event arm puts on screen: the class carrying the row's meaning, the field that becomes its words, and
// which kind discloses a body. Exhaustiveness is the type check's job.

import { describe, it, expect, vi } from "vitest";
import { buildEvent, type EventEntry } from "./messages-events.js";
import type { EntryKind, KindedEntry } from "./types.js";
import { glyphMarkup, registryMarkup } from "./__test-helpers__/glyph.js";
import {
  ICON_ALERT,
  ICON_COMPACT,
  ICON_REFRESH,
  ICON_REWIND,
  ICON_SHIELD,
  ICON_SHIELD_DOT,
  ICON_SHIELD_LINES_FOUR,
  ICON_SHIELD_LINES_THREE,
  ICON_TOOL_SWITCH,
} from "./icons.js";

function event<K extends EntryKind & EventEntry["kind"]>(
  kind: K,
  payload: KindedEntry<K>["payload"],
): EventEntry {
  return {
    id: `t1-e1-${kind}`,
    turn: "t1",
    kind,
    seq: 1,
    ts: 2,
    payload,
  } as EventEntry;
}

function textOf(node: HTMLElement): string {
  return node.textContent ?? "";
}

/** The row's words apart from its glyph, so a glyph change does not redden every wording case. */
function labelOf(node: HTMLElement): string {
  return node.querySelector(".boundary-label")?.textContent ?? "";
}

describe("the row a kind draws", () => {
  // The two switch kinds share one face deliberately; every other kind carries its own.
  it("gives each kind its boundary face, the two switches sharing one", () => {
    const faces: readonly (readonly [EventEntry, string])[] = [
      [event("model_switched", { from: "a", to: "b" }), "boundary-switched"],
      [event("mode_switched", { from: "spec", to: "vibe", source: "user" }), "boundary-switched"],
      [event("model_routed", { message: "" }), "boundary-switched"],
      [event("model_fallback", { from: "a", to: "b", trigger: "refusal" }), "boundary-switched"],
      [event("compaction", { summary: "" }), "boundary-compacted"],
      [event("compaction_failed", { reason: "" }), "boundary-failed"],
      [event("safety_blocked", { properties: [] }), "boundary-blocked"],
      [event("context_reset", { cause: "load_failed" }), "boundary-reset"],
    ];
    for (const [entry, face] of faces) {
      expect(buildEvent(entry).className, entry.kind).toContain(face);
    }
  });

  it("draws each kind's registry glyph, hidden from assistive tech", () => {
    const glyphs: readonly (readonly [string, EventEntry, string])[] = [
      ["a model switch", event("model_switched", { from: "a", to: "b" }), ICON_TOOL_SWITCH],
      [
        "a mode switch",
        event("mode_switched", { from: "spec", to: "vibe", source: "user" }),
        ICON_TOOL_SWITCH,
      ],
      ["a routed model", event("model_routed", { message: "" }), ICON_TOOL_SWITCH],
      [
        "a fallback",
        event("model_fallback", { from: "a", to: "b", trigger: "refusal" }),
        ICON_TOOL_SWITCH,
      ],
      [
        "a rewind",
        event("turn_revert", {
          from: "t-2",
          from_n: 2,
          through: "t-2",
          kas_message_id: "kas-2",
          cause: "rewind",
        }),
        ICON_REWIND,
      ],
      ["a compaction", event("compaction", { summary: "" }), ICON_COMPACT],
      [
        "a compaction with a summary",
        event("compaction", { summary: "Kept the plan." }),
        ICON_COMPACT,
      ],
      ["a failed compaction", event("compaction_failed", { reason: "" }), ICON_ALERT],
      ["a safety block", event("safety_blocked", { properties: [] }), ICON_SHIELD],
      ["a context reset", event("context_reset", { cause: "load_failed" }), ICON_REFRESH],
    ];
    for (const [name, entry, glyph] of glyphs) {
      const icon = buildEvent(entry).querySelector(".boundary-icon, .compaction-icon");
      expect(icon?.getAttribute("aria-hidden"), name).toBe("true");
      expect(icon?.childElementCount, name).toBe(1);
      // An icon string with no element root parses to an empty <svg>, which paints as a blank 300x150 box.
      expect(icon?.firstElementChild?.childElementCount, name).toBeGreaterThan(0);
      expect(glyphMarkup(icon?.firstElementChild), name).toBe(registryMarkup(glyph));
    }
  });
});

describe("model_routed", () => {
  it("shows KAS's notice as the row's words", () => {
    const node = buildEvent(
      event("model_routed", { message: "Found a better model for this task. Switched to it." }),
    );
    expect(labelOf(node)).toBe("Found a better model for this task. Switched to it.");
  });

  it("says what happened when KAS sent no notice text", () => {
    expect(labelOf(buildEvent(event("model_routed", { message: "" })))).toBe(
      "Auto moved to a stronger model",
    );
  });
});

describe("model_fallback", () => {
  const label = (payload: KindedEntry<"model_fallback">["payload"]): string =>
    labelOf(buildEvent(event("model_fallback", payload)));

  it.each([
    [
      "refusal",
      "Switched to model-b-5: model-a-5 declined the request\u00a0\u00b7 for this turn only",
    ],
    [
      "availability",
      "Switched to model-b-5: model-a-5 was unavailable\u00a0\u00b7 for this turn only",
    ],
    [
      "latency",
      "Switched to model-b-5: model-a-5 stopped for an unknown reason\u00a0\u00b7 for this turn only",
    ],
  ])(
    "names the model a turn-scope %s fallback moved to, its cause, and this turn",
    (trigger, want) => {
      expect(label({ from: "model-a-5", to: "model-b-5", scope: "turn", trigger })).toBe(want);
    },
  );

  it("says a session-wide fallback's model stays on the chat, in the same row", () => {
    const node = buildEvent(
      event("model_fallback", {
        from: "model-a-5",
        to: "model-b-5",
        scope: "session",
        trigger: "refusal",
      }),
    );
    expect(node.className).toContain("boundary-switched");
    expect(labelOf(node)).toBe(
      "Switched to model-b-5: model-a-5 declined the request\u00a0\u00b7 this chat stays on it from now on",
    );
  });

  it("names no scope a notice does not state", () => {
    expect(label({ from: "model-a-5", to: "model-b-5", trigger: "availability" })).toBe(
      "Switched to model-b-5: model-a-5 was unavailable",
    );
  });

  it("words KAS's same-model retry as a retry, naming the model once", () => {
    expect(label({ from: "auto", to: "auto", scope: "turn", trigger: "refusal" })).toBe(
      "auto declined the request, retried",
    );
  });

  it.each([
    ["noServedTarget", "none of its fallback models is offered to this account"],
    ["chainExhausted", "every fallback model was already tried"],
    ["unsafeToReissue", "the turn had already run tools, so a retry could repeat them"],
    ["raceLost", "the model changed while Kiro was switching"],
  ])("words the %s decline", (reason, why) => {
    expect(label({ from: "model-a-5", trigger: "availability", reason })).toBe(
      `model-a-5 was unavailable, no fallback model available\u00a0\u00b7 ${why}`,
    );
  });

  it("names a decline's cause from its trigger", () => {
    expect(label({ from: "model-a-5", trigger: "refusal", reason: "chainExhausted" })).toBe(
      "model-a-5 declined the request, no fallback model available\u00a0\u00b7 every fallback model was already tried",
    );
  });

  // KAS's decline log carries the model it would have tried; the notice decides on `reason` alone.
  it("reads a reason as a decline even when a model is named", () => {
    expect(
      label({
        from: "model-a-5",
        to: "model-b-5",
        scope: "session",
        trigger: "availability",
        reason: "raceLost",
      }),
    ).toBe(
      "model-a-5 was unavailable, no fallback model available\u00a0\u00b7 the model changed while Kiro was switching",
    );
  });

  it("shows a decline code it does not know as sent, and an inherited name as a code", () => {
    expect(label({ from: "model-a-5", trigger: "availability", reason: "quotaGone" })).toBe(
      "model-a-5 was unavailable, no fallback model available\u00a0\u00b7 quotaGone",
    );
    expect(label({ from: "model-a-5", trigger: "availability", reason: "constructor" })).toBe(
      "model-a-5 was unavailable, no fallback model available\u00a0\u00b7 constructor",
    );
  });

  it("names the cause alone with no target", () => {
    expect(label({ from: "model-a-5", trigger: "refusal" })).toBe("model-a-5 declined the request");
  });
});

describe("model_switched", () => {
  it("names the model the turn continued on and the tier it continued at", () => {
    const node = buildEvent(
      event("model_switched", { from: "model-b-5", to: "model-a-5", effort: "high" }),
    );
    expect(labelOf(node)).toBe("Switched to model-a-5 (high)");
  });

  // `from === to` is the effort-only discriminator.
  it("names the tier rather than the model when only the effort changed", () => {
    const node = buildEvent(
      event("model_switched", { from: "model-a-5", to: "model-a-5", effort: "high" }),
    );
    expect(labelOf(node)).toBe("Reasoning effort: high");
  });

  it("names the unavailable model, the one now running and why", () => {
    const node = buildEvent(
      event("model_switched", {
        from: "model-a-9",
        to: "model-b-5",
        effort: "high",
        reason: "unavailable",
      }),
    );
    expect(labelOf(node)).toBe(
      "Switched from model-a-9 to model-b-5\u00a0\u00b7 not available for this account",
    );
  });

  it("names the model KAS moved the chat to when it gave no cause", () => {
    const node = buildEvent(
      event("model_switched", { from: "model-a-9", to: "model-b-5", reason: "repinned" }),
    );
    expect(labelOf(node)).toBe(
      "Switched to model-b-5\u00a0\u00b7 Kiro moved this chat off model-a-9",
    );
  });

  it("names the unavailable default, the model the chat uses and where to change it", () => {
    const node = buildEvent(
      event("model_switched", {
        from: "model-a-9",
        to: "model-b-5",
        reason: "default_unavailable",
      }),
    );
    expect(labelOf(node)).toBe(
      "Your default model model-a-9 is not available, so this chat uses model-b-5. Change it in Settings.",
    );
  });

  it("says so when the new model does not offer the tier the chat wanted", () => {
    const node = buildEvent(
      event("model_switched", {
        from: "model-a-5",
        to: "model-e-5.6",
        effort: "high",
        unoffered: "max",
      }),
    );
    expect(labelOf(node)).toBe("Switched to model-e-5.6 (high; max is not offered)");
  });

  it("names the unoffered tier alone when the new model runs at none", () => {
    const node = buildEvent(
      event("model_switched", { from: "model-a-5", to: "model-e-5.6", unoffered: "xhigh" }),
    );
    expect(labelOf(node)).toBe("Switched to model-e-5.6 (x-high is not offered)");
  });

  it("names the model alone when the entry carries no tier", () => {
    const node = buildEvent(event("model_switched", { from: "model-b-5", to: "model-a-5" }));
    expect(labelOf(node)).toBe("Switched to model-a-5");
  });

  it("names the model when neither the model nor a tier moved", () => {
    const node = buildEvent(event("model_switched", { from: "model-a-5", to: "model-a-5" }));
    expect(labelOf(node)).toBe("Switched to model-a-5");
  });

  it("spells the tier the way the effort vocabulary does", () => {
    const node = buildEvent(
      event("model_switched", { from: "model-b-5", to: "model-a-5", effort: "xhigh" }),
    );
    expect(labelOf(node)).toBe("Switched to model-a-5 (x-high)");
  });

  // A reset has its own kind, so an empty target is never read as one.
  it("never words an empty target as a context reset", () => {
    const node = buildEvent(event("model_switched", { from: "model-b-5", to: "" }));
    expect(labelOf(node)).not.toContain("Context reset");
  });
});

describe("mode_switched", () => {
  const switched = (from: string, to: string, source: "user" | "agent"): HTMLElement =>
    buildEvent(event("mode_switched", { from, to, source }));

  it("names the mode the turn left and the one it continued in", () => {
    expect(labelOf(switched("spec", "vibe", "user"))).toBe("Mode: Spec \u2192 Default");
  });

  it("says so when the agent made the switch rather than the reader", () => {
    expect(labelOf(switched("plan", "vibe", "agent"))).toBe(
      "Mode: Plan \u2192 Default, switched by the agent",
    );
  });

  it("names the destination alone when the previous mode was never recorded", () => {
    expect(labelOf(switched("", "spec", "user"))).toBe("Mode: Spec");
  });

  // `labelForMode` ends its chain at the id.
  it("falls back to the id for a mode the catalog does not know", () => {
    expect(labelOf(switched("spec", "semantic_reviewer", "user"))).toBe(
      "Mode: Spec \u2192 Semantic Reviewer",
    );
  });
});

describe("profile_switched", () => {
  const switched = (from: string, to: string): HTMLElement =>
    buildEvent(event("profile_switched", { from, to }));

  it("names the profile the chat runs from here, as the composer's pill names it", () => {
    expect(labelOf(switched("trusted", "read-only"))).toBe("Security profile: Read-only");
    expect(labelOf(switched("read-only", "delegated"))).toBe("Security profile: Approve for me");
  });

  it("draws the switch face with the new level's shield, hidden from assistive tech", () => {
    for (const [to, glyph] of [
      ["guarded", ICON_SHIELD_LINES_FOUR],
      ["read-only", ICON_SHIELD_LINES_THREE],
      ["custom", ICON_SHIELD_DOT],
    ] as const) {
      const node = switched("trusted", to);
      expect(node.className, to).toContain("boundary-switched");
      const icon = node.querySelector(".boundary-icon");
      expect(icon?.getAttribute("aria-hidden"), to).toBe("true");
      expect(glyphMarkup(icon?.firstElementChild), to).toBe(registryMarkup(glyph));
    }
  });
});

// The words come from the cause, not the arm, so a second cause cannot render the first one's wording.
describe("turn_revert", () => {
  it("draws the rewind boundary and words it from the cause", () => {
    const node = buildEvent(
      event("turn_revert", {
        from: "t-2",
        from_n: 2,
        through: "t-2",
        kas_message_id: "kas-2",
        cause: "rewind",
      }),
    );

    expect(node.className).toContain("boundary-rewound");
    expect(labelOf(node)).toBe("Rewound to here");
    expect(node.querySelector("details")).toBeNull();
  });
});

describe("context_reset", () => {
  it("draws one reset boundary per cause, each in its own words", () => {
    const causes = ["session_missing", "load_failed", "empty_retry", "launching_session"] as const;
    const labels = causes.map((cause) => {
      const node = buildEvent(event("context_reset", { cause }));
      expect(node.className, cause).toContain("boundary-reset");
      expect(labelOf(node), cause).toMatch(/^Context reset\u00a0\u00b7 /);
      return labelOf(node);
    });
    expect(new Set(labels).size).toBe(causes.length);
  });

  it("says the agent had lost the chat when its session record was gone", () => {
    expect(labelOf(buildEvent(event("context_reset", { cause: "session_missing" })))).toBe(
      "Context reset\u00a0\u00b7 the agent had lost this chat's earlier turns, so a new session started",
    );
  });
});

describe("compaction", () => {
  const compacted = (summary: string): HTMLElement => buildEvent(event("compaction", { summary }));

  it("makes the marker itself the summary's trigger", () => {
    const node = compacted("The user asked to refactor auth; we split it into three files.");
    expect(node.tagName).toBe("DETAILS");
    expect(node.querySelector(".boundary")).toBeNull();
    const head = node.querySelector("summary.compaction-head");
    expect(head?.textContent ?? "").toContain("Conversation compacted");
    // The chevron says it opens, so a trailing "summary" word would restate it.
    expect(head?.textContent ?? "").not.toContain("summary");
  });

  // `list-style: none` leaves this glyph as the only sign the row opens.
  it("carries the app's disclosure chevron, leading its head", () => {
    const node = compacted("A summary.");
    expect(node.querySelectorAll(".disclosure-chevron")).toHaveLength(1);
    const head = node.querySelector("summary.compaction-head");
    expect(head?.firstElementChild?.classList.contains("disclosure-chevron")).toBe(true);
  });

  it("renders the summary as markdown on first open, and not before", async () => {
    const node = compacted("## Goal\n\nSplit `auth` into three files.\n");
    const body = node.querySelector(".compaction-body");
    expect(body).not.toBeNull();
    expect(body?.textContent).toBe("");

    (node as HTMLDetailsElement).open = true;
    // `toggle` is queued, not dispatched synchronously.
    // The summary sits under the chat's title, so `#` is an h2 and `##` an h3.
    await vi.waitFor(() => {
      expect(body?.querySelector("h3")?.textContent).toBe("Goal");
    });
    expect(body?.querySelector("code")?.textContent).toBe("auth");
    expect(body?.textContent ?? "").not.toContain("##");
    expect(body?.textContent ?? "").not.toContain("`");
  });

  it("renders just the marker, with no disclosure, when there is no summary", () => {
    const node = compacted("");
    expect(node.tagName).not.toBe("DETAILS");
    expect(node.className).toContain("boundary-compacted");
    expect(node.querySelector("details")).toBeNull();
    expect(textOf(node)).toContain("Conversation compacted");
  });
});

describe("compaction_failed", () => {
  it("states the compaction's own reason", () => {
    const node = buildEvent(event("compaction_failed", { reason: "the summary was refused" }));
    expect(textOf(node)).toContain("Compaction failed: the summary was refused");
  });

  it("falls back to naming the failure when no reason arrived", () => {
    const node = buildEvent(event("compaction_failed", { reason: "" }));
    expect(textOf(node)).toContain("Compaction failed");
    expect(textOf(node)).not.toContain(":");
  });
});

describe("safety_blocked", () => {
  // The payload's properties are the only account of why that survives a reload.
  it("carries the violated properties", () => {
    const node = buildEvent(
      event("safety_blocked", {
        properties: ["no public S3 buckets", "encrypt at rest"],
      }),
    );
    expect(textOf(node)).toContain("Infrastructure Safety blocked");
    expect(textOf(node)).toContain("no public S3 buckets, encrypt at rest");
  });

  it("falls back to a default label when the block names no property", () => {
    const node = buildEvent(event("safety_blocked", { properties: [] }));
    expect(textOf(node)).toContain("Infrastructure Safety blocked a change");
  });
});

describe("code_review_notice", () => {
  it("reads KAS's words with the review it names under them, never as the reader's message", () => {
    const node = buildEvent(
      event("code_review_notice", {
        review_id: "rev-0123456789abcdef01234567",
        severity: "info",
        text: "Code review finished: 2 findings.",
      }),
    );
    expect(labelOf(node.querySelector<HTMLElement>(".boundary")!)).toBe(
      "Code review finished: 2 findings.",
    );
    expect(node.querySelector(".boundary-review")).not.toBeNull();
    expect(node.querySelector(".code-review")?.getAttribute("data-review-id")).toBe(
      "rev-0123456789abcdef01234567",
    );
    expect(node.querySelector(".steer-note, .message.user")).toBeNull();
  });

  it("names Kiro reviewer and the review when KAS sent no words", () => {
    const node = buildEvent(
      event("code_review_notice", {
        review_id: "rev-0123456789abcdef01234567",
        severity: "info",
        text: "",
      }),
    );
    expect(labelOf(node.querySelector<HTMLElement>(".boundary")!)).toBe(
      "Kiro reviewer review rev-0123456789abcdef01234567 changed",
    );
  });

  it("takes the failed tone for an error notice", () => {
    const node = buildEvent(
      event("code_review_notice", {
        review_id: "rev-0123456789abcdef01234567",
        severity: "error",
        text: "x",
      }),
    );
    expect(node.querySelector(".boundary-failed")).not.toBeNull();
  });
});

describe("job_ended", () => {
  const ended = (
    status: "completed" | "failed" | "timed_out" | "cancelled" | "detached",
    description?: string,
  ) =>
    event("job_ended", {
      job_id: "7",
      ...(description !== undefined && { description }),
      end: { status, duration_ms: 61000 },
    });

  it("reads Job <description> ended: <outcome>, never as the reader's message", () => {
    const node = buildEvent(ended("completed", "sleep 60"));

    expect(labelOf(node)).toBe("Job sleep 60 ended: completed");
    expect(node.className).toContain("boundary-job");
    expect(node.querySelector(".steer-note, .message.user")).toBeNull();
  });

  it("names the job by its id when kiro-cli gave no description", () => {
    expect(labelOf(buildEvent(ended("cancelled")))).toBe("Job 7 ended: cancelled");
  });

  it("reads a fork's copy of a job as left running, not as an end", () => {
    const node = buildEvent(ended("detached", "sleep 60"));

    expect(labelOf(node)).toBe("Job sleep 60 left running");
    expect(node.className).not.toContain("boundary-failed");
  });

  it("takes the failed tone for a failure or a timeout only", () => {
    expect(buildEvent(ended("failed", "x")).className).toContain("boundary-failed");
    expect(labelOf(buildEvent(ended("timed_out", "x")))).toBe("Job x ended: timed out");
    expect(buildEvent(ended("timed_out", "x")).className).toContain("boundary-failed");
    expect(buildEvent(ended("cancelled", "x")).className).not.toContain("boundary-failed");
  });

  it("Show the job scrolls to the job's card and moves focus to its heading", () => {
    const messages = document.createElement("div");
    messages.id = "messages";
    const card = document.createElement("div");
    card.className = "tool-call";
    card.dataset["jobId"] = "7";
    const heading = document.createElement("div");
    heading.className = "tool-header";
    card.append(heading);
    const row = buildEvent(ended("completed", "sleep 60"));
    messages.append(card, row);
    document.body.append(messages);
    const scroll = vi.fn();
    card.scrollIntoView = scroll;

    row.querySelector<HTMLButtonElement>(".boundary-action")?.click();

    expect(scroll).toHaveBeenCalledOnce();
    expect(document.activeElement).toBe(heading);
    messages.remove();
  });

  it("drops Show the job when the card is not in the transcript, since it could change nothing", async () => {
    const messages = document.createElement("div");
    messages.id = "messages";
    const row = buildEvent(ended("completed", "sleep 60"));
    messages.append(row);
    document.body.append(messages);

    await Promise.resolve();

    expect(row.querySelector(".boundary-action")).toBeNull();
    messages.remove();
  });
});
