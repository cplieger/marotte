// Tests for the run tab: its control row, its structure, its outputs and its empty-step notes.

import {
  vi,
  describe,
  it,
  expect,
  beforeEach,
  afterEach,
  beforeAll,
  afterAll,
  onTestFinished,
} from "vitest";
import { page } from "vitest/browser";
import type * as RunStore from "./run-store.js";
import { loadCSS, mountAppCSS, ruleBody } from "./__test-helpers__/css-rules.js";

/** The run store's own module type, so the partial mock below keeps every export it does not
 *  override. Spelled as a namespace type import rather than an inline `import()` annotation,
 *  which the lint forbids; `docs.test.ts` is the precedent. */
type RunStoreModule = typeof RunStore;

interface RunInspectReply {
  workflowId: string;
  state?: {
    workflowId: string;
    status?: string;
    root?: unknown;
    inputs?: Record<string, string>;
    /** KAS's own answer to "was this launched by an agent": an ACP session id, empty for a
     *  manual and a scheduled launch alike. */
    parentSessionId?: string;
    pauseReason?: string;
    pauseDetail?: { class?: string; code?: string };
  };
  nodePlan?: unknown;
  step_ends?: Record<string, { outcome: string; failure_kind?: string; failure_reason?: string }>;
  step_starts?: Record<
    string,
    { started_at: string; ended: boolean; turn?: string; tail?: string }
  >;
}

/** What a door decided, which is all a door decides now: `owns` (does the × stop the run) and
 *  `parent` (which chat it nests under). Both are SUBJECT fields, so they travel to every device
 *  rather than living in a local spec. */
interface OpenedTab {
  id: string;
  opts?: { parent?: string; owns?: boolean; activate?: boolean } | undefined;
}

interface ControlsReply {
  verbs: string[];
  refused?: Record<string, string>;
  pause_node_id?: string;
}

// Hoisted with the vi.mock factories below, which run before ordinary top-level initialisers and
// would otherwise read these in their TDZ.
const m = vi.hoisted(() => ({
  reply: { current: undefined as unknown },
  controls: { current: undefined as unknown },
  opened: [] as {
    id: string;
    opts?: { parent?: string; owns?: boolean; activate?: boolean } | undefined;
  }[],
  dispatched: [] as string[],
  /** The launching chat a run tab's `TabSubject.Parent` resolves to. The post-reload answer for
   *  a chat-parented run whose lease has been released, and the only client-side one. */
  parentChat: { current: "" },
  /** The run store's own record of the launching chat — the LIVE answer, fed by SSE frames and
   *  by `GET /api/runs/live`, and the first of the two sources. */
  runChat: { current: "" },
  /** What `openTab` was asked for. The affordance's whole observable. */
  tabbed: [] as { kind: string; ref?: string }[],
  /** The node paths the chat-step stream was handed a slice for, and the hosts it was given.
   *  Together they are the no-orphan-host rule's observable. */
  projected: [] as string[],
  hosted: [] as HTMLElement[],
  /** The LAST paint per node path: how many turns were painted for it and each turn's `live`
   *  flag (its own `turn_close` absence). Per path rather than a flat list, because the module's
   *  one view effect legitimately paints the PREVIOUS case's plan on its first pass of the next
   *  one, and a cumulative list would carry that. */
  paint: new Map<string, { turns: number; live: boolean[]; closes: (string | undefined)[] }>(),
  /** `<kind>:<ref>` for every open tab, as `hasTab` sees it. */
  tabsOpen: new Set<string>(),
  /** The step read's VERDICT per node path, which is all a read carries now: its entries are
   *  adopted into the run store, so there is no second copy of the content for this suite to
   *  hold. A `ready` verdict with no turn in the log is a real state and is exactly the case one
   *  note arm exists for. */
  reads: new Map<string, { state: string }>(),
  /** Every path a read was ARMED for, in order. `armStepRead`'s gates are all about what must
   *  NOT reach here, so the observable is this list staying empty. */
  requested: [] as string[],
  /** Every path a settled-looking turn was RE-READ for. The second arm: a turn with no
   *  `turn_close` is a client that missed the close, and re-reading is the repair. */
  reread: [] as string[],
  cleared: { count: 0 },
  /** The run tabs `openRunRefs` answers with; `close` drops one and bumps the tracked read, as a
   *  closed tab's `removed_ids` does. */
  runTabs: { refs: [] as string[], close: (_ref: string): void => undefined },
}));

// `mockReset: true` wipes every implementation between tests, so these are ARMED in beforeEach
// rather than only here. Each test now genuinely fetches.
vi.mock("./api-client.js", () => ({
  apiBlobOrError: vi.fn(),
  // Present-but-inert so real-ESM linking succeeds: other modules in this graph read it.
  apiGet: vi.fn(),
  apiGetTyped: vi.fn(),
  // The run READ goes through the OrError variant, because the store spends a failed read's STATUS:
  // a 404 is the server's settled answer about the run and skips its retry ladder, where a 0 (no
  // request) keeps it.
  apiGetOrError: vi.fn(),
}));

// `refreshRun` reaches the launching chat's window through a lazy import, so the graph resolves at
// runtime and stops here.
vi.mock("./chat.js", () => ({ refreshChatView: vi.fn() }));

vi.mock("./tabs.js", async () => {
  const { signal } = await import("@cplieger/reactive");
  const runTabsVersion = signal(0);
  m.runTabs.close = (ref) => {
    m.runTabs.refs = m.runTabs.refs.filter((r) => r !== ref);
    runTabsVersion.value = runTabsVersion.peek() + 1;
  };
  return {
    // Complete and inert first: the run composer's steer stack reaches the chat notice path too.
    ...(await import("./__test-helpers__/tabs-mock.js")).tabsMock(),
    // The spec is the FACTORY's now, so there is no onShow and no onClose to capture: what a door
    // decides is `owns` (does the × stop the run) and `parent` (which chat it nests under), both
    // subject fields.
    openRunTab: vi.fn(
      (
        id: string,
        _name: string,
        opts?: { parent?: string; owns?: boolean; activate?: boolean },
      ) => {
        m.opened.push({ id, opts });
        return Promise.resolve();
      },
    ),
    // Both reached through run-dots.js, which run-view imports to seed a parentless run's tab dot
    // from the fetch. "" keeps the seed inert here: this suite opens no real tabs, so there is no dot
    // to paint.
    tabIdFor: vi.fn(() => ""),
    tabSetVersion: vi.fn(() => 0),
    // Tracked like the real read, so closing a tab re-runs the effects that read it.
    openRunRefs: () => {
      void runTabsVersion.value;
      return [...m.runTabs.refs];
    },
    // A run's tab row is renamed once its state arrives (run-dots.ts). Inert here; a Browser-Mode
    // mock is linked as real ESM, so a name any module in the graph reaches has to exist on it.
    renameTab: vi.fn(),
    setTabStatus: vi.fn(),
    // The names this graph pulls in through the run CARD, whose markdown bubble reaches the linkifier
    // and through it the editor openers. All inert: no case here closes a tab, reads which tab is on
    // screen, or opens a file.
    closeTab: vi.fn(),
    getActiveTabId: vi.fn(() => ""),
    openEditorView: vi.fn(),
    setTabDirty: vi.fn(),
    openGitView: vi.fn(),
    // The cases below drive it directly, because the alternative is a whole tab projection for one
    // string.
    parentChatRef: vi.fn(() => m.parentChat.current),
    // `hasTab` answers off a set the cases drive; `openTab` records so the link's dispatch is
    // observable.
    hasTab: vi.fn((kind: string, ref: string) => m.tabsOpen.has(`${kind}:${ref}`)),
    openTab: vi.fn((args: { kind: string; ref?: string }) => {
      m.tabbed.push({ kind: args.kind, ...(args.ref === undefined ? {} : { ref: args.ref }) });
      return Promise.resolve("opened");
    }),
  };
});

// `run-store.js` is REAL except for its LAUNCHING-CHAT MEMORY, and that carve-out is not
// convenience.
vi.mock("./run-store.js", async (importOriginal) => {
  const actual = await importOriginal<RunStoreModule>();
  return {
    ...actual,
    // Spied so the split can be pinned by CALL rather than by request count, and delegating so
    // every case above keeps the real store's behaviour.
    invalidateRun: vi.fn(actual.invalidateRun),
    runChatID: vi.fn(() => m.runChat.current),
    noteRunChat: vi.fn((_workflowID: string, chatID: string) => {
      if (chatID !== "") {
        m.runChat.current = chatID;
      }
    }),
  };
});

vi.mock("./decision-dock.js", () => ({
  mountRunDecisionDock: vi.fn(),
  rerenderDocks: vi.fn(),
  // Reached through run-dots.js, which run-view imports to seed a parentless run's tab dot from the
  // fetch.
  hasPendingDecision: vi.fn(() => false),
  // The card's second input beside `inspect`: which step is blocked on a person, which no node
  // status can say. None is, in every case here.
  runPendingAsks: vi.fn(() => ({ count: 0, asked: [], label: "" })),
}));

vi.mock("./actions/runs.js", () => {
  const stub = (verb: string) => ({
    // `name` is read by the pending binding on each button, so the stub carries the real action
    // name rather than only a dispatch.
    name: `runs.${verb}`,
    dispatch: vi.fn((arg: unknown) => {
      m.dispatched.push(`${verb}:${typeof arg === "string" ? arg : JSON.stringify(arg)}`);
      return Promise.resolve();
    }),
  });
  return {
    cancelRun: stub("cancel"),
    pauseRun: stub("pause"),
    resumeRun: stub("resume"),
    retryRun: stub("retry"),
    extendRunRepeat: stub("extend"),
    finishRunRepeat: stub("finish_loop"),
    endRunStep: stub("end_step"),
    // Linked by the run composer and the step's pending-message stack.
    messageRunStep: stub("message"),
    removeRunStepSteer: stub("steer_remove"),
    clearRunStepSteers: stub("steer_clear"),
  };
});

// `run-chat-steps.js` is MOCKED, and for two reasons. Unmocked, the lazy import links the real
// `messages-blocks.ts` graph — the editor openers, the navigator and through them `chat.ts`, the
// whole transcript stack — in a suite that mounts only `#run-body` and `#run-dock`.
vi.mock("./run-chat-steps.js", () => ({
  createRunStepStream: vi.fn((hostFor: (path: string) => HTMLElement) => ({
    // A LIST of paints per path, not one: a healed step re-opens the same node path as a NEW turn,
    // so a run's log carries one closed turn per attempt and the pane renders every one of them.
    apply: (
      paints: ReadonlyMap<
        string,
        readonly { turn: { id: string; body: Entry[] }; live: boolean }[]
      >,
    ) => {
      for (const [path, list] of paints) {
        m.projected.push(path);
        m.paint.set(path, {
          turns: list.length,
          live: list.map((p) => p.live),
          // Each painted turn's close as `outcome/failure_kind`, the grade the pane is handed, with
          // `/declined` when it still carries a refusal.
          closes: list.map((p) => {
            const close = p.turn.body.find((e) => e.kind === "turn_close")?.payload as
              { outcome: string; failure_kind?: string; refusal?: unknown } | undefined;
            return close === undefined
              ? undefined
              : `${close.outcome}/${close.failure_kind ?? ""}${close.refusal === undefined ? "" : "/declined"}`;
          }),
        });
        const host = hostFor(path);
        m.hosted.push(host);
        const marker = document.createElement("p");
        marker.className = "step-marker";
        // `turns:bodyEntries` — the number of TURNS painted for this path and the entries under
        // them. A healed step is several turns at one path, so both halves are worth reading.
        marker.textContent = `${path}:${String(list.length)}:${String(
          list.reduce((n, p) => n + p.turn.body.length, 0),
        )}`;
        // Each text entry as a line block, so a long transcript makes a long page.
        const texts = list.flatMap((p) =>
          p.turn.body
            .filter((e) => e.kind === "text")
            .map((e) => {
              const line = document.createElement("pre");
              line.className = "step-text";
              line.textContent = (e.payload as { text: string }).text;
              return line;
            }),
        );
        host.replaceChildren(marker, ...texts);
      }
    },
    dispose: vi.fn(),
  })),
}));

// `run-step-transcript.js` is MOCKED for the same division of labour as the stream above: what
// run-view owns is WHEN a read is armed and WHICH sentence each verdict produces, and
// `run-step-transcript.test.ts` owns the module's own rules (the URL, the no-refetch gate, the
// failure grading, the projection).
vi.mock("./run-step-transcript.js", async () => {
  const { signal } = await import("@cplieger/reactive");
  return {
    stepTranscriptVersion: signal(0),
    stepRead: vi.fn((_workflowID: string, nodePath: string) => m.reads.get(nodePath)),
    requestStepTranscript: vi.fn((_workflowID: string, nodePath: string) => {
      m.requested.push(nodePath);
    }),
    rereadStepTranscript: vi.fn((_workflowID: string, nodePath: string) => {
      m.reread.push(nodePath);
    }),
    clearStepTranscripts: vi.fn(() => {
      m.cleared.count += 1;
    }),
  };
});

// `showRun` is what the tab FACTORY calls as the run tab's activation hook (registered by the
// composition root), so it is the seam this suite paints through; a door carries no `onShow` of
// its own.
import { openRunTab } from "./tabs.js";
import { runPendingAsks } from "./decision-dock.js";
import { openRunView, refreshRun, showRun } from "./run-view.js";
import { apiGetOrError, apiGetTyped } from "./api-client.js";
// The MOCK's signal, which is the one the view effect subscribes to. Imported so a case can drive
// the "a read resolved" half of `fetchStep`'s `finally` directly.
import { stepTranscriptVersion } from "./run-step-transcript.js";
// The REAL invalidation (the run-store mock overrides only its launching-chat memory), so a case
// can drive a second fetch of the SAME run: that is how a step settling under the reader's cursor
// reaches the page in production.
import {
  appendRunEntry,
  forgetRun,
  invalidateRun,
  openRunTurn,
  registerRunStateDemand,
  rereadHeldRuns,
} from "./run-store.js";
// The REAL router: a zero-import leaf, so no mock, and taking the node from the PARSER rather than
// a literal is what makes the fragment case below cover the
import { parseRoute } from "./route-path.js";
import { openDockPanel, openRunDockPanel, settledOpen } from "./__test-helpers__/exec-dock.js";
import type { Entry } from "./types.js";

/** Kept as a helper rather than inlined per case so a case reads as "this run offers these
 *  verbs" — but it is a FIXTURE of the server's answer, not a reimplementation of its table: the
 *  table itself is pinned in Go, over all three of its inputs. */
const CONTROLS_FOR: Record<string, ControlsReply> = {
  running: { verbs: ["pause", "cancel"] },
  paused: { verbs: ["resume", "cancel"] },
  completed: { verbs: [] },
  failed: { verbs: ["retry"] },
  aborted: { verbs: ["retry"] },
};

