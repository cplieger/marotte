import { describe, expect, it, vi } from "vitest";
import type * as SettingsHighlight from "./settings-highlight.js";
import type { PermissionNeededPayload } from "./types.js";

vi.mock("./settings-highlight.js", async (importOriginal) => ({
  ...(await importOriginal<typeof SettingsHighlight>()),
  openSetting: vi.fn(),
}));

import { buildPermissionCard } from "./permission.js";

/** KAS's create_session ask, as the server forwards it: KAS's own title, and the task it would start. */
function createSessionAsk(over: Partial<PermissionNeededPayload>): PermissionNeededPayload {
  return {
    request_id: 1,
    title: "Create local session",
    kind: "other",
    options: [
      { option_id: "accept", name: "Allow", kind: "allow_once" },
      { option_id: "reject", name: "Deny", kind: "reject_once" },
    ],
    ...over,
  };
}

describe("a create-session ask's card", () => {
  it("a create-session ask shows the task and the requested agent, model and effort", () => {
    const task = "Run the tests\nthen report back";
    const card = buildPermissionCard(
      "c-1",
      createSessionAsk({
        create_session: {
          prompt: { text: task },
          agent: "reviewer",
          model: "model-b-5",
          effort: "high",
        },
      }),
      vi.fn(),
    );

    expect(card.querySelector(".approval-body > strong")?.textContent).toBe(
      "Start a new chat with this task",
    );
    expect(card.querySelector(".approval-input")?.textContent).toBe(task);
    expect(card.querySelector(".approval-requested")?.textContent).toBe(
      "With agent reviewer, model model-b-5, effort high",
    );
  });

  it("shows no requested line when the agent asked for nothing", () => {
    const card = buildPermissionCard(
      "c-1",
      createSessionAsk({ create_session: { prompt: { text: "Fix the lint" } } }),
      vi.fn(),
    );

    expect(card.querySelector(".approval-input")?.textContent).toBe("Fix the lint");
    expect(card.querySelector(".approval-requested")).toBeNull();
  });

  it("says why a task the connect snapshot dropped is not shown", () => {
    const card = buildPermissionCard(
      "c-1",
      createSessionAsk({ create_session: { prompt: { text: "", omitted_bytes: 900 } } }),
      vi.fn(),
    );

    expect(card.querySelector(".approval-hint")?.textContent).toBe(
      "This task is not shown because too many approvals are waiting. Deny it unless you can vouch for it.",
    );
  });
});
