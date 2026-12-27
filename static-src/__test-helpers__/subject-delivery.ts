// subject-delivery: every generated subject kind's golden frame (internal/agent/testdata/
// subject-delivery.golden.json, written by Go's emit) reaches a page whose registered holder of
// that kind is shown, on a topic the page's computed scope holds, and changes the holder's DOM.
// One file per scenario, since the canned app boots once per file (app.js is imported once).
import { afterAll, expect, it, vi } from "vitest";

import goldenText from "../../internal/agent/testdata/subject-delivery.golden.json?raw";
import { bootCanned, type CannedApp, type CannedOverride } from "./canned-app.js";
import { heldVersion } from "../subject-versions.js";
import { heldShown } from "../subjects/hold.js";
import { subjectEntry } from "../subjects/table.js";
import type { SubjectStamp } from "../wire/types.gen.js";
import { topicOf } from "../wire/topics.gen.js";
import type { SubjectKind } from "../wire/types.gen.js";
import { $ } from "../dom.js";

export interface GoldenCase {
  readonly kind: SubjectKind;
  readonly ref: string;
  /** The ref the topic is spelled from and the hold is keyed by: a live turn's chat, else `ref`. */
  readonly topic_ref: string;
  readonly type: string;
  readonly topic: string;
  readonly scope: string;
  readonly data: Record<string, unknown> | null;
}

/** Where a kind's holder is drawn shown: the scenario that shows it and the element it paints. */
export interface Holder {
  readonly scenario: string;
  readonly root: string;
  /** Puts the page in the state the change moves, before the paint is taken. */
  readonly prepare?: (app: CannedApp) => Promise<void>;
  /** A kind with no frame (`catalog`): the change its digest verdict reads. */
  readonly change?: (app: CannedApp) => Promise<void>;
}

const answerFiles = import.meta.glob<string>("../perf/canned/answers/*.json", {
  query: "?raw",
  import: "default",
  eager: true,
});
const frameFiles = import.meta.glob<string>("../perf/canned/frames/*.json", {
  query: "?raw",
  import: "default",
  eager: true,
});

function cannedBody(route: string): Record<string, unknown> {
  for (const text of Object.values(answerFiles)) {
    const a = JSON.parse(text) as { route: string; body: Record<string, unknown> };
    if (a.route === route) {
      return a.body;
    }
  }
  throw new Error(`the canned set answers no ${route}`);
}

export const HOLDERS: Readonly<Record<SubjectKind, Holder>> = {
  chats: { scenario: "chat-long", root: "#tab-list" },
  chat: { scenario: "chat-long", root: "#prompt-box", prepare: typeDraft },
  live_turn: { scenario: "chat-stream", root: "#messages", prepare: openStreamTurn },
  run_turn: { scenario: "run-page", root: "#run-view" },
  pending: { scenario: "chat-long", root: "#decision-dock" },
  runs: { scenario: "run-dock", root: "#run-bar" },
  tabs: { scenario: "tabs", root: "#tab-list" },
  catalog: {
    scenario: "chat-long",
    root: "#model-switch-list",
    prepare: openModelCard,
    change: readMovedCatalog,
  },
  status: { scenario: "chat-long", root: "#tab-list" },
  forge_inventory: { scenario: "git-prs", root: "#git-view" },
  mcp_status: { scenario: "settings-tools", root: "#settings-view" },
  mcp_identity_provider: { scenario: "settings-tools", root: "#settings-view" },
};

/** Answers a scenario boots with beyond the canned set: the canned workspace configures no
 *  organization sign-in, whose card draws nothing a status frame can move. */
const BOOT_OVERRIDES: Readonly<Record<string, () => Map<string, CannedOverride>>> = {
  "settings-tools": () =>
    new Map([
      [
        "GET /api/mcp/identity-provider",
        () => ({
          body: {
            ...cannedBody("GET /api/mcp/identity-provider"),
            config: { issuer: "https://idp.example.invalid", client_id: "marotte" },
            status: { known: true },
          },
        }),
      ],
    ]),
};

export const GOLDEN = JSON.parse(goldenText) as GoldenCase[];

/** The words the chat case's resend takes (its golden frame's `taken`). */
function typeDraft(): Promise<void> {
  $.promptInput.value = "draft";
  $.promptInput.dispatchEvent(new Event("input", { bubbles: true }));
  return Promise.resolve();
}

