// One bindList over `servers` (keyed by id), so a row element persists across changes and keeps toggle focus. Each
// row's one effect reads its server, status and prewarm signals and patches the row surgically.

import { el, bindList, effect, signal } from "@cplieger/reactive";
import { saidOr } from "./actions/server-sentence.js";

import { $, maybeEl, setControlBusy } from "./dom.js";
import { reconcile } from "./reconcile.js";
import { sigChanged, wireSignature } from "./paint-sig.js";
import { isHttpURL } from "./url-safety.js";
import { onSSE } from "./bus.js";
import { GOVERNANCE_UNAVAILABLE, governanceReasonKind, onGovernanceChange } from "./governance.js";
import type { GovernanceMCPRegistry, GovernanceStatePayload } from "./types.js";
import { onModalClose, openModal } from "./modals.js";
import { refreshConfigStanding, standingBadge } from "./config-standing.js";
import { confirm as confirmDialog } from "./confirm.js";
import { showToast } from "./toast.js";
import { ICON_EDIT_UI, ICON_TRASH_UI, ICON_PLUS_UI, ICON_REFRESH, ICON_WARN } from "./icons.js";
import { iconEl } from "./icon-el.js";
import { spinnerEl } from "./spinner.js";
import {
  type Server,
  type EnvRef,
  type KeyPair,
  type RuntimeStatus,
  type RuntimeState,
  type PrewarmState,
  type ServerDiscovery,
  servers,
  unconfiguredNames,
  unreadableEntries,
  kasUnreadable,
  mcpState,
  adaptStatus,
  standingFor,
  statusSignalFor,
  prewarmSignalFor,
  discoverySignalFor,
  setPrewarm,
  configuredServers,
  identityProviderName,
  identityProviderStatus,
  clientSecretsAvailable,
} from "./mcp-state.js";
import { mountIdentityProviderCard } from "./mcp-identity-provider.js";
import { setEditing, initModal, cleanupModal, CLIENT_SECRET_ID } from "./mcp-panels.js";
import type { MCPEnterpriseAuth, MCPOrigin } from "./wire/types.gen.js";
import { editModeFor } from "./mcp-panels.js";
import {
  toggleServer,
  deleteServer,
  openEdit,
  saveServer,
  reconnectServer,
  relayOAuthCallback,
  signInOrganization,
  signInServer,
} from "./actions/mcp.js";
import { bindLoadingState, isPending, registerCleanup } from "./actions/index.js";
import { holdFields } from "./unsaved.js";
import { holdSubject } from "./subjects/hold.js";

let sectionBody: HTMLDivElement | null = null;
let foreignBody: HTMLDivElement | null = null;
let emptyMsg: HTMLParagraphElement | null = null;
let listBound = false;
let foreignBound = false;
// Held so the governance effect can disable it and toggle the notice.
let addBtn: HTMLButtonElement | null = null;
let govDisabledMsg: HTMLParagraphElement | null = null;

// Per-row cleanups (the row effect and its loading bindings), disposed when the row leaves.
const rowCleanups = new Map<string, (() => void)[]>();
registerCleanup(() => {
  for (const cs of rowCleanups.values()) {
    for (const fn of cs) {
      fn();
    }
  }
  rowCleanups.clear();
});

function buildSectionScaffold(): void {
  const section = maybeEl("mcp-section");
  if (section === null) {
    return;
  }

  const title = el("h2", { className: "section-title" }, "MCP integrations");

  const hint = el(
    "p",
    { className: "section-hint" },
    "Connect your agent to external systems: GitHub, Linear, Postgres, Sentry, or anything else that speaks the Model Context Protocol. Changes apply immediately, including to chats already running. Disabled servers are kept on disk but do not consume context tokens or spawn subprocesses. For servers that need a local package, such as a pip or npm package or a binary, install it first with Add tool in the Tools section above, then fill in credentials here.",
  );

  const btn = el("button", {
    type: "button",
    className: "action-pill",
    "data-tooltip": "Connect integration",
    "aria-label": "Connect integration",
  }) as HTMLButtonElement;
  btn.replaceChildren(iconEl(ICON_PLUS_UI));
  btn.addEventListener("click", () => {
    openAddModal();
  });
  addBtn = btn;

  const actionRow = el("div", { className: "page-toolbar" }, btn);

  govDisabledMsg = el("p", {
    className: "mcp-gov-disabled",
    hidden: true,
  }) as HTMLParagraphElement;
  const unreadableMsg = el("p", {
    className: "mcp-store-unreadable",
    role: "status",
    hidden: true,
  });
  registerCleanup(bindUnreadableNotice(unreadableMsg));
  const registryPanel = el("div", { className: "mcp-registry-panel hidden" }) as HTMLDivElement;
  bindRegistryPanel(registryPanel);

  emptyMsg = el("p", { className: "mcp-empty" }, EMPTY_DEFAULT) as HTMLParagraphElement;
  sectionBody = el("div", { className: "mcp-server-list" }) as HTMLDivElement;
  // A separate container: these servers have no persisted id, and every mutation path on the configured collection
  // addresses a record that does not exist for them.
  foreignBody = el("div", { className: "mcp-server-list mcp-foreign-list" }) as HTMLDivElement;
  const idpCard = el("section", { className: "mcp-idp", "aria-label": "Organization sign-in" });
  registerCleanup(
    mountIdentityProviderCard(idpCard, {
      link: renderOAuthPill,
      // The relay picks the sign-in by the pasted callback's state; the server is only logged.
      paste: () => renderOAuthRelay(""),
    }),
  );

  section.replaceChildren(
    title,
    hint,
    actionRow,
    govDisabledMsg,
    unreadableMsg,
    registryPanel,
    emptyMsg,
    sectionBody,
    foreignBody,
    idpCard,
  );
  bindServerList();
  bindForeignList();
}

/** Show why kiro-cli's mcp.json was refused and how many saved servers the store could not read, hidden while both
 *  read. Exported for testing. */
export function bindUnreadableNotice(host: HTMLElement): () => void {
  return effect(() => {
    const kas = kasUnreadable.value;
    const n = unreadableEntries.value;
    const parts = [
      kas === "" ? "" : `${kas} ${KAS_UNREADABLE_CONSEQUENCE}`,
      n === 0 ? "" : unreadableText(n),
    ];
    const text = parts.filter((p) => p !== "").join(" ");
    host.hidden = text === "";
    host.textContent = text;
  });
}

const KAS_UNREADABLE_CONSEQUENCE =
  "Until the file is fixed, kiro-cli starts none of its servers in any chat.";

