import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatBackups } from "./types.js";
import { backupsText, loadChatBackups } from "./chat-backups.js";
import { apiGetTyped } from "./api-client.js";

vi.mock("./api-client.js", { spy: true });

const two: ChatBackups = {
  folder: "/config/backups",
  running: false,
  backups: [
    { name: "marotte-b.db", made_at: new Date(2026, 11, 29, 2, 0).getTime(), bytes: 3 * 1024 ** 3 },
    { name: "marotte-a.db", made_at: new Date(2026, 11, 28, 2, 0).getTime(), bytes: 1024 },
  ],
};

describe("the line about the backups of the chats", () => {
  it("names the newest one, its size and the folder", () => {
    const text = backupsText(two);
    expect(text).toMatch(/^Last backup: .*29.*, 3\.0 GB, in \/config\/backups\.$/);
  });

  it.each([
    ["backup_failed", "The last backup failed."],
    ["backup_late", "Last night's backup is missing."],
    ["backup_unreadable", "The folder of the backups could not be read."],
    ["constructor", "The folder of the backups could not be read."],
  ])("says %s first, and still names the newest one", (problem, want) => {
    const text = backupsText({ ...two, problem });
    expect(text.startsWith(want)).toBe(true);
    expect(text).toContain("Last backup:");
  });

  it("says that there is none yet, and that one is being made", () => {
    expect(backupsText({ ...two, backups: [], running: true })).toBe(
      "A backup is being made now. There is no backup yet.",
    );
  });
});

describe("loadChatBackups", () => {
  beforeEach(() => {
    document.body.innerHTML = `<p id="chat-backups-status">Checking the backups.</p>`;
  });

  it.each([
    ["the answer", two, /^Last backup:/],
    ["a read that failed", null, /^How the backups stand could not be read\.$/],
  ])("shows %s", async (_, answer, want) => {
    vi.mocked(apiGetTyped).mockResolvedValueOnce(answer);
    await loadChatBackups();
    expect(document.getElementById("chat-backups-status")?.textContent).toMatch(want);
  });
});
