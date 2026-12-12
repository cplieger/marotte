// Settings > General > Agent capabilities > Code intelligence: the switch's status line and its language-server
// button. The switch gives the agent kiro-cli's code tool; an installed language server adds its LSP operations.

import { effect } from "@cplieger/reactive";

import { byId } from "./dom.js";
import { shownSettingsSignal } from "./persist.js";
import { onToolInventory, refreshToolInventory, showLanguageServers } from "./tools.js";
import type { Inventory } from "./types.js";

/** The language each bundled language server serves, keyed by its tool name. kascap
 *  TestBundledLanguageServersAreKiroServers holds every bundled server to a row here and one in
 *  kiro-cli's server table, reading this literal: keep one `["<tool>", "<language>"]` pair per line. */
const LANGUAGE_OF: ReadonlyMap<string, string> = new Map([
  ["clangd", "C/C++"],
  ["gopls", "Go"],
  ["jdtls", "Java"],
  ["kotlin-language-server", "Kotlin"],
  ["pyright", "Python"],
  ["rust-analyzer", "Rust"],
  ["typescript-language-server", "TypeScript/JavaScript"],
]);

const LIST = new Intl.ListFormat("en", { style: "long", type: "conjunction" });

interface CodeIntelStatus {
  text: string;
  action: "Install" | "Manage";
}

/** The row for one inventory read; null is a failed read. A server counts once it is installed and switched on; an
 *  unnamed one reads as its tool name. */
function codeIntelStatus(inv: Inventory | null, on: boolean): CodeIntelStatus {
  if (inv === null) {
    return {
      text: on
        ? "Could not read the installed tools. Settings > Tools says why."
        : "Off: the agent has no code tool and starts no language server.",
      action: "Manage",
    };
  }
  const languages = new Set<string>();
  for (const t of inv.tools) {
    if (t.lsp === true && t.installed && t.disabled !== true) {
      languages.add(LANGUAGE_OF.get(t.name) ?? t.name);
    }
  }
  const action = languages.size === 0 ? "Install" : "Manage";
  if (!on) {
    return { text: "Off: the agent has no code tool and starts no language server.", action };
  }
  if (languages.size === 0) {
    return {
      text: "No language server: the agent has symbol search, file outlines and structural search. Install one for navigation, references, rename and error checks.",
      action,
    };
  }
  const names = [...languages].sort((a, b) => a.localeCompare(b));
  return { text: `Language servers for ${LIST.format(names)}.`, action };
}

function paint(s: CodeIntelStatus): void {
  byId("code-intel-status").textContent = s.text;
  const btn = byId<HTMLButtonElement>("code-intel-action");
  btn.textContent = s.action;
  btn.setAttribute(
    "aria-label",
    s.action === "Install" ? "Install a language server" : "Manage language servers",
  );
}

/** Wire the row once; it repaints on every inventory read the Tools tab makes and on every shown switch value,
 *  reading on until the settings load, as the shipped markup does. */
export function initCodeIntelStatus(): void {
  byId<HTMLButtonElement>("code-intel-action").addEventListener("click", () => {
    void showLanguageServers();
  });
  let inventory: Inventory | null | undefined;
  let on = true;
  const repaint = (): void => {
    if (inventory !== undefined) {
      paint(codeIntelStatus(inventory, on));
    }
  };
  onToolInventory((inv) => {
    inventory = inv;
    repaint();
  });
  effect(() => {
    on = shownSettingsSignal.value?.code_intelligence_enabled !== false;
    repaint();
  });
}

/** The General panel's read: the row has no data of its own until an inventory read lands. */
export function loadCodeIntelStatus(): void {
  refreshToolInventory();
}
