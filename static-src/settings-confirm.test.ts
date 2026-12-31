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

beforeEach(() => {
  initSettingsConfirm();
});
afterEach(() => {
  vi.restoreAllMocks();
});

it("asks with the values that will be in force, until a person says yes", async () => {
  expect(asked()[0]).toBeNull();
  const waiting = { confirmed: false, settings_epoch: 1 };
  adoptSettings(settingsPayload({ ...waiting, settings_revision: 1 }));
  expect(asked()[0]).toContain(
    "Days kept (7), Workspace trust (Trusted) and Share content with AWS (on)",
  );
  adoptSettings(
    settingsPayload({
      ...waiting,
      settings_revision: 2,
      chat_retention_days: -1,
      workspace_trust: "untrusted",
      content_collection_enabled: false,
    }),
  );
  expect(asked()[0]).toContain(
    "Days kept (forever), Workspace trust (Untrusted) and Share content with AWS (off)",
  );
  press("Open settings");
  expect(m.openSettingsView).toHaveBeenCalledWith("general");

  const send = vi
    .spyOn(globalThis, "fetch")
    .mockResolvedValue(Response.json(settingsPayload({ settings_epoch: 1, settings_revision: 3 })));
  press("These are right");
  await vi.waitFor(() => {
    expect(asked()[0]).toBeNull();
  });
  const [path, init] = send.mock.calls[0] ?? [];
  expect([new URL(String(path)).pathname, init?.method]).toEqual(["/api/settings/confirm", "POST"]);
});
