// The master switch going ON writes the switch alone and leaves every kind as it is. A write that
// newer settings superseded still does this click's own part when those settings agree with it,
// and a kind write that committed applies what it committed. settings-sync.test.ts runs the
// switch and the kinds together on the real persist.

import { describe, it, expect, beforeEach, vi } from "vitest";
import { settingsPayload } from "./__test-helpers__/settings.js";
import type { EffectiveSettings, PatchAnswer } from "./persist.js";
import { LS_NOTIFY_ASK_KEY } from "./ls-keys.js";
import { KEYED_PUSH_DEFAULTS, KEYED_PUSH_KINDS } from "./push-kinds.js";
import type * as ActionsIndex from "./actions/index.js";
import indexHtml from "../static/index.html?raw";

const mocks = vi.hoisted(() => ({
  patches: [] as Record<string, unknown>[],
  patchResult: { outcome: "failed" } as PatchAnswer,
  /** Whether the newest settings have notifications on; null when they cannot be read. */
  newestOn: null as boolean | null,
  unregisters: 0,
  registers: 0,
  /** While set, every settings write waits for it before answering. */
  hold: null as Promise<void> | null,
}));

vi.mock("./persist.js", () => ({
  patchSettings: async (patch: Record<string, unknown>): Promise<PatchAnswer> => {
    mocks.patches.push(patch);
    await mocks.hold;
    return mocks.patchResult;
  },
  newestSettings: async () =>
    mocks.newestOn === null ? null : settingsPayload({ notifications_enabled: mocks.newestOn }),
  settingsAsShown: () => null,
}));

vi.mock("./actions/notify.js", () => ({
  registerPush: {
    dispatch: async (): Promise<null> => {
      mocks.registers += 1;
      return null;
    },
    cancel: (): void => {
      mocks.unregisters += 1;
    },
  },
  unsubscribePush: { dispatch: async (): Promise<null> => null },
}));

vi.mock("./actions/index.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ActionsIndex>()),
  bindLoadingState: (): (() => void) => vi.fn(),
  registerCleanup: vi.fn(),
}));

const notify = await import("./notify.js");
const { initNotificationToggles, KIND_INPUT_IDS } = await import("./settings-notifications.js");

const KIND_IDS = {
  agent_finished: "notify-finished-toggle",
  pr_status: "notify-pr-status-toggle",
  run_outcome: "notify-run-outcome-toggle",
} as const;

/** The three kind toggles are authored with the CHECKED state index.html gives them, so the
 *  pr_status box starts unchecked like the real first frame. */
function mountPanel(): void {
  const host = document.createElement("div");
  host.innerHTML = `
    <input type="checkbox" id="notify-toggle">
    <p id="notify-hint" class="hidden"></p>
    <div id="notify-sub-options" class="hidden">
      <input type="checkbox" id="notify-finished-toggle" checked>
      <input type="checkbox" id="notify-pr-status-toggle">
      <input type="checkbox" id="notify-run-outcome-toggle" checked>
    </div>`;
  document.body.replaceChildren(host);
}

function committed(settings: EffectiveSettings): PatchAnswer {
  return { outcome: "committed", settings };
}

function input(id: string): HTMLInputElement {
  const el = document.getElementById(id);
  expect(el, `${id} is not mounted`).not.toBeNull();
  return el as HTMLInputElement;
}

async function settle(): Promise<void> {
  for (let i = 0; i < 12; i++) {
    await Promise.resolve();
  }
}

/** A browser that has not been asked yet, answering the prompt with answer. */
function promptable(answer = "default"): ReturnType<typeof vi.fn> {
  const fake = {
    permission: "default",
    requestPermission: vi.fn(async (): Promise<string> => {
      fake.permission = answer;
      return answer;
    }),
  };
  vi.stubGlobal("Notification", fake);
  return fake.requestPermission;
}

/** Holds every settings write until the returned function is called. */
function holdWrites(): () => void {
  let release = (): void => undefined;
  mocks.hold = new Promise((resolve) => {
    release = resolve;
  });
  return release;
}

async function turnMasterOn(): Promise<void> {
  const master = input("notify-toggle");
  master.checked = true;
  master.dispatchEvent(new Event("change"));
  for (let i = 0; i < 12; i++) {
    await Promise.resolve();
  }
}