async function paint(
  door: (id: string, name: string) => Promise<void> | void,
  status: string,
  opts: {
    controls?: ControlsReply;
    /** A run read that carries no verbs, which draws none. */
    noControls?: boolean;
    /** Defaults to `wf_1`, which `beforeEach` forgets. */
    id?: string;
    /** Whether the run was launched MANUALLY. */
    parentless?: boolean;
    root?: unknown;
    inputs?: Record<string, string>;
    nodePlan?: unknown;
    /** The RUN's own answer to "was this launched by an agent". Defaults from `parentless`. */
    parentSessionId?: string;
    /** More of the run's state, as `inspect` carries it (a pause reason). */
    state?: { pauseReason?: string; pauseDetail?: { class?: string; code?: string } };
    /** The run read's `step_ends`, the server's grade of each step under KAS's record. */
    stepEnds?: RunInspectReply["step_ends"];
    /** The run read's `step_starts`, each in-flight step's turn and printed line among them. */
    stepStarts?: RunInspectReply["step_starts"];
  } = {},
): Promise<{ labels: string[]; refusals: string[]; tab: OpenedTab; body: HTMLElement }> {
  const id = opts.id ?? "wf_1";
  const parentless = opts.parentless ?? true;
  const parentSessionId = opts.parentSessionId ?? (parentless ? "" : "acp-sess-1");
  const reply: RunInspectReply = {
    workflowId: id,
    state: {
      workflowId: id,
      status,
      ...(opts.root === undefined ? {} : { root: opts.root }),
      ...(opts.inputs === undefined ? {} : { inputs: opts.inputs }),
      ...(parentSessionId === "" ? {} : { parentSessionId }),
      ...opts.state,
    },
    // Beside `state`, not inside it: the plan is its own member of KAS's inspect reply and the
    // store keeps the two apart for that reason.
    ...(opts.nodePlan === undefined ? {} : { nodePlan: opts.nodePlan }),
    ...(opts.stepEnds === undefined ? {} : { step_ends: opts.stepEnds }),
    ...(opts.stepStarts === undefined ? {} : { step_starts: opts.stepStarts }),
  };
  m.reply.current = reply;
  m.controls.current =
    opts.noControls === true ? undefined : (opts.controls ?? CONTROLS_FOR[status] ?? { verbs: [] });

  // The run view as `static/index.html` lays it out: the scrolling body, then the bottom bar's
  // run dock and decision dock. `body` is the whole view, so a case reads either half.
  document.body.replaceChildren();
  const body = document.createElement("div");
  const runBody = document.createElement("div");
  runBody.id = "run-body";
  const execDock = document.createElement("div");
  execDock.id = "run-exec-dock";
  execDock.className = "ev-dock-host";
  const dock = document.createElement("div");
  dock.id = "run-dock";
  body.append(runBody, execDock, dock);
  document.body.append(body);

  const opening = door(id, "nightly");
  const tab = m.opened.at(-1);
  if (tab === undefined) {
    throw new Error("the opener did not open a tab");
  }
  // The activation hook, driven the way the composition root wires it.
  showRun(tab.id);
  // The pair `activateTabQuietly` runs: the activation points the view, the refresh fetches.
  // `showRun` issues nothing of its own.
  refreshRun(tab.id);
  // Drain enough microtasks for the run read's promise chain without reaching for fake timers.
  for (let i = 0; i < 12; i++) {
    await Promise.resolve();
  }

  const labels = [...execDock.querySelectorAll<HTMLButtonElement>(".run-controls button")].map(
    (b) => b.getAttribute("aria-label") ?? "",
  );
  const refusals = [...execDock.querySelectorAll(".ev-dock-note")].map((n) =>
    (n.textContent ?? "").trim(),
  );
  await opening;
  return { labels, refusals, tab, body };
}

/** One step turn in a RUN's own log, written the way the run-scoped entry events write it: a
 *  `turn_open` carrying the step's `node_path` (the only join available, since `TurnState`
 *  carries no path of its own), one `text` entry, and a `turn_close` unless the turn is still
 *  open. */
function logStep(
  workflowID: string,
  nodePath: string,
  text: string,
  opts: { live?: boolean; attempt?: number; close?: unknown } = {},
): void {
  const turn = `t-${workflowID}-${nodePath}-${String(opts.attempt ?? 1)}`;
  const entry = (seq: number, kind: Entry["kind"], payload: unknown): Entry => ({
    id: `${turn}-${String(seq)}`,
    turn,
    lane: "",
    kind,
    payload,
    seq,
    ts: 0,
  });
  openRunTurn(
    workflowID,
    entry(0, "turn_open", { source: "workflow_step", node_path: nodePath, n: 1 }),
  );
  appendRunEntry(workflowID, entry(1, "text", { text }));
  if (opts.live !== true) {
    appendRunEntry(workflowID, entry(2, "turn_close", opts.close ?? { outcome: "completed" }));
  }
}

/** A callback is delivered after layout and before paint, so ONE frame is the settle; the second is
 *  margin for the cold-cache full-suite run, not a second mechanism (measured: every clamp case here
 *  passes at one frame). */
async function settleClamp(): Promise<void> {
  for (let i = 0; i < 2; i++) {
    await new Promise<void>((resolve) => {
      requestAnimationFrame(() => {
        resolve();
      });
    });
  }
}

// The shipped stylesheet, because the instructions clamp DECIDES on a measurement: with no
// `-webkit-line-clamp` in force nothing is ever clipped, so every clamp case would report "fits"
// and pass for the wrong reason.
let styleEl: HTMLStyleElement;

beforeAll(() => {
  styleEl = mountAppCSS();
});

afterAll(() => {
  styleEl?.remove();
});

beforeEach(() => {
  m.opened.length = 0;
  m.dispatched.length = 0;
  m.tabbed.length = 0;
  m.projected.length = 0;
  m.hosted.length = 0;
  m.paint.clear();
  m.parentChat.current = "";
  m.runChat.current = "";
  m.tabsOpen.clear();
  m.reads.clear();
  m.requested.length = 0;
  m.reread.length = 0;
  m.cleared.count = 0;
  m.runTabs.refs = [];
  // The chat STORE is not part of this suite's state: a step's entries are the RUN's, in
  // `runs/<workflowId>/entries.jsonl`, so nothing here writes a chat window and there is none to
  // clear.
  m.controls.current = undefined;
  // The run read, carrying the run's verbs as the server splices them beside the state; the store
  // decodes them with the generated decoder.
  vi.mocked(apiGetOrError).mockImplementation(() =>
    Promise.resolve(
      m.reply.current === undefined
        ? { ok: false, status: 0, data: null, error: "" }
        : {
            ok: true,
            status: 200,
            data: {
              ...(m.reply.current as object),
              ...(m.controls.current === undefined ? {} : { controls: m.controls.current }),
            },
            error: "",
          },
    ),
  );
  // Every other typed GET this graph makes answers as a failed fetch.
  vi.mocked(apiGetTyped).mockResolvedValue(null);
  // `showRun` paints the shown run's cached state at once, so a case must not inherit the last
  // case's `wf_1`. The view holds the run it shows, so it is pointed at no case's run first.
  showRun("wf_none");
  forgetRun("wf_1");
});

describe("run view controls", () => {
  // The page renders what the server hands it and decides nothing. These cases drive the affordance
  // answer rather than a status, because the status is not the input: consulting the exec view's own
  // state word would make a second, drifting copy of the rule.
  it("renders the verbs the server offers, in the server's order", async () => {
    expect((await paint(openRunView, "running")).labels).toEqual(["Pause", "Cancel"]);
    expect((await paint(openRunView, "paused")).labels).toEqual(["Resume", "Cancel"]);
  });

  // The server offers retry and the page draws it.
  it("offers retry on an aborted CHAT-PARENTED run", async () => {
    const painted = await paint(openRunView, "aborted", {
      controls: { verbs: ["retry"] },
    });
    expect(painted.labels).toEqual(["Retry failed steps"]);
  });

  // A COMPLETED run offers nothing and says nothing: its state word in the header already says why,
  // so a sentence there would be noise.
  it("renders no row at all for a run with no verbs and no refusal", async () => {
    const painted = await paint(openRunView, "completed");
    expect(painted.labels).toEqual([]);
    expect(painted.refusals).toEqual([]);
  });

  // A refusal renders in the place they are already looking for the control.
  it("shows the server's sentence where the buttons would have been", async () => {
    const painted = await paint(openRunView, "running", {
      controls: {
        verbs: ["cancel"],
        refused: { pause: 'This run is driven by an agent in "Findings cleanup"' },
      },
    });
    // A partly-refused row keeps its buttons: the sentence is for a row with none.
    expect(painted.labels).toEqual(["Cancel"]);

    const stuck = await paint(openRunView, "running", {
      controls: {
        verbs: [],
        refused: {
          pause: "A pause is already requested; the run's current turn is being stopped.",
        },
      },
    });
    expect(stuck.labels).toEqual([]);
    expect(stuck.refusals).toEqual([
      "A pause is already requested; the run's current turn is being stopped.",
    ]);
  });

  // Before the answer lands there is nothing to render.
  it("renders nothing while the affordance is still in flight", async () => {
    const painted = await paint(openRunView, "running", {
      noControls: true,
      id: "wf_never_fetched",
    });
    expect(painted.labels).toEqual([]);
    expect(painted.refusals).toEqual([]);
  });

  // The view is shared — one DOM element serves every run tab — so switching to a run with a
  // different answer must repaint the row. A stale row would be the failure mode of the
  // shared-element design.
  it("repaints the row when the shown run's answer differs", async () => {
    expect((await paint(openRunView, "running")).labels).toEqual(["Pause", "Cancel"]);
    expect((await paint(openRunView, "completed")).labels).toEqual([]);
  });

  // A run tab is a VIEW: every door opens it with `owns: false`, so its × closes a view and stops
  // nothing.
  it("opens as a view from every door", async () => {
    const review = await paint(openRunView, "running");
    expect(review.tab.opts?.owns).toBe(false);
  });

  // A DEEP LINK awaits this, and the router's claim on the location is released when it settles:
  // `app.ts`'s `run` branch returns the promise so no unrelated projection emit can write the
  // restored tab's route over the URL the reader opened.
  it("returns the tab open, so a deep link can await it", async () => {
    let release = (): void => undefined;
    vi.mocked(openRunTab).mockImplementationOnce(
      () =>
        new Promise<void>((res) => {
          release = res;
        }),
    );
    let settled = false;
    const opening = openRunView("wf-await", "wf-await").then(() => {
      settled = true;
    });

    await Promise.resolve();
    expect(settled, "must not settle before the tab open does").toBe(false);
    release();
    await opening;
    expect(settled).toBe(true);
  });

  it("dispatches the verb the button carries", async () => {
    const painted = await paint(openRunView, "aborted");
    const retry = [
      ...painted.body.querySelectorAll<HTMLButtonElement>(".run-controls button"),
    ].find((b) => (b.getAttribute("aria-label") ?? "").includes("Retry"));
    retry?.click();
    expect(m.dispatched).toEqual(["retry:wf_1"]);
  });

  // A repeat paused at its cap addresses the NODE the server reported, so the two buttons carry it
  // rather than a path derived here, and extend carries the count.
  it("sends the paused node and the count from the repeat controls", async () => {
    const painted = await paint(openRunView, "paused", {
      controls: {
        verbs: ["extend", "finish_loop", "cancel"],
        pause_node_id: "loop-1",
      },
    });
    expect(painted.labels).toEqual(["Add passes", "End this loop", "Cancel"]);
    const count = painted.body.querySelector<HTMLInputElement>(".run-extend-count");
    if (count === null) {
      throw new Error("no count field beside Add passes");
    }
    expect(count.getAttribute("aria-label")).toBe("Passes to add");
    count.value = "5";
    const buttons = [...painted.body.querySelectorAll<HTMLButtonElement>(".run-controls button")];
    buttons[0]?.click();
    buttons[1]?.click();
    expect(m.dispatched).toEqual([
      'extend:{"workflowID":"wf_1","nodeID":"loop-1","iterations":5}',
      'finish_loop:{"workflowID":"wf_1","nodeID":"loop-1"}',
    ]);
  });

  it("refuses an out-of-range count without sending", async () => {
    const painted = await paint(openRunView, "paused", {
      controls: { verbs: ["extend"], pause_node_id: "loop-1" },
    });
    const count = painted.body.querySelector<HTMLInputElement>(".run-extend-count");
    if (count === null) {
      throw new Error("no count field");
    }
    count.value = "1001";
    painted.body.querySelector<HTMLButtonElement>(".run-controls button")?.click();
    expect(m.dispatched).toEqual([]);
  });

  it("re-addresses the repeat controls when the paused node changes", async () => {
    const painted = await paint(openRunView, "paused", {
      controls: { verbs: ["finish_loop"], pause_node_id: "loop-1" },
    });
    m.controls.current = { verbs: ["finish_loop"], pause_node_id: "loop-2" };
    invalidateRun("wf_1");
    for (let i = 0; i < 12; i++) {
      await Promise.resolve();
    }
    painted.body.querySelector<HTMLButtonElement>(".run-controls button")?.click();
    expect(m.dispatched).toEqual(['finish_loop:{"workflowID":"wf_1","nodeID":"loop-2"}']);
  });

  /** Every run-verb button in a painted row, with what a reader and a screen reader get from it. */
  function verbFaces(body: HTMLElement): {
    name: string | null;
    glyph: boolean;
    btn: HTMLButtonElement;
  }[] {
    return [...body.querySelectorAll<HTMLButtonElement>(".run-controls button")].map((btn) => ({
      name: btn.getAttribute("aria-label"),
      glyph: btn.querySelector(":scope > svg") !== null,
      btn,
    }));
  }

  const ROWS: readonly (readonly [status: string, verbs: string[]])[] = [
    ["running", ["Pause", "Cancel"]],
    ["paused", ["Resume", "Cancel"]],
    ["aborted", ["Retry failed steps"]],
  ];

  it.each(ROWS)("draws each %s verb icon-only on a desktop, named", async (status, verbs) => {
    const painted = await paint(openRunView, status);
    const faces = verbFaces(painted.body);
    expect(faces.map((f) => f.name)).toEqual(verbs);
    for (const face of faces) {
      expect(face.glyph, `${face.name ?? ""} has no glyph`).toBe(true);
      expect(face.btn.textContent, `${face.name ?? ""} shows a word`).toBe("");
      const box = face.btn.getBoundingClientRect();
      expect(box.width, `${face.name ?? ""} is not square`).toBeCloseTo(box.height, 0);
    }
  });

  it("draws Pause, Resume and Cancel as one button class holding one filled glyph at one size", async () => {
    const seen = new Map<
      string,
      { cls: string; svgCls: string | null; side: number; glyphH: number; filled: boolean }
    >();
    for (const status of ["running", "paused"]) {
      const painted = await paint(openRunView, status);
      for (const { name, btn } of verbFaces(painted.body)) {
        const glyph = btn.querySelector<SVGSVGElement>(":scope > svg");
        if (name === null || glyph === null) {
          throw new Error(`no glyph on ${name ?? "a verb"}`);
        }
        const shapes = [...glyph.querySelectorAll<SVGGraphicsElement>("path, rect, polygon")];
        const tops = shapes.map((s) => s.getBoundingClientRect().top);
        const bottoms = shapes.map((s) => s.getBoundingClientRect().bottom);
        seen.set(name, {
          cls: [...btn.classList].filter((c) => c !== "is-danger").join(" "),
          svgCls: glyph.getAttribute("class"),
          side: glyph.getBoundingClientRect().width,
          glyphH: Math.max(...bottoms) - Math.min(...tops),
          filled: shapes.every((s) => {
            const cs = getComputedStyle(s);
            return cs.fill !== "none" && cs.stroke === "none";
          }),
        });
      }
    }
    const faceOf = (n: string) => {
      const face = seen.get(n);
      if (face === undefined) {
        throw new Error(`no ${n} button painted`);
      }
      return face;
    };
    const verbs = ["Pause", "Resume", "Cancel"].map((n) => [n, faceOf(n)] as const);
    const pause = faceOf("Pause");
    for (const [name, face] of verbs) {
      expect(face.cls, `${name} button class`).toBe("icon-btn run-icon-btn");
      expect(face.svgCls, `${name} icon tier`).toBe("ic-ui");
      expect(face.side, `${name} icon size`).toBe(pause.side);
      expect(face.filled, `${name} is a filled glyph`).toBe(true);
      expect(Math.abs(face.glyphH - pause.glyphH), `${name} glyph height`).toBeLessThanOrEqual(1);
    }
  });

  it.each(ROWS)("draws each %s verb icon-only on a phone, named and square", async (status) => {
    try {
      await page.viewport(390, 844);
      const painted = await paint(openRunView, status);
      const faces = verbFaces(painted.body);
      expect(faces.length).toBeGreaterThan(0);
      for (const face of faces) {
        expect(face.name, "the accessible name survives the hidden word").toBeTruthy();
        expect(face.glyph).toBe(true);
        const box = face.btn.getBoundingClientRect();
        expect(box.width, `${face.name ?? ""} is not square`).toBeCloseTo(box.height, 0);
      }
      document.documentElement.setAttribute("data-pointer", "coarse");
      for (const face of faces) {
        // The mouse's square under a finger too; the coarse 44px is the target around it.
        const box = face.btn.getBoundingClientRect();
        expect(box.width, `${face.name ?? ""} is not square`).toBeCloseTo(box.height, 0);
        const cx = box.left + box.width / 2;
        const cy = box.top + box.height / 2;
        for (const [dx, dy] of [
          [-21, 0],
          [21, 0],
          [0, -21],
          [0, 21],
        ] as const) {
          const hit = document.elementFromPoint(cx + dx, cy + dy);
          expect(face.btn.contains(hit), `${face.name ?? ""} at ${String(dx)},${String(dy)}`).toBe(
            true,
          );
        }
      }
    } finally {
      document.documentElement.removeAttribute("data-pointer");
      await page.viewport(1280, 720);
    }
  });

  it("draws Cancel neutral at rest and red with the red wash under focus", async () => {
    const painted = await paint(openRunView, "running");
    const cancel = verbFaces(painted.body).find((f) => f.name === "Cancel");
    const pause = verbFaces(painted.body).find((f) => f.name === "Pause");
    expect(cancel?.btn.classList.contains("is-danger")).toBe(true);
    if (cancel === undefined || pause === undefined) {
      throw new Error("no Cancel or Pause");
    }
    expect(getComputedStyle(cancel.btn).color).toBe(getComputedStyle(pause.btn).color);
    const rule = ruleBody(loadCSS("31-exec-view.css"), ".run-icon-btn");
    for (const state of ["&.is-danger:hover", "&.is-danger:focus-visible"]) {
      const at = rule.indexOf(`${state} {`);
      expect(at, state).toBeGreaterThan(-1);
      const body = rule.slice(at, rule.indexOf("}", at));
      expect(body, state).toContain("color: var(--c-red)");
      expect(body, state).toContain(
        "background: color-mix(in srgb, var(--c-red) 15%, transparent)",
      );
    }
  });

  it("draws no repeat control when the server named no paused node", async () => {
    const painted = await paint(openRunView, "paused", {
      controls: { verbs: ["extend", "finish_loop", "cancel"] },
    });
    expect(painted.labels).toEqual(["Cancel"]);
  });
});

