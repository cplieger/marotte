// The Remote environments section in Settings → Integrations: the account's persistent Kiro sandboxes, their
// lifecycle verbs and Open shell. kiro-cli pushes the list (environments_changed), so a verb's effect arrives as the
// next push and the section only repaints from it. Hidden while kiro-cli reports the list unavailable.

import { el } from "@cplieger/reactive";
import { confirm as confirmDialog } from "./confirm.js";
import { maybeEl } from "./dom.js";
import { BUS_SHELL_TARGET, emitBus, onSSE } from "./bus.js";
import {
  createEnvironment,
  deleteEnvironment,
  loadEnvironmentNetwork,
  loadEnvironments,
  openEnvironmentShell,
  resumeEnvironment,
  stopEnvironment,
  updateEnvironment,
} from "./actions/environments.js";
import type { EnvironmentNetwork, EnvironmentSandbox, EnvironmentsView } from "./wire/types.gen.js";
import { holdFields } from "./unsaved.js";

const NETWORK_WORDS: Readonly<Record<string, string>> = {
  open_internet: "Open internet",
  common_dependencies: "Common package registries only",
  integrations_only: "Connected integrations only",
};

/** A sandbox Open shell found starting: its shell opens on the push that shows it running. */
let waitingToOpen: string | null = null;
let shown: readonly EnvironmentSandbox[] = [];

function wholeNumber(input: HTMLInputElement): number | undefined {
  const n = input.valueAsNumber;
  return Number.isInteger(n) ? n : undefined;
}

/** `wait` arms one retry on the push showing the sandbox running; the retry itself arms none. */
async function openShell(s: EnvironmentSandbox, wait: boolean): Promise<void> {
  const res = await openEnvironmentShell.dispatch({ id: s.id });
  if (res !== null) {
    emitBus(BUS_SHELL_TARGET, { id: s.id, label: s.display_name });
    return;
  }
  if (wait) {
    waitingToOpen = s.id;
  }
}

function networkLine(n: EnvironmentNetwork): string {
  const parts = [NETWORK_WORDS[n.network_access ?? ""] ?? "Network access not reported"];
  if (n.vpc !== undefined && n.vpc !== "") {
    parts.push(`VPC ${n.vpc}`);
  }
  if (n.custom_domains.length > 0) {
    parts.push(`also ${n.custom_domains.join(", ")}`);
  }
  return parts.join("; ");
}

function renameForm(s: EnvironmentSandbox, row: HTMLElement): HTMLFormElement {
  const name = el("input", {
    type: "text",
    className: "rf-input",
    value: s.display_name,
    maxLength: 128,
    required: true,
    "aria-label": "Sandbox name",
  }) as HTMLInputElement;
  const idle = el("input", {
    type: "number",
    className: "rf-input rf-number",
    min: "1",
    step: "1",
    inputMode: "numeric",
    "aria-label": "Idle timeout in minutes",
  }) as HTMLInputElement;
  if (s.idle_timeout_minutes !== undefined) {
    idle.value = String(s.idle_timeout_minutes);
  }
  const form = el(
    "form",
    { className: "environment-form" },
    name,
    idle,
    el("button", { type: "submit", className: "btn-small btn-primary" }, "Save"),
  ) as HTMLFormElement;
  holdFields(`changes to ${s.display_name}`, [name, idle]);
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    const minutes = wholeNumber(idle);
    void updateEnvironment
      .dispatch({
        id: s.id,
        changes: {
          ...(name.value !== s.display_name && { display_name: name.value }),
          ...(minutes !== undefined &&
            minutes !== s.idle_timeout_minutes && { idle_timeout_minutes: minutes }),
        },
      })
      .then((res) => {
        if (res !== null) {
          form.remove();
          row.classList.remove("is-editing");
        }
      });
  });
  return form;
}