/** The notice for n unreadable entries of marotte's mcp.json. */
function unreadableText(n: number): string {
  return n === 1
    ? "1 saved integration could not be read from marotte's mcp.json in its config folder, so it is not listed here. Its entry stays in the file, and the agent keeps its last settings if it had them. Fix or delete the entry, and restart marotte right after editing the file, before changing anything in this section: a change here writes the entry back as it was first read, at the end of the list. The startup log gives its position in the list, and its name when that reads."
    : `${String(n)} saved integrations could not be read from marotte's mcp.json in its config folder, so they are not listed here. Their entries stay in the file, and the agent keeps their last settings if it had them. Fix or delete the entries, and restart marotte right after editing the file, before changing anything in this section: a change here writes the entries back as they were first read, at the end of the list. The startup log gives each one's position in the list, and its name when that reads.`;
}

// Holds the section's elements, keeping applyMcpGovernance pure and testable.
function applyGovernance(g: GovernanceStatePayload): void {
  applyMcpRowPolicy(g);
  if (addBtn !== null && govDisabledMsg !== null && emptyMsg !== null) {
    applyMcpGovernance(g, { add: addBtn, notice: govDisabledMsg, empty: emptyMsg });
  }
}

/** What the organization decides about the configured rows and the registry panel. */
interface RowPolicy {
  /** Why MCP is blocked, while it is; the rows are read-only. */
  readonly lockReason: string | undefined;
  /** Configured servers the organization's registry does not allow. */
  readonly filtered: ReadonlySet<string>;
  /** The registry MCP is restricted to, while it is. */
  readonly registry: GovernanceMCPRegistry | undefined;
}

const rowPolicy = signal<RowPolicy>({
  lockReason: undefined,
  filtered: new Set(),
  registry: undefined,
});

const NOT_IN_REGISTRY = "Not allowed by your organization's MCP registry";
const MCP_ORG_OFF = "MCP is disabled by your organization";
const MCP_UNAVAILABLE = "MCP is unavailable";

/** Publish the row policy every configured row reads. Exported for testing. */
export function applyMcpRowPolicy(g: GovernanceStatePayload): void {
  rowPolicy.value = {
    lockReason: mcpBlockReason(g),
    filtered: new Set(g.mcp_registry?.filtered ?? []),
    registry: g.mcp_registry,
  };
}

/**
 * The registry panel's one writer, repainting on a policy change and on a configured-list change, so neither drops the
 * other's block. Exported for testing.
 */
export function bindRegistryPanel(host: HTMLElement): () => void {
  return effect(() => {
    const policy = rowPolicy.value;
    const configured = servers.ids.value.length === 0 ? [] : configuredServers();
    renderRegistryPanel(host, policy.registry, configured, addRegistryServer, policy.lockReason);
  });
}

/** The account profile turning MCP off outranks an administrator's deny, as in the notice. */
function mcpBlockReason(g: GovernanceStatePayload): string | undefined {
  if (g.known && !g.features.mcp_enabled) {
    return governanceReasonKind(g.disabled_reason) === "unavailable"
      ? MCP_UNAVAILABLE
      : MCP_ORG_OFF;
  }
  return g.locks?.["mcp"]?.reason;
}

/** A `{"type":"registry"}` entry; KAS resolves the rest. */
async function addRegistryServer(name: string): Promise<void> {
  const o = await saveServer.dispatch({
    id: "",
    body: { name, transport: "registry", enabled: true },
  }).outcome;
  if (o.status !== "success") {
    return;
  }
  mcpState.refetchServers();
  void mcpState.refetchStatus();
}

/**
 * Render the organization's registry: a notice naming the configured servers it hides, allowed catalog servers with
 * Add, and entries the catalog lacks. Hidden when not restricted; Add disabled while `lockReason` is set. Exported
 * for testing.
 */
export function renderRegistryPanel(
  host: HTMLElement,
  reg: GovernanceMCPRegistry | undefined,
  configured: readonly Server[],
  onAdd: (name: string) => Promise<void>,
  lockReason?: string,
): void {
  host.classList.toggle("hidden", reg === undefined);
  if (reg === undefined) {
    host.replaceChildren();
    return;
  }
  const have = new Set(configured.map((s) => s.name));
  const children: HTMLElement[] = [
    el(
      "p",
      { className: "mcp-gov-disabled" },
      "Your organization limits MCP to its registry: only the servers below can run, and any other server you configure stays off.",
    ),
  ];
  const list = el("ul", { className: "mcp-registry-list" });
  for (const srv of reg.servers) {
    const added = have.has(srv.name);
    const locked = lockReason !== undefined;
    const btn = el(
      "button",
      { type: "button", className: "btn-small", disabled: added || locked },
      added ? "Added" : "Add",
    ) as HTMLButtonElement;
    btn.setAttribute("aria-label", added ? `${srv.name} is added` : `Add ${srv.name}`);
    if (lockReason !== undefined && !added) {
      btn.dataset["tooltip"] = lockReason;
    }
    btn.addEventListener("click", () => {
      btn.disabled = true;
      void onAdd(srv.name).finally(() => {
        btn.disabled = have.has(srv.name) || locked;
      });
    });
    const text = el("div", { className: "mcp-registry-text" }, el("strong", null, srv.name));
    if (srv.description !== undefined && srv.description !== "") {
      text.appendChild(el("span", { className: "section-hint" }, srv.description));
    }
    list.appendChild(el("li", { className: "mcp-registry-row" }, text, btn));
  }
  if (reg.servers.length === 0) {
    children.push(el("p", { className: "section-hint" }, "Its catalog lists no servers."));
  } else {
    children.push(list);
  }
  // After the catalog: the lead's "the servers below" names the catalog's rows.
  if (reg.filtered.length > 0) {
    children.push(renderHiddenNotice(reg.filtered));
  }
  if (reg.unresolved.length > 0) {
    children.push(
      el(
        "p",
        { className: "section-hint" },
        `Not in your organization's catalog: ${reg.unresolved.join(", ")}.`,
      ),
    );
  }
  host.replaceChildren(...children);
}

/**
 * Every configured server KAS drops in registry mode (its `accessModeFilteredServers`), whether or not this page
 * holds its row: the TUI's managed view names the same list.
 */
function renderHiddenNotice(names: readonly string[]): HTMLElement {
  return el(
    "div",
    { className: "mcp-registry-hidden", role: "note" },
    el(
      "p",
      null,
      "Your organization's MCP registry doesn't include these servers, so kiro-cli won't start them.",
    ),
    el("ul", { className: "mcp-registry-hidden-list" }, ...names.map((n) => el("li", null, n))),
  );
}

/**
 * The three elements the MCP policy decides: the add affordance, the notice saying why it is off, and the empty state
 * naming that affordance. Named, since a positional swap would be silent.
 */
export interface McpGovernanceEls {
  add: HTMLButtonElement;
  notice: HTMLElement;
  empty: HTMLElement;
}