// THE RESULTS REGION, and it is the SELECTED STEP's rather than the run's.

/** One step node carrying whatever a case needs it to have produced. */
function resultStep(
  nodeId: string,
  status: string,
  extra: { capturedOutput?: string; artifacts?: Record<string, string> } = {},
): unknown {
  return { nodeId, type: "step", status, children: [], ...extra };
}

/** A sequence root over the steps, which is the shape KAS sends: `runToExec` unwraps it, so each
 *  step is a top-level node addressed `wf_1:<nodeId>`. */
function resultPlan(...steps: unknown[]): unknown {
  return { nodeId: "wf_1", type: "sequence", status: "running", children: steps };
}

function resultKeys(body: HTMLElement): (string | null)[] {
  return [...body.querySelectorAll(".ev-r-item-key")].map((n) => n.textContent);
}

async function selectRow(body: HTMLElement, path: string): Promise<void> {
  await openRunDockPanel(body);
  body.querySelector<HTMLElement>(`.ev-row[data-path="${path}"] > .ev-row-main`)?.click();
}

describe("the run dock", () => {
  const live = (status: string): unknown => ({
    nodeId: "wf_1",
    type: "sequence",
    status,
    children: [{ nodeId: "coder", type: "step", status, children: [] }],
  });
  const names = (sel: string): string[] =>
    [...document.querySelectorAll<HTMLButtonElement>(`${sel} .run-controls button`)].map(
      (b) => b.getAttribute("aria-label") ?? "",
    );
  const flush = async (): Promise<void> => {
    for (let i = 0; i < 20; i++) {
      await Promise.resolve();
    }
  };
  const verb = (name: string): HTMLButtonElement => {
    const btn = document.querySelector<HTMLButtonElement>(
      `#run-exec-dock .run-controls button[aria-label="${name}"]`,
    );
    if (btn === null) {
      throw new Error(`no ${name} in the dock`);
    }
    return btn;
  };
  /** The dock's statement of what wants the reader: a note under the head, never in it. */
  const alertText = (): string =>
    document.querySelector("#run-exec-dock .ev-dock-note .ev-dock-note-text")?.textContent ?? "";
  const alertRole = (): string | null | undefined =>
    document.querySelector("#run-exec-dock .ev-dock-note")?.closest("ul")?.getAttribute("role");
  // A pause is the head's, in the progress's place, and a hidden status region says it.
  const pauseText = (): string =>
    document.querySelector("#run-exec-dock .ev-dock-head .ev-alert-text")?.textContent ?? "";
  const pauseSaid = (): Element | null =>
    document.querySelector("#run-exec-dock .ev-dock-pause-said");
  const expectPause = (text: string): void => {
    expect(pauseText()).toBe(text);
    expect(pauseSaid()?.textContent).toBe(text);
    expect(pauseSaid()?.getAttribute("role")).toBe("status");
    expect(document.querySelector("#run-exec-dock .ev-dock-note")).toBeNull();
  };

  it("holds the run's name, state, progress and clock, and the page none of them", async () => {
    const { body } = await paint(openRunView, "running", {
      root: {
        nodeId: "wf_1",
        type: "sequence",
        status: "running",
        children: [
          {
            nodeId: "a",
            type: "step",
            status: "completed",
            startedAt: "2026-08-26T18:00:00Z",
            endedAt: "2026-08-26T18:01:00Z",
            children: [],
          },
          { nodeId: "b", type: "step", status: "running", children: [] },
        ],
      },
      inputs: { repo: "marotte" },
    });
    const dock = document.getElementById("run-exec-dock")!;
    expect(dock.querySelector(".ev-sum-state")?.textContent).toBe("running");
    expect(dock.querySelector(".ev-sum-compact")?.textContent).toBe("2/2");
    expect(dock.querySelector(".ev-sum-clock")?.textContent).not.toBe("");
    const page = body.querySelector("#run-body")!;
    for (const gone of [".ev-head", ".ev-inputs", ".ev-alert", ".ev-notice", ".run-controls"]) {
      expect(page.querySelector(gone), gone).toBeNull();
    }
  });

  it("puts every offered verb on the dock and none on the step", async () => {
    await paint(openRunView, "running", { root: live("running") });
    expect(names("#run-exec-dock")).toEqual(["Pause", "Cancel"]);
    expect(names("#run-body")).toEqual([]);
    expect(verb("Pause").getAttribute("data-tooltip")).toBe(
      "Pause the run. Its current turn is cancelled, and the run picks up from there when resumed",
    );
  });

  it("dispatches Pause, Resume and Cancel for the run", async () => {
    await paint(openRunView, "running", { root: live("running") });
    verb("Pause").click();
    verb("Cancel").click();
    await paint(openRunView, "paused", { root: live("paused") });
    verb("Resume").click();
    expect(m.dispatched).toEqual(["pause:wf_1", "cancel:wf_1", "resume:wf_1"]);
  });

  // The stuck Resume: a resume's run_start re-reads only the state, so before the store tied the
  // verbs to the status, the row kept Resume after the run was running again.
  it("turns Resume into Pause once the resumed run reads running", async () => {
    await paint(openRunView, "paused", { root: live("paused") });
    expect(names("#run-exec-dock")).toEqual(["Resume", "Cancel"]);
    m.reply.current = {
      workflowId: "wf_1",
      state: { workflowId: "wf_1", status: "running", root: live("running") },
    } satisfies RunInspectReply;
    m.controls.current = CONTROLS_FOR["running"];
    invalidateRun("wf_1");
    await flush();
    expect(names("#run-exec-dock")).toEqual(["Pause", "Cancel"]);
  });

  it("keeps the same verbs element, and focus in it, across a repaint", async () => {
    await paint(openRunView, "running", { root: live("running") });
    const pause = verb("Pause");
    pause.focus();
    invalidateRun("wf_1");
    await flush();
    expect(verb("Pause")).toBe(pause);
    expect(document.activeElement).toBe(pause);
  });

  describe("each notice", () => {
    it("waiting on a step's question: shows it whole in its region, with no Answer", async () => {
      vi.mocked(runPendingAsks).mockReturnValue({
        count: 1,
        asked: [
          {
            nodeID: "coder",
            sessionID: "",
            answer: true,
            path: "",
            askID: "a1",
            text: "Which branch?",
          },
        ],
        label: "Which branch?",
      });
      await paint(openRunView, "running", { root: live("running") });
      const dock = document.getElementById("run-exec-dock")!;
      expect(dock.querySelector(".ev-dock-ask-q")?.textContent).toBe("Which branch?");
      expect(dock.querySelector(".ev-dock-head")?.textContent).not.toContain("Which branch?");
      expect(dock.querySelector('button[aria-label="Answer"], .ev-dock-alert-act')).toBeNull();
    });

    it("paused at a loop's limit: Add passes with its count and End this loop", async () => {
      await paint(openRunView, "paused", {
        root: live("paused"),
        state: { pauseReason: "Repeat 'loop-1' reached maxIterations." },
        controls: {
          verbs: ["extend", "finish_loop", "cancel"],
          pause_node_id: "loop-1",
        },
      });
      expectPause("Waiting: Repeat 'loop-1' reached maxIterations.");
      expect(names("#run-exec-dock")).toEqual(["Add passes", "End this loop", "Cancel"]);
      const count = document.querySelector<HTMLInputElement>("#run-exec-dock .run-extend-count")!;
      count.value = "4";
      verb("Add passes").click();
      verb("End this loop").click();
      expect(m.dispatched).toEqual([
        'extend:{"workflowID":"wf_1","nodeID":"loop-1","iterations":4}',
        'finish_loop:{"workflowID":"wf_1","nodeID":"loop-1"}',
      ]);
    });

    it("failed: names the step and its reason as an alert, with Retry", async () => {
      await paint(openRunView, "failed", {
        root: {
          nodeId: "wf_1",
          type: "sequence",
          status: "failed",
          children: [
            {
              nodeId: "build",
              type: "step",
              status: "failed",
              failureReason: "exit status 2",
              children: [],
            },
          ],
        },
      });
      expect(alertText()).toBe("Failed at build: exit status 2");
      expect(alertRole()).toBe("alert");
      verb("Retry failed steps").click();
      expect(m.dispatched).toEqual(["retry:wf_1"]);
    });

    it("interrupted: states the restart, with Resume", async () => {
      await paint(openRunView, "paused", {
        root: live("paused"),
        state: { pauseReason: "Interrupted by agent restart; the previously running step re-runs" },
      });
      expectPause("Waiting: Interrupted by agent restart; the previously running step re-runs");
      expect(names("#run-exec-dock")).toEqual(["Resume", "Cancel"]);
    });

    it("unreachable host: states the pause and its error code, with Resume", async () => {
      await paint(openRunView, "paused", {
        root: live("paused"),
        state: {
          pauseReason: "host unreachable",
          pauseDetail: { class: "transient-error", code: "ECONNREFUSED" },
        },
      });
      expectPause("Waiting: host unreachable \u00b7 after a transient error (ECONNREFUSED)");
      expect(names("#run-exec-dock")).toEqual(["Resume", "Cancel"]);
    });

    it("validation error: the failed step's reason as an alert, with Retry", async () => {
      await paint(openRunView, "failed", {
        root: {
          nodeId: "wf_1",
          type: "sequence",
          status: "failed",
          children: [
            {
              nodeId: "plan",
              type: "step",
              status: "failed",
              failureReason: "input 'branch' is required",
              children: [],
            },
          ],
        },
      });
      expect(alertText()).toBe("Failed at plan: input 'branch' is required");
      expect(alertRole()).toBe("alert");
      expect(names("#run-exec-dock")).toEqual(["Retry failed steps"]);
    });

    it("no verb: the server's sentences as notes", async () => {
      await paint(openRunView, "running", {
        root: live("running"),
        controls: {
          verbs: [],
          refused: {
            pause: "A pause is already requested; the run's current turn is being stopped.",
          },
        },
      });
      expect(
        [...document.querySelectorAll("#run-exec-dock .ev-dock-note")].map((n) => n.textContent),
      ).toEqual(["A pause is already requested; the run's current turn is being stopped."]);
      expect(names("#run-exec-dock")).toEqual([]);
    });
  });

  it("shows what a running step last printed on its live row", async () => {
    logStep("wf_1", "wf_1:printer", "Reading the brief\nChecking the tree", { live: true });
    await paint(openRunView, "running", {
      root: {
        nodeId: "wf_1",
        type: "sequence",
        status: "running",
        children: [{ nodeId: "printer", type: "step", status: "running", children: [] }],
      },
    });
    expect(document.querySelector("#run-exec-dock .ev-dock-tail")?.textContent).toBe(
      "Checking the tree",
    );
  });

  // A continuation after a throttled turn opens a new turn that prints nothing for minutes.
  it("keeps the previous turn's line while the step's newest turn is silent", async () => {
    logStep("wf_1", "wf_1:resumer", "Running the suite");
    const turn = "t-wf_1-wf_1:resumer-2";
    openRunTurn("wf_1", {
      id: `${turn}-0`,
      turn,
      lane: "",
      kind: "turn_open",
      payload: { source: "workflow_step", node_path: "wf_1:resumer", n: 1 },
      seq: 0,
      ts: 0,
    });
    await paint(openRunView, "running", {
      root: {
        nodeId: "wf_1",
        type: "sequence",
        status: "running",
        children: [{ nodeId: "resumer", type: "step", status: "running", children: [] }],
      },
    });
    expect(document.querySelector("#run-exec-dock .ev-dock-tail")?.textContent).toBe(
      "Running the suite",
    );
  });

  it("offers no Answer for a request decision: its own card answers it", async () => {
    vi.mocked(runPendingAsks).mockReturnValue({
      count: 1,
      asked: [{ nodeID: "", sessionID: "", answer: false, text: "Allow git push?" }],
      label: "Allow git push?",
    });
    await paint(openRunView, "running", { root: live("running") });
    expect(document.querySelector('#run-exec-dock button[aria-label="Answer"]')).toBeNull();
    expect(document.querySelector("#run-exec-dock .ev-dock-ask")).toBeNull();
  });

  describe("a tab opened while parallel steps are printing", () => {
    const fan = (seats: readonly string[]): unknown => ({
      nodeId: "wf_1",
      type: "sequence",
      status: "running",
      children: [
        {
          nodeId: "fan",
          type: "parallel",
          status: "running",
          children: seats.map((nodeId) => ({
            nodeId,
            type: "step",
            status: "running",
            children: [],
          })),
        },
      ],
    });
    const flush = async (): Promise<void> => {
      for (let i = 0; i < 20; i++) {
        await Promise.resolve();
      }
    };
    const tails = (): string[] =>
      [...document.querySelectorAll("#run-exec-dock .ev-dock-tail")]
        .map((n) => n.textContent ?? "")
        .sort();
    const started = (lines: Record<string, string>): NonNullable<RunInspectReply["step_starts"]> =>
      Object.fromEntries(
        Object.entries(lines).map(([path, tail]) => [
          path,
          { started_at: "2026-11-10T10:00:00Z", ended: false, turn: `t-${path}`, tail },
        ]),
      );

    it("gives every folded row the line the run read names, reading only the shown step", async () => {
      const seats = ["late-a", "late-b", "late-c"];
      const paths = seats.map((s) => `wf_1:fan:${s}`);
      await paint(openRunView, "running", {
        root: fan(seats),
        stepStarts: started(Object.fromEntries(paths.map((p) => [p, `latest ${p}`]))),
      });
      await flush();
      expect(tails()).toEqual(paths.map((p) => `latest ${p}`));
      // The shown step is the first seat, whose transcript the pane reads; its siblings read none.
      expect(m.requested).toEqual(["wf_1:fan:late-a"]);
    });

    it("reads nothing for a sibling whose turn the log already holds", async () => {
      logStep("wf_1", "wf_1:fan:held-b", "already here", { live: true });
      await paint(openRunView, "running", { root: fan(["held-a", "held-b"]) });
      expect(m.requested).toEqual(["wf_1:fan:held-a"]);
    });

    it("draws a held step's own line over the run read's", async () => {
      logStep("wf_1", "wf_1:fan:mine-b", "printed here", { live: true });
      await paint(openRunView, "running", {
        root: fan(["mine-a", "mine-b"]),
        stepStarts: started({ "wf_1:fan:mine-b": "read earlier" }),
      });
      await flush();
      expect(tails()).toEqual(["", "printed here"]);
    });
  });
});

