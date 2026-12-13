// Turning a posted MESSAGE into a push target, `subject ?? ""` included, through the real seam
// with a spy opener; the destination is push-route.test.ts's. An arrival on the focused page shows
// through the real notify.ts unless its own chat or run is the tab on screen.

import { vi, describe, it, expect, beforeEach, afterEach } from "vitest";
import type { Route } from "../route-path.js";
import { registerNotificationOpener } from "../notification-open.js";
import { join } from "@cplieger/keyenc";
import { chatTarget, runTarget, type PushTarget } from "../push-subject.js";
import type * as SSEAdapter from "../sse-adapter.js";
import type * as Tabs from "../tabs.js";
import type * as ApiClient from "../api-client.js";

/** The keepalive reports not yet answered: the body is measured before the send, so a report reaches fetch a task
 *  or more after it is made, and one left unanswered would land in the next test. */
const posts = vi.hoisted(() => [] as Promise<void>[]);

async function settled(): Promise<void> {
  await Promise.all(posts.splice(0));
}

vi.mock("../persist.js", () => ({
  patchSettings: async (): Promise<{ outcome: string }> => ({ outcome: "committed" }),
}));

vi.mock("../actions/notify.js", () => ({
  registerPush: { dispatch: async (): Promise<null> => null, cancel: vi.fn() },
  unsubscribePush: { dispatch: async (): Promise<null> => null },
}));

// The tab on screen, for the arrival's own on-screen test.
const tabsState = vi.hoisted(() => ({ active: "", ids: new Map<string, string>() }));
vi.mock("../tabs.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Tabs>()),
  getActiveTabId: (): string => tabsState.active,
  tabIdFor: (kind: string, ref = ""): string => tabsState.ids.get(`${kind}:${ref}`) ?? "",
}));

vi.mock("../sse-adapter.js", async (importOriginal) => ({
  ...(await importOriginal<typeof SSEAdapter>()),
  presentedTag: (): string => "tag-A",
}));

vi.mock("../api-client.js", async (importOriginal) => {
  const real = await importOriginal<typeof ApiClient>();
  return {
    ...real,
    apiPostKeepalive: (...a: Parameters<typeof real.apiPostKeepalive>): Promise<void> => {
      const p = real.apiPostKeepalive(...a);
      posts.push(p);
      return p;
    },
  };
});

const notify = await import("../notify.js");
const { initPushMessages, routePushMessage } = await import("./push-message.js");

const opened = vi.fn<(route: Route) => void>();
// Installed ONCE for the file: the listener it adds outlives every test, so a second
// install would fan one posted message out to two callbacks.
const onSubscriptionChanged = vi.fn();
initPushMessages(onSubscriptionChanged);

/** What the worker posts: a MessageEvent on the page's ServiceWorkerContainer. */
function postFromWorker(data: unknown): void {
  navigator.serviceWorker.dispatchEvent(new MessageEvent("message", { data }));
}

let shown: { title: string; body: string | undefined; tag: string | undefined }[] = [];

/** `target`'s tab is open and active on a visible page. */
function onScreen(target: PushTarget): void {
  const [kind, ref] =
    target.kind === "chat"
      ? ["chat", target.chatID]
      : target.kind === "run" || target.kind === "run_ask"
        ? ["run", target.workflowID]
        : ["", ""];
  tabsState.ids.set(`${kind}:${ref}`, `tab-${kind}-${ref}`);
  tabsState.active = `tab-${kind}-${ref}`;
  vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
}

function shadowNotification(): void {
  const fake = function fakeNotification(title: string, o?: NotificationOptions): void {
    shown.push({ title, body: o?.body, tag: o?.tag });
  } as unknown as {
    (title: string, o?: NotificationOptions): void;
    permission: string;
    prototype: { addEventListener: (t: string, f: () => void) => void };
  };
  fake.permission = "granted";
  fake.prototype = { addEventListener: vi.fn() };
  vi.stubGlobal("Notification", fake);
}