/**
 * Apply the MCP governance policy. Known and off: the add affordance is disabled, the notice says why, and the empty
 * state stops naming it. Unknown leaves it enabled. Registry mode hides it (KAS would discard what it adds). Exported
 * for testing.
 */
export function applyMcpGovernance(g: GovernanceStatePayload, els: McpGovernanceEls): void {
  // An administrator's deny on mcp blocks MCP on any account.
  const adminLock = g.locks?.["mcp"];
  const orgOff = g.known && !g.features.mcp_enabled;
  const disabled = orgOff || adminLock !== undefined;
  const unavailable = orgOff && governanceReasonKind(g.disabled_reason) === "unavailable";
  const registry = g.mcp_registry !== undefined;
  els.add.classList.toggle("hidden", registry);
  els.add.disabled = disabled;
  els.add.setAttribute("data-tooltip", mcpBlockReason(g) ?? "Connect integration");
  els.notice.hidden = !disabled;
  if (disabled) {
    els.notice.textContent =
      !orgOff && adminLock !== undefined
        ? `${adminLock.reason}.`
        : unavailable
          ? `MCP integrations are unavailable. ${GOVERNANCE_UNAVAILABLE}`
          : "MCP integrations are disabled by your organization.";
  }
  els.empty.textContent = disabled ? EMPTY_GOV_OFF : registry ? EMPTY_REGISTRY : EMPTY_DEFAULT;
}

const EMPTY_DEFAULT =
  "No integrations connected yet. Click + to search the official MCP registry or paste a config.";
const EMPTY_GOV_OFF = "No integrations connected, and none can be added while MCP is disabled.";
const EMPTY_REGISTRY =
  "No integrations connected yet. Add one from your organization's registry above.";

function bindServerList(): void {
  if (listBound || sectionBody === null) {
    return;
  }
  listBound = true;
  const empty = emptyMsg;
  bindList(sectionBody, servers, {
    mount: (s, id) => mountRow(s, id),
    onRemove: (_el, id) => {
      cleanupRow(id);
    },
  });
  // Empty-state toggle, a sibling of the bindList container.
  effect(() => {
    if (empty !== null) {
      empty.hidden = servers.ids.value.length > 0;
    }
  });
}

function cleanupRow(id: string): void {
  const cs = rowCleanups.get(id);
  if (cs !== undefined) {
    for (const fn of cs) {
      fn();
    }
    rowCleanups.delete(id);
  }
}

/** Read-only rows for servers this page does not configure, mirroring the configured list's shape. */
function bindForeignList(): void {
  if (foreignBound || foreignBody === null) {
    return;
  }
  foreignBound = true;
  const host = foreignBody;
  registerCleanup(
    effect(() => {
      const names = unconfiguredNames.value;
      // Keyed by name: a row holds a `<details>` the reader can open, and this effect re-runs on any status move.
      // `onRemove` disposes a departing row's effect.
      reconcile(host, names, {
        key: (name: string) => name,
        mount: (name: string) => mountForeignRow(name),
        onRemove: (_el: HTMLElement, name: string) => {
          foreignRowCleanups.get(name)?.();
          foreignRowCleanups.delete(name);
        },
      });
      host.hidden = names.length === 0;
    }),
  );
}

/** Its own map, keyed by name where `rowCleanups` is keyed by id. */
const foreignRowCleanups = new Map<string, () => void>();
registerCleanup(() => {
  for (const stop of foreignRowCleanups.values()) {
    stop();
  }
  foreignRowCleanups.clear();
});

/**
 * One read-only row for a server KAS runs that marotte's store does not hold: dot, name, provenance chip, discovery,
 * and Reconnect and sign-in while live. No toggle, edit or delete. Exported for testing.
 */
export function mountForeignRow(name: string): HTMLElement {
  const dot = el("span", { className: "mcp-dot", role: "img" });
  const nameEl = el("span", { className: "mcp-row-name" }, name);
  const standingSlot = el("span", { className: "mcp-row-standing" });
  const originChip = buildOriginChip();
  const metaText = el("span", { className: "mcp-row-meta-text" });
  const discoveryBox = el("div", { className: "mcp-discovery" }) as HTMLDivElement;
  const ignored = ignoredLine();
  const body = el(
    "div",
    { className: "mcp-row-body" },
    el("div", { className: "mcp-row-name-line" }, dot, nameEl, standingSlot),
    el("div", { className: "mcp-row-meta" }, originChip, metaText),
    ignored.line,
    discoveryBox,
  );
  const reconnectBtn = renderReconnectBtn(name, () => name);
  const actions = el("div", { className: "mcp-row-actions" }, reconnectBtn);
  const row = el(
    "div",
    { className: "mcp-row mcp-row-readonly", "data-server-name": name },
    body,
    actions,
  ) as HTMLDivElement;

  const syncOAuth = oauthControls(body, () => name);

  // A nested effect is not disposed by its enclosing effect, so the list holds its stop function and `onRemove` calls it.
  foreignRowCleanups.get(name)?.();
  foreignRowCleanups.set(
    name,
    effect(() => {
      const st = statusSignalFor(name).value;
      applyStatusDotForeign(dot, name, st);
      applyOriginChip(originChip, st);
      metaText.textContent = renderForeignMeta(st, identityProviderName.value);
      ignored.paint(st);
      applyStanding(standingSlot, name);
      const live = carriesLiveReport(st, false);
      reconnectBtn.hidden = !live;
      syncOAuth(st, live, offersOrgSignIn(st));
      renderDiscovery(discoveryBox, name, discoverySignalFor(name).value, true);
    }),
  );
  return row;
}

/** No config record here, so the reported state is the only input. */
function applyStatusDotForeign(dot: HTMLSpanElement, name: string, st: RuntimeStatus): void {
  dot.className = "mcp-dot";
  const meta = STATUS_META[st.state] ?? STATUS_META.idle; // eslint-disable-line @typescript-eslint/no-unnecessary-condition
  dot.classList.add(meta.css);
  if (isFailedWithError(st)) {
    dot.dataset["tooltip"] = `Failed to initialise: ${st.error}`;
    dot.setAttribute("aria-label", `${name} failed. ${st.error}`);
    return;
  }
  dot.dataset["tooltip"] = meta.title;
  dot.setAttribute("aria-label", `${name}: ${meta.title.toLowerCase()}`);
}

/** The keys kiro-cli ignores for a server, or "" when none. Exported for its test. */
export function ignoredText(st: RuntimeStatus): string {
  const keys = st.ignoredFields ?? [];
  return keys.length === 0 ? "" : `Kiro ignores: ${keys.join(", ")}`;
}

/** Its own line under the meta line, never in it: the meta line ellipsises, and the user must read every key to fix
 *  the config. */