describe("run view step results", () => {
  // PER-STEP SCOPING. Two settled steps with different captures: only the selected one's is on
  // screen, and clicking the other row swaps which.
  it("shows only the selected step's capture, and swaps on a selection change", async () => {
    const { body } = await paint(openRunView, "completed", {
      root: resultPlan(
        resultStep("build", "completed", { capturedOutput: "built it" }),
        resultStep("review", "completed", { capturedOutput: "reviewed it" }),
      ),
    });
    // The auto-follow opens on the first leaf, so `build` is the subject.
    expect(body.querySelector(".ev-d-title")?.textContent).toBe("build");
    expect(body.querySelector(".ev-r-text")?.textContent).toContain("built it");
    expect(body.querySelector(".ev-r-text")?.textContent).not.toContain("reviewed it");

    await selectRow(body, "wf_1:review");
    expect(body.querySelector(".ev-d-title")?.textContent).toBe("review");
    expect(body.querySelector(".ev-r-text")?.textContent).toContain("reviewed it");
    expect(body.querySelector(".ev-r-text")?.textContent).not.toContain("built it");
  });

  it("labels a step's own capture Output, and its artifacts by key", async () => {
    const { body } = await paint(openRunView, "completed", {
      root: resultPlan(
        resultStep("build", "completed", {
          capturedOutput: "the report",
          artifacts: { diff: "a patch" },
        }),
      ),
    });
    expect(resultKeys(body)).toEqual(["Output", "diff"]);
  });

  // THE DONE GATE. A step still in flight has produced nothing YET and one that never ran has
  // produced nothing at all, so a region that appeared empty and then filled itself would be a
  // claim the source cannot make good on.
  it.each([
    ["running", false],
    ["pending", false],
    ["skipped", false],
    ["completed", true],
    ["failed", true],
    ["aborted", true],
  ])("renders the region for a %s step: %s", async (status, shown) => {
    const { body } = await paint(openRunView, "running", {
      root: resultPlan(resultStep("build", status, { capturedOutput: "a capture" })),
    });
    expect(body.querySelector(".ev-results")?.hasAttribute("hidden")).toBe(!shown);
  });

  // NOT IN THE DOM AT ALL, which is stronger than hidden and is what the `hidden` attribute plus
  // `.ev-results[hidden] { display: none }` buys: nothing inside the region is reachable, by a
  // reader or by find-in-page, until it has a subject.
  it("renders no entry for an unsettled step even though the node holds one", async () => {
    const { body } = await paint(openRunView, "running", {
      root: resultPlan(resultStep("build", "running", { capturedOutput: "a capture" })),
    });
    expect(body.querySelectorAll(".ev-r-item")).toHaveLength(0);
  });

  it("hides the region for a settled step that captured nothing", async () => {
    const { body } = await paint(openRunView, "completed", {
      root: resultPlan(resultStep("build", "completed")),
    });
    expect(body.querySelector(".ev-results")?.hasAttribute("hidden")).toBe(true);
  });

  // A step only gets a capture when it captured, and the captured value is its last assistant text.
  it("renders an empty capture with its reason instead of dropping it", async () => {
    const { body } = await paint(openRunView, "completed", {
      root: resultPlan(resultStep("build", "completed", { capturedOutput: "   " })),
    });
    expect(resultKeys(body)).toEqual(["Output"]);
    expect(body.querySelector(".ev-r-item-empty")?.textContent).toContain(
      "without producing any text",
    );
    // Unclamped: one sentence never overflows, and an opener under it would open nothing.
    expect(body.querySelectorAll(".ev-r-more")).toHaveLength(0);
  });

  it("renders a non-empty capture as MARKDOWN, not as preformatted text", async () => {
    // A captured report is a step's last assistant message, so it is markdown and the review page
    // is where it gets read.
    const { body } = await paint(openRunView, "completed", {
      root: resultPlan(resultStep("build", "completed", { capturedOutput: "**shipped** ok" })),
    });
    expect(body.querySelector(".ev-r-text strong")?.textContent).toBe("shipped");
    expect(body.querySelector("pre.run-output-body")).toBeNull();
  });

  it("gives every entry its own box", async () => {
    const { body } = await paint(openRunView, "completed", {
      root: resultPlan(
        resultStep("build", "completed", {
          capturedOutput: "the report",
          artifacts: { diff: "a patch" },
        }),
      ),
    });
    expect(body.querySelectorAll(".ev-r-item")).toHaveLength(2);
  });

  // The detail pane renders no capture: `.ev-r-item` already renders it, one pane apart on the
  // same screen.
  it("renders the capture once, in the results region and not in the detail pane", async () => {
    const { body } = await paint(openRunView, "completed", {
      root: resultPlan(resultStep("build", "completed", { capturedOutput: "the report" })),
    });
    expect(body.querySelectorAll(".ev-d-out")).toHaveLength(0);
    expect(
      [...body.querySelectorAll("*")].filter((n) => n.textContent?.trim() === "the report").length,
    ).toBeGreaterThan(0);
    expect(body.querySelectorAll(".ev-r-text")).toHaveLength(1);
  });
});

// NO TOGGLE, AT EITHER LEVEL.

describe("run view step results have no toggle", () => {
  async function region(): Promise<HTMLElement> {
    const { body } = await paint(openRunView, "completed", {
      root: resultPlan(
        resultStep("build", "completed", {
          capturedOutput: "the report",
          artifacts: { diff: "a patch" },
        }),
      ),
    });
    const el = body.querySelector<HTMLElement>(".ev-results");
    if (el === null) {
      throw new Error("the results region did not render");
    }
    return el;
  }

  it("carries no chevron, no role=button, and no aria-expanded of its own", async () => {
    const el = await region();
    expect(el.querySelectorAll(".disclosure-chevron")).toHaveLength(0);
    expect(el.querySelectorAll('[role="button"]')).toHaveLength(0);
    expect(el.querySelectorAll("[tabindex]")).toHaveLength(0);
    // The clamp opener is EXEMPT and its `aria-expanded` is not the toggle's: it states whether the
    // report below it is clipped, which is a fact about that one box's text, not about whether the
    // region is showing anything.
    expect(el.querySelectorAll("[aria-expanded]:not(.ev-r-more)")).toHaveLength(0);
  });

  // The clamp opener is the ONE button the region may hold, and it is a real `<button>` rather than
  // a `role`-bearing div for that reason.
  it("holds no button other than a clamp opener", async () => {
    const el = await region();
    const buttons = [...el.querySelectorAll("button")];
    for (const b of buttons) {
      expect(b.className).toBe("ev-r-more");
    }
  });

  it("changes nothing when the head is clicked", async () => {
    const el = await region();
    const before = el.querySelectorAll(".ev-r-item").length;
    const keysBefore = el.textContent;
    el.querySelector<HTMLElement>(".ev-r-head")?.click();
    expect(el.querySelectorAll(".ev-r-item")).toHaveLength(before);
    expect(el.textContent).toBe(keysBefore);
    expect(el.hasAttribute("hidden")).toBe(false);
  });
});

// PLACEMENT: the region is a child of `.ev-page` sitting AFTER the detail pane, at the column's
// full width.

describe("run view step results placement", () => {
  async function page(): Promise<HTMLElement> {
    const { body } = await paint(openRunView, "completed", {
      root: resultPlan(
        resultStep("build", "completed", { capturedOutput: "the report" }),
        resultStep("review", "completed", { capturedOutput: "reviewed it" }),
      ),
    });
    const el = body.querySelector<HTMLElement>(".ev-page");
    if (el === null) {
      throw new Error("the page did not render");
    }
    return el;
  }

  it("follows the step and output boxes among the page's children", async () => {
    const el = await page();
    const kids = [...el.children].map((n) => n.className.split(" ")[0]);
    expect(kids.indexOf("ev-pane")).toBeGreaterThanOrEqual(0);
    expect(kids.indexOf("ev-results")).toBeGreaterThan(kids.indexOf("ev-pane"));
  });

  it("renders at the same width as the detail above it", async () => {
    const el = await page();
    const results = el.querySelector<HTMLElement>(".ev-results")!;
    const panes = el.querySelector<HTMLElement>(".ev-pane")!;
    // The premise: both boxes really were laid out.
    expect(panes.getBoundingClientRect().width).toBeGreaterThan(0);
    expect(results.getBoundingClientRect().width).toBe(panes.getBoundingClientRect().width);
  });
});

// THE CLAMP on a result box: `clamp-text.ts` `attachClamp`, the `data-clamped` attribute and the
// `.ev-r-more` text opener.

describe("run view step result clamp", () => {
  async function capture(output: string): Promise<HTMLElement> {
    const { body } = await paint(openRunView, "completed", {
      root: resultPlan(resultStep("build", "completed", { capturedOutput: output })),
    });
    await settleClamp();
    return body;
  }

  function openers(body: HTMLElement): HTMLButtonElement[] {
    return [...body.querySelectorAll<HTMLButtonElement>(".ev-r-more")];
  }

  it("offers NO opener on a short capture", async () => {
    const body = await capture("shipped");
    const text = body.querySelector<HTMLElement>(".ev-r-text")!;
    // The premise: this report really is not clipped.
    expect(text.scrollHeight - text.clientHeight).toBeLessThanOrEqual(1);
    expect(openers(body).map((b) => b.hidden)).toEqual([true]);
  });

  it("round-trips the opener on a capture that overflows the clamp", async () => {
    // Twelve lines is the clamp, so a paragraph per line comfortably exceeds it at any width this
    // suite runs at.
    const long = Array.from({ length: 40 }, (_, i) => `line ${String(i)} of the report`).join(
      "\n\n",
    );
    const body = await capture(long);
    const text = body.querySelector<HTMLElement>(".ev-r-text")!;
    const [more] = openers(body);
    // The premise: the clamp really is clipping this report.
    expect(text.scrollHeight - text.clientHeight).toBeGreaterThan(1);
    expect(more?.hidden).toBe(false);
    expect(more?.tagName).toBe("BUTTON");
    expect(more?.getAttribute("aria-expanded")).toBe("false");
    expect(more?.textContent).toBe("Show more");
    expect(text.hasAttribute("data-clamped")).toBe(true);

    more?.click();
    expect(text.hasAttribute("data-clamped")).toBe(false);
    expect(more?.getAttribute("aria-expanded")).toBe("true");
    expect(more?.textContent).toBe("Show less");

    more?.click();
    expect(text.hasAttribute("data-clamped")).toBe(true);
    expect(more?.getAttribute("aria-expanded")).toBe("false");
    expect(more?.textContent).toBe("Show more");
  });

  // THE MEASUREMENT CASE. Longer than `RESULT_CLAMP.fallbackChars` and still inside twelve lines at
  // this width, so the pre-layout guess says "overflows" and the observer has to overrule it. A
  // character-count implementation leaves an opener here that opens nothing.
  it("withdraws the opener when layout says the long capture fits", async () => {
    // `i ` packs ~200 chars per line, so 999 chars clears `RESULT_CLAMP.fallbackChars` (900) while
    // filling six of the twelve. Prose runs ~109/line at this width, which leaves the premise one
    // font-width from failing; the glyph is what buys the margin.
    const long = "i ".repeat(500).trim();
    expect(long.length).toBeGreaterThan(900);
    const body = await capture(long);
    const text = body.querySelector<HTMLElement>(".ev-r-text")!;
    // The premise, or this case would assert nothing.
    expect(text.scrollHeight - text.clientHeight).toBeLessThanOrEqual(1);
    expect(openers(body).map((b) => b.hidden)).toEqual([true]);
  });
});

// The run's inputs: one key/value line each above the dock panel's switcher, absent with none.
describe("run view inputs", () => {
  const keys = (body: HTMLElement): (string | null)[] =>
    [...body.querySelectorAll("#run-exec-dock .ev-dock-input > dt")].map((n) => n.textContent);
  const values = (body: HTMLElement): (string | null)[] =>
    [...body.querySelectorAll("#run-exec-dock .ev-dock-input > dd")].map((n) => n.textContent);

  it("draws one line per input in the dock's panel, and no Inputs segment", async () => {
    const { body } = await paint(openRunView, "running", {
      inputs: { repo: "marotte", target: "static-src" },
    });
    expect(keys(body)).toEqual(["repo", "target"]);
    expect(values(body)).toEqual(["marotte", "static-src"]);
    expect(body.querySelector('[data-ev-seg="inputs"]')).toBeNull();
  });

  it("hides the lines for a run with no inputs", async () => {
    const { body } = await paint(openRunView, "running", {});
    expect(body.querySelector<HTMLElement>("#run-exec-dock .ev-dock-inputs")?.hidden).toBe(true);
  });

  /** A settled step whose capture this render carries. */
  const capturing = (output: string): unknown => ({
    nodeId: "wf_1",
    type: "sequence",
    status: "running",
    children: [
      { nodeId: "build", type: "step", status: "completed", capturedOutput: output, children: [] },
    ],
  });

  /** Re-render the SAME mounted page from a fresh `inspect` reply. */
  async function rerender(
    tabID: string,
    inputs: Record<string, string>,
    capture: string,
  ): Promise<void> {
    m.reply.current = {
      workflowId: "wf_1",
      state: { workflowId: "wf_1", status: "running", inputs, root: capturing(capture) },
    } satisfies RunInspectReply;
    showRun(tabID);
    refreshRun(tabID);
    for (let i = 0; i < 10; i++) {
      await Promise.resolve();
    }
  }

  // `render` runs on every store invalidation, so an unguarded rebuild would take a reader's
  // focus off an input's link. Node identity is the assertion because that is what survives.
  it("does not rebuild the lines when the inputs are unchanged", async () => {
    const { body, tab } = await paint(openRunView, "running", {
      inputs: { repo: "marotte" },
      root: capturing("first"),
    });
    const before = body.querySelector(".ev-dock-input");
    await rerender(tab.id, { repo: "marotte" }, "second");
    // The premise, or this case asserts nothing: the page really did re-render.
    expect(body.querySelector(".ev-r-text")?.textContent).toContain("second");
    expect(body.querySelector(".ev-dock-input")).toBe(before);
  });

  it("rebuilds the lines when the inputs change", async () => {
    const { body, tab } = await paint(openRunView, "running", {
      inputs: { repo: "marotte" },
      root: capturing("first"),
    });
    const before = body.querySelector(".ev-dock-input");
    await rerender(tab.id, { repo: "subflux" }, "second");
    expect(body.querySelector(".ev-dock-input")).not.toBe(before);
    expect(values(body)).toEqual(["subflux"]);
  });
});

