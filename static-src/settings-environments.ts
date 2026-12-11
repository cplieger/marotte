// Settings → Integrations → Remote environments: the account's persistent Kiro sandboxes, their lifecycle verbs and
// Open shell. kiro-cli pushes the list (environments_changed); the section patches its rows from each push and never
// rebuilds a form, so typed input survives every push.

import { el } from "@cplieger/reactive";
import { saidOr } from "./actions/server-sentence.js";

import { buildAddForm, wireAddForm } from "./add-form.js";
import { BUS_SHELL_OPEN, emitBus, onSSE } from "./bus.js";
import { confirm } from "./confirm.js";
import { maybeEl } from "./dom.js";
import { reconcile } from "./reconcile.js";
import { holdFields } from "./unsaved.js";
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
import type {
  EnvironmentNetwork,
  EnvironmentSandbox,
  EnvironmentsView,
  EnvironmentUpdateRequest,
} from "./wire/types.gen.js";

const NETWORK_WORDS: Readonly<Record<string, string>> = {
  open_internet: "Open internet",
  common_dependencies: "Common package registries only",
  integrations_only: "Connected integrations only",
};

/** kiro-cli's PersistentSandboxStatus values on the way to RUNNING. */
const STARTING = new Set(["PENDING", "BOOTSTRAPPING", "WAITING"]);
const OPEN_RETRY_MS = 10 * 60_000;

/** An Open shell in flight or waiting for its sandbox to run. A later click replaces it, so a stale answer is
 *  dropped by its token. `armed` holds one retry; `sawActive` lets a later STOPPED cancel it. */
interface PendingOpen {
  readonly id: string;
  readonly token: number;
  readonly deadline: number;
  armed: boolean;
  sawActive: boolean;
}

let pending: PendingOpen | null = null;
let tokens = 0;
/** The last view applied with its list; a reload's `loading` view keeps the one before it. */
let applied: EnvironmentsView | null = null;
let lastBoot = "";
let lastSeq = -1;
let list: HTMLElement | null = null;
let empty: HTMLElement | null = null;
/** Each open rename form's close, by sandbox id. */
const renames = new Map<string, () => void>();
let formSeq = 0;

function sandboxOf(id: string): EnvironmentSandbox | undefined {
  return applied?.sandboxes.find((s) => s.id === id);
}

function wholeNumber(input: HTMLInputElement): number | undefined {
  const n = input.valueAsNumber;
  return Number.isInteger(n) ? n : undefined;
}

function smallButton(label: string, onClick: () => void): HTMLButtonElement {
  const b = el("button", { type: "button", className: "btn-small" }, label) as HTMLButtonElement;
  b.addEventListener("click", onClick);
  return b;
}

function clickOpen(id: string): void {
  const token = ++tokens;
  pending = { id, token, deadline: Date.now() + OPEN_RETRY_MS, armed: false, sawActive: false };
  void openShell(id, token, false);
}

async function openShell(id: string, token: number, retry: boolean): Promise<void> {
  const out = await openEnvironmentShell.dispatch({ id, retry }).outcome;
  const p = pending;
  if (p?.token !== token) {
    return;
  }
  if (out.status === "success") {
    pending = null;
    // A retry fires on a push, so it never takes focus from what the person is doing meanwhile.
    emitBus(BUS_SHELL_OPEN, { id, label: sandboxOf(id)?.display_name ?? id, focus: !retry });
    return;
  }
  if (out.status === "error" && out.error.code === "environment_not_ready" && !retry) {
    p.armed = true;
    if (applied !== null) {
      advancePending(applied);
    }
    return;
  }
  pending = null;
}

/** Fire, keep or cancel the armed retry against a view: RUNNING fires it once, and a sandbox gone, FAILED, DELETED,
 *  STOPPED after it was seen starting, or the list unavailable for any reason but a reload cancels it. */
function advancePending(v: EnvironmentsView): void {
  const p = pending;
  if (p?.armed !== true) {
    return;
  }
  if (Date.now() > p.deadline) {
    pending = null;
    return;
  }
  if (v.availability !== "available") {
    if (v.reason !== "loading") {
      pending = null;
    }
    return;
  }
  const status = v.sandboxes.find((s) => s.id === p.id)?.status;
  if (status === "RUNNING") {
    p.armed = false;
    void openShell(p.id, p.token, true);
  } else if (status !== undefined && STARTING.has(status)) {
    p.sawActive = true;
  } else if (
    status === undefined ||
    status === "FAILED" ||
    status === "DELETED" ||
    (status === "STOPPED" && p.sawActive)
  ) {
    pending = null;
  }
}