function ignoredLine(): { readonly line: HTMLElement; paint: (st: RuntimeStatus | null) => void } {
  const text = el("span");
  const line = el("p", { className: "mcp-mode-hint", hidden: true }, iconEl(ICON_WARN), " ", text);
  return {
    line,
    paint: (st) => {
      const t = st === null ? "" : ignoredText(st);
      line.hidden = t === "";
      text.textContent = t;
    },
  };
}

/** Meta text for a read-only row; `org` names the organization provider. Exported for testing. */
export function renderForeignMeta(st: RuntimeStatus, org = ""): string {
  const enterprise = enterprisePhrase(st, org);
  if (enterprise !== undefined) {
    return enterprise;
  }
  if (isFailedWithError(st)) {
    return `Failed to start. ${st.error}`;
  }
  switch (st.state) {
    case "connected":
      return "Connected. Its tools are available to the agent";
    case "needs_auth":
      return signInWaitPhrase(st);
    case "signing_in":
      return "Signing in";
    case "disabled":
      return "Disabled. The agent is not using it";
    default:
      return "Not connected";
  }
}

/**
 * One row for a server marotte's store holds. Edit, delete and the toggle unless an administrator denies MCP;
 * Reconnect and sign-in follow the live report. Exported for testing.
 */
export function mountRow(s: Server, id: string): HTMLElement {
  const cleanups: (() => void)[] = [];

  // Built once; the effect syncs only `.checked`, so focus survives.
  const input = el("input", { type: "checkbox" }) as HTMLInputElement;
  input.addEventListener("change", () => {
    input.setAttribute("aria-label", `${input.checked ? "Disable" : "Enable"} ${s.name}`);
    void toggleServer.dispatch(
      { id, enabled: input.checked },
      {
        silent: true,
        onSuccess: () => {
          mcpState.refetchServers();
          // A toggle changes what KAS runs, so status is re-read.
          void mcpState.refetchStatus();
        },
      },
    );
  });
  // A settled toggle returns to the lock's answer, not to enabled.
  cleanups.push(
    bindLoadingState("mcp.toggle_server", input, {
      disabledFn: () => rowPolicy.peek().lockReason !== undefined,
    }),
  );
  const toggle = el(
    "label",
    { className: "toggle mcp-toggle" },
    input,
    el("span", { className: "toggle-slider" }),
  );

  const dot = el("span", { className: "mcp-dot", role: "img" });
  const nameEl = el("span", { className: "mcp-row-name" });
  const transportBadge = el("span", { className: "mcp-transport" });
  const standingSlot = el("span", { className: "mcp-row-standing" });
  const nameLine = el(
    "div",
    { className: "mcp-row-name-line" },
    dot,
    nameEl,
    transportBadge,
    standingSlot,
  );
  const metaText = el("span", { className: "mcp-row-meta-text" });
  const meta = el("div", { className: "mcp-row-meta" }, metaText);
  const ignored = ignoredLine();
  const body = el("div", { className: "mcp-row-body" }, nameLine, meta, ignored.line);

  const reconnectBtn = renderReconnectBtn(s.name, () => (servers.signalFor(id)?.value ?? s).name);
  const editBtn = renderEditBtn(s, cleanups);
  const deleteBtn = renderDeleteBtn(s, cleanups);
  const actions = el("div", { className: "mcp-row-actions" }, reconnectBtn, editBtn, deleteBtn);

  // Its own effect, re-rendering only when this server's discovery changes.
  const discoveryBox = el("div", { className: "mcp-discovery" }) as HTMLDivElement;
  body.appendChild(discoveryBox);
  cleanups.push(
    effect(() => {
      const cur = servers.signalFor(id)?.value ?? s;
      const disc = discoverySignalFor(cur.name).value;
      // A shadowed name's discovery belongs to the running server's own read-only row.
      const live = carriesLiveReport(statusSignalFor(cur.name).value, true);
      renderDiscovery(discoveryBox, cur.name, disc, live);
    }),
  );

  const row = el(
    "div",
    { className: "mcp-row", "data-server-id": id },
    toggle,
    body,
    actions,
  ) as HTMLDivElement;

  // Patch surgically, never replaceChildren, so focus and identity are kept.
  const syncOAuth = oauthControls(body, () => (servers.signalFor(id)?.value ?? s).name);
  const syncClientSecret = clientSecretControl(body, id);
  let prewarmBadge: HTMLSpanElement | null = null;
  cleanups.push(
    effect(() => {
      const cur = servers.signalFor(id)?.value ?? s;
      const st = statusSignalFor(cur.name).value;
      const pw = prewarmSignalFor(id).value;
      const policy = rowPolicy.value;
      const notInRegistry = policy.filtered.has(cur.name);
      const lockReason = policy.lockReason;

      input.checked = cur.enabled;
      input.setAttribute("aria-label", `${cur.enabled ? "Disable" : "Enable"} ${cur.name}`);
      if (!isPending("mcp.toggle_server")) {
        input.disabled = lockReason !== undefined;
      }
      if (lockReason === undefined) {
        toggle.removeAttribute("data-tooltip");
      } else {
        toggle.dataset["tooltip"] = lockReason;
      }
      editBtn.classList.toggle("hidden", lockReason !== undefined);
      deleteBtn.classList.toggle("hidden", lockReason !== undefined);
      row.classList.toggle("mcp-row-readonly", lockReason !== undefined);
      nameEl.textContent = cur.name;
      transportBadge.className = `mcp-transport mcp-transport-${cur.transport}`;
      transportBadge.textContent = cur.transport;
      applyStatusDot(dot, cur, st, notInRegistry);
      metaText.textContent = renderMeta(cur, st, notInRegistry, identityProviderName.value);
      // A shadowed name's report belongs to the running server's own row.
      ignored.paint(st.origin === "user" ? st : null);
      applyStanding(standingSlot, cur.name);

      const live = carriesLiveReport(st, true);
      reconnectBtn.hidden = !live;
      syncOAuth(st, live, offersOrgSignIn(st));
      syncClientSecret(
        live &&
          lockReason === undefined &&
          st.state === "failed" &&
          st.clientSecretRequired === true &&
          clientSecretsAvailable.value,
      );

      prewarmBadge = applyPrewarm(prewarmBadge, nameEl, pw);
    }),
  );

  rowCleanups.set(id, cleanups);
  return row;
}

function applyStanding(slot: HTMLElement, name: string): void {
  const s = standingFor(name);
  if (s === undefined) {
    slot.replaceChildren();
    return;
  }
  slot.replaceChildren(standingBadge(s));
}

/**
 * Whether a row shows a server KAS is running, which Reconnect, sign-in and discovery act on. A config row carries one
 * only for a `user` status. Exported for testing.
 */
export function carriesLiveReport(st: RuntimeStatus, ownRow: boolean): boolean {
  if (ownRow && st.origin !== "user") {
    return false;
  }
  return st.state !== "idle" && st.state !== "disabled";
}