// The page's whole reason for existing: an execution is a TREE over time, and the two things a
// single column cannot express are nesting and concurrency.
describe("run view structure", () => {
  const looping = {
    nodeId: "wf_1",
    type: "sequence",
    status: "running",
    children: [
      {
        nodeId: "fix-loop",
        type: "repeat",
        status: "running",
        children: [
          {
            nodeId: "coder",
            type: "step",
            status: "completed",
            agentName: "wf-coder",
            children: [],
          },
          {
            nodeId: "verify",
            type: "step",
            status: "running",
            agentName: "wf-verify",
            children: [],
          },
        ],
      },
    ],
  };

  it("renders control-flow containers as rows, not as an indent", async () => {
    const { body } = await paint(openRunView, "running", { root: looping });
    await openRunDockPanel(body);
    const kinds = [...body.querySelectorAll(".ev-row")].map((r) => r.getAttribute("data-kind"));
    // The repeat is a row of its own, and its two steps are rows beneath it.
    expect(kinds).toEqual(["repeat", "step", "step"]);
  });

  it("states a repeat's bound and stop condition from the node PLAN", async () => {
    // `nodePlan` had ZERO client readers: it is passed through verbatim by GET /api/runs/{id} and
    // its only content the state tree lacks is exactly this.
    const { body } = await paint(openRunView, "running", {
      root: looping,
      nodePlan: [
        { nodeId: "fix-loop", maxIterations: 5, stopCondition: "verify.output contains PASS" },
      ],
    });
    await openRunDockPanel(body);
    const sub = body.querySelector('.ev-row[data-kind="repeat"] .ev-sub')?.textContent ?? "";
    expect(sub).toContain("up to 5 passes");
    expect(sub).toContain("verify.output contains PASS");
  });

  // A container's own status reads `running` for as long as anything inside it is open, which tells
  // a reader nothing. What is worth surfacing is the worst outcome beneath it, so a collapsed group
  // still says a step inside it failed.
  it("rolls a failure up to the container that holds it", async () => {
    const { body } = await paint(openRunView, "running", {
      root: {
        ...looping,
        children: [
          {
            ...looping.children[0],
            children: [{ nodeId: "coder", type: "step", status: "failed", children: [] }],
          },
        ],
      },
    });
    await openRunDockPanel(body);
    expect(body.querySelector('.ev-row[data-kind="repeat"]')?.getAttribute("data-state")).toBe(
      "fail",
    );
  });

  // Every node carries its own timestamps, so the execution's shape over time is on the wire and no
  // surface had ever drawn it. One lane per leaf.
  it("draws a lane per leaf on the timeline", async () => {
    // A live run's window ends at the browser's now, so the stamps sit just before it: fixed dates
    // shrink b's offset below the bar's 0.001% precision as the calendar moves on.
    const at = (secondsAgo: number): string =>
      new Date(Date.now() - secondsAgo * 1000).toISOString();
    const { body } = await paint(openRunView, "running", {
      root: {
        nodeId: "wf_1",
        type: "sequence",
        status: "running",
        children: [
          {
            nodeId: "a",
            type: "step",
            status: "completed",
            startedAt: at(120),
            endedAt: at(60),
            children: [],
          },
          {
            nodeId: "b",
            type: "step",
            status: "completed",
            startedAt: at(90),
            endedAt: at(0),
            children: [],
          },
        ],
      },
    });
    await openRunDockPanel(body, "timeline");
    const names = [...body.querySelectorAll(".ev-tl-name")].map((n) => n.textContent);
    expect(names).toEqual(["a", "b"]);
    // Overlapping steps overlap on screen, which is the whole point: `b` starts a quarter of the
    // way into the window rather than after `a`.
    const bar = body.querySelector<HTMLElement>('.ev-tl-lane[data-path$=":b"] .ev-tl-bar');
    expect(parseFloat(bar?.style.insetInlineStart ?? "0")).toBeGreaterThan(0);
    expect(parseFloat(bar?.style.insetInlineStart ?? "100")).toBeLessThan(50);
  });

  // HIERARCHY IS A BOX. A top-level container gets `.ev-group` — bordered, with its own row as the
  // filled header — and a top-level leaf does not. The common flat workflow is all depth-0 leaves,
  // so this item is a no-op for it by design.
  it("boxes a top-level container and leaves a top-level leaf plain", async () => {
    const { body } = await paint(openRunView, "running", {
      root: {
        nodeId: "wf_1",
        type: "sequence",
        status: "running",
        children: [
          looping.children[0],
          { nodeId: "publish", type: "step", status: "pending", children: [] },
        ],
      },
    });
    await openRunDockPanel(body);
    const top = [...body.querySelectorAll<HTMLElement>(".ev-tree > .ev-row")];
    expect(top.map((r) => r.getAttribute("data-kind"))).toEqual(["repeat", "step"]);
    expect(top.map((r) => r.classList.contains("ev-group"))).toEqual([true, false]);
  });

  // One indent step per level, so a child's dot sits under its parent's; every child row carries
  // the guide lines (31-exec-view.css) instead of a nesting glyph.
  it("indents one step per level and marks every child row for guides", async () => {
    const { body } = await paint(openRunView, "running", {
      root: {
        nodeId: "wf_1",
        type: "sequence",
        status: "running",
        children: [
          {
            nodeId: "outer",
            type: "parallel",
            status: "running",
            children: [
              {
                nodeId: "inner",
                type: "repeat",
                status: "running",
                children: [{ nodeId: "coder", type: "step", status: "running", children: [] }],
              },
            ],
          },
        ],
      },
    });
    await openRunDockPanel(body);
    const row = (id: string): HTMLElement | null =>
      body.querySelector<HTMLElement>(`.ev-row[data-path$=":${id}"]`);
    const depthOf = (id: string): string => row(id)?.style.getPropertyValue("--ev-depth") ?? "";
    expect([depthOf("outer"), depthOf("inner"), depthOf("coder")]).toEqual(["0", "1", "2"]);
    expect(["outer", "inner", "coder"].map((id) => row(id)?.dataset["guides"])).toEqual([
      undefined,
      "through-dot",
      "",
    ]);
    expect(body.querySelector(".ev-nest")).toBeNull();
  });

  // STEPS MUST NOT BECOME COLLAPSIBLE. A childless row has no disclosure at all, and the grouping
  // change must not have given it one.
  it("leaves a step row non-collapsible", async () => {
    const { body } = await paint(openRunView, "running", { root: looping });
    await openRunDockPanel(body);
    const steps = [...body.querySelectorAll<HTMLElement>('.ev-row[data-kind="step"]')];
    expect(steps).toHaveLength(2);
    for (const step of steps) {
      expect(step.querySelector<HTMLElement>(":scope > .ev-row-main > .ev-twist")?.hidden).toBe(
        true,
      );
      expect(step.hasAttribute("aria-expanded")).toBe(false);
      expect(step.querySelector(":scope > .ev-kids")).toBeNull();
    }
  });

  // ONE FOLD PER BOX. The top-level box discloses and a container inside it does not, so a loop's
  // passes are always on screen. Reported: the box's chevron could open onto rows that were
  // themselves still shut, and the inner fold hid the very rows a reader opens the box to read.
  const nested = {
    nodeId: "wf_1",
    type: "sequence",
    status: "running",
    children: [
      {
        nodeId: "outer",
        type: "parallel",
        status: "running",
        children: [
          {
            nodeId: "inner",
            type: "repeat",
            status: "running",
            children: [{ nodeId: "coder", type: "step", status: "running", children: [] }],
          },
        ],
      },
    ],
  };

  it("gives the top-level box a fold and a container inside it none", async () => {
    const { body } = await paint(openRunView, "running", { root: nested });
    await openRunDockPanel(body);
    const row = (id: string): HTMLElement =>
      body.querySelector<HTMLElement>(`.ev-row[data-path$=":${id}"]`)!;
    const twistHidden = (id: string) =>
      row(id).querySelector<HTMLElement>(":scope > .ev-row-main > .ev-twist")?.hidden;

    expect(row("outer").classList.contains("ev-group")).toBe(true);
    expect(twistHidden("outer")).toBe(false);
    expect(row("outer").getAttribute("aria-expanded")).toBe("true");

    // No chevron AND no `aria-expanded`: announcing a disclosure state for a row with no disclosure
    // is the half that hiding the chevron alone would leave.
    expect(twistHidden("inner")).toBe(true);
    expect(row("inner").hasAttribute("aria-expanded")).toBe(false);
    expect(row("inner").querySelector<HTMLElement>(":scope > .ev-kids")?.hidden).toBe(false);
    expect(row("coder").isConnected).toBe(true);
  });

  it("still folds the box on its own twist, and the loop stays open under it", async () => {
    const { body } = await paint(openRunView, "running", { root: nested });
    await openRunDockPanel(body);
    const box = body.querySelector<HTMLElement>('.ev-row[data-path$=":outer"]')!;
    const kidsOf = (row: HTMLElement): HTMLElement =>
      row.querySelector<HTMLElement>(":scope > .ev-kids")!;
    const inner = body.querySelector<HTMLElement>('.ev-row[data-path$=":inner"]')!;

    box.querySelector<HTMLElement>(":scope > .ev-row-main > .ev-twist")!.click();
    expect(kidsOf(box).hidden).toBe(true);
    expect(box.getAttribute("aria-expanded")).toBe("false");
    // The loop's own children never fold, so reopening the box reveals the whole subtree rather
    // than a second layer of shut rows.
    expect(kidsOf(inner).hidden).toBe(false);

    box.querySelector<HTMLElement>(":scope > .ev-row-main > .ev-twist")!.click();
    expect(kidsOf(box).hidden).toBe(false);
    expect(box.getAttribute("aria-expanded")).toBe("true");
  });
});

// A DOOR THAT NAMES A NODE. The request travels as `openRunView`'s fourth argument into
// `ExecRun.focus`, the field the subagent adapter has always set and the workflow one never did.

describe("run view door focus", () => {
  const stepNode = (nodeId: string, status: string): unknown => ({
    nodeId,
    type: "step",
    status,
    children: [],
  });
  const plan = (...ids: [string, string][]): unknown => ({
    nodeId: "wf_1",
    type: "sequence",
    status: "running",
    children: ids.map(([id, status]) => stepNode(id, status)),
  });

  /** The door the card's step row is: an ordinary open plus the node it names. */
  const rowDoor = (path: string) => (id: string, name: string) => openRunView(id, name, "", path);

  function selectedPath(body: HTMLElement): string {
    openDockPanel(body);
    return body.querySelector<HTMLElement>(".ev-row.ev-selected")?.dataset["path"] ?? "";
  }

  /** One ordinary store invalidation, the way a `run_progress` frame arrives. The reply is
   *  rebuilt rather than reused: the store's cell is a signal, so an identical state OBJECT
   *  wakes nobody and the page would never repaint. */
  async function invalidated(root: unknown): Promise<void> {
    m.reply.current = {
      workflowId: "wf_1",
      state: { workflowId: "wf_1", status: "running", root },
    } satisfies RunInspectReply;
    invalidateRun("wf_1");
    for (let i = 0; i < 5; i++) {
      await Promise.resolve();
    }
  }

  it("selects the node the door named, not the one the page would follow", async () => {
    // The auto-follow would pick `build` (it is running), so the door has to name the OTHER step
    // for this to say anything.
    const { body } = await paint(rowDoor("wf_1:lint"), "running", {
      root: plan(["build", "running"], ["lint", "pending"]),
    });
    expect(selectedPath(body)).toBe("wf_1:lint");
    expect(body.querySelector(".ev-d-title")?.textContent).toBe("lint");
  });

  it("re-selects the same node after the reader has moved off it", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const two = plan(["build", "running"], ["lint", "pending"]);
    const { body } = await paint(rowDoor("wf_1:build"), "running", { root: two });
    expect(selectedPath(body)).toBe("wf_1:build");

    // The reader moves in the tree, and a frame lands meanwhile — which is the render that carries
    // no focus.
    await openRunDockPanel(body);
    body.querySelector<HTMLElement>('.ev-row[data-path="wf_1:lint"] > .ev-row-main')?.click();
    expect(selectedPath(body)).toBe("wf_1:lint");
    await invalidated(two);
    expect(selectedPath(body)).toBe("wf_1:lint");

    // The same row again. Without the watermark reset this stays on `lint`.
    kept.push(openRunView("wf_1", "nightly", "", "wf_1:build"));
    await invalidated(two);
    expect(selectedPath(body)).toBe("wf_1:build");
    await Promise.all(kept);
  });

  it("focuses the node a `#node=` URL named, decoded by the router", async () => {
    // The COLD-DEEP-LINK chain, end to end minus one line: parseRoute reads the fragment,
    // openRunView records it, ExecRun.focus spends it. A node path key may carry a `/` from a node
    // id, which is why the route spells it as a fragment rather than a path segment.
    const r = parseRoute("/run/wf_1", "#node=wf_1%3Alint");
    const node = r.kind === "run" ? (r.node ?? "") : "";
    // The auto-follow would pick the running `build`, so a lost fragment shows up as that step
    // being selected instead.
    const { body } = await paint((id, name) => openRunView(id, name, "", node), "running", {
      root: plan(["build", "running"], ["lint", "pending"]),
    });
    expect(selectedPath(body)).toBe("wf_1:lint");
  });

  it("holds a pick the plan does not describe yet rather than losing it", async () => {
    // The click-beats-fetch race: the row was clicked before `inspect` answered, so the first paint
    // has no such node and the request must survive to the next one.
    const { body } = await paint(rowDoor("wf_1:lint"), "running", {
      root: plan(["build", "running"], ["publish", "pending"]),
    });
    expect(selectedPath(body)).toBe("wf_1:build");

    await invalidated(plan(["build", "running"], ["publish", "pending"], ["lint", "pending"]));
    expect(selectedPath(body)).toBe("wf_1:lint");
  });
});

// WHAT AN EMPTY STEP PANE SAYS.

describe("run view empty step notes", () => {
  const root = {
    nodeId: "wf_1",
    type: "sequence",
    status: "running",
    children: [{ nodeId: "coder", type: "step", status: "running", children: [] }],
  };

  function settled(status: string): unknown {
    return {
      ...root,
      status,
      children: [{ nodeId: "coder", type: "step", status, children: [] }],
    };
  }

  /** A run whose ONE leaf carries `status`. One leaf because the pane picks its own default:
   *  `autoSelect` takes the node wanting attention, and `pending`, `skipped` and `ok` all rank
   *  last, so with two rank-last leaves the case would be asserting on whichever the walk
   *  reached first. */
  function oneLeaf(status: string): unknown {
    return { ...root, children: [{ nodeId: "verify", type: "step", status, children: [] }] };
  }

  async function note(
    status: string,
    opts: { parentless?: boolean; root?: unknown } = {},
  ): Promise<string> {
    const { body } = await paint(openRunView, status, { root, ...opts });
    return body.querySelector(".ev-d-empty")?.textContent ?? "";
  }

  // `gone` is the verdict for a step whose session KAS no longer holds, whatever removed it: the
  // cost prune, or a person by hand with the prune switched off. So the note names no cause.
  it("says a gone transcript's log is no longer stored and the run's result is kept, on either route", async () => {
    for (const parentless of [true, false]) {
      m.reads.set("wf_1:coder", { state: "gone" });
      const text = await note("completed", { parentless, root: settled("completed") });
      expect(text).toContain("This step's log is no longer stored.");
      expect(text).not.toMatch(/removed|fast|prune/i);
      expect(text).toContain("The run's result and timeline are kept");
      expect(text).toContain("captureOutput");
      expect(text).not.toContain("Waiting");
    }
  });

  // `unavailable` is the transient verdict, and it must not read as `gone`: the read could not be
  // COMPLETED, so it is worth asking again, where a gone transcript never will be.
  it("says an unavailable transcript could not be read, not that it is gone", async () => {
    m.reads.set("wf_1:coder", { state: "unavailable" });
    const text = await note("completed", { root: settled("completed") });
    expect(text).toContain("could not be read");
    expect(text).not.toContain("log was removed");
    expect(text).not.toContain("captureOutput");
  });

  // A `ready` read reaches the NOTE only with the slice empty and the read holding no blocks, which
  // is its own fact rather than a failure: the step ran and wrote nothing.
  it("says a ready read with no blocks means the step wrote nothing", async () => {
    m.reads.set("wf_1:coder", { state: "ready" });
    const text = await note("completed", { root: settled("completed") });
    expect(text).toContain("without producing a transcript");
    expect(text).not.toContain("captureOutput");
    expect(text).not.toContain("could not be read");
  });

  // While the read is in flight the pane says so rather than showing one of the settled answers,
  // which would be a verdict nothing has reached yet.
  it("says the transcript is loading while the read is in flight", async () => {
    m.reads.set("wf_1:coder", { state: "loading" });
    expect(await note("completed", { root: settled("completed") })).toContain("Loading this step");
  });

  // The DEFAULT arm, reached for a SETTLED step in the instant before its request exists: `repaint`
  // builds this note and only then fires `onShowNode`, which is what arms the read. So loading is
  // what is true there, and a verdict would report an answer nothing has reached yet.
  it("says loading for a settled step whose read this repaint is arming", async () => {
    const text = await note("completed", { root: settled("completed") });
    expect(text).toContain("Loading this step");
    expect(text).not.toContain("could not be read");
    expect(text).not.toContain("log was removed");
  });

  // The FOURTH arm, and the only one that is not the endpoint's own verdict: a 4xx means the server
  // refused the ADDRESS itself.
  it("says an unaddressable transcript is not named by the plan, not that it failed", async () => {
    m.reads.set("wf_1:coder", { state: "unaddressable" });
    const text = await note("completed", { root: settled("completed") });
    expect(text).toContain("the run's plan does not name it");
    expect(text).not.toContain("could not be read");
    expect(text).not.toContain("log was removed");
  });

  // IN FLIGHT is answered IN FULL and identically for both run populations, which is the collapse
  // itself: a live step's entries arrive on the RUN's own log, so there is no residency question
  // left to key a second sentence on and nothing about this pane is route-dependent.
  it("says a live step has not spoken yet, whoever launched it", async () => {
    for (const parentless of [true, false]) {
      expect(await note("running", { parentless })).toContain("Waiting for this step");
    }
  });

  // The same answer for the other IN-FLIGHT state, because `inFlight` spans three: a PAUSED step is
  // not producing output either, and the answer may not read as a verdict about its transcript.
  it("says the same for a paused step, never a verdict about its transcript", async () => {
    const text = await note("running", { root: oneLeaf("paused") });
    expect(text).toContain("Waiting for this step");
    expect(text).not.toContain("Loading");
    expect(text).not.toContain("log was removed");
  });

  // The FIRST question, asked ahead of every verdict because no read can change its answer: a
  // `pending` step opened no turn, so the pane may not claim it is working and may not claim a load
  // is in flight either. It has not begun.
  it("says a pending step has not started, never that it ran", async () => {
    const text = await note("running", { root: oneLeaf("pending") });
    expect(text).toContain("has not started");
    expect(text).not.toContain("Waiting");
    expect(text).not.toContain("Loading");
    expect(text).not.toContain("captureOutput");
  });

  // The other not-run state, and the one no wording can promise a future for: a branch that did not
  // run never will.
  it("says a skipped step produced nothing, never that it ran", async () => {
    const text = await note("completed", { root: oneLeaf("skipped") });
    expect(text).toContain("was skipped");
    expect(text).not.toContain("yet");
    expect(text).not.toContain("captureOutput");
  });
});

