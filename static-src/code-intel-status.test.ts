// Settings > Agent capabilities > Code intelligence: the switch's status line over the Tools inventory, on the shipped
// markup.
import { beforeEach, describe, expect, it, vi } from "vitest";

import indexHtml from "../static/index.html?raw";
import { shownSettingsSignal } from "./persist.js";
import type * as Tools from "./tools.js";
import type { Inventory, ToolInfo } from "./types.js";
import type { EffectiveSettings } from "./wire/types.gen.js";

const mocks = vi.hoisted(() => ({
  listeners: [] as ((inv: Inventory | null) => void)[],
  refresh: vi.fn(),
  show: vi.fn(() => Promise.resolve()),
}));

vi.mock("./tools.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Tools>()),
  onToolInventory: (fn: (inv: Inventory | null) => void) => {
    mocks.listeners.push(fn);
    return () => undefined;
  },
  refreshToolInventory: mocks.refresh,
  showLanguageServers: mocks.show,
}));

import { initCodeIntelStatus, loadCodeIntelStatus } from "./code-intel-status.js";

const page = new DOMParser().parseFromString(indexHtml, "text/html");

function mountRow(): void {
  const row = page.getElementById("code-intel-action")?.closest(".section-option");
  if (row === null || row === undefined) {
    throw new Error("index.html has no Code intelligence row");
  }
  document.body.replaceChildren(document.importNode(row, true));
}

function server(name: string, overrides: Partial<ToolInfo> = {}): ToolInfo {
  return { name, source: "aqua:o/r", installed: true, installing: false, lsp: true, ...overrides };
}

function deliver(inv: Inventory | null): void {
  for (const fn of mocks.listeners) {
    fn(inv);
  }
}

const status = (): string => document.getElementById("code-intel-status")?.textContent ?? "";
const action = (): HTMLButtonElement =>
  document.getElementById("code-intel-action") as HTMLButtonElement;

const NO_SERVER =
  "No language server: the agent has symbol search, file outlines and structural search. Install one for " +
  "navigation, references, rename and error checks.";
const OFF = "Off: the agent has no code tool and starts no language server.";

function switchTo(on: boolean): void {
  shownSettingsSignal.value = { code_intelligence_enabled: on } as EffectiveSettings;
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.listeners.length = 0;
  shownSettingsSignal.value = null;
  mountRow();
  initCodeIntelStatus();
});

describe("Code intelligence status row", () => {
  it("says what the agent has with Install while no language server is installed and switched on", () => {
    deliver({
      tools: [
        server("gopls", { installed: false, disabled: true }),
        server("pyright", { installed: false, last_error: "download failed" }),
        { name: "shellcheck", source: "aqua:o/r", installed: true, installing: false },
      ],
      system: [],
    });
    expect(status()).toBe(NO_SERVER);
    expect(action().textContent).toBe("Install");
    expect(action().getAttribute("aria-label")).toBe("Install a language server");
  });

  it("names each language with an installed, switched-on server, with Manage", () => {
    deliver({
      tools: [
        server("typescript-language-server"),
        server("gopls"),
        server("rust-analyzer", { installed: false, disabled: true }),
      ],
      system: [],
    });
    expect(status()).toBe("Language servers for Go and TypeScript/JavaScript.");
    expect(action().textContent).toBe("Manage");
    expect(action().getAttribute("aria-label")).toBe("Manage language servers");
  });

  it("drops a server switched off while its uninstall is still queued", () => {
    deliver({
      tools: [server("gopls"), server("pyright", { installed: true, disabled: true })],
      system: [],
    });
    expect(status()).toBe("Language servers for Go.");
  });

  it("names a language server it has no language for by its tool name", () => {
    deliver({ tools: [server("solargraph")], system: [] });
    expect(status()).toBe("Language servers for solargraph.");
  });

  it("reads off while the switch is off, whatever is installed, keeping the button", () => {
    switchTo(false);
    deliver({ tools: [server("gopls")], system: [] });
    expect(status()).toBe(OFF);
    expect(action().textContent).toBe("Manage");
    deliver({ tools: [], system: [] });
    expect(status()).toBe(OFF);
    expect(action().textContent).toBe("Install");
  });

  it("repaints when the switch moves after the inventory landed", () => {
    deliver({ tools: [server("gopls")], system: [] });
    switchTo(false);
    expect(status()).toBe(OFF);
    switchTo(true);
    expect(status()).toBe("Language servers for Go.");
  });

  it("reads on before the settings load, as the shipped switch does", () => {
    deliver({ tools: [], system: [] });
    expect(status()).toBe(NO_SERVER);
  });

  it("says the read failed rather than reading off", () => {
    deliver(null);
    expect(status()).toBe("Could not read the installed tools. Settings > Tools says why.");
    expect(action().textContent).toBe("Manage");
  });

  it("opens Settings > Tools narrowed to language servers", () => {
    action().click();
    expect(mocks.show).toHaveBeenCalledTimes(1);
  });

  it("reads the inventory when the General panel loads", () => {
    loadCodeIntelStatus();
    expect(mocks.refresh).toHaveBeenCalledTimes(1);
  });
});