function metaText(s: EnvironmentSandbox): string {
  const meta = [s.status.toLowerCase()];
  if (s.idle_timeout_minutes !== undefined) {
    meta.push(`stops after ${String(s.idle_timeout_minutes)} idle minutes`);
  }
  return meta.join(", ");
}

function networkLine(n: EnvironmentNetwork): string {
  const word = Object.hasOwn(NETWORK_WORDS, n.network_access ?? "")
    ? NETWORK_WORDS[n.network_access ?? ""]
    : undefined;
  const parts = [word ?? "Network access not reported"];
  if (n.vpc !== undefined && n.vpc !== "") {
    parts.push(`VPC ${n.vpc}`);
  }
  if (n.custom_domains.length > 0) {
    parts.push(`also ${n.custom_domains.join(", ")}`);
  }
  return parts.join("; ");
}

/** The row's Resume or Stop, by the sandbox's status. */
function powerButton(s: EnvironmentSandbox): HTMLButtonElement {
  const id = s.id;
  const b =
    s.status === "STOPPED"
      ? smallButton("Resume", () => void resumeEnvironment.dispatch({ id }))
      : smallButton("Stop", () => void stopEnvironment.dispatch({ id }));
  b.dataset["power"] = "";
  return b;
}

function openRename(id: string, row: HTMLElement): void {
  const s = sandboxOf(id);
  if (s === undefined || renames.has(id)) {
    return;
  }
  const name = el("input", {
    type: "text",
    value: s.display_name,
    maxLength: 128,
    autocomplete: "off",
  }) as HTMLInputElement;
  const idle = el("input", {
    type: "number",
    min: "1",
    step: "1",
    inputMode: "numeric",
    autocomplete: "off",
  }) as HTMLInputElement;
  if (s.idle_timeout_minutes !== undefined) {
    idle.value = String(s.idle_timeout_minutes);
  }
  const form = buildAddForm({
    fields: [
      { label: "Name", control: name },
      { label: "Idle minutes", control: idle, optional: true, size: "compact" },
    ],
    label: "Save",
    ariaLabel: `Rename ${s.display_name}`,
    errorId: `environment-rename-error-${String(++formSeq)}`,
  });
  const release = holdFields(`changes to ${s.display_name}`, [name, idle]);
  const close = (): void => {
    release();
    renames.delete(id);
    form.remove();
  };
  form.append(smallButton("Cancel", close));
  const control = wireAddForm(form, {
    onSubmit: async () => {
      const now = sandboxOf(id) ?? s;
      const minutes = wholeNumber(idle);
      const changes: EnvironmentUpdateRequest = {
        ...(name.value !== now.display_name && { display_name: name.value }),
        ...(minutes !== undefined &&
          minutes !== now.idle_timeout_minutes && { idle_timeout_minutes: minutes }),
      };
      if (Object.keys(changes).length === 0) {
        close();
        return;
      }
      const out = await updateEnvironment.dispatch({ id, changes }).outcome;
      if (out.status === "success") {
        close();
      } else if (out.status === "error") {
        control.setError(saidOr(out.error, "Could not change the environment"));
      }
    },
  });
  renames.set(id, close);
  row.append(form);
  name.focus();
}

function sandboxRow(s: EnvironmentSandbox): HTMLElement {
  const id = s.id;
  const network = el(
    "details",
    { className: "ssh-import environment-network" },
    el("summary", { className: "ssh-import-summary" }, "Network"),
  ) as HTMLDetailsElement;
  network.addEventListener(
    "toggle",
    () => {
      void loadEnvironmentNetwork.dispatch({ id }).then((n) => {
        network.append(
          el(
            "p",
            { className: "ssh-row-meta" },
            n === null ? "The network settings could not be read." : networkLine(n),
          ),
        );
      });
    },
    { once: true },
  );
  const row = el("div", { className: "ssh-row" });
  row.dataset["environmentId"] = id;
  const open = smallButton("Open shell", () => {
    clickOpen(id);
  });
  open.classList.add("btn-primary");
  const remove = smallButton("Delete", () => {
    const label = sandboxOf(id)?.display_name ?? s.display_name;
    void confirm({
      title: `Delete ${label}?`,
      body: "The sandbox and everything on its disk are removed from your Kiro account.",
      confirmLabel: "Delete",
      variant: "destructive",
    }).then((yes) => {
      if (yes) {
        void deleteEnvironment.dispatch({ id });
      }
    });
  });
  remove.classList.add("btn-danger");
  row.append(
    el(
      "div",
      { className: "ssh-row-head" },
      el("strong", { className: "ssh-row-name" }, s.display_name),
      el("span", { className: "ssh-row-meta" }, metaText(s)),
    ),
    el(
      "div",
      { className: "ssh-row-actions" },
      open,
      powerButton(s),
      smallButton("Rename", () => {
        openRename(id, row);
      }),
      remove,
    ),
    network,
  );
  return row;
}