async function flipped(id: string, on: boolean): Promise<void> {
  const box = input(id);
  box.checked = on;
  box.dispatchEvent(new Event("change"));
  for (let i = 0; i < 12; i++) {
    await Promise.resolve();
  }
}

beforeEach(() => {
  mocks.patches = [];
  mocks.patchResult = committed(settingsPayload({ notifications_enabled: true }));
  mocks.newestOn = null;
  mocks.unregisters = 0;
  mocks.registers = 0;
  mocks.hold = null;
  localStorage.removeItem(LS_NOTIFY_ASK_KEY);
  // Granted, so requestPermission neither prompts nor returns a hint — the prompt is
  // notify-permission.test.ts's subject, not this file's.
  vi.stubGlobal("Notification", { permission: "granted" });
  notify.setNotificationsEnabled(false);
  for (const kind of Object.keys(KIND_IDS)) {
    notify.setKindEnabled(kind, false);
  }
  mountPanel();
  initNotificationToggles();
});

describe("the master switch going on", () => {
  it("writes the switch alone", async () => {
    await turnMasterOn();
    expect(mocks.patches).toEqual([{ notifications_enabled: true }]);
  });

  it("leaves every kind's checkbox as it was", async () => {
    notify.setKindEnabled("run_outcome", true);
    mountPanel();
    initNotificationToggles();
    await turnMasterOn();
    expect(input(KIND_IDS.agent_finished).checked).toBe(false);
    expect(input(KIND_IDS.pr_status).checked).toBe(false);
    expect(input(KIND_IDS.run_outcome).checked).toBe(true);
  });

  it("leaves the in-memory state agreeing with the committed settings", async () => {
    mocks.patchResult = committed(
      settingsPayload({
        notifications_enabled: true,
        notify_agent_finished: false,
        notify_pr_status: true,
        notify_run_outcome: true,
      }),
    );
    await turnMasterOn();
    expect(notify.areNotificationsEnabled()).toBe(true);
    expect(notify.isKindEnabled("agent_finished")).toBe(false);
    expect(notify.isKindEnabled("pr_status")).toBe(true);
    expect(notify.isKindEnabled("run_outcome")).toBe(true);
  });
});

// A plain-HTTP LAN origin is not a secure context, where an engine reports the permission "denied".
describe("the hint on an insecure origin", () => {
  it("keeps saying notifications need HTTPS when the settings repaint the panel", async () => {
    vi.stubGlobal("isSecureContext", false);
    vi.stubGlobal("Notification", { permission: "denied" });
    await turnMasterOn();
    notify.restoreNotifications(settingsPayload({ notifications_enabled: true }));
    const hint = document.getElementById("notify-hint");
    expect(hint?.classList.contains("hidden"), "the hint shows").toBe(false);
    expect(hint?.textContent).toBe(
      "Notifications need HTTPS. Open marotte over HTTPS to turn them on.",
    );
  });
});

describe("a refused write tears the feature down", () => {
  it("turns notifications off and leaves the kinds as they were", async () => {
    mocks.patchResult = { outcome: "failed" };
    notify.setKindEnabled("agent_finished", true);
    await turnMasterOn();
    expect(notify.areNotificationsEnabled()).toBe(false);
    expect(notify.isKindEnabled("agent_finished"), "the kind no click moved").toBe(true);
    expect(notify.isKindEnabled("run_outcome")).toBe(false);
    expect(mocks.unregisters).toBe(1);
  });
});

describe("a write newer settings superseded", () => {
  beforeEach(() => {
    mocks.patchResult = { outcome: "superseded" };
  });

  it("still asks for browser permission when the newest settings have notifications on", async () => {
    const requestPermission = promptable();
    mocks.newestOn = true;
    await turnMasterOn();
    expect(requestPermission).toHaveBeenCalledOnce();
    expect(input("notify-hint").textContent).toContain("Browser permission is pending");
  });

  it("subscribes nothing when the newest settings turned notifications off", async () => {
    promptable("granted");
    mocks.newestOn = false;
    await turnMasterOn();
    expect(mocks.registers).toBe(0);
  });

  it("spends this device's ask when the master switch went off and the newest settings agree", async () => {
    notify.setNotificationsEnabled(true);
    mocks.newestOn = false;
    await flipped("notify-toggle", false);
    expect(localStorage.getItem(LS_NOTIFY_ASK_KEY)).toBe("1");
    expect(mocks.unregisters).toBe(1);
  });

  it("keeps the ask when the newest settings turned notifications back on", async () => {
    notify.setNotificationsEnabled(true);
    mocks.newestOn = true;
    await flipped("notify-toggle", false);
    expect(localStorage.getItem(LS_NOTIFY_ASK_KEY)).toBeNull();
    expect(mocks.unregisters).toBe(0);
  });
});

