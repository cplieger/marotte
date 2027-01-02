import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type * as BannerStack from "./banner-stack.js";
import { showKeyFile } from "./key-file.js";

const m = vi.hoisted(() => ({ show: vi.fn(), clear: vi.fn() }));
vi.mock("./banner-stack.js", async (importOriginal) => ({
  ...(await importOriginal<typeof BannerStack>()),
  showBanner: m.show,
  clearBannerCodes: m.clear,
}));

const dialog = (): HTMLDialogElement | null =>
  document.querySelector<HTMLDialogElement>("dialog.uip-ask[open]");
const press = (name: string): void => {
  dialog()?.querySelector<HTMLButtonElement>(`.uip-ask-${name}`)?.click();
};
const banner = (): { text: string; act: { label: string; onClick: () => void } } => {
  const call = m.show.mock.lastCall as unknown[];
  return { text: call[2] as string, act: call[5] as { label: string; onClick: () => void } };
};

let begun = 0;
let state: Record<string, unknown>;

beforeEach(() => {
  begun = 0;
  vi.clearAllMocks();
  state = {
    fault: "key_file_missing",
    path: "/config/keys/marotte.key",
    reason: "",
    later_key_at: 0,
    kiro_sign_ins: 1,
    api_keys: 1,
    git_accounts: 2,
    tool_secrets: 0,
    browsers: 3,
  };
  vi.spyOn(globalThis, "fetch").mockImplementation((path, init) => {
    if (String(path).endsWith("/new") && init?.method === "POST") {
      begun += 1;
      return Promise.resolve(new Response(null, { status: 204 }));
    }
    return Promise.resolve(Response.json(state));
  });
});
afterEach(() => {
  vi.restoreAllMocks();
});

it("names the place of the missing file, and begins anew only after a yes to what goes", async () => {
  const after = vi.fn();
  await showKeyFile(["key_file_missing", "sign-in required"], after);
  expect(banner().text).toContain("Put it back at /config/keys/marotte.key, or begin with a new");
  banner().act.onClick();
  await vi.waitFor(() => {
    expect(dialog()?.querySelector("dl")?.innerText.split("\n")).toEqual([
      "Sign-in to Kiro",
      "1",
      "API key for Kiro",
      "1",
      "Accounts at git sites",
      "2",
      "Browsers that get notifications",
      "3",
    ]);
  });
  expect(dialog()?.innerText).toContain("forgets the browsers at once");
  expect(dialog()?.innerText).toContain("put it back at /config/keys/marotte.key instead");
  press("cancel");
  await vi.waitFor(() => {
    expect(dialog()).toBeNull();
  });
  expect(begun).toBe(0);

  banner().act.onClick();
  await vi.waitFor(() => {
    expect(dialog()).not.toBeNull();
  });
  press("ok");
  await vi.waitFor(() => {
    expect(after).toHaveBeenCalledOnce();
  });
  expect(begun).toBe(1);
});

it("says what is wrong with a file that is there, and offers no new key over it", async () => {
  const reason = "key file not private: owned by uid 1000, not the effective uid 0. Run: chown";
  state = { ...state, fault: "key_file_unusable", reason };
  await showKeyFile(["key_file_unusable"], vi.fn());
  expect(banner().text).toContain("cannot use its key file /config/keys/marotte.key");
  expect(banner().text).toContain(`${reason}.`);
  expect(banner().text).not.toContain("Put it back");
  expect(banner().act).toBeUndefined();
  expect(m.clear).toHaveBeenCalledWith("*", [
    "key_file_missing",
    "key_file_foreign",
    "key_file_older",
  ]);
});

it("names a file from before by the day of the one it needs, and says what of it is lost", async () => {
  state = { ...state, fault: "key_file_older", later_key_at: new Date(2026, 2, 3, 12).getTime() };
  await showKeyFile(["key_file_older"], vi.fn());
  expect(banner().text).toMatch(/is of .*Mar.*2026,/);
  banner().act.onClick();
  await vi.waitFor(() => {
    expect(dialog()?.innerText).toMatch(/saved since .*Mar.* has to be entered again/);
  });
  expect(dialog()?.querySelector("dl")).toBeNull();
  expect(dialog()?.innerText).not.toContain("forgets the browsers");
  press("cancel");
  await vi.waitFor(() => {
    expect(dialog()).toBeNull();
  });
});

it("tells the file of another installation apart, and goes with the fault", async () => {
  await showKeyFile(["key_file_foreign"], vi.fn());
  expect(banner().text).toContain("is that of another installation");
  expect(banner().act.label).toBe("Go on with this key");
  const late = showKeyFile(["key_file_foreign"], vi.fn());
  m.show.mockClear();
  await showKeyFile([], vi.fn());
  await late;
  expect(m.show).not.toHaveBeenCalled();
  expect(m.clear).toHaveBeenCalled();
});