/**
 * Shared by both row kinds: a server awaiting sign-in may be on either. Waiting for sign-in offers Sign in, and waiting
 * for the organization sign-in (`org`) offers that one; a sign-in in progress offers its consent page and the paste box.
 */
function oauthControls(
  body: HTMLElement,
  nameOf: () => string,
): (st: RuntimeStatus, live: boolean, org: boolean) => void {
  let signIn: HTMLButtonElement | null = null;
  let orgSignIn: HTMLButtonElement | null = null;
  let pill: HTMLAnchorElement | null = null;
  let pillUrl: string | null = null;
  let hint: HTMLParagraphElement | null = null;
  let relay: HTMLDetailsElement | null = null;
  return (st, live, org) => {
    if (live && st.state === "needs_auth") {
      signIn ??= body.appendChild(renderSignInBtn(nameOf));
    } else {
      signIn?.remove();
      signIn = null;
    }
    if (live && org) {
      orgSignIn ??= body.appendChild(renderOrgSignInBtn());
    } else {
      orgSignIn?.remove();
      orgSignIn = null;
    }
    if (!live || st.state !== "signing_in") {
      pill?.remove();
      pill = null;
      pillUrl = null;
      hint?.remove();
      hint = null;
      relay?.remove();
      relay = null;
      return;
    }
    if (pill === null || pillUrl !== st.oauth_url) {
      pill?.remove();
      pill = renderOAuthPill(st.oauth_url);
      pillUrl = st.oauth_url;
      body.appendChild(pill);
    }
    hint ??= body.appendChild(
      el("p", { className: "mcp-sign-in-hint" }, SIGN_IN_TIME_LIMIT) as HTMLParagraphElement,
    );
    // A relayed code is spent, so a second paste can only fail.
    if (st.relayed) {
      relay?.remove();
      relay = null;
    } else if (relay === null) {
      relay = renderOAuthRelay(nameOf());
      body.appendChild(relay);
    }
  };
}

/** A failed row's "Add client secret", for a server whose authorization server refused its OAuth client: it opens the
 *  server's form at the secret field. */
function clientSecretControl(body: HTMLElement, id: string): (shown: boolean) => void {
  let btn: HTMLButtonElement | null = null;
  return (shown) => {
    if (!shown) {
      btn?.remove();
      btn = null;
      return;
    }
    if (btn === null) {
      btn = el(
        "button",
        { type: "button", className: "btn-small mcp-sign-in-btn" },
        "Add client secret",
      ) as HTMLButtonElement;
      btn.addEventListener("click", () => {
        void openEditModal(id, CLIENT_SECRET_ID);
      });
      body.appendChild(btn);
    }
  };
}

/** KAS waits for the consent at most the server's connect timeout: 60 s by default, 600 s at most. */
const SIGN_IN_TIME_LIMIT =
  "Finish signing in within the server's connection timeout: 60 seconds unless its timeout is set higher, up to 10 minutes.";

const STATUS_META: Readonly<Record<RuntimeState, { css: string; title: string }>> = {
  connected: { css: "connected", title: "Connected" },
  needs_auth: { css: "oauth", title: "Needs authentication" },
  needs_org_sign_in: { css: "oauth", title: "Needs organization sign-in" },
  signing_in: { css: "oauth", title: "Signing in" },
  idle: { css: "idle", title: "Not connected because no chat is running" },
  failed: { css: "failed", title: "Failed to initialise" },
  disabled: { css: "disabled", title: "Disabled" },
};

/** The provenance a row's chip and copy read off a status. */
type RowProvenance = Pick<RuntimeStatus, "origin" | "originRoot" | "originPower">;

/** `user` has no entry: the config list already owns that row, and a chip on every row means nothing. */
const ORIGIN_META: Readonly<
  Record<Exclude<MCPOrigin, "user">, (p: RowProvenance) => { label: string; title: string }>
> = {
  workspace: (p) => ({
    label: "from the workspace config",
    title: `Defined in ${p.originRoot ?? "a workspace"}/.kiro/settings/mcp.json. Edit it there; this page cannot edit or remove it.`,
  }),
  power: (p) => ({
    label: p.originPower === undefined ? "from a Power" : `from the ${p.originPower} Power`,
    title:
      "An installed Power contributed this server. Manage it where the Power is installed. This page cannot edit or remove it.",
  }),
  bundled: () => ({
    label: "bundled with Kiro",
    title: "Kiro ships this server, so this page cannot edit or remove it.",
  }),
  unknown: () => ({
    label: "not managed here",
    title:
      "The agent reported this server, but it is not in this page's configuration. It comes from a config marotte does not manage, so it cannot be edited or removed here.",
  }),
};

function buildOriginChip(): HTMLSpanElement {
  return el("span", { className: "mcp-origin", hidden: true });
}

/** Show or hide the provenance chip for a status's origin. Exported for testing. */
export function applyOriginChip(chip: HTMLSpanElement, p: RowProvenance): void {
  if (p.origin === "user") {
    chip.hidden = true;
    chip.textContent = "";
    chip.removeAttribute("data-tooltip");
    return;
  }
  const meta = ORIGIN_META[p.origin](p);
  chip.hidden = false;
  chip.textContent = meta.label;
  chip.dataset["tooltip"] = meta.title;
}

/** Who defines the server running under a name marotte holds. */
function shadowSource(p: RowProvenance): string {
  switch (p.origin) {
    case "workspace":
      return "the workspace config";
    case "power":
      return p.originPower === undefined ? "a Power" : `the ${p.originPower} Power`;
    case "bundled":
      return "Kiro's bundled config";
    default:
      return "another config";
  }
}

function isFailedWithError(
  st: RuntimeStatus,
): st is RuntimeStatus & { state: "failed"; error: string } {
  const FAILED: RuntimeState = "failed";
  return st.state === FAILED && st.error !== "";
}

function applyStatusDot(
  dot: HTMLSpanElement,
  s: Server,
  st: RuntimeStatus,
  notInRegistry: boolean,
): void {
  dot.className = "mcp-dot";
  if (st.origin !== "user") {
    dot.classList.add(STATUS_META.idle.css);
    dot.dataset["tooltip"] = "Not in use";
    dot.setAttribute("aria-label", `${s.name}: not in use`);
    return;
  }
  if (notInRegistry) {
    dot.classList.add("disabled");
    dot.dataset["tooltip"] = NOT_IN_REGISTRY;
    dot.setAttribute("aria-label", `${s.name}: not allowed by the MCP registry`);
    return;
  }
  if (!s.enabled) {
    dot.classList.add("disabled");
    dot.dataset["tooltip"] = "Disabled";
    dot.setAttribute("aria-label", `${s.name}: disabled`);
    return;
  }
  const meta = STATUS_META[st.state] ?? STATUS_META.idle; // eslint-disable-line @typescript-eslint/no-unnecessary-condition
  dot.classList.add(meta.css);
  if (isFailedWithError(st)) {
    dot.dataset["tooltip"] = `Failed to initialise: ${st.error}`;
    dot.setAttribute("aria-label", `${s.name} failed. ${st.error}`);
  } else {
    dot.dataset["tooltip"] = meta.title;
    dot.setAttribute("aria-label", `${s.name}: ${meta.title.toLowerCase()}`);
  }
}