describe("a kind write that committed", () => {
  it("notifies by the kind the write committed, not by the box painted since", async () => {
    let release = (): void => undefined;
    mocks.hold = new Promise((resolve) => {
      release = resolve;
    });
    mocks.patchResult = committed(settingsPayload({ notify_agent_finished: false }));
    notify.setKindEnabled("agent_finished", true);
    await flipped(KIND_IDS.agent_finished, false);
    // A later click's write, still on its way, painted the box back on.
    input(KIND_IDS.agent_finished).checked = true;
    release();
    await settle();
    expect(notify.isKindEnabled("agent_finished")).toBe(false);
  });
});

// Firefox refuses a prompt raised more than 5 s after the click (dom.user_activation.transient.timeout),
// and a settings write can take longer than that.
describe("the browser prompt", () => {
  it("is raised inside the click, before the switch's write is answered", () => {
    const release = holdWrites();
    const requestPermission = promptable();
    const master = input("notify-toggle");
    master.checked = true;
    master.dispatchEvent(new Event("change"));
    expect(requestPermission).toHaveBeenCalledOnce();
    release();
  });

  it("subscribes this device only once the server holds the switch on", async () => {
    const release = holdWrites();
    promptable("granted");
    await turnMasterOn();
    expect(mocks.registers, "granted, but the write is not answered").toBe(0);
    release();
    await settle();
    expect(mocks.registers).toBe(1);
  });

  it("subscribes nothing when the switch's write is refused", async () => {
    mocks.patchResult = { outcome: "failed" };
    promptable("granted");
    await turnMasterOn();
    expect(mocks.registers).toBe(0);
  });

  it("subscribes nothing when the switch is turned off before the reader answers", async () => {
    let answer = (_v: string): void => undefined;
    vi.stubGlobal("Notification", {
      permission: "default",
      requestPermission: (): Promise<string> =>
        new Promise((resolve) => {
          answer = resolve;
        }),
    });
    await turnMasterOn();
    mocks.patchResult = committed(settingsPayload({ notifications_enabled: false }));
    await flipped("notify-toggle", false);
    answer("granted");
    await settle();
    expect(mocks.registers).toBe(0);
  });

  it("names the block when the reader refused before the write was answered", async () => {
    const release = holdWrites();
    promptable("denied");
    await turnMasterOn();
    release();
    await settle();
    expect(input("notify-hint").textContent).toBe(
      "Notifications were blocked on this device. Allow them in your browser settings.",
    );
  });
});

describe("the notification panel in index.html", () => {
  const page = new DOMParser().parseFromString(indexHtml, "text/html");

  it.each(Object.entries(KEYED_PUSH_KINDS))(
    "has a switch for %s, checked as its default, with its save status",
    (kind, settingsKey) => {
      const id = KIND_INPUT_IDS[kind] ?? "";
      const box = page.querySelector<HTMLInputElement>(`#notify-sub-options input#${id}`);
      expect(box, `#${id} is not in the notification panel`).not.toBeNull();
      expect(box?.type).toBe("checkbox");
      expect(box?.hasAttribute("checked")).toBe(KEYED_PUSH_DEFAULTS[kind]);
      expect(page.querySelector(`[data-save-status="${settingsKey}"]`)).not.toBeNull();
    },
  );

  // A page with marotte in front still raises an OS notification (notify.ts raise); only a page
  // showing the notice's own chat or run stays quiet (handlers/push-message.ts, the ledger's views).
  it("says the switch's alerts reach this device unless their chat or run is on screen", () => {
    const option = page.querySelector("#notify-toggle")?.closest(".section-option");
    const hint = option?.querySelector("p.section-hint:not(#notify-hint)");
    expect(hint?.textContent).toBe(
      "Get notified on your devices even when Marotte is closed. Nothing pops up for the chat or run on your screen.",
    );
  });
});