// A STEP'S TRANSCRIPT, FROM THE RUN'S OWN LOG.

describe("run view step transcripts", () => {
  /** A two-leaf plan naming this case's OWN leaves. TWO because the page hides its tree pane for
   *  a single row, and because the second one is the unstarted step the no-orphan-host rule is
   *  measured against. */
  const steps = (first: string, second: string): unknown => ({
    nodeId: "wf_1",
    type: "sequence",
    status: "running",
    children: [
      { nodeId: first, type: "step", status: "running", children: [] },
      { nodeId: second, type: "step", status: "pending", children: [] },
    ],
  });

  /** Let the lazy `import("./run-chat-steps.js")` resolve and this case's OWN path reach the
   *  pane. */
  async function painted(path: string): Promise<void> {
    for (let i = 0; i < 200 && !m.paint.has(path); i++) {
      await new Promise<void>((resolve) => {
        setTimeout(resolve, 1);
      });
    }
  }

  /** Poll until the pane has re-projected. A store append reaches this effect through the run
   *  log's own version signal, so the wait is for a real flush rather than a fixed number of
   *  drained microtasks. */
  async function reprojected(was: number): Promise<void> {
    for (let i = 0; i < 200 && m.projected.length === was; i++) {
      await new Promise<void>((resolve) => {
        setTimeout(resolve, 1);
      });
    }
  }

  it("renders a step's own entries in its own body", async () => {
    logStep("wf_1", "wf_1:build", "compiling");
    const { body } = await paint(openRunView, "running", { root: steps("build", "verify") });
    await painted("wf_1:build");

    const host = body.querySelector<HTMLElement>('.ev-d-body[data-path="wf_1:build"]');
    expect(host?.childElementCount).toBeGreaterThan(0);
    // One turn, two body entries (the text and the close). The `turn_open` is the turn's identity
    // rather than a row, which is why it is not among them.
    expect(host?.querySelector(".step-marker")?.textContent).toBe("wf_1:build:1:2");
    // The host has content, so no empty-note copy may claim anything about it.
    expect(body.querySelector<HTMLElement>(".ev-d-empty")?.hidden).toBe(true);
  });

  // The no-orphan-host rule: a step the log holds no turn for gets no host minted for it, or the
  // pane would carry an empty region per unstarted step.
  it("mints a host only for a step the log holds a turn for", async () => {
    logStep("wf_1", "wf_1:lint", "linting");
    const { body } = await paint(openRunView, "running", { root: steps("lint", "unstarted") });
    await painted("wf_1:lint");

    expect(m.paint.has("wf_1:lint")).toBe(true);
    expect(m.paint.has("wf_1:unstarted")).toBe(false);
    expect(body.querySelector('.ev-d-body[data-path="wf_1:unstarted"]')).toBeNull();
  });

  // A turn whose path names no node of THIS plan is dropped, so no orphan host is minted for it.
  // Two runs of one recipe share every path, so a log carrying a path this plan does not have is
  // the ordinary case rather than an edge.
  it("drops a turn whose node path this plan does not name", async () => {
    logStep("wf_1", "wf_1:mine", "mine");
    logStep("wf_1", "wf_1:absent", "not in this plan");
    const { body } = await paint(openRunView, "running", { root: steps("mine", "other") });
    await painted("wf_1:mine");

    expect(m.paint.has("wf_1:mine")).toBe(true);
    expect(m.paint.has("wf_1:absent")).toBe(false);
    expect(body.querySelector('.ev-d-body[data-path="wf_1:absent"]')).toBeNull();
  });

  // A CONTAINER hosts nothing (`transcript !== true`), so it is out by construction rather than by
  // a filter — and a host minted for one would be a region the pane can never fill.
  it("mints no host for a container", async () => {
    logStep("wf_1", "wf_1:loop", "container work");
    logStep("wf_1", "wf_1:loop:inner", "leaf work");
    const { body } = await paint(openRunView, "completed", {
      root: {
        nodeId: "wf_1",
        type: "sequence",
        status: "completed",
        children: [
          {
            nodeId: "loop",
            type: "repeat",
            status: "completed",
            children: [{ nodeId: "inner", type: "step", status: "completed", children: [] }],
          },
        ],
      },
    });
    await painted("wf_1:loop:inner");

    expect(m.paint.has("wf_1:loop:inner")).toBe(true);
    expect(m.paint.has("wf_1:loop")).toBe(false);
    expect(body.querySelector('.ev-d-body[data-path="wf_1:loop"]')).toBeNull();
  });

  // SEVERAL turns at one path is the normal answer for a healed step rather than an edge case: a
  // resume after a restart re-opens the same path as a NEW turn, so the log carries one closed turn
  // per attempt and the pane renders every one.
  it("paints every attempt of a healed step, not just the newest", async () => {
    logStep("wf_1", "wf_1:heal", "first attempt", { attempt: 1 });
    logStep("wf_1", "wf_1:heal", "second attempt", { attempt: 2 });
    const { body } = await paint(openRunView, "running", { root: steps("heal", "after") });
    await painted("wf_1:heal");

    expect(m.paint.get("wf_1:heal")?.turns).toBe(2);
    expect(
      body.querySelector<HTMLElement>('.ev-d-body[data-path="wf_1:heal"] .step-marker')
        ?.textContent,
    ).toBe("wf_1:heal:2:4");
  });

  // `live` is each turn's OWN `turn_close` absence and never the run's status, so one node's caret
  // says nothing about its siblings': a `parallel` node holds several open turns in one log, and a
  // settled step inside a running run is settled.
  it("marks a turn live from its own close, not from the run's status", async () => {
    logStep("wf_1", "wf_1:open", "still going", { live: true });
    await paint(openRunView, "running", { root: steps("open", "after") });
    await painted("wf_1:open");
    expect(m.paint.get("wf_1:open")?.live).toEqual([true]);

    // The SAME running run, with a step whose own turn is closed: `live` follows the turn's
    // `turn_close` and not the run's status, which is what makes a settled step inside a running
    // run render settled.
    m.paint.clear();
    m.projected.length = 0;
    logStep("wf_1", "wf_1:closed", "finished");
    await paint(openRunView, "running", { root: steps("closed", "after") });
    await painted("wf_1:closed");
    expect(m.paint.get("wf_1:closed")?.live).toEqual([false]);
  });

  // A live `turn_close` on a `tool_use` stop says KAS's `completed`: only the run read's `step_ends`,
  // graded under KAS's record of the node, can say the step hit the model-call limit, and the held
  // close is never replaced (a re-read of the same entry is a redelivery). The row grades the
  // step's NEWEST attempt only: an earlier attempt keeps the close it ended with.
  it("paints a step's newest turn with the run read's grade of the step", async () => {
    const toolUse = { outcome: "completed", stop_reason_raw: "tool_use" };
    logStep("wf_1", "wf_1:limited", "first attempt", {
      attempt: 1,
      close: { outcome: "interrupted" },
    });
    logStep("wf_1", "wf_1:limited", "working", { attempt: 2, close: toolUse });
    logStep("wf_1", "wf_1:handoff", "plan accepted", { close: toolUse });
    const root = {
      nodeId: "wf_1",
      type: "sequence",
      status: "running",
      children: [
        { nodeId: "limited", type: "step", status: "completed", children: [] },
        { nodeId: "handoff", type: "step", status: "completed", children: [] },
      ],
    };
    const { body } = await paint(openRunView, "running", {
      root,
      stepEnds: {
        "wf_1:limited": {
          outcome: "failed",
          failure_kind: "model_call_limit",
          failure_reason: "kiro-cli stopped this step at its model-call limit for one turn.",
        },
      },
    });
    await selectRow(body, "wf_1:limited");
    await painted("wf_1:limited");
    await selectRow(body, "wf_1:handoff");
    await painted("wf_1:handoff");

    expect(m.paint.get("wf_1:limited")?.closes).toEqual([
      "interrupted/",
      "failed/model_call_limit",
    ]);
    // A step KAS completed on a success signal has no row, so its turn keeps its own close.
    expect(m.paint.get("wf_1:handoff")?.closes).toEqual(["completed/"]);
  });

  // A step's prose GROWS after the first paint, and the pane has to follow it or the transcript is
  // only correct for entries that arrived before the tab was opened. The run log's own version
  // signal is what `installViewEffect` reads, so an append is the whole trigger.
  it("re-projects a step when an entry lands in its turn", async () => {
    logStep("wf_1", "wf_1:grow", "compiling", { live: true });
    const { body } = await paint(openRunView, "running", { root: steps("grow", "after") });
    await painted("wf_1:grow");
    const first = m.projected.length;

    appendRunEntry("wf_1", {
      id: "t-wf_1-wf_1:grow-1-2",
      turn: "t-wf_1-wf_1:grow-1",
      lane: "",
      kind: "text",
      payload: { text: "linking" },
      seq: 2,
      ts: 0,
    });
    await reprojected(first);

    expect(m.projected.length).toBeGreaterThan(first);
    expect(
      body.querySelector<HTMLElement>('.ev-d-body[data-path="wf_1:grow"] .step-marker')
        ?.textContent,
    ).toBe("wf_1:grow:1:2");
  });
});

// A step's grade is the run read's `step_ends` (the server records it once, in the run log), and
// the step pane and the step tree both read it there, so one run read keeps them together.
describe("a step's recorded grade", () => {
  const root = (status: string): unknown => ({
    nodeId: "wf_1",
    type: "sequence",
    status: "running",
    children: [
      { nodeId: "declined", type: "step", status, children: [] },
      { nodeId: "limited", type: "step", status, children: [] },
    ],
  });
  const limit = {
    outcome: "failed",
    failure_kind: "model_call_limit",
    failure_reason: "kiro-cli stopped this step at its model-call limit for one turn.",
  };
  let unhold: (() => void) | undefined;

  afterEach(() => {
    unhold?.();
    unhold = undefined;
    forgetRun("wf_1");
  });

  function rowState(body: HTMLElement, path: string): string | null | undefined {
    openDockPanel(body);
    return body.querySelector(`.ev-row[data-path="${path}"]`)?.getAttribute("data-state");
  }

  async function until(done: () => boolean): Promise<void> {
    for (let i = 0; i < 200 && !done(); i++) {
      await new Promise<void>((resolve) => {
        setTimeout(resolve, 1);
      });
    }
  }

  /** Answer the next run read with `ends` as its `step_ends`, re-read the held runs, and wait for
   *  the read to land. */
  async function rereadWith(ends: Record<string, unknown>): Promise<void> {
    const was = m.projected.length;
    m.reply.current = {
      ...(m.reply.current as RunInspectReply),
      step_ends: ends,
    } as RunInspectReply;
    rereadHeldRuns();
    await until(() => m.projected.length > was);
  }

  it("paints a refused step KAS completed as completed, with no declined note", async () => {
    logStep("wf_1", "wf_1:declined", "no", {
      close: { outcome: "refused", refusal: { category: "x" } },
    });
    const { body } = await paint(openRunView, "running", {
      root: root("completed"),
      stepEnds: { "wf_1:declined": { outcome: "completed" } },
    });
    await until(() => m.paint.has("wf_1:declined"));

    expect(m.paint.get("wf_1:declined")?.closes).toEqual(["completed/"]);
    expect(rowState(body, "wf_1:declined")).toBe("ok");
  });

  it("the pane and the tree follow the run re-read after a missed refused-but-completed grade", async () => {
    unhold = registerRunStateDemand((id) => id === "wf_1", "tree");
    logStep("wf_1", "wf_1:declined", "no", {
      close: { outcome: "refused", refusal: { category: "x" } },
    });
    const { body } = await paint(openRunView, "running", {
      root: root("completed"),
      stepEnds: { "wf_1:declined": { outcome: "refused" } },
    });
    await until(() => m.paint.has("wf_1:declined"));
    expect(m.paint.get("wf_1:declined")?.closes).toEqual(["refused//declined"]);
    expect(rowState(body, "wf_1:declined")).toBe("fail");

    await rereadWith({ "wf_1:declined": { outcome: "completed" } });
    await until(() => rowState(body, "wf_1:declined") === "ok");

    expect(m.paint.get("wf_1:declined")?.closes).toEqual(["completed/"]);
    expect(rowState(body, "wf_1:declined")).toBe("ok");
  });

  it("the pane and the tree follow the run re-read after a missed model-call-limit grade", async () => {
    unhold = registerRunStateDemand((id) => id === "wf_1", "tree");
    logStep("wf_1", "wf_1:limited", "working", {
      close: { outcome: "completed", stop_reason_raw: "tool_use" },
    });
    const { body } = await paint(openRunView, "running", { root: root("completed"), stepEnds: {} });
    await selectRow(body, "wf_1:limited");
    await until(() => m.paint.has("wf_1:limited"));
    expect(m.paint.get("wf_1:limited")?.closes).toEqual(["completed/"]);
    expect(rowState(body, "wf_1:limited")).toBe("ok");

    await rereadWith({ "wf_1:limited": limit });
    await until(() => rowState(body, "wf_1:limited") === "fail");

    expect(m.paint.get("wf_1:limited")?.closes).toEqual(["failed/model_call_limit"]);
    expect(rowState(body, "wf_1:limited")).toBe("fail");
  });

  it("a second re-read follows a grade the first did not carry yet", async () => {
    unhold = registerRunStateDemand((id) => id === "wf_1", "tree");
    logStep("wf_1", "wf_1:limited", "working", {
      close: { outcome: "completed", stop_reason_raw: "tool_use" },
    });
    const { body } = await paint(openRunView, "running", { root: root("completed"), stepEnds: {} });
    await selectRow(body, "wf_1:limited");
    await until(() => m.paint.has("wf_1:limited"));

    await rereadWith({});
    expect(m.paint.get("wf_1:limited")?.closes).toEqual(["completed/"]);
    expect(rowState(body, "wf_1:limited")).toBe("ok");

    await rereadWith({ "wf_1:limited": limit });
    await until(() => rowState(body, "wf_1:limited") === "fail");

    expect(m.paint.get("wf_1:limited")?.closes).toEqual(["failed/model_call_limit"]);
    expect(rowState(body, "wf_1:limited")).toBe("fail");
  });
});