/**
 * `collectKeyPairs` skips a row with an empty trimmed name and the editor seeds one blank row, so a bare count would
 * report a credential nobody entered.
 */
function namedPairs(pairs: readonly KeyPair[] | undefined): number {
  return (pairs ?? []).filter((p) => p.name.trim() !== "").length;
}

/**
 * What credentials this server carries. Read off the masked record (pair names and slice length survive, oauth
 * members are unmasked), reporting what the record holds whatever the transport uses.
 */
export function credentialSummary(s: Server): string {
  const parts: string[] = [];
  const env = namedPairs(s.env);
  if (env > 0) {
    parts.push(env === 1 ? "1 environment variable" : `${env} environment variables`);
  }
  const headers = namedPairs(s.headers);
  if (headers > 0) {
    parts.push(headers === 1 ? "1 header" : `${headers} headers`);
  }
  if ((s.oauth_client_id ?? "") !== "" || (s.oauth_client_metadata_url ?? "") !== "") {
    parts.push("OAuth client configured");
  }
  return parts.length === 0 ? "no credentials" : parts.join(", ");
}

const REF_CAUSE_PHRASE: Record<EnvRef["cause"], string> = {
  withheld: "is withheld from kiro-cli",
  unset: "is not set",
  unsupported: "is not Kiro syntax",
};

/** The references kiro-cli will hand this server literally: the first two by name, then a count. Exported for testing. */
export function refsPhrase(s: Server): string {
  const refs = s.unresolved_refs ?? [];
  const named = refs.slice(0, 2).map((r) => "${" + r.name + "} " + REF_CAUSE_PHRASE[r.cause]);
  if (refs.length > 2) {
    named.push(`+${String(refs.length - 2)} more`);
  }
  return named.join(", ");
}

function signInWaitPhrase(st: RuntimeStatus & { state: "needs_auth" }): string {
  return st.error === undefined ? "Waiting for sign-in" : `Sign-in failed. ${st.error}`;
}

/** `connected` and `idle` get none: the dot says so, and a phrase would push the rest out of the track. */
function statePhrase(st: RuntimeStatus, org: string): string {
  const enterprise = enterprisePhrase(st, org);
  if (enterprise !== undefined) {
    return enterprise;
  }
  if (st.state === "failed") {
    return st.error === "" ? "Failed to start" : `Failed to start. ${st.error}`;
  }
  if (st.state === "needs_auth") {
    return signInWaitPhrase(st);
  }
  if (st.state === "signing_in") {
    return "Signing in";
  }
  return "";
}

/**
 * The row's meta line: state phrase, unfilled references, credentials, then the source, because the line ellipsises
 * and the source is the long segment; `org` names the organization provider. Exported for its order test.
 */
export function renderMeta(s: Server, st: RuntimeStatus, notInRegistry = false, org = ""): string {
  if (st.origin !== "user") {
    return `Not in use: ${shadowSource(st)} defines a server with this name`;
  }
  if (notInRegistry) {
    return NOT_IN_REGISTRY;
  }
  if (!s.enabled) {
    return "Disabled";
  }
  const source = s.transport === "stdio" ? (s.command ?? "") : (s.url ?? "");
  return [statePhrase(st, org), refsPhrase(s), credentialSummary(s), source]
    .filter((p) => p !== "")
    .join(" · ");
}

/** kiro-cli's reasons a server waits on the organization sign-in, which its row's Sign in starts. */
const ORG_SIGN_IN_REASONS: ReadonlySet<string> = new Set([
  "idp-sign-in-required",
  "idp-session-expired",
]);

/** Whether a row offers the organization Sign in: the server waits on it and no organization sign-in runs. Reactive. */
function offersOrgSignIn(st: RuntimeStatus): boolean {
  if (!ORG_SIGN_IN_REASONS.has(st.enterprise?.reason ?? "")) {
    return false;
  }
  const org = identityProviderStatus.value;
  return org?.signing_in !== true && org?.status?.state !== "signing-in";
}

/**
 * A server's organization sign-in in kiro-cli's own words (its TUI's MCP list), undefined for a server that does not
 * use it or a reason kiro-cli added later. `org` is the provider's name, "" when unknown.
 */
function enterprisePhrase(st: RuntimeStatus, org: string): string | undefined {
  const e: MCPEnterpriseAuth | undefined = st.enterprise;
  if (e === undefined) {
    return undefined;
  }
  const named = org === "" ? "" : ` (${org})`;
  const desc = e.server_description ?? "";
  switch (e.reason ?? "") {
    case "":
      if (st.state === "connected") {
        return org === "" ? "Signed in through your organization" : `Signed in through ${org}`;
      }
      return desc === "" ? undefined : desc;
    case "idp-sign-in-required":
      return `Needs organization sign-in${named}`;
    case "idp-session-expired":
      return `Organization sign-in expired${named}`;
    case "denied":
      return `Not granted by your organization${desc === "" ? "" : `: ${desc}`}. Reconnect to check again`;
    case "idp-not-configured":
      return "Needs an organization sign-in. Set one up under Organization sign-in below";
    case "unsupported":
      return "Does not accept organization sign-in";
    case "failed":
      return `Organization sign-in failed${desc === "" ? "" : `: ${desc}`}`;
    default:
      return undefined;
  }
}

/** Returns the badge, or null when cleared, so the caller tracks it. */
function applyPrewarm(
  badge: HTMLSpanElement | null,
  nameEl: HTMLElement,
  pw: PrewarmState,
): HTMLSpanElement | null {
  if (pw === "none") {
    badge?.remove();
    return null;
  }
  let b = badge;
  if (b === null) {
    b = el("span", { className: "prewarm-badge" });
    nameEl.after(b);
  }
  b.textContent = pw === "installing" ? "Installing…" : "Install failed";
  b.classList.toggle("prewarm-failed", pw !== "installing");
  return b;
}

/** A link, never window.open: the consent URL arrives over SSE, which is no user gesture. */
function renderOAuthPill(url: string): HTMLAnchorElement {
  const safe = isHttpURL(url);
  return el(
    "a",
    {
      className: "mcp-oauth-pill",
      href: safe ? url : "#",
      target: "_blank",
      rel: "noopener noreferrer",
      title: safe
        ? "Open the server's authorisation page in a new tab."
        : "The server sent an unsafe URL that is not http or https.",
    },
    safe ? "Open sign-in page" : "Invalid OAuth URL",
  ) as HTMLAnchorElement;
}

