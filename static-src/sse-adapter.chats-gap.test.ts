// The whole app, booted against the canned set, sent a `chat_deleted` frame whose `chats` version
// skips one past what the page holds: the frame applies, and the missed change is read back.
import { afterAll, describe, expect, it, vi } from "vitest";

import { bootCanned } from "./__test-helpers__/canned-app.js";
import factsText from "./perf/canned/facts.json?raw";

const CHATS = "GET /api/chats";

const lists = Object.values(
  import.meta.glob<string>("./perf/canned/answers/GET-api-chats.*.json", {
    query: "?raw",
    import: "default",
    eager: true,
  }),
);
const list = JSON.parse(lists[0] ?? "null") as {
  body: { chats: { id: string }[]; subject: { version: string; epoch: string } };
};
const tabbed = (JSON.parse(factsText) as { tabs: Record<string, string> }).tabs;
// No tab names it, so its removal closes nothing and navigates nowhere.
const deleted = list.body.chats.find((c) => !Object.hasOwn(tabbed, c.id))?.id ?? "";

const held = Number(list.body.subject.version);
const frameVersion = String(held + 2);
// The server moved again before the read answered.
const readVersion = String(held + 3);

afterAll(() => {
  vi.useRealTimers();
});

describe("a chats frame past the next version", () => {
  it("applies the delete, reads the list once, and holds the read's version", async () => {
    expect(lists, "the canned set records one chat list").toHaveLength(1);
    const app = await bootCanned("settings");
    const [store, versions] = await Promise.all([
      import("./store.js"),
      import("./subject-versions.js"),
    ]);
    expect(store.get(deleted), "the canned list holds the chat").toBeDefined();
    app.overrides.set(CHATS, () => ({
      body: {
        ...list.body,
        chats: list.body.chats.filter((c) => c.id !== deleted),
        subject: { ...list.body.subject, version: readVersion },
      },
    }));

    const from = app.counted.length;
    app.hub.send(
      {
        type: "chat_deleted",
        chat_id: "",
        payload: { id: deleted },
        subject: { kind: "chats", ref: "", version: frameVersion },
      },
      undefined,
    );
    await app.settle(false);

    expect(store.get(deleted), "the deleted chat's row").toBeUndefined();
    expect(app.counted.slice(from).filter((c) => c.route === CHATS)).toHaveLength(1);
    expect(versions.versionMap().snapshot().held).toContainEqual({
      kind: "chats",
      ref: "",
      version: readVersion,
    });
  }, 180_000);
});
