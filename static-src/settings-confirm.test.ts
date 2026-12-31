import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type * as Tabs from "./tabs.js";
import type * as PageLine from "./page-line.js";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { adoptSettings } from "./persist.js";
import { initSettingsConfirm } from "./settings-confirm.js";

const m = vi.hoisted(() => ({ setStanding: vi.fn(), openSettingsView: vi.fn() }));
vi.mock("./page-line.js", async (importOriginal) => ({
  ...(await importOriginal<typeof PageLine>()),
  setStanding: m.setStanding,
}));
vi.mock("./tabs.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Tabs>()),
  openSettingsView: m.openSettingsView,
}));

type Asked = [text: string | null, buttons?: { label: string; onClick: () => void }[]];
const asked = (): Asked => m.setStanding.mock.lastCall as Asked;
const press = (label: string): void => {
  asked()[1]
    ?.find((b) => b.label === label)
    ?.onClick();
};

/** Each call sent, and the default profile the server has. */
const sent: string[] = [];
let profile = "delegated";

beforeEach(() => {
  vi.spyOn(globalThis, "fetch").mockImplementation((path, init) => {
    const call = `${init?.method ?? "GET"} ${new URL(String(path), location.href).pathname}`;
    sent.push(call);
    return Promise.resolve(
      Response.json(
        call === "POST /api/settings/confirm"
          ? settingsPayload({ settings_epoch: 1, settings_revision: 9 })
          : { profiles: [], default: profile, saved_grants: false },
      ),
    );
  });
  initSettingsConfirm();
});
afterEach(() => {
  vi.restoreAllMocks();
});

it("asks with the values that will be in force, until a person says yes", async () => {
  expect(asked()[0]).toBeNull();
  const waiting = { confirmed: false, settings_epoch: 1 };
  adoptSettings(settingsPayload({ ...waiting, settings_revision: 1, settings_readable: false }));
  expect(asked()).toEqual([expect.stringContaining("cannot read its settings")]);

  adoptSettings(settingsPayload({ ...waiting, settings_revision: 2 }));
  await vi.waitFor(() => {
    expect(asked()[0]).toContain(
      "Days kept (7), Prune old workflow logs (on), Workspace trust (Trusted), the security profile for new chats (Approve for me), and Share content with AWS (on)",
    );
  });
  profile = "guarded";
  adoptSettings(
    settingsPayload({
      ...waiting,
      settings_revision: 3,
      chat_retention_days: -1,
      prune_step_logs: false,
      workspace_trust: "untrusted",
      content_collection_enabled: false,
    }),
  );
  await vi.waitFor(() => {
    expect(asked()[0]).toContain(
      "Days kept (forever), Prune old workflow logs (off), Workspace trust (Untrusted), the security profile for new chats (Guarded), and Share content with AWS (off)",
    );
  });
  press("Open settings");
  expect(m.openSettingsView).toHaveBeenCalledWith("general");

  press("These are right");
  await vi.waitFor(() => {
    expect(asked()[0]).toBeNull();
  });
  expect(sent).toContain("POST /api/settings/confirm");
});