/** Starts the organization sign-in, which the Organization sign-in card follows. */
function renderOrgSignInBtn(): HTMLButtonElement {
  const btn = el(
    "button",
    { type: "button", className: "btn-small mcp-sign-in-btn mcp-org-sign-in-btn" },
    "Sign in",
  ) as HTMLButtonElement;
  btn.addEventListener("click", () => {
    if (btn.disabled) {
      return;
    }
    setControlBusy(btn, true);
    void signInOrganization.dispatch(undefined).finally(() => {
      setControlBusy(btn, false);
    });
  });
  return btn;
}

function renderSignInBtn(serverName: () => string): HTMLButtonElement {
  const btn = el(
    "button",
    {
      type: "button",
      className: "btn-small mcp-sign-in-btn",
      "data-tooltip": "Start a new sign-in. It replaces the credentials this server has stored.",
    },
    "Sign in",
  ) as HTMLButtonElement;
  btn.addEventListener("click", () => {
    if (btn.disabled) {
      return;
    }
    setControlBusy(btn, true);
    void signInServer.dispatch({ server: serverName() }).finally(() => {
      setControlBusy(btn, false);
    });
  });
  return btn;
}

/**
 * The rescue box for a sign-in whose redirect landed on the wrong machine: KAS listens on the container's localhost,
 * so a remote browser's callback dies. Inline, beside the field the refusal names; collapsed by default.
 */
export function renderOAuthRelay(serverName: string): HTMLDetailsElement {
  const input = el("input", {
    type: "url",
    className: "mcp-relay-input",
    // No `required` or `pattern`: the server checks against the authorization URL it stored.
    placeholder: "http://localhost:1234/oauth/callback?code=…",
    "aria-label": "The address the sign-in page could not reach",
    autocomplete: "off",
    spellcheck: "false",
  }) as HTMLInputElement;
  holdFields(`a sign-in address for ${serverName}`, [input]);

  const note = el("p", { className: "mcp-relay-note" }) as HTMLParagraphElement;
  const setNote = (text: string, kind: "err" | "ok" | "") => {
    note.textContent = text;
    note.classList.toggle("mcp-relay-err", kind === "err");
    note.classList.toggle("mcp-relay-ok", kind === "ok");
  };

  const submit = el(
    "button",
    { type: "button", className: "btn-small" },
    "Finish",
  ) as HTMLButtonElement;
  submit.addEventListener("click", () => {
    const pasted = input.value.trim();
    if (pasted === "") {
      setNote("Paste the address from the page that failed to load.", "err");
      return;
    }
    setControlBusy(submit, true);
    setNote("Delivering…", "");
    void relayOAuthCallback
      .dispatch(
        { server: serverName, redirect_url: pasted },
        {
          onSuccess: () => {
            // Delivered, not connected: the token exchange is KAS's to finish, and only `_kiro/mcp/status` reports it.
            setNote("Delivered. Waiting for the server to finish signing in…", "ok");
            input.value = "";
            void mcpState.refetchStatus();
          },
          // Only the server can name which part was wrong; the client never sees the stored authorization URL.
          onError: (err) => {
            setNote(saidOr(err, "Could not deliver the sign-in"), "err");
          },
        },
      )
      .finally(() => {
        setControlBusy(submit, false);
      });
  });

  const box = el(
    "details",
    { className: "mcp-relay" },
    el("summary", {}, "The sign-in page did not load?"),
    el(
      "p",
      { className: "mcp-relay-help" },
      "The sign-in redirects to an address only this container can reach. Copy the " +
        "whole address from the page that failed to load and paste it here.",
    ),
    el("div", { className: "mcp-relay-row" }, input, submit),
    note,
  ) as HTMLDetailsElement;
  return box;
}

function renderEditBtn(s: Server, cleanups: (() => void)[]): HTMLButtonElement {
  const btn = el("button", {
    type: "button",
    className: "icon-btn",
    "data-tooltip": "Edit",
    "aria-label": `Edit ${s.name}`,
  }) as HTMLButtonElement;
  btn.replaceChildren(iconEl(ICON_EDIT_UI));
  // Visibility is the row effect's: a locked row has no edit.
  btn.addEventListener("click", () => {
    void openEditModal(s.id);
  });
  cleanups.push(bindLoadingState("mcp.open_edit", btn));
  return btn;
}

function renderDeleteBtn(s: Server, cleanups: (() => void)[]): HTMLButtonElement {
  const btn = el("button", {
    type: "button",
    className: "icon-btn danger",
    "data-tooltip": "Remove",
    "aria-label": `Remove ${s.name}`,
  }) as HTMLButtonElement;
  btn.replaceChildren(iconEl(ICON_TRASH_UI));
  cleanups.push(bindLoadingState("mcp.delete_server", btn));
  btn.addEventListener("click", () => {
    void (async () => {
      const ok = await confirmDialog({
        title: `Remove "${s.name}"?`,
        body: "The agent loses access to this integration immediately.",
        confirmLabel: "Remove",
        variant: "destructive",
      });
      if (!ok) {
        return;
      }
      void deleteServer.dispatch(
        { id: s.id },
        {
          onSuccess: () => {
            mcpState.refetchServers();
            void mcpState.refetchStatus();
          },
        },
      );
    })();
  });
  return btn;
}

function renderReconnectBtn(label: string, serverName: () => string): HTMLButtonElement {
  const btn = el("button", {
    type: "button",
    className: "icon-btn",
    "data-tooltip": "Reconnect",
    "aria-label": `Reconnect ${label}`,
  }) as HTMLButtonElement;
  btn.replaceChildren(iconEl(ICON_REFRESH));
  btn.addEventListener("click", () => {
    if (btn.disabled) {
      return;
    }
    setControlBusy(btn, true);
    btn.replaceChildren(spinnerEl());
    void reconnectServer
      .dispatch(
        { server: serverName() },
        {
          onSuccess: () => {
            // The reset re-emits _kiro/mcp/status; refetch for the dot and discovery.
            void mcpState.refetchStatus();
          },
        },
      )
      .finally(() => {
        setControlBusy(btn, false);
        btn.replaceChildren(iconEl(ICON_REFRESH));
      });
  });
  return btn;
}

function orFallback(primary: string, fallback: string): string {
  return primary !== "" ? primary : fallback;
}

/** The served skills kiro-cli does not load, and why, or "" when none. Exported for its test. */
function skippedSkillsText(disc: ServerDiscovery): string {
  const parts = disc.skipped_skills.map((s) => {
    const name = s.name ?? s.uri ?? "";
    return name === "" ? s.reason : `${name} (${s.reason})`;
  });
  if (disc.skills_error !== "") {
    parts.push(`list failed: ${disc.skills_error}`);
  }
  return parts.length === 0 ? "" : `Kiro skipped skills: ${parts.join(", ")}`;
}

