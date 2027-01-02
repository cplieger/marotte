import { join } from "@cplieger/keyenc";
import { beforeEach, expect, it, vi } from "vitest";

vi.mock("./banner-stack.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  showBanner: vi.fn(),
  clearBannerCodes: vi.fn(),
}));

import { clearBannerCodes, showBanner } from "./banner-stack.js";
import { dispatch } from "./bus.js";
import { checkConditions, initConditions } from "./conditions.js";

interface One {
  code: string;
  id?: string;
  level?: string;
  reason?: string;
}
let standing: One[] = [];
let asked = 0;

const shown = (): [string, string, string, boolean][] =>
  vi
    .mocked(showBanner)
    .mock.calls.map(([, code, text, level, dismissible]) => [code, text, level, dismissible]);

beforeEach(() => {
  asked = 0;
  vi.clearAllMocks();
  vi.stubGlobal("fetch", (path: RequestInfo | URL) => {
    asked += 1;
    const body = String(path).includes("key-file")
      ? {
          fault: "",
          path: "/made-up/marotte.key",
          reason: "",
          later_key_at: 0,
          kiro_sign_ins: 0,
          api_keys: 0,
          git_accounts: 0,
          tool_secrets: 0,
          browsers: 0,
        }
      : { conditions: standing.map((c) => ({ id: "", level: "problem", since: 1, ...c })) };
    return Promise.resolve(Response.json(body));
  });
});

it("says each code once, for all that have it", async () => {
  standing = [
    { code: "store_unreadable", id: "chats", reason: "full" },
    { code: "store_gone", id: "chats" },
    { code: "store_gone", id: "marotte" },
    { code: "store_damaged", id: "chats" },
    { code: "store_disk_low", id: "chats", level: "warning" },
    { code: "folder_takes_nothing", id: "tools" },
    { code: "key_file_gone" },
  ];
  await checkConditions();
  const all = shown();
  expect(all.map(([code, , level, dismissible]) => [code, level, dismissible])).toEqual([
    [join("store_unreadable", "full"), "error", false],
    ["store_gone", "error", false],
    ["store_damaged", "error", false],
    ["store_disk_low", "warning", true],
    ["folder_takes_nothing", "error", false],
    ["key_file_gone", "error", false],
  ]);
  expect(all[0]?.[1]).toContain(
    "cannot open its database with the chats, so it runs without the chats, and no chat can start. It deleted nothing.",
  );
  expect(all[1]?.[1]).toContain(
    "its databases with the chats and the settings and sign-ins, which",
  );
  expect(all[2]?.[1]).toContain("damage in marotte's database with the chats.");
  expect(all[4]?.[1]).toContain("the folder of the tools");
  expect(all[5]?.[1]).toContain("/made-up/marotte.key");
  // While only the running marotte has the key, nobody is sent to stop it first.
  const first = "But put the key file back before you stop or restart marotte";
  expect(all.map(([, text]) => text.includes(first))).toEqual([
    true,
    true,
    true,
    true,
    true,
    false,
  ]);
});

it("says what helps against each reason", async () => {
  const texts = async (...reasons: string[]): Promise<string[]> => {
    vi.clearAllMocks();
    standing = reasons.map((reason, i) => ({
      code: "store_unreadable",
      id: ["chats", "marotte"][i] ?? "",
      reason,
    }));
    await checkConditions();
    return shown().map(([, text]) => text);
  };
  const damaged = /The file is damaged\. Stop marotte and bring a backup back\.$/;
  const newer = /Start that version again, or stop marotte and run its command store back, which/;
  const other = /Look in the container's log for the reason, and restart/;
  const is = (re: RegExp): unknown => expect.stringMatching(re);
  expect(await texts("damaged")).toEqual([is(damaged)]);
  expect(await texts("newer", "newer")).toEqual([is(newer)]);
  expect(await texts("damaged", "newer")).toEqual([is(damaged), is(newer)]);
  expect(await texts("of_tomorrow")).toEqual([is(other)]);
});

it("leaves to others what they say, and has words for a code it does not know", async () => {
  standing = [
    { code: "store_lost", id: "chats" },
    { code: "settings_unconfirmed", level: "warning" },
    { code: "of_tomorrow" },
  ];
  await checkConditions();
  expect(shown().map(([code]) => code)).toEqual(["of_tomorrow"]);
  expect(shown()[0]?.[1]).toContain("(of_tomorrow)");
});

it("takes away what is over, when marotte says that something changed", async () => {
  standing = [{ code: "store_saves_failing", id: "chats" }];
  await checkConditions();
  standing = [];
  initConditions();
  asked = 0;
  dispatch({ type: "conditions_changed" });
  await vi.waitFor(() => {
    expect(clearBannerCodes).toHaveBeenLastCalledWith("*", ["store_saves_failing"]);
  });
  expect(asked).toBe(1);
});
