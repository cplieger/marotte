import { afterAll, afterEach, beforeAll, expect, it, vi } from "vitest";
import indexHtml from "../static/index.html?raw";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { adoptSettings } from "./persist.js";
import { initTimeZone, zoneInWords } from "./settings-time-zone.js";

const host = document.createElement("div");
const row = (): HTMLSelectElement =>
  host.querySelector<HTMLSelectElement>("[id='time-zone']") as HTMLSelectElement;

beforeAll(() => {
  const general = new DOMParser()
    .parseFromString(indexHtml, "text/html")
    .querySelector('[data-settings-panel="general"]');
  host.append(document.importNode(general as Element, true));
  document.body.append(host);
  initTimeZone();
});
afterAll(() => {
  host.remove();
});
afterEach(() => {
  vi.restoreAllMocks();
});

it("offers the server's clock first, saves another zone and names it", async () => {
  adoptSettings(settingsPayload({ settings_epoch: 1, settings_revision: 1 }));
  expect(row().options[0]?.text).toBe("The server's clock (Europe/Paris)");
  expect(row().value).toBe("");
  expect(zoneInWords("")).toBe("Europe/Paris, this server's time zone");

  let zone = "";
  vi.spyOn(globalThis, "fetch").mockImplementation((path, init) => {
    if (init?.method === "PUT") {
      zone = (JSON.parse(String(init.body)) as { value: { time_zone: string } }).value.time_zone;
      return Promise.resolve(Response.json({ value: {}, tag: "b" }));
    }
    return Promise.resolve(
      String(path).includes("/general")
        ? Response.json({ value: { time_zone: zone }, tag: "a" })
        : Response.json(
            settingsPayload({ time_zone: zone, settings_epoch: 1, settings_revision: 2 }),
          ),
    );
  });
  row().value = "Asia/Tokyo";
  row().dispatchEvent(new Event("change"));
  await vi.waitFor(() => {
    expect(zoneInWords("")).toBe("Asia/Tokyo, the time zone in Settings");
  });
  expect(row().value).toBe("Asia/Tokyo");

  adoptSettings(
    settingsPayload({ time_zone: "Mars/Olympus", settings_epoch: 1, settings_revision: 3 }),
  );
  expect(row().value).toBe("Mars/Olympus");
});