function sandboxRow(s: EnvironmentSandbox): HTMLElement {
  const button = (label: string, onClick: () => void, extra = ""): HTMLButtonElement => {
    const b = el(
      "button",
      { type: "button", className: `btn-small ${extra}`.trim() },
      label,
    ) as HTMLButtonElement;
    b.addEventListener("click", onClick);
    return b;
  };
  const network = el("details", { className: "environment-network" }, el("summary", {}, "Network"));
  network.addEventListener(
    "toggle",
    () => {
      void loadEnvironmentNetwork.dispatch({ id: s.id }).then((n) => {
        network.appendChild(
          el("p", {}, n === null ? "The network settings could not be read." : networkLine(n)),
        );
      });
    },
    { once: true },
  );
  const meta = [s.status.toLowerCase()];
  if (s.idle_timeout_minutes !== undefined) {
    meta.push(`stops after ${String(s.idle_timeout_minutes)} idle minutes`);
  }
  const row = el("li", { className: "forge-account-row environment-row" });
  row.dataset["environmentId"] = s.id;
  const actions = el(
    "div",
    { className: "forge-account-actions" },
    button("Open shell", () => void openShell(s, true), "btn-primary"),
    s.status === "STOPPED"
      ? button("Resume", () => void resumeEnvironment.dispatch({ id: s.id }))
      : button("Stop", () => void stopEnvironment.dispatch({ id: s.id })),
    button("Rename", () => {
      if (!row.classList.contains("is-editing")) {
        row.classList.add("is-editing");
        row.appendChild(renameForm(s, row));
      }
    }),
    button(
      "Delete",
      () => {
        void confirmDialog({
          title: `Delete ${s.display_name}?`,
          body: "The sandbox and everything on its disk are removed from your Kiro account.",
          confirmLabel: "Delete",
          variant: "destructive",
        }).then((ok) => {
          if (ok) {
            void deleteEnvironment.dispatch({ id: s.id });
          }
        });
      },
      "btn-danger",
    ),
  );
  row.append(
    el(
      "div",
      { className: "forge-account-row-top" },
      el(
        "div",
        { className: "forge-account-identity" },
        el("span", { className: "forge-account-primary" }, s.display_name),
        el("span", { className: "forge-account-meta" }, meta.join(", ")),
      ),
      actions,
    ),
    network,
  );
  return row;
}

function createForm(): HTMLFormElement {
  const name = el("input", {
    type: "text",
    className: "rf-input",
    maxLength: 128,
    required: true,
    placeholder: "Name",
    "aria-label": "New sandbox name",
  }) as HTMLInputElement;
  const number = (placeholder: string, label: string): HTMLInputElement =>
    el("input", {
      type: "number",
      className: "rf-input rf-number",
      min: "1",
      step: "1",
      inputMode: "numeric",
      placeholder,
      "aria-label": label,
    }) as HTMLInputElement;
  const idle = number("Idle minutes", "Idle timeout in minutes");
  const disk = number("Extra GiB", "Extra disk in GiB");
  const form = el(
    "form",
    { className: "environment-form" },
    name,
    idle,
    disk,
    el("button", { type: "submit", className: "btn-small btn-primary" }, "Create"),
  ) as HTMLFormElement;
  holdFields("a new sandbox", [name, idle, disk]);
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    const minutes = wholeNumber(idle);
    const gib = wholeNumber(disk);
    void createEnvironment
      .dispatch({
        display_name: name.value,
        ...(minutes !== undefined && { idle_timeout_minutes: minutes }),
        ...(gib !== undefined && { extra_volume_size_gib: gib }),
      })
      .then((res) => {
        if (res !== null) {
          form.reset();
        }
      });
  });
  return form;
}

/** Paint the section from a view. Exported for the test, which drives it without a server. */
export function renderEnvironments(root: HTMLElement, v: EnvironmentsView): void {
  for (const gone of shown.filter((s) => !v.sandboxes.some((n) => n.id === s.id))) {
    emitBus(BUS_SHELL_TARGET, { id: gone.id, label: null });
  }
  shown = v.sandboxes;
  if (v.availability !== "available") {
    root.replaceChildren();
    root.hidden = true;
    return;
  }
  root.hidden = false;
  const list = el("ul", { className: "forge-account-list" }, ...v.sandboxes.map(sandboxRow));
  root.replaceChildren(
    el("h2", { className: "section-title" }, "Remote environments"),
    el(
      "p",
      { className: "section-hint" },
      "Your Kiro account's persistent sandboxes. Open shell opens one in the Shell panel.",
    ),
    v.sandboxes.length === 0 ? el("p", { className: "section-hint" }, "No sandboxes yet.") : list,
    createForm(),
  );
  const waiting = v.sandboxes.find((s) => s.id === waitingToOpen);
  if (waiting?.status === "RUNNING") {
    waitingToOpen = null;
    void openShell(waiting, false);
  }
}

/** Repaint the section on each pushed list. Reads nothing: the Integrations panel's loader does. */
export function initEnvironmentsSection(): void {
  const root = maybeEl("environments-mount");
  if (root === null) {
    return;
  }
  root.hidden = true;
  onSSE("environments_changed", (_chat, v) => {
    renderEnvironments(root, v);
  });
}

/** Read the list again, on each activation of the Integrations tab. */
export async function refreshEnvironments(): Promise<void> {
  const root = maybeEl("environments-mount");
  const v = root === null ? null : await loadEnvironments.dispatch();
  if (root !== null && v !== null) {
    renderEnvironments(root, v);
  }
}