beforeEach(() => {
  vi.clearAllMocks();
  registerNotificationOpener(opened);
  shown = [];
  tabsState.active = "";
  tabsState.ids.clear();
  shadowNotification();
  notify.setNotificationsEnabled(true);
  for (const kind of ["agent_finished", "run_outcome", "pr_status"]) {
    notify.setKindEnabled(kind, true);
  }
  notify.setKindEnabled("bot_rule", false);
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("initPushMessages", () => {
  it("re-derives the presence tag on a rotated subscription, and neither routes nor notifies", () => {
    postFromWorker({
      type: "push",
      reason: "subscription_changed",
      chatId: "",
      subject: "",
      kind: "",
      title: "",
      body: "",
    });
    expect(onSubscriptionChanged).toHaveBeenCalledTimes(1);
    expect(opened).not.toHaveBeenCalled();
    expect(shown).toEqual([]);
  });

  it("notifies an arrived push about a background chat under that chat's tag", () => {
    onScreen(chatTarget("c2"));
    postFromWorker({
      type: "push",
      reason: "arrived",
      chatId: "c1",
      subject: "",
      kind: "permission",
      title: "Fix the parser",
      body: "Permission required · git push",
    });
    expect(shown).toEqual([
      { title: "Fix the parser", body: "Permission required · git push", tag: "marotte:c1" },
    ]);
    expect(onSubscriptionChanged).not.toHaveBeenCalled();
    expect(opened).not.toHaveBeenCalled();
  });

  it("notifies an arrived automatic Bot turn once its switch is on", () => {
    onScreen(chatTarget("c2"));
    notify.setKindEnabled("bot_rule", true);
    postFromWorker({
      type: "push",
      reason: "arrived",
      chatId: "c1",
      subject: "",
      kind: "bot_rule",
      title: "Triage bot",
      body: "Response complete · Rule: Weekly questions",
    });
    expect(shown).toEqual([
      {
        title: "Triage bot",
        body: "Response complete · Rule: Weekly questions",
        tag: "marotte:c1",
      },
    ]);
  });

  it("says nothing about an arrived push for the chat on screen", () => {
    onScreen(chatTarget("c1"));
    postFromWorker({
      type: "push",
      reason: "arrived",
      chatId: "c1",
      subject: "",
      kind: "permission",
      title: "Fix the parser",
      body: "Permission required · git push",
    });
    expect(shown).toEqual([]);
  });

  it("notifies an arrived run outcome while another tab is on screen", () => {
    onScreen(chatTarget("c1"));
    postFromWorker({
      type: "push",
      reason: "arrived",
      chatId: "",
      subject: "run:wf1",
      kind: "run_outcome",
      title: "deploy",
      body: "Workflow failed · step timed out",
    });
    expect(shown).toEqual([
      { title: "deploy", body: "Workflow failed · step timed out", tag: "marotte:run:wf1" },
    ]);
  });

  it("says nothing about an arrived run outcome while that run is on screen", () => {
    onScreen(runTarget("wf1"));
    postFromWorker({
      type: "push",
      reason: "arrived",
      chatId: "",
      subject: "run:wf1",
      kind: "run_outcome",
      title: "deploy",
      body: "Workflow completed",
    });
    expect(shown).toEqual([]);
  });

  it("drops an arrival whose kind the server does not send", () => {
    postFromWorker({
      type: "push",
      reason: "arrived",
      chatId: "c1",
      subject: "",
      kind: "exploded",
      title: "Fix the parser",
      body: "Response complete",
    });
    expect(shown).toEqual([]);
  });
});

describe("an arrival on a focused page", () => {
  const fetchSpy = vi.fn(
    async (_url: string, _init?: RequestInit): Promise<Response> =>
      new Response(null, { status: 204 }),
  );

  function reports(): unknown[] {
    return fetchSpy.mock.calls
      .filter(([url]) => url === "/api/events/notice")
      .map(
        ([, init]) => JSON.parse(new TextDecoder().decode(init?.body as ArrayBuffer)) as unknown,
      );
  }

  beforeEach(() => {
    fetchSpy.mockClear();
    vi.stubGlobal("fetch", fetchSpy);
  });

  afterEach(async () => {
    await settled();
    vi.unstubAllGlobals();
  });

  function arrive(id: string, chatID: string): void {
    postFromWorker({
      type: "push",
      reason: "arrived",
      id,
      chatId: chatID,
      subject: "",
      kind: "agent_finished",
      title: `title ${id}`,
      body: "Response complete",
    });
  }

  it("raises nothing and reports nothing for the chat on screen", async () => {
    onScreen(chatTarget("c1"));
    arrive("n-on", "c1");
    await new Promise((r) => setTimeout(r, 0));
    await settled();
    expect(shown).toEqual([]);
    expect(reports()).toEqual([]);
  });

  function askArrives(id: string, position: string): void {
    postFromWorker({
      type: "push",
      reason: "arrived",
      id,
      chatId: "",
      subject: `runask:${position}`,
      kind: "permission",
      title: `title ${id}`,
      body: "Input required",
    });
  }

  it("is silent for a step question only while its run's tab is on screen", () => {
    const wait = join("wf1", join("wf1", "review"), "sess-1");
    onScreen(chatTarget("c1"));
    askArrives("n-ask-1", wait);
    expect(shown.map((n) => n.title)).toEqual(["title n-ask-1"]);
    onScreen(runTarget("wf1"));
    askArrives("n-ask-2", wait);
    expect(shown.map((n) => n.title)).toEqual(["title n-ask-1"]);
  });

  it("shows on a hidden page whatever tab is active", () => {
    onScreen(chatTarget("c1"));
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    arrive("n-hidden", "c1");
    expect(shown.map((n) => n.title)).toEqual(["title n-hidden"]);
  });

  it("shows for a chat with no open tab", () => {
    arrive("n-gone", "gone");
    expect(shown.map((n) => n.title)).toEqual(["title n-gone"]);
  });

  it("raises nothing for a late arrival, whatever is on screen", async () => {
    onScreen(chatTarget("c2"));
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    postFromWorker({
      type: "push",
      reason: "arrived",
      id: "n-late",
      chatId: "c3",
      subject: "",
      kind: "agent_finished",
      title: "title n-late",
      body: "Response complete",
      late: true,
    });
    await new Promise((r) => setTimeout(r, 0));
    await settled();
    expect(shown).toEqual([]);
    expect(reports()).toEqual([]);
  });

  it("raises an arrival for another chat once and reports it shown", async () => {
    onScreen(chatTarget("c2"));
    arrive("n-off", "c3");
    expect(shown.map((n) => n.title)).toEqual(["title n-off"]);
    await vi.waitFor(() => {
      expect(reports()).toEqual([{ id: "n-off", outcome: "shown" }]);
    });
  });
});

describe("routePushMessage", () => {
  it("sends a PR subject to the PRs tab, focused on that pull request", () => {
    routePushMessage({
      type: "push",
      reason: "clicked",
      chatId: "",
      subject: "pr:github:github.com:cplieger/marotte#42",
      title: "cplieger/marotte #42",
      body: "Checks passed",
    });
    expect(opened).toHaveBeenCalledWith({
      kind: "git",
      tab: "prs",
      pr: "github:github.com:cplieger/marotte#42",
    });
  });

  it("sends a chat notification to its chat", () => {
    routePushMessage({
      type: "push",
      reason: "clicked",
      chatId: "c1",
      title: "Marotte",
      body: "Reviewing the poller",
    });
    expect(opened).toHaveBeenCalledWith({ kind: "chat", id: "c1" });
  });

  it("sends a workspace-global notification to the default chat", () => {
    routePushMessage({
      type: "push",
      reason: "clicked",
      chatId: "",
      title: "Marotte",
      body: "something happened",
    });
    expect(opened).toHaveBeenCalledWith({ kind: "chat", id: "" });
  });

  it("prefers the subject over an accidental chat id", () => {
    // Exactly one subject field is set on the wire, so this is a defensive
    // ordering rather than a live case — and the PR branch is the right winner: a
    // PR notification has no chat to open.
    routePushMessage({
      type: "push",
      reason: "clicked",
      chatId: "c1",
      subject: "pr:github:github.com:a/b#1",
      title: "Marotte",
      body: "checks failed",
    });
    expect(opened).toHaveBeenCalledWith({
      kind: "git",
      tab: "prs",
      pr: "github:github.com:a/b#1",
    });
  });
});