// THE STEP READ: `GET /api/runs/{id}/steps?path=`, the fallback for a step whose turn the run's
// log does not hold — a step that opened and closed entirely inside a connection gap, or a client
// that missed its close.

describe("run view step reads", () => {
  const oneStep = (status: string): unknown => oneNamedStep("coder", status);

  /** One leaf under the run's own root, named by the case so a log written for one case cannot
   *  reach another's pane (the transcripts group above states why every case shares the run id). */
  const oneNamedStep = (nodeId: string, status: string): unknown => ({
    nodeId: "wf_1",
    type: "sequence",
    status,
    children: [{ nodeId, type: "step", status, children: [] }],
  });

  /** A two-leaf plan: `first` is the step the reader watches, `second` the one that picks up
   *  after it. */
  const twoLeaves = (first: string, second: string): unknown => ({
    nodeId: "wf_1",
    type: "sequence",
    status: "running",
    children: [
      { nodeId: "coder", type: "step", status: first, children: [] },
      { nodeId: "verify", type: "step", status: second, children: [] },
    ],
  });

  // THE ARM, and the case every gate below is measured against: a settled leaf the log holds NO
  // turn for is exactly what the read exists for.
  it("arms a read for a settled step with no turn in the log", async () => {
    await paint(openRunView, "completed", { root: oneStep("completed") });
    expect(m.requested).toEqual(["wf_1:coder"]);
    expect(m.reread).toEqual([]);
  });

  // GATE 1. A step with no execution behind it has nothing to load, so the round trip would be
  // spent being told what the note already answers locally.
  it("arms no read for a step that never ran", async () => {
    for (const status of ["pending", "skipped"]) {
      m.requested.length = 0;
      await paint(openRunView, "running", { root: oneStep(status) });
      expect(m.requested).toEqual([]);
    }
  });

  // GATE 2. A live step's later entries reach the pane on the run's own log, but what it printed
  // before this page held the log arrives only through a read: a step stalled for minutes (a
  // throttled model) sends no next entry to reveal the gap. The server answers it from the run's
  // log; a transient miss is retried by the ladder cases below.
  it("reads a step still in flight once when the page holds none of it", async () => {
    for (const [i, status] of ["running", "paused"].entries()) {
      m.requested.length = 0;
      // A fresh tab per status: the mocked request has no no-refetch gate, so a cached `live0`
      // painted on the second show would be asked for again.
      showRun("wf_none");
      forgetRun("wf_1");
      await paint(openRunView, "running", { root: oneNamedStep(`live${String(i)}`, status) });
      expect(m.requested).toEqual([`wf_1:live${String(i)}`]);
    }
  });

  it("reads nothing for a step in flight whose turn the page holds", async () => {
    logStep("wf_1", "wf_1:streaming", "working", { live: true });
    await paint(openRunView, "running", { root: oneNamedStep("streaming", "running") });
    expect(m.requested).toEqual([]);
    expect(m.reread).toEqual([]);
  });

  // A transient miss moves neither the shown path nor its state, so only the ladder asks again.
  describe("after a transient miss", () => {
    beforeEach(() => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    /** What `fetchStep`'s `finally` does with an answer: record the verdict, bump the version. */
    async function answer(path: string, state: "unavailable" | "ready"): Promise<void> {
      m.reads.set(path, { state });
      stepTranscriptVersion.value = stepTranscriptVersion.peek() + 1;
      for (let i = 0; i < 20; i++) {
        await Promise.resolve();
      }
    }

    it("asks again for a running step whose catch-up failed, until one answers", async () => {
      await paint(openRunView, "running", { root: oneNamedStep("retry1", "running") });
      expect(m.requested).toEqual(["wf_1:retry1"]);

      await answer("wf_1:retry1", "unavailable");
      vi.advanceTimersByTime(999);
      expect(m.requested).toHaveLength(1);
      vi.advanceTimersByTime(1);
      expect(m.requested).toEqual(["wf_1:retry1", "wf_1:retry1"]);

      await answer("wf_1:retry1", "ready");
      vi.advanceTimersByTime(60_000);
      expect(m.requested).toHaveLength(2);

      // A later miss is a new question, back on the first rung.
      await answer("wf_1:retry1", "unavailable");
      vi.advanceTimersByTime(1000);
      expect(m.requested).toHaveLength(3);
    });

    it("stops after three retries", async () => {
      await paint(openRunView, "running", { root: oneNamedStep("retry2", "running") });
      for (const delay of [1000, 2000, 4000, 8000]) {
        await answer("wf_1:retry2", "unavailable");
        vi.advanceTimersByTime(delay);
      }
      expect(m.requested).toHaveLength(4);
    });

    // Output streamed after the tab opened says nothing about what the step printed before it.
    it("keeps asking for the step's earlier output after new output arrives", async () => {
      await paint(openRunView, "running", { root: oneNamedStep("retry3", "running") });
      await answer("wf_1:retry3", "unavailable");
      logStep("wf_1", "wf_1:retry3", "printed meanwhile", { live: true, attempt: 2 });
      for (let i = 0; i < 20; i++) {
        await Promise.resolve();
      }
      vi.advanceTimersByTime(1000);
      expect(m.requested).toEqual(["wf_1:retry3", "wf_1:retry3"]);

      await answer("wf_1:retry3", "ready");
      vi.advanceTimersByTime(60_000);
      expect(m.requested).toHaveLength(2);
    });

    // An answered catch-up owes nothing, so the settled step's missing close takes the re-read.
    it("re-reads a step whose catch-up answered once it settles with its close missing", async () => {
      await paint(openRunView, "running", { root: oneNamedStep("unclosed", "running") });
      logStep("wf_1", "wf_1:unclosed", "adopted", { live: true });
      await answer("wf_1:unclosed", "ready");
      m.reply.current = {
        workflowId: "wf_1",
        state: {
          workflowId: "wf_1",
          status: "completed",
          root: oneNamedStep("unclosed", "completed"),
        },
      } satisfies RunInspectReply;
      invalidateRun("wf_1");
      for (let i = 0; i < 20; i++) {
        await Promise.resolve();
      }
      expect(m.requested).toEqual(["wf_1:unclosed"]);
      expect(m.reread).toEqual(["wf_1:unclosed"]);
    });

    it("asks again when the reader returns to a step that printed after its retries ran out", async () => {
      const { body } = await paint(openRunView, "running", {
        root: {
          nodeId: "wf_1",
          type: "sequence",
          status: "running",
          children: [
            { nodeId: "back", type: "step", status: "running", children: [] },
            { nodeId: "away", type: "step", status: "completed", children: [] },
          ],
        },
      });
      await answer("wf_1:back", "unavailable");
      for (const delay of [1000, 2000, 4000]) {
        vi.advanceTimersByTime(delay);
        await answer("wf_1:back", "unavailable");
      }
      expect(m.requested).toHaveLength(4);
      logStep("wf_1", "wf_1:back", "printed meanwhile", { live: true, attempt: 2 });
      const pick = async (path: string): Promise<void> => {
        await openRunDockPanel(body);
        body.querySelector<HTMLElement>(`.ev-row[data-path="${path}"] > .ev-row-main`)?.click();
        for (let i = 0; i < 20; i++) {
          await Promise.resolve();
        }
      };
      await pick("wf_1:away");
      await pick("wf_1:back");
      expect(m.requested.slice(4)).toEqual(["wf_1:away", "wf_1:back"]);
    });

    // A new hole is a new question, so its failed repair gets three retries of its own even after
    // the catch-up's ladder ran out.
    it("gives a later hole all three retries after the catch-up's ran out", async () => {
      const turn = "t-wf_1-wf_1:retry5-1";
      const text = (seq: number): Entry => ({
        id: `${turn}-${String(seq)}`,
        turn,
        lane: "",
        kind: "text",
        payload: { text: "more" },
        seq,
        ts: 0,
      });
      const flush = async (): Promise<void> => {
        for (let i = 0; i < 20; i++) {
          await Promise.resolve();
        }
      };
      await paint(openRunView, "running", { root: oneNamedStep("retry5", "running") });
      await answer("wf_1:retry5", "unavailable");
      for (const delay of [1000, 2000, 4000]) {
        vi.advanceTimersByTime(delay);
        await answer("wf_1:retry5", "unavailable");
      }
      expect(m.requested).toHaveLength(4);
      logStep("wf_1", "wf_1:retry5", "printed meanwhile", { live: true });
      await flush();
      for (let seq = 2; seq < 6; seq++) {
        appendRunEntry("wf_1", text(seq));
        await flush();
        vi.advanceTimersByTime(8000);
      }
      expect(m.requested).toHaveLength(4);

      // A seq gap holes the turn and its repair read fails: the ladder starts over at three.
      appendRunEntry("wf_1", text(9));
      await flush();
      expect(m.reread).toEqual(["wf_1:retry5"]);
      await answer("wf_1:retry5", "unavailable");
      for (const delay of [1000, 2000, 4000]) {
        vi.advanceTimersByTime(delay);
        await answer("wf_1:retry5", "unavailable");
      }
      expect(m.requested).toHaveLength(7);
    });

    it("asks nothing for a step the reader has left", async () => {
      const { body } = await paint(openRunView, "running", {
        root: {
          nodeId: "wf_1",
          type: "sequence",
          status: "running",
          children: [
            { nodeId: "left", type: "step", status: "running", children: [] },
            { nodeId: "next", type: "step", status: "completed", children: [] },
          ],
        },
      });
      expect(m.requested).toEqual(["wf_1:left"]);
      await answer("wf_1:left", "unavailable");
      // A step that needs its own read, which its selection issues once.
      await openRunDockPanel(body);
      body.querySelector<HTMLElement>('.ev-row[data-path="wf_1:next"] > .ev-row-main')?.click();
      for (let i = 0; i < 20; i++) {
        await Promise.resolve();
      }
      vi.advanceTimersByTime(60_000);
      expect(m.requested).toEqual(["wf_1:left", "wf_1:next"]);
    });
  });

  // ...and gate 2 is a DEFERRAL, not a refusal, which is the half a path-keyed guard loses.
  it("arms the read when the step the reader picked settles where it stands", async () => {
    const { body } = await paint(openRunView, "running", {
      root: twoLeaves("running", "pending"),
    });
    // The in-flight read is gate 2's own case.
    expect(m.requested).toEqual(["wf_1:coder"]);
    m.requested.length = 0;

    // The reader's own gesture. A row is an ordinary `treeitem` whose click selects it
    // (`exec-view/tree.ts`), so this is the real pin rather than a reach into state.
    await openRunDockPanel(body);
    body.querySelector<HTMLElement>('.ev-row[data-path="wf_1:coder"] > .ev-row-main')?.click();
    await Promise.resolve();
    expect(m.requested).toEqual([]);

    // One ordinary refetch: the first step finished and the second picked up. Same run, same page,
    // same selection — and `autoSelect` would have MOVED to the now-running `verify`, so the pin is
    // what keeps `coder` on screen.
    m.reply.current = {
      workflowId: "wf_1",
      state: { workflowId: "wf_1", status: "running", root: twoLeaves("completed", "running") },
    } satisfies RunInspectReply;
    invalidateRun("wf_1");
    for (let i = 0; i < 5; i++) {
      await Promise.resolve();
    }

    expect(body.querySelector<HTMLElement>(".ev-d-title")?.textContent).toBe("coder");
    // EXACTLY one, which is the other half: arming per repaint would re-ask on every frame of a
    // live run, and `unavailable` is a verdict a repeat ask retries. `verify`'s dock row reads its
    // line from the run read, not a transcript.
    expect(m.requested).toEqual(["wf_1:coder"]);
  });

  // GATE 3, and the one that makes the log the SOURCE rather than a preference: the turn is already
  // held and settled, so asking would fetch a second copy of what is on screen. Neither verb fires
  // — not the request, and not the re-read either.
  it("arms nothing when the log already holds the step's settled turn", async () => {
    logStep("wf_1", "wf_1:held", "compiled");
    await paint(openRunView, "completed", { root: oneNamedStep("held", "completed") });
    expect(m.requested).toEqual([]);
    expect(m.reread).toEqual([]);
  });

  // THE SECOND ARM: a turn the log holds with NO `turn_close` while `inspect` reports the node
  // settled is a client that missed the close, and it would otherwise read live for the tab's life.
  it("re-reads a settled step whose turn is missing its close", async () => {
    logStep("wf_1", "wf_1:reopen", "no close arrived", { live: true });
    await paint(openRunView, "completed", { root: oneNamedStep("reopen", "completed") });
    expect(m.reread).toEqual(["wf_1:reopen"]);
    expect(m.requested).toEqual([]);
  });

  // GATE 4. A container hosts no transcript, so there is nothing to read for it — and it must not
  // be asked about, because the endpoint answers 404 for a path that names no STEP.
  it("arms no read for a container the reader selects", async () => {
    const { body } = await paint(openRunView, "completed", {
      root: {
        nodeId: "wf_1",
        type: "sequence",
        status: "completed",
        children: [
          {
            nodeId: "loop",
            type: "repeat",
            status: "completed",
            children: [{ nodeId: "coder", type: "step", status: "completed", children: [] }],
          },
        ],
      },
    });
    m.requested.length = 0;

    // The root sequence is the run's own header rather than a row, so `wf_1:loop` is the container
    // on screen.
    await openRunDockPanel(body);
    const head = body.querySelector<HTMLElement>('.ev-row[data-path="wf_1:loop"] > .ev-row-main');
    expect(head).not.toBeNull();
    head?.click();
    await Promise.resolve();
    expect(m.requested).toEqual([]);
  });

  // A RESOLVED read has to repaint the pane, and its VERDICT is what this signal carries: the
  // entries the same answer adopted bump the run log's own version, so the two halves reach the
  // page on two channels.
  it("repaints when a read's verdict resolves after the first paint", async () => {
    const { body } = await paint(openRunView, "completed", { root: oneStep("completed") });
    expect(body.querySelector<HTMLElement>(".ev-d-empty")?.textContent).toContain(
      "Loading this step",
    );

    m.reads.set("wf_1:coder", { state: "ready" });
    stepTranscriptVersion.value = stepTranscriptVersion.peek() + 1;
    for (let i = 0; i < 20; i++) {
      await Promise.resolve();
    }

    expect(body.querySelector<HTMLElement>(".ev-d-empty")?.textContent).toContain(
      "without producing a transcript",
    );
  });

  // Every read is dropped when the page mounts. The on-demand reads go with the page, which is the
  // cache's whole bound: a run tab retargeting or closing is the one moment a step's answer stops
  // being wanted.
  it("drops every read on mount", async () => {
    await paint(openRunView, "completed", { root: oneStep("completed") });
    expect(m.cleared.count).toBeGreaterThan(0);
  });
});

// The affordance: a real anchor into the launching conversation, rendered only where there is a
// conversation to name.
describe("run view empty step action", () => {
  const root = {
    nodeId: "wf_1",
    type: "sequence",
    status: "completed",
    children: [{ nodeId: "coder", type: "step", status: "completed", children: [] }],
  };

  it("offers a link to the launching chat when one is known", async () => {
    m.parentChat.current = "c-1";
    const { body } = await paint(openRunView, "completed", {
      parentless: false,
      root,
    });
    const link = body.querySelector<HTMLAnchorElement>(".ev-d-link");
    expect(link?.getAttribute("href")).toBe("/chat/c-1");
    expect(link?.textContent).toContain("Open the conversation");
    expect(body.querySelector<HTMLElement>(".ev-d-empty-action")?.hidden).toBe(false);
  });

  // THE CASE A COPY STRING MUST NOT OVER-CLAIM ON. A cold client reaching a finished chat-parented
  // run through a bare `/run/{id}` link can prove the run WAS chat-parented and cannot name the
  // chat, so it gets the sentence and no door.
  it("offers no link when the launching chat is unknown", async () => {
    const { body } = await paint(openRunView, "completed", {
      parentless: false,
      root,
    });
    expect(body.querySelector(".ev-d-link")).toBeNull();
    expect(body.querySelector<HTMLElement>(".ev-d-empty-action")?.hidden).toBe(true);
    // ...and the note still stands on its own. It is the READ's verdict now, which is what makes
    // the note and the door independent: the door needs a launching chat, the sentence does not.
    expect(body.querySelector(".ev-d-empty")?.textContent).toContain("Loading this step");
  });

  it("offers no link on a parentless run", async () => {
    m.parentChat.current = "";
    const { body } = await paint(openRunView, "completed", { root });
    expect(body.querySelector(".ev-d-link")).toBeNull();
  });

  /** Click the link and report whether the APP's own handler cancelled the event, without
   *  letting the browser act on it. */
  function clickLink(link: HTMLElement | null, init: MouseEventInit = {}): boolean {
    let prevented = false;
    const guard = (e: Event): void => {
      prevented = e.defaultPrevented;
      e.preventDefault();
    };
    document.addEventListener("click", guard);
    try {
      link?.dispatchEvent(
        new MouseEvent("click", { bubbles: true, cancelable: true, button: 0, ...init }),
      );
    } finally {
      document.removeEventListener("click", guard);
    }
    return prevented;
  }

  it("opens the conversation on a plain click", async () => {
    m.parentChat.current = "c-1";
    const { body } = await paint(openRunView, "completed", {
      parentless: false,
      root,
    });
    expect(clickLink(body.querySelector(".ev-d-link"))).toBe(true);
    expect(m.tabbed).toEqual([{ kind: "chat", ref: "c-1" }]);
  });

  // The middle-click / modified-click escape: a reader asking the BROWSER to open it gets the
  // browser's behaviour, which is what the real `href` is for.
  it("stands aside for a modified click", async () => {
    m.parentChat.current = "c-1";
    const { body } = await paint(openRunView, "completed", {
      parentless: false,
      root,
    });
    expect(clickLink(body.querySelector(".ev-d-link"), { metaKey: true })).toBe(false);
    expect(m.tabbed).toEqual([]);
  });

  it("stands aside for a middle click", async () => {
    m.parentChat.current = "c-1";
    const { body } = await paint(openRunView, "completed", {
      parentless: false,
      root,
    });
    expect(clickLink(body.querySelector(".ev-d-link"), { button: 1 })).toBe(false);
    expect(m.tabbed).toEqual([]);
  });

  // `detail.ts` guards its slot on element IDENTITY, and re-seating a node BLURS it, so a fresh
  // element per render would drop focus out of the link several times a minute on a live run.
  it("returns the same element across repaints", async () => {
    m.parentChat.current = "c-1";
    const { body, tab } = await paint(openRunView, "running", {
      parentless: false,
      root: {
        ...root,
        status: "running",
        children: [{ nodeId: "coder", type: "step", status: "running", children: [] }],
      },
    });
    const before = body.querySelector(".ev-d-link");
    expect(before).not.toBeNull();
    showRun(tab.id);
    refreshRun(tab.id);
    for (let i = 0; i < 10; i++) {
      await Promise.resolve();
    }
    expect(body.querySelector(".ev-d-link")).toBe(before);
  });
});

// The activation half and the fetch half. Leaving the two `invalidate*` calls in `showRun` would
// double-fetch on every run activation, since the dispatcher now calls `refresh` immediately after
// `onShow`.

describe("showRun and refreshRun", () => {
  it("showRun fetches nothing", () => {
    showRun("wf_show");

    expect(invalidateRun).not.toHaveBeenCalled();
  });

  it("refreshRun reads the run, whose read carries its controls, unless a read of it is out", async () => {
    showRun("wf_refresh");
    refreshRun("wf_refresh");
    refreshRun("wf_refresh");
    // The reads wait for the stream to answer the tab's ask for the run.
    for (let i = 0; i < 10; i++) {
      await Promise.resolve();
    }

    const reads = vi
      .mocked(apiGetOrError)
      .mock.calls.filter(([path]) => path.split("?")[0] === "/api/runs/wf_refresh");
    expect(reads).toHaveLength(1);
  });
});

// `.page-content` is ONE scroller for every run tab, so each run keeps its own offset.
describe("the page's scroll position", () => {
  function steps(id: string): unknown {
    return {
      nodeId: id,
      type: "sequence",
      status: "completed",
      children: Array.from({ length: 40 }, (_, i) => ({
        nodeId: `${id}-step-${String(i)}`,
        type: "step",
        status: "completed",
        agentName: "wf-coder",
        children: [],
        // The shown step's results are what the page scrolls, so the first one is long.
        ...(i === 0
          ? {
              artifacts: Object.fromEntries(
                Array.from({ length: 40 }, (_, k) => [`part-${String(k)}`, `result ${String(k)}`]),
              ),
            }
          : {}),
      })),
    };
  }

  /** Two agent steps with no results, so each step's page is its transcript alone. */
  function transcriptSteps(id: string): unknown {
    return {
      nodeId: id,
      type: "sequence",
      status: "completed",
      children: [0, 1].map((i) => ({
        nodeId: `${id}-step-${String(i)}`,
        type: "step",
        status: "completed",
        agentName: "wf-coder",
        children: [],
      })),
    };
  }

  function scroller(): HTMLElement {
    const el = document.querySelector<HTMLElement>("[id='run-view'] > .page-content");
    if (el === null) {
      throw new Error("no .page-content");
    }
    return el;
  }

  /** Two frames: the scroll event is dispatched in the rendering step, and the offset is
   *  recorded from it. */
  async function frames(): Promise<void> {
    for (let i = 0; i < 2; i++) {
      await new Promise<void>((resolve) => {
        requestAnimationFrame(() => {
          resolve();
        });
      });
    }
  }

  /** Activate a run tab the way the factory does, and wait for its page. */
  async function activate(id: string): Promise<void> {
    showRun(id);
    refreshRun(id);
    await vi.waitFor(() => {
      expect(document.getElementById("run-body")?.textContent).toContain(`${id}-step-`);
    });
  }

  beforeEach(() => {
    const ids = [
      "wf_scroll_a",
      "wf_scroll_b",
      "wf_shrink_a",
      "wf_shrink_b",
      "wf_steps",
      "wf_shrink_c",
      "wf_prune_a",
      "wf_prune_b",
    ];
    m.runTabs.refs = [...ids, "wf_tx"];
    const replies = new Map(
      [
        ...ids.map((id) => ({ id, root: steps(id) })),
        { id: "wf_tx", root: transcriptSteps("wf_tx") },
      ].map(({ id, root }) => [
        `/api/runs/${id}`,
        { workflowId: id, state: { workflowId: id, status: "completed", root } },
      ]),
    );
    vi.mocked(apiGetOrError).mockImplementation((path: string) => {
      const data = replies.get(path.split("?")[0] ?? path);
      return Promise.resolve(
        data === undefined
          ? { ok: false, status: 0, data: null, error: "" }
          : { ok: true, status: 200, data, error: "" },
      );
    });
  });

  // ONCE for the block: the module binds its follower to the first page it finds, as the app's one
  // page, so a page rebuilt per case would leave every later case scrolling a detached box.
  beforeAll(() => {
    document.body.replaceChildren();
    const view = document.createElement("div");
    view.id = "run-view";
    view.style.cssText = "display:flex;flex-direction:column;height:300px;width:900px";
    const content = document.createElement("div");
    content.className = "page-content";
    content.style.cssText = "flex:1 1 0;min-height:0;overflow-y:auto";
    const body = document.createElement("div");
    body.id = "run-body";
    content.appendChild(body);
    view.appendChild(content);
    const resume = document.createElement("button");
    resume.id = "run-scroll-bottom";
    resume.className = "hidden";
    // Out of flow, as the app's stylesheet places it, so its own show and hide resize nothing.
    resume.style.position = "absolute";
    resume.appendChild(document.createElement("span"));
    content.appendChild(resume);
    const execDock = document.createElement("div");
    execDock.id = "run-exec-dock";
    view.appendChild(execDock);
    const dock = document.createElement("div");
    dock.id = "run-dock";
    document.body.append(view, dock);
  });

  afterAll(() => {
    document.body.replaceChildren();
  });

  /** The reader's own scroll: the wheel says whose it is, then the position it reaches. */
  function readerScrollTo(top: number): void {
    scroller().dispatchEvent(
      new WheelEvent("wheel", { deltaY: top < scroller().scrollTop ? -1 : 1 }),
    );
    scroller().scrollTop = top;
  }

  function bottom(): number {
    return scroller().scrollHeight - scroller().clientHeight;
  }

  // Autoscroll like the chat: a run opens at its live edge, and a reader who scrolled up is put back
  // where they were.
  it("opens each run at its live edge and lands a reader where they left it", async () => {
    await activate("wf_scroll_a");
    await frames();
    expect(scroller().scrollHeight).toBeGreaterThan(scroller().clientHeight + 800);
    expect(scroller().scrollTop).toBe(bottom());
    readerScrollTo(300);
    await frames();
    await activate("wf_scroll_b");
    await frames();
    expect(scroller().scrollTop).toBe(bottom());
    await activate("wf_scroll_a");
    await frames();
    expect(scroller().scrollTop).toBe(300);
    expect(document.getElementById("run-scroll-bottom")?.classList.contains("hidden")).toBe(false);
    await activate("wf_scroll_b");
    await frames();
    expect(scroller().scrollTop).toBe(bottom());
  });

  // No size change moves a reader between Reading and Following: a shrink that brings the end near a reader who
  // scrolled up leaves them Reading, and the run parks and restores that state.
  it("keeps a reader the shrink brought near the end Reading across a run switch", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    await activate("wf_shrink_a");
    await frames();
    const body = document.getElementById("run-body");
    if (body === null) {
      throw new Error("no #run-body");
    }
    const spacer = document.createElement("div");
    spacer.style.height = "250px";
    body.appendChild(spacer);
    await frames();
    vi.advanceTimersByTime(800);
    await frames();
    const parkedAt = bottom() - 300;
    readerScrollTo(parkedAt);
    await frames();
    vi.advanceTimersByTime(350);
    await frames();
    const resume = document.getElementById("run-scroll-bottom");
    expect(resume?.classList.contains("hidden"), "the premise: Reading").toBe(false);
    spacer.remove();
    await frames();
    await frames();
    expect([scroller().scrollTop, resume?.classList.contains("hidden")]).toEqual([parkedAt, false]);

    await activate("wf_shrink_b");
    await frames();
    await activate("wf_shrink_a");
    await frames();
    const back = scroller().scrollTop;
    const more = document.createElement("div");
    more.style.height = "400px";
    body.appendChild(more);
    await frames();

    expect({
      shown: resume?.classList.contains("hidden") === false,
      kept: scroller().scrollTop === back,
    }).toEqual({
      shown: true,
      kept: true,
    });
  });

  // A step pick swaps the page's subject in place: the step left keeps its own position, and the
  // step shown gets its own page height, so a short step after a long one never opens on blank space.
  it("gives each step its own page height and position across a step pick", async () => {
    await activate("wf_steps");
    await frames();
    await openRunDockPanel(document.body);
    await settledOpen(document.body);
    const longEnd = bottom();
    expect(longEnd, "the premise: the first step's page overflows").toBeGreaterThan(400);
    const readAt = longEnd - 100;
    readerScrollTo(readAt);
    await frames();

    pickStep("wf_steps:wf_steps-step-1");
    await frames();
    await frames();
    const port = scroller().getBoundingClientRect();
    const detail = document.querySelector(".ev-pane-detail")?.getBoundingClientRect();
    if (detail === undefined) {
      throw new Error("no detail pane");
    }
    // Where the short step's content ends in the scroller's own coordinates; past it is blank.
    const contentEnd = detail.bottom - port.top + scroller().scrollTop;
    // A step never shown before opens Following, at its own end, as a run tab opens.
    expect({
      atOwnEnd: scroller().scrollTop === bottom(),
      blankRange: scroller().scrollHeight > Math.max(scroller().clientHeight, contentEnd + 40),
    }).toEqual({ atOwnEnd: true, blankRange: false });

    pickStep("wf_steps:wf_steps-step-0");
    await frames();
    await frames();
    expect(scroller().scrollTop).toBe(readAt);
  });

  // A step whose page is its transcript is rebuilt from the log when shown again, and the rebuild
  // lands before the parked position is restored, or the restore clamps to the short page left.
  it("restores a revisited step whose page is its rebuilt transcript", async () => {
    logStep(
      "wf_tx",
      "wf_tx:wf_tx-step-0",
      Array.from({ length: 120 }, (_, i) => `line ${String(i)}`).join("\n"),
    );
    logStep("wf_tx", "wf_tx:wf_tx-step-1", "done");
    await activate("wf_tx");
    await vi.waitFor(() => {
      expect(
        document.querySelector('.ev-d-body[data-path="wf_tx:wf_tx-step-0"] .step-text'),
      ).not.toBeNull();
    });
    await frames();
    await openRunDockPanel(document.body);
    await settledOpen(document.body);
    const longEnd = bottom();
    expect(longEnd, "the premise: the long transcript overflows").toBeGreaterThan(400);
    const readAt = longEnd - 100;
    readerScrollTo(readAt);
    await frames();

    pickStep("wf_tx:wf_tx-step-1");
    await vi.waitFor(() => {
      expect(
        document.querySelector('.ev-d-body[data-path="wf_tx:wf_tx-step-1"] .step-text'),
      ).not.toBeNull();
    });
    await frames();
    await frames();
    const port = scroller().getBoundingClientRect();
    const detail = document.querySelector(".ev-pane-detail")?.getBoundingClientRect();
    if (detail === undefined) {
      throw new Error("no detail pane");
    }
    const contentEnd = detail.bottom - port.top + scroller().scrollTop;
    expect(
      scroller().scrollHeight > Math.max(scroller().clientHeight, contentEnd + 40),
      "the short step shows a blank range",
    ).toBe(false);

    pickStep("wf_tx:wf_tx-step-0");
    await frames();
    await frames();
    expect(scroller().scrollTop).toBe(readAt);
  });

  // A closed run tab takes its parked positions with it, so the run opened again starts fresh.
  it("forgets a run's positions when its tab closes", async () => {
    await activate("wf_prune_a");
    await frames();
    readerScrollTo(300);
    await frames();
    await activate("wf_prune_b");
    await frames();
    m.runTabs.close("wf_prune_a");
    m.runTabs.refs.push("wf_prune_a");
    await activate("wf_prune_a");
    await frames();
    expect(scroller().scrollTop).toBe(bottom());
  });

  // The clamp floor holds the page's height through a shrink only until the follower answers it, so a
  // step whose own content shrinks ends at that content.
  it("lowers the page to a step's content when the step's content shrinks", async () => {
    await activate("wf_shrink_c");
    await frames();
    expect(bottom(), "the premise: the step's page overflows").toBeGreaterThan(400);
    const items = [...document.querySelectorAll(".ev-r-item")];
    for (const item of items.slice(2)) {
      item.remove();
    }
    await frames();
    await frames();
    const port = scroller().getBoundingClientRect();
    const results = document.querySelector(".ev-results")?.getBoundingClientRect();
    if (results === undefined) {
      throw new Error("no results region");
    }
    const contentEnd = results.bottom - port.top + scroller().scrollTop;
    expect(scroller().scrollHeight).toBeLessThanOrEqual(
      Math.max(scroller().clientHeight, contentEnd + 40),
    );
  });
});

/** A click on a step's row in the open dock panel, the way a reader picks the step the page shows. */
function pickStep(path: string): void {
  const row = document.querySelector<HTMLElement>(`.ev-row[data-path="${path}"] > .ev-row-main`);
  if (row === null) {
    throw new Error(`no step row ${path}`);
  }
  row.click();
}