/**
 * (Re)render the per-server prompts/resources/skills disclosure; hidden when disabled or empty. Guarded: the box is a
 * `<details>` whose open state nothing else records, and both callers run on state that moves without it.
 */
function renderDiscovery(
  box: HTMLDivElement,
  serverName: string,
  disc: ServerDiscovery,
  enabled: boolean,
): void {
  if (!sigChanged(box, [serverName, enabled ? "1" : "", wireSignature(disc)])) {
    return;
  }
  box.replaceChildren();
  const count =
    disc.prompts.length +
    disc.resources.length +
    disc.resource_templates.length +
    disc.skills.length;
  const skipped = skippedSkillsText(disc);
  if (!enabled || (count === 0 && skipped === "")) {
    box.hidden = true;
    return;
  }
  box.hidden = false;
  if (skipped !== "") {
    // Outside the disclosure: a skill the user expects and the agent lacks must be seen unopened.
    box.appendChild(el("p", { className: "mcp-mode-hint" }, iconEl(ICON_WARN), " ", skipped));
  }
  if (count === 0) {
    return;
  }

  const details = el("details", { className: "mcp-discovery-details" });
  const label = disc.skills.length > 0 ? "Prompts, resources & skills" : "Prompts & resources";
  details.appendChild(
    el("summary", { className: "mcp-discovery-summary" }, `${label} (${String(count)})`),
  );
  if (disc.prompts.length > 0) {
    details.appendChild(el("div", { className: "mcp-disc-group" }, "Prompts"));
    for (const p of disc.prompts) {
      details.appendChild(discItem(p.name, p.description));
    }
  }
  if (disc.resources.length > 0) {
    details.appendChild(el("div", { className: "mcp-disc-group" }, "Resources"));
    for (const res of disc.resources) {
      details.appendChild(discItem(orFallback(res.name, res.uri), res.description));
    }
  }
  if (disc.resource_templates.length > 0) {
    details.appendChild(el("div", { className: "mcp-disc-group" }, "Resource templates"));
    for (const t of disc.resource_templates) {
      details.appendChild(
        discItem(orFallback(t.name, t.uri_template), t.description ?? t.uri_template),
      );
    }
  }
  if (disc.skills.length > 0) {
    details.appendChild(el("div", { className: "mcp-disc-group" }, "Skills"));
    for (const sk of disc.skills) {
      details.appendChild(discItem(sk.handle, sk.description));
    }
  }
  box.appendChild(details);
}

function discItemLabel(name: string, description: string | undefined): HTMLElement {
  const label = el(
    "div",
    { className: "mcp-disc-item-label" },
    el("span", { className: "mcp-disc-item-name" }, name),
  );
  if (description !== undefined && description !== "") {
    label.appendChild(el("span", { className: "mcp-disc-item-desc" }, description));
  }
  return label;
}

/** A listed prompt, resource, template or skill: its name and description, nothing to press. The composer reaches
 *  them: a prompt is a slash command, a resource or template a `#mcp:` mention on the engine's pool, and a skill
 *  the agent loads by its handle. */
function discItem(name: string, description: string | undefined): HTMLElement {
  return el("div", { className: "mcp-disc-item" }, discItemLabel(name, description));
}

function openAddModal(): void {
  setEditing({ id: "" });
  initModal({ mode: "search", server: null });
  openModal($.mcpModal);
}

/** focusId names the field the form opens at, the dialog's own first field when absent. */
async function openEditModal(id: string, focusId?: string): Promise<void> {
  const s = await openEdit.dispatch(id);
  if (s === null) {
    return;
  }
  setEditing({ id });
  initModal({ mode: editModeFor(s), server: s });
  openModal($.mcpModal);
  if (focusId !== undefined) {
    maybeEl(focusId)?.focus();
  }
}

export function initMCP(): void {
  buildSectionScaffold();

  // The cleanup must run on every close path, so it hangs off the controller's onClose.
  onModalClose($.mcpModal, cleanupModal);

  // Held for the page's life, so each first hold is the boot read: the status toasts fire on every
  // page, and this section, which draws the sign-in, mounts at boot.
  const page = signal(true);
  holdSubject("mcp_status", "", page);
  holdSubject("mcp_identity_provider", "", page);
  // Status and config flow through the per-server signals; rows re-render reactively.
  onSSE("mcp_config_changed", () => {
    mcpState.refetchServers();
    void mcpState.refetchStatus();
    void mcpState.refetchIdentityProvider();
  });
  onSSE("mcp_identity_provider", (_chat, p, subject) => {
    mcpState.applyIdentityProviderFrame(p, subject);
  });
  onSSE("mcp_status", (_chat, p, subject) => {
    // Toasts fire from the change the mirror applied, so a frame older than the row held raises none.
    const c = mcpState.applyStatusFrame(p.server, p.status, subject);
    const next = c?.next;
    if (next === undefined) {
      return;
    }
    const prev = c?.prev === undefined ? undefined : adaptStatus(c.prev);
    if (next.state === "failed") {
      announceMCPFailure(p.server, next.error ?? "", prev?.state ?? "idle");
    } else if (
      next.state === "needs_auth" &&
      next.error !== undefined &&
      next.error !== "" &&
      (prev?.state !== "needs_auth" || prev.error !== next.error)
    ) {
      showToast(signInFailureText(p.server, next.error), "error");
    }
  });
  onSSE("mcp_prewarm", (_chat, p) => {
    for (const id of p.server_ids) {
      setPrewarm(id, p.state);
    }
  });

  // Fires immediately if governance is known, then on every change.
  onGovernanceChange(applyGovernance);

  mcpState.refetchServers();
  refreshConfigStanding();
}

// A toast when a server turns out to be broken, with no proactive probing: the failure is the one kiro-cli reported.

/**
 * Dedupe on the state transition: KAS emits one status copy per resident session, so one reconnect is a broadcast
 * storm. Leaving `failed` re-arms it.
 */
export function announceMCPFailure(server: string, reason: string, prevState: RuntimeState): void {
  if (prevState === "failed") {
    return;
  }
  showToast(mcpFailureText(server, reason), "error");
}

/** The toast for a Sign in kiro-cli refused; the server still waits, so its row offers Sign in again. */
function signInFailureText(server: string, reason: string): string {
  return `Signing in to "${server}" failed: ${reason.trim()}`;
}

/** kiro-cli's own text separates "command not found" from a timeout. It can be empty, so the fallback names the server. */
export function mcpFailureText(server: string, reason: string): string {
  const trimmed = reason.trim();
  if (trimmed === "") {
    return `Integration "${server}" failed to start.`;
  }
  return `Integration "${server}" failed to start: ${trimmed}`;
}