/** The stream chat's recorded live window opens the turn the live_turn case appends to. */
async function openStreamTurn(app: CannedApp): Promise<void> {
  const text = frameFiles["../perf/canned/frames/stream.prompt-shown.chat-stream-live.json"];
  if (text === undefined) {
    throw new Error("the canned set has no chat-stream live window");
  }
  const [first] = (JSON.parse(text) as { frames: { envelope: unknown; id: string }[] }).frames;
  if (first === undefined) {
    throw new Error("the chat-stream live window has no frame");
  }
  app.hub.send(first.envelope, first.id);
  await app.settle(false);
}

async function openModelCard(app: CannedApp): Promise<void> {
  $.switchModelBtn.click();
  await app.settle(false);
}

/** The catalog rides no frame: a digest naming it moved runs its table read, which answers a
 *  model the page did not list. */
async function readMovedCatalog(app: CannedApp): Promise<void> {
  const body = cannedBody("GET /api/config-template");
  const stamp = { ...(body["subject"] as SubjectStamp), version: "3" };
  app.overrides.set("GET /api/config-template", () => ({
    body: {
      ...body,
      subject: stamp,
      models: [
        ...(body["models"] as unknown[]),
        { id: "model-b", name: "Model B", rate_multiplier: 1 },
      ],
    },
  }));
  const from = app.counted.length;
  const read = subjectEntry("catalog")?.read(stamp);
  expect(read, "the subject table has a catalog entry").toBeDefined();
  await app.settle(false);
  await read;
  expect(
    app.counted.slice(from).map((r) => r.route),
    "the catalog's digest read",
  ).toContain("GET /api/config-template");
}

/** The root's markup with its controls' values, which a property write leaves out of the markup. */
function paintOf(selector: string): string {
  const root = document.querySelector(selector);
  if (root === null) {
    return "";
  }
  const values = [
    ...root.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>("input, textarea"),
  ].map((c) => c.value);
  return root.outerHTML + JSON.stringify(values);
}

/** The golden frame stamped one past the version the page holds, so the applier takes it as the
 *  next change rather than one it already applied. */
function nextVersion(c: GoldenCase): Record<string, unknown> {
  const data = c.data ?? {};
  const stamp = data["subject"] as { kind: string; ref: string; version: string } | undefined;
  if (stamp === undefined) {
    return data;
  }
  const held = Number(heldVersion(c.kind, c.ref) ?? "0");
  return { ...data, subject: { ...stamp, version: String(held + 1) } };
}

/** The golden cases whose holder `scenario` draws, run in golden order on one boot. */
export function deliveryCases(scenario: string): void {
  const cases = GOLDEN.filter((c) => HOLDERS[c.kind].scenario === scenario);
  let booted: Promise<CannedApp> | undefined;
  afterAll(() => {
    vi.useRealTimers();
  });
  it("names a golden case", () => {
    expect(cases.length, `no golden case is held in ${scenario}`).toBeGreaterThan(0);
  });
  it.each(cases.map((c) => [c.kind, c] as const))(
    "%s reaches its shown holder and repaints it",
    { timeout: 180_000 },
    async (_kind, c) => {
      const holder = HOLDERS[c.kind];
      expect(topicOf(c.kind, c.topic_ref), "the page computes the topic Go's TopicOf names").toBe(
        c.scope,
      );
      booted ??= bootCanned(scenario, BOOT_OVERRIDES[scenario]?.());
      const app = await booted;
      app.restub();
      expect(
        document.querySelector(holder.root),
        `${scenario} draws ${holder.root}`,
      ).not.toBeNull();
      await holder.prepare?.(app);
      const before = paintOf(holder.root);
      if (c.data === null) {
        if (holder.change === undefined) {
          throw new Error(
            `${c.kind} has no frame, so its holder names the change its digest reads`,
          );
        }
        expect(heldShown(c.kind, c.ref), `the page holds ${c.kind}:${c.ref} shown`).toBe(true);
        await holder.change(app);
      } else {
        expect(
          heldShown(c.kind, c.topic_ref),
          `the page holds ${c.kind}:${c.topic_ref} shown`,
        ).toBe(true);
        const scope = app.hub.held();
        expect(
          c.topic === "" || scope === null || scope.includes(c.topic),
          `topic ${c.topic} is a broadcast or in the page's scope ${JSON.stringify(scope)}`,
        ).toBe(true);
        app.hub.send(nextVersion(c), undefined);
        await app.settle(false);
      }
      expect(paintOf(holder.root), `${c.kind}'s holder repainted`).not.toBe(before);
    },
  );
}
