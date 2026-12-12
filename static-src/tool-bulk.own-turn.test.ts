// The whole app, booted against the canned set at the long chat: a truncated tool card's expand and
// a permission prompt on a previewed input each read the call whole under its own turn.
import { afterAll, describe, expect, it, vi } from "vitest";

import { bootCanned, clickRow, type CannedApp } from "./__test-helpers__/canned-app.js";
import factsText from "./perf/canned/facts.json?raw";

const PAGE = "GET /api/chats/{chat}";
const BULK = "GET /api/chats/{chat}/turns/{id}/tools/{id}";

interface WireEntry {
  readonly id: string;
  readonly turn: string;
  readonly kind: string;
  readonly payload: Readonly<Record<string, unknown>>;
}

interface PageAnswer {
  readonly url: string;
  readonly body: { readonly entries: readonly WireEntry[] };
}

const long = (JSON.parse(factsText) as { long_chat: string }).long_chat;
const page = Object.values(
  import.meta.glob<string>("./perf/canned/answers/GET-api-chats-chat.*.json", {
    query: "?raw",
    import: "default",
    eager: true,
  }),
)
  .map((text) => JSON.parse(text) as PageAnswer)
  .find((a) => a.url === `/api/chats/${long}`);
const entries = page?.body.entries ?? [];
const newest = entries.at(-1)?.turn ?? "";
const results = new Set(entries.filter((e) => e.kind === "tool_result").map((e) => e.id));
const calls = entries.filter((e) => e.kind === "tool_call" && e.turn === newest);
/** A settled command the page previews, so its card fetches the whole output on first open. */
const expanded = calls.findLast(
  (c) => c.payload["kind"] === "execute" && results.has(`${c.id}:result`),
);
/** An edit the page previews with no result to revise its input, so its input is the preview. */
const asked = calls.findLast((c) => c.payload["kind"] === "edit" && !results.has(`${c.id}:result`));
const previewed = new Set([expanded?.id, asked?.id]);

/** The long chat's canned page with both calls, and the expanded call's result, marked previewed. */
function previewedPage(): { body: unknown } {
  return {
    body: {
      ...page?.body,
      entries: entries.map((e) =>
        e.turn === newest && previewed.has(e.id.replace(/:result$/, ""))
          ? { ...e, payload: { ...e.payload, has_full: true } }
          : e,
      ),
    },
  };
}

function readsSince(app: CannedApp, from: number): string[] {
  return app.counted.slice(from).map((c) => c.route);
}

afterAll(() => {
  vi.useRealTimers();
});

describe("a previewed tool call read whole", () => {
  it("names the call's turn for a card's expand and for a permission prompt", async () => {
    expect(expanded, "the long chat's newest turn holds a settled command").toBeDefined();
    expect(asked, "the long chat's newest turn holds an edit with no result").toBeDefined();
    const bulkPaths: string[] = [];
    const overrides = new Map([
      [
        PAGE,
        (req: { url: string }) => (req.url.endsWith(`/api/chats/${long}`) ? previewedPage() : null),
      ],
      [
        BULK,
        (req: { url: string }) => {
          bulkPaths.push(new URL(req.url, location.origin).pathname);
          return { body: { id: "", output: "the whole output", input: { path: "a.md" } } };
        },
      ],
    ]);
    const app = await bootCanned("chat-long", overrides);

    let from = app.counted.length;
    clickRow(`.tool-call[data-tool-id="${expanded?.id ?? ""}"] .tool-disclosure`);
    await app.settle(false);
    expect(readsSince(app, from), "the card's expand").toEqual([BULK]);
    expect(bulkPaths.at(-1), "the card's expand").toBe(
      `/api/chats/${long}/turns/${expanded?.turn ?? ""}/tools/${expanded?.id ?? ""}`,
    );

    from = app.counted.length;
    app.hub.send(
      {
        type: "permission_needed",
        chat_id: long,
        payload: {
          request_id: 1,
          title: "Edit File",
          kind: "edit",
          tool_call_id: asked?.id ?? "",
          options: [{ option_id: "a", name: "Allow", kind: "allow_once" }],
        },
      },
      undefined,
    );
    await app.settle(false);
    expect(readsSince(app, from), "the permission prompt").toEqual([BULK]);
    expect(bulkPaths.at(-1), "the permission prompt").toBe(
      `/api/chats/${long}/turns/${asked?.turn ?? ""}/tools/${asked?.id ?? ""}`,
    );
  }, 180_000);
});
