import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatBackups } from "./types.js";
import { backupsText, loadChatBackups } from "./chat-backups.js";
import { apiGetTyped } from "./api-client.js";

vi.mock("./api-client.js", { spy: true });

const good: ChatBackups = {
  folder: "/config/backups",
  running: false,
  last: { made_at: new Date(2026, 11, 29, 2, 0).getTime(), bytes: 3 * 1024 ** 3 },
};

describe("the line about the backups of the chats", () => {
  it("names the newest one, its size and the folder", () => {
    const text = backupsText(good);
    expect(text).toMatch(/^Last backup: .*29.*, 3\.0 GB, in \/config\/backups\.$/);
  });

  it.each([
    ["backup_failed", "The last backup of the chats failed."],
    ["backup_late", "Last night's backup of the chats is missing."],
    ["constructor", "Something is wrong with the backups."],
  ])("says %s first, and still names the newest one", (problem, want) => {
    const text = backupsText({ ...good, problem });
    expect(text.startsWith(want)).toBe(true);
    expect(text).toContain("Last backup:");
  });

  it("does not say that there is none when nobody could look", () => {
    expect(backupsText({ folder: good.folder, running: false, problem: "backup_unreadable" })).toBe(
      "The folder of the backups could not be read. marotte's log says why.",
    );
  });

  it("says that there is none yet, and that one is being made", () => {
    expect(backupsText({ folder: good.folder, running: true })).toBe(
      "A backup is being made now. There is no backup yet.",
    );
  });
});

describe("loadChatBackups", () => {
  beforeEach(() => {
    document.body.innerHTML = `<p id="chat-backups-status">Checking the backups.</p>`;
  });

  it.each([
    ["the answer", good, /^Last backup:/],
    ["a read that failed", null, /^How the backups stand could not be read\.$/],
  ])("shows %s", async (_, answer, want) => {
    vi.mocked(apiGetTyped).mockResolvedValueOnce(answer);
    await loadChatBackups();
    expect(document.getElementById("chat-backups-status")?.textContent).toMatch(want);
  });
});