/** Text and the Resume or Stop swap only: an open rename form, the Network disclosure and focus stay as they are. */
function patchRow(row: HTMLElement, s: EnvironmentSandbox): void {
  const name = row.querySelector(".ssh-row-name");
  if (name !== null) {
    name.textContent = s.display_name;
  }
  const meta = row.querySelector(".ssh-row-head > .ssh-row-meta");
  if (meta !== null) {
    meta.textContent = metaText(s);
  }
  const power = row.querySelector<HTMLButtonElement>("[data-power]");
  const want = s.status === "STOPPED" ? "Resume" : "Stop";
  if (power !== null && power.textContent !== want) {
    power.replaceWith(powerButton(s));
  }
}

function createForm(): HTMLFormElement {
  const name = el("input", {
    type: "text",
    maxLength: 128,
    autocomplete: "off",
    placeholder: "dev box",
  }) as HTMLInputElement;
  const number = (): HTMLInputElement =>
    el("input", {
      type: "number",
      min: "1",
      step: "1",
      inputMode: "numeric",
      autocomplete: "off",
    }) as HTMLInputElement;
  const idle = number();
  const disk = number();
  const form = buildAddForm({
    fields: [
      { label: "Name", control: name },
      { label: "Idle minutes", control: idle, optional: true, size: "compact" },
      { label: "Extra disk (GiB)", control: disk, optional: true, size: "compact" },
    ],
    label: "Create sandbox",
    ariaLabel: "Create a sandbox",
    errorId: "environment-create-error",
  });
  form.classList.add("environment-create");
  holdFields("a new sandbox", [name, idle, disk]);
  const control = wireAddForm(form, {
    onSubmit: async () => {
      const minutes = wholeNumber(idle);
      const gib = wholeNumber(disk);
      const out = await createEnvironment.dispatch({
        display_name: name.value,
        ...(minutes !== undefined && { idle_timeout_minutes: minutes }),
        ...(gib !== undefined && { extra_volume_size_gib: gib }),
      }).outcome;
      if (out.status === "success") {
        form.reset();
        control.setError(null);
      } else if (out.status === "error") {
        control.setError(saidOr(out.error, "Could not create the environment"));
      }
    },
  });
  return form;
}

/** Apply a view unless it is older than the one shown: a new boot, or a higher seq under the same one. A reload's
 *  `loading` keeps the rows and the section as they are. */
function applyView(root: HTMLElement, v: EnvironmentsView): void {
  if (v.boot === lastBoot && v.seq <= lastSeq) {
    return;
  }
  lastBoot = v.boot;
  lastSeq = v.seq;
  if (v.availability === "available" || v.reason !== "loading") {
    applied = v;
  }
  if (v.availability !== "available") {
    root.hidden = root.hidden || v.reason !== "loading";
    advancePending(v);
    return;
  }
  root.hidden = false;
  if (list !== null) {
    reconcile(list, v.sandboxes, {
      key: (s) => s.id,
      mount: sandboxRow,
      update: patchRow,
      onRemove: (_row, id) => {
        renames.get(id)?.();
      },
    });
  }
  if (empty !== null) {
    empty.hidden = v.sandboxes.length > 0;
  }
  advancePending(v);
}

/** Build the section once and apply each pushed list. Reads nothing: the Integrations panel's loader does. */
export function initEnvironmentsSection(): void {
  const root = maybeEl("environments-mount");
  if (root === null) {
    return;
  }
  list = el("div", { className: "ssh-list" });
  empty = el("p", { className: "section-hint" }, "No sandboxes yet.");
  root.hidden = true;
  root.replaceChildren(
    el("h2", { className: "section-title" }, "Remote environments"),
    el(
      "p",
      { className: "section-hint" },
      "Your Kiro account's persistent sandboxes. Open shell opens one in the Shell panel; chats still run here.",
    ),
    list,
    empty,
    createForm(),
  );
  onSSE("environments_changed", (_chat, v) => {
    applyView(root, v);
  });
}

/** Read the list again, on each activation of the Integrations tab. */
export async function refreshEnvironments(): Promise<void> {
  const root = maybeEl("environments-mount");
  if (root === null) {
    return;
  }
  const v = await loadEnvironments.dispatch();
  if (v !== null) {
    applyView(root, v);
  }
}
