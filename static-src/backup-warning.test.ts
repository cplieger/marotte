import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initBackupWarning } from "./backup-warning.js";
import { showBanner, clearBannerCodes } from "./banner-stack.js";
import { openSetting } from "./settings-highlight.js";
import type * as BannerStack from "./banner-stack.js";
import type * as SettingsHighlight from "./settings-highlight.js";

vi.mock("./banner-stack.js", async (importOriginal) => ({
  ...(await importOriginal<typeof BannerStack>()),
  showBanner: vi.fn(),
  clearBannerCodes: vi.fn(),
}));
vi.mock("./settings-highlight.js", async (importOriginal) => ({
  ...(await importOriginal<typeof SettingsHighlight>()),
  openSetting: vi.fn(),
}));

const shown = vi.mocked(showBanner);
const cleared = vi.mocked(clearBannerCodes);

/** What the server answers from now on, through the page's real reader. */
function serverSays(body: unknown, status = 200): void {
  vi.stubGlobal("fetch", () =>
    Promise.resolve(
      new Response(JSON.stringify(body), {
        status,
        headers: { "Content-Type": "application/json" },
      }),
    ),
  );
}

const MINUTE = 60_000;
const realTimeout = globalThis.setTimeout;

/** Let ms pass on the page's clock, then let the answer it asked for arrive: a Response is read off the fake clock. */
async function pass(ms: number): Promise<void> {
  await vi.advanceTimersByTimeAsync(ms);
  await new Promise((done) => realTimeout(done, 20));
}

describe("the banner about a missing backup", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("comes five minutes after the page, jumps to the setting, and goes soon after a good backup", async () => {
    serverSays({ folder: "/config/backups", running: false, problem: "backup_failed" });
    initBackupWarning();
    await pass(5 * MINUTE - 1);
    expect(shown).not.toHaveBeenCalled();
    await pass(1);
    const [chat, code, message, level, , link] = shown.mock.calls[0]!;
    expect([chat, code, level]).toEqual(["*", "chats_not_backed_up", "warning"]);
    expect(message).toMatch(/^The last backup of the chats failed\./);
    link?.onClick?.();
    expect(openSetting).toHaveBeenCalledWith("general", "flag-nightly-backup");

    serverSays({ folder: "/config/backups", running: false });
    await pass(5 * MINUTE);
    expect(cleared).toHaveBeenCalledWith("*", ["chats_not_backed_up"]);
  });

  it("comes to a page that has been open since before the night", async () => {
    serverSays({ folder: "/config/backups", running: false });
    initBackupWarning();
    await pass(5 * MINUTE);
    expect(shown).not.toHaveBeenCalled();
    serverSays({ folder: "/config/backups", running: false, problem: "backup_late" });
    await pass(60 * MINUTE);
    expect(shown).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["an old backup that stays", { folder: "/b", running: false, problem: "backup_old_stay" }, 200],
    ["a server that does not answer", { error: "no" }, 500],
  ])("says nothing for %s", async (_label, body, status) => {
    serverSays(body, status);
    initBackupWarning();
    await pass(5 * MINUTE);
    expect(shown).not.toHaveBeenCalled();
  });
});
