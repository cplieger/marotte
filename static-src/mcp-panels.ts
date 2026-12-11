// Add/edit modal forms (registry search, npm, remote, raw JSON, registry overrides), submit helpers and pair editors.

import { $, byId, maybeEl, queryAll, queryEl } from "./dom.js";
import { inDoubt, saidOr, unanswered } from "./actions/server-sentence.js";
import { el } from "@cplieger/reactive";
import { closeModal, RollingOutput } from "./modals.js";
import {
  type Server,
  type Transport,
  SECRET_MASK,
  mcpState,
  clientSecretsAvailable,
  discoverySignalFor,
  identityProviderConfigured,
  statusSignalFor,
} from "./mcp-state.js";
import {
  type EditablePair,
  renderKeyPairList,
  appendKeyPair,
  collectKeyPairs,
} from "./mcp-pairs.js";
import { buildChip } from "./chip.js";
import { wireAddForm } from "./add-form.js";
import type { AddForm } from "./add-form.js";
import {
  type ImportNote,
  type ValidationField,
  clearClientSecret,
  importServers,
  saveServer,
  setClientSecret,
  searchRegistry,
  validationFieldsOf,
} from "./actions/mcp.js";
import { getToolsStatus } from "./actions/tools.js";
import { installToolAndWait } from "./tools.js";
import { bindLoadingState } from "./actions/index.js";
import type { ActionOutcome } from "./actions/index.js";
import { initSegmentedBar } from "./segmented-bar.js";
import {
  type InstallField,
  initSearchPanel,
  setSwitchMode,
  cleanupSearch,
} from "./mcp-panels-search.js";
import { bindLoadingSpinner } from "./spinner.js";
import { holdUnsaved, recheckUnsaved } from "./unsaved.js";

// "registry" has no tab: it is reached only by editing an organization-catalog row.
type AddMode = "search" | "remote" | "npm" | "raw" | "registry";

interface EditingContext {
  id: string;
}

class EditSession {
  editing: EditingContext = { id: "" };
  disabledToolsList: string[] = [];

  reset(): void {
    this.editing = { id: "" };
    this.disabledToolsList = [];
  }

  startEdit(id: string): void {
    this.reset();
    this.editing = { id };
  }

  startAdd(): void {
    this.reset();
  }
}

const session = new EditSession();

/** Cancel in-flight work, tear down the search subscription and drop what a secret may sit in (the client secret, a
 *  raw paste and their opening snapshot) on every dismissal, since the parked modal is reused by every mode. */
export function cleanupModal(): void {
  cleanupSearch();
  searchRegistry.cancel();
  for (const id of [CLIENT_SECRET_ID, "mcp-raw-input"]) {
    const f = maybeEl<HTMLInputElement | HTMLTextAreaElement>(id);
    if (f !== null) {
      f.value = "";
    }
  }
  for (const id of ["mcp-remote-error", "mcp-raw-error"]) {
    const e = maybeEl(id);
    e?.replaceChildren();
    e?.classList.add("hidden");
  }
  openedFields = [];
}

export function setEditing(ctx: EditingContext): void {
  if (ctx.id === "") {
    session.startAdd();
  } else {
    session.startEdit(ctx.id);
  }
}

interface InitArgs {
  mode: AddMode;
  server: Server | null;
}

const MODE_TABS: readonly { readonly id: AddMode; readonly label: string }[] = [
  { id: "search", label: "Search registry" },
  { id: "remote", label: "Remote URL" },
  { id: "npm", label: "npm package" },
  { id: "raw", label: "Paste JSON" },
];

/** Wired once per bar: the controller adds listeners, and the modal opens many times. */
const paintTabsFor = new WeakMap<HTMLElement, (mode: AddMode) => void>();
let paintTabs: ((mode: AddMode) => void) | undefined;

export function initModal(args: InitArgs): void {
  const title = byId<HTMLSpanElement>("mcp-modal-title");
  title.textContent = session.editing.id === "" ? "Connect integration" : "Edit integration";

  const tabs = byId<HTMLElement>("mcp-modal-tabs");
  tabs.classList.toggle("hidden", session.editing.id !== "");
  paintTabs = paintTabsFor.get(tabs);
  if (paintTabs === undefined) {
    paintTabs = initSegmentedBar(tabs, {
      attr: "data-mcp-mode",
      idPrefix: "mcp",
      tabs: MODE_TABS,
      onSelect: (mode) => {
        setMode(mode, null);
      },
    });
    paintTabsFor.set(tabs, paintTabs);
  }

  initToolListSection(SECTION_DISABLED, args.server);
  // Seeded all the same, so the save sends the stored list back unchanged.
  if (args.mode === "registry") {
    byId<HTMLDivElement>(SECTION_DISABLED.sectionID).classList.add("hidden");
  }
  setMode(args.mode, args.server);
  holdModal();
}

/** The modal's text fields as initModal left them; the search box only steers the list. */
let openedFields: readonly (readonly [HTMLInputElement | HTMLTextAreaElement, string])[] = [];
let modalHeld = false;

function modalFields(modal: HTMLElement): (HTMLInputElement | HTMLTextAreaElement)[] {
  return [
    ...modal.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>(
      'input:not([type="checkbox"], [type="search"]), textarea',
    ),
  ];
}

/** Held while the modal is open (closed, it is parked off the page) and a field differs from its
 *  opening value, or a pair row holding text was removed. */
function holdModal(): void {
  openedFields = modalFields($.mcpModal).map((f) => [f, f.value] as const);
  recheckUnsaved();
  if (modalHeld) {
    return;
  }
  modalHeld = true;
  holdUnsaved("an integration being connected", () => {
    const modal = $.mcpModal;
    if (!modal.isConnected) {
      return false;
    }
    const opened = new Map(openedFields);
    return (
      modalFields(modal).some((f) => f.value !== (opened.get(f) ?? "")) ||
      openedFields.some(([f, v]) => v !== "" && !modal.contains(f))
    );
  });
}

// Each mode's initialiser. The npm form states its own transport at its save site.
const PANEL_MODES: Readonly<Record<AddMode, (existing: Server | null) => void>> = {
  search: () => {
    initSearchPanel();
  },
  remote: (s) => {
    initRemotePanel(s);
  },
  npm: (s) => {
    initNpmPanel(s);
  },
  raw: (s) => {
    initRawPanel(s);
  },
  registry: (s) => {
    if (s !== null) {
      initRegistryPanel(s);
    }
  },
};

// `data-mcp-mode` marks a panel and a tab button per mode, so the selector must say which.
const PANEL_SELECTOR = ".mcp-mode-panel[data-mcp-mode]";

function setMode(mode: AddMode, existing: Server | null): void {
  // HTMLElement: the remote panel is a <form>, and this loop touches only classList and dataset.
  for (const panel of queryAll<HTMLElement>(PANEL_SELECTOR)) {
    const panelMode = panel.dataset["mcpMode"] ?? "";
    panel.classList.toggle("hidden", panelMode !== mode);
    if (!MODE_TABS.some((t) => t.id === panelMode)) {
      continue;
    }
    // The panel half of the pairing the controller's `aria-controls` writes.
    panel.setAttribute("role", "tabpanel");
    panel.id = `mcp-panel-${panelMode}`;
    panel.setAttribute("aria-labelledby", `mcp-tab-${panelMode}`);
  }
  paintTabs?.(mode);

  PANEL_MODES[mode](existing);
}

// One response can name several bad fields, so the fields are marked and the messages listed under them.

const OAUTH_MODE_ID = "mcp-remote-oauth-mode";
const OAUTH_ISSUER_ID = "mcp-remote-oauth-issuer";

/** The remote form's write-only client secret field, which a failed row's "Add client secret" focuses. */
export const CLIENT_SECRET_ID = "mcp-remote-oauth-client-secret";

/** Wire field name -> input id; the wire names are the server's own. A field with no input still prints its message. */
const FIELD_INPUT_IDS: ReadonlyMap<string, readonly string[]> = new Map([
  ["name", ["mcp-remote-name", "mcp-npm-name"]],
  ["url", ["mcp-remote-url"]],
  ["command", ["mcp-npm-pkg"]],
  ["args", ["mcp-npm-pkg"]],
  ["transport", ["mcp-remote-transport"]],
  ["headers", ["mcp-remote-headers", "mcp-registry-headers"]],
  ["env", ["mcp-npm-env", "mcp-registry-env"]],
  ["oauth_client_id", ["mcp-remote-oauth-client-id"]],
  ["oauth_mode", [OAUTH_MODE_ID]],
  ["oauth_issuer", [OAUTH_ISSUER_ID]],
  ["identity_provider.issuer", ["mcp-idp-issuer"]],
  ["identity_provider.client_id", ["mcp-idp-client-id"]],
  ["identity_provider.name", ["mcp-idp-name"]],
  ["identity_provider.authorization_endpoint", ["mcp-idp-authorization-endpoint"]],
  ["identity_provider.token_endpoint", ["mcp-idp-token-endpoint"]],
]);

const CLS_FIELD_INVALID = "field-invalid";

/** Runs at the top of each submit, so a fixed field stops claiming to be wrong. */
export function clearFieldMarks(): void {
  for (const node of queryAll<HTMLElement>("." + CLS_FIELD_INVALID)) {
    node.classList.remove(CLS_FIELD_INVALID);
    node.removeAttribute("aria-invalid");
  }
}

function markInvalidFields(fields: readonly ValidationField[]): string[] {
  const lines: string[] = [];
  for (const f of fields) {
    lines.push(f.message);
    for (const id of FIELD_INPUT_IDS.get(f.field) ?? []) {
      const node = maybeEl(id);
      if (node === null) {
        continue;
      }
      node.classList.add(CLS_FIELD_INVALID);
      node.setAttribute("aria-invalid", "true");
    }
  }
  return lines;
}

/** A validation failure lists every named field; any other failure keeps one message, so the list is absent there. */
export function showSubmitError(
  errEl: HTMLElement,
  o: Exclude<ActionOutcome<unknown>, { status: "success" }>,
  fallback: string,
): void {
  const fields = validationFieldsOf(o.status === "error" ? o.error : undefined);
  errEl.replaceChildren();
  if (fields.length > 1) {
    const lines = markInvalidFields(fields);
    errEl.appendChild(el("span", {}, `${String(lines.length)} problems to fix:`));
    const list = el("ul", { className: "mcp-error-list" });
    for (const line of lines) {
      list.appendChild(el("li", {}, line));
    }
    errEl.appendChild(list);
  } else {
    if (fields.length === 1) {
      markInvalidFields(fields);
    }
    errEl.textContent = o.status === "error" ? saidOr(o.error, fallback) : unanswered(o, fallback);
  }
  errEl.classList.remove("hidden");
}

/**
 * Fields no form control edits, copied from the stored record: Update replaces the whole record, so an omitted field
 * is cleared. The raw panel sends its box instead.
 */
function formCarry(existing: Server | null): Partial<Server> {
  const out: Partial<Server> = {};
  if (existing?.wait_for_ready !== undefined) {
    out.wait_for_ready = existing.wait_for_ready;
  }
  if (existing?.timeout_ms !== undefined) {
    out.timeout_ms = existing.timeout_ms;
  }
  if (existing?.version_negotiation !== undefined) {
    out.version_negotiation = existing.version_negotiation;
  }
  if (existing?.oauth_client_metadata_url !== undefined) {
    out.oauth_client_metadata_url = existing.oauth_client_metadata_url;
  }
  if (existing?.oauth_redirect_uri !== undefined) {
    out.oauth_redirect_uri = existing.oauth_redirect_uri;
  }
  if (existing?.oauth_mode !== undefined) {
    out.oauth_mode = existing.oauth_mode;
  }
  if (existing?.oauth_scopes !== undefined) {
    out.oauth_scopes = existing.oauth_scopes;
  }
  return out;
}

/** Saves the form's server, then runs afterSave on the saved record, closing the modal unless afterSave answers
 *  false. A failed save shows its error and keeps the modal open. */
async function submitServer(
  body: Partial<Server>,
  errEl: HTMLElement,
  saveBtn: HTMLButtonElement | null,
  afterSave?: (saved: Server) => Promise<boolean>,
): Promise<void> {
  errEl.classList.add("hidden");
  errEl.replaceChildren();
  clearFieldMarks();

  // The list goes out on every edit, empty included: the store reads an omitted list as unchanged.
  if (session.editing.id !== "") {
    body.disabled_tools = session.disabledToolsList;
  }

  const unbind = saveBtn != null ? bindLoadingSpinner("mcp.save_server", saveBtn) : undefined;

  // The typed outcome is this dispatch's own, so a concurrent save cannot cross into the inline error.
  const o = await saveServer.dispatch(
    { id: session.editing.id, body },
    {
      onSettled: () => {
        unbind?.();
      },
    },
  ).outcome;

  if (o.status !== "success") {
    showSubmitError(errEl, o, "Save failed.");
    return;
  }
  if (afterSave === undefined || (await afterSave(o.value))) {
    closeModal($.mcpModal);
  }
  mcpState.refetchServers();
  // A save can change what KAS runs, so status is re-read.
  void mcpState.refetchStatus();
}

setSwitchMode((kind, slug, identifier, fields) => {
  if (kind === "npm") {
    setMode("npm", null);
    fillNpmForm(slug, identifier, fields);
  } else {
    // A non-npm registry hit lands on the remote panel with `kind` preselected. That holds only while npm is the one
    // package registry the server surfaces (registry_proxy.go supportedPackageRegistries).
    setMode("remote", null);
    fillRemoteForm(slug, identifier, fields, kind);
  }
});

function initNpmPanel(existing: Server | null): void {
  const name = byId<HTMLInputElement>("mcp-npm-name");
  const pkg = byId<HTMLInputElement>("mcp-npm-pkg");
  const prewarm = byId<HTMLInputElement>("mcp-npm-prewarm");
  const envList = byId<HTMLDivElement>("mcp-npm-env");
  const errEl = byId<HTMLParagraphElement>("mcp-npm-error");
  errEl.classList.add("hidden");
  errEl.textContent = "";

  showOtherCommandsNote();

  // npx servers need the opt-in Node runtime; probe it and gate the form.
  void gateNpmPanelOnNode();

  if (existing !== null) {
    name.value = existing.name;
    pkg.value = extractNpxPackage(existing);
    prewarm.checked = existing.prewarm === true;
    renderKeyPairList(envList, existing.env ?? [], "env");
  } else {
    name.value = "";
    pkg.value = "";
    prewarm.checked = true;
    renderKeyPairList(envList, [], "env");
  }

  byId<HTMLButtonElement>("mcp-npm-add-env").onclick = (): void => {
    appendKeyPair(envList, { name: "", value: "" }, "env");
  };

  byId<HTMLButtonElement>("mcp-npm-save").onclick = (): void => {
    const args = ["-y", pkg.value.trim()].filter((a) => a !== "");
    void submitServer(
      {
        ...formCarry(existing),
        transport: "stdio",
        name: name.value.trim(),
        command: NPX_COMMAND,
        args,
        env: collectKeyPairs(envList),
        prewarm: prewarm.checked,
        enabled: existing?.enabled ?? true,
      },
      errEl,
      byId<HTMLButtonElement>("mcp-npm-save"),
    );
  };
}

const CLS_NPM_ALT = "mcp-npm-alt";
const NPM_PANEL_SELECTOR = '.mcp-mode-panel[data-mcp-mode="npm"]';

/** Paste JSON is the only tab that can express a `uvx`, `docker` or bare-binary server. */
function showOtherCommandsNote(): void {
  const panel = queryEl<HTMLDivElement>(NPM_PANEL_SELECTOR);
  if (panel?.querySelector("." + CLS_NPM_ALT) !== null) {
    return;
  }
  const note = el(
    "p",
    { className: `mcp-mode-hint ${CLS_NPM_ALT}` },
    "Paste JSON takes a server that runs any other command: ",
    el("code", {}, "uvx"),
    ", ",
    el("code", {}, "docker"),
    ", or a binary of your own.",
  );
  panel.querySelector(".mcp-mode-hint")?.after(note);
}

// The banner installs Node in one click; the fields stay usable meanwhile, and the banner removes itself on success.
async function gateNpmPanelOnNode(): Promise<void> {
  const panel = queryEl<HTMLDivElement>(NPM_PANEL_SELECTOR);
  if (panel === null) {
    return;
  }
  const existingBanner = panel.querySelector(".mcp-node-banner");
  if (existingBanner !== null) {
    existingBanner.remove();
  }

  const status = await getToolsStatus.dispatch();
  if (status !== null && status["npx"] === true) {
    return; // Node already present.
  }

  const banner = el("div", { className: "mcp-node-banner inline-install-banner" });
  const msg = el(
    "p",
    { className: "section-hint" },
    "npx-based MCP servers need the Node.js runtime (~100 MB). It is not installed yet.",
  );
  const btn = el(
    "button",
    { type: "button", className: "btn-small btn-primary" },
    "Install Node.js runtime",
  ) as HTMLButtonElement;
  const out = el("div", {
    className: "rolling-output hidden",
    role: "log",
    "aria-live": "polite",
    "aria-label": "Node install progress",
  }) as HTMLDivElement;

  bindLoadingState("tools.ensure", btn);
  btn.addEventListener("click", () => {
    void (async () => {
      const roll = new RollingOutput(out, "git-output-modal");
      out.classList.remove("hidden");
      roll.append("Installing Node.js runtime…");
      const res = await installToolAndWait("node", (line) => {
        roll.append(line);
      });
      if (!res.ok) {
        roll.append(`Install failed${res.error !== undefined ? `: ${res.error}` : ""}`);
        return;
      }
      // Re-probe; drop the banner if npx is now present.
      const after = await getToolsStatus.dispatch();
      if (after !== null && after["npx"] === true) {
        banner.remove();
      }
    })();
  });

  banner.append(msg, btn, out);
  panel.prepend(banner);
}

function fillNpmForm(name: string, pkg: string, fields: InstallField[]): void {
  byId<HTMLInputElement>("mcp-npm-name").value = name;
  byId<HTMLInputElement>("mcp-npm-pkg").value = pkg;
  byId<HTMLInputElement>("mcp-npm-prewarm").checked = true;
  renderKeyPairList(byId<HTMLDivElement>("mcp-npm-env"), declaredRows(fields), "env");
}

/** The publisher's description and required/secret markers ride onto the form rows. */
function declaredRows(fields: InstallField[]): EditablePair[] {
  return fields.map((f) => ({
    name: f.name,
    value: "",
    declared: {
      description: f.description,
      required: f.required,
      secret: f.secret,
    },
  }));
}

const NPX_COMMAND = "npx";

/** `prewarm.npmPkgSpecRe`, transcribed. A leading `-` fails the first class, refusing a flag. */
const NPM_PKG_SPEC =
  /^(?:@[a-z0-9][a-z0-9._-]*\/)?[a-z0-9][a-z0-9._-]*(?:@[A-Za-z0-9^~><=.+_-][A-Za-z0-9^~><=.+_-]*)?$/;

/**
 * The npm package a stdio server runs through `npx`, or "": the npm form prefills from it and `editModeFor` offers
 * the npm form only when it is set. The command must be npx, a flag past the package refuses, and the spec must
 * match NPM_PKG_SPEC.
 */
export function extractNpxPackage(s: Server): string {
  if (s.transport !== "stdio" || (s.command ?? "").trim() !== NPX_COMMAND) {
    return "";
  }
  for (const arg of s.args ?? []) {
    const a = arg.trim();
    if (a === "" || a === "-y" || a === "--yes") {
      continue;
    }
    return NPM_PKG_SPEC.test(a) ? a : "";
  }
  return "";
}

/**
 * The panel that can edit this server without rewriting it, chosen by the record's shape: the npm form can only
 * express `npx -y <pkg>`.
 */
export function editModeFor(s: Server): AddMode {
  if (s.transport === "registry") {
    return "registry";
  }
  if (s.transport !== "stdio") {
    return "remote";
  }
  return npmFormFits(s) ? "npm" : "raw";
}

/** Narrower than extractNpxPackage: an argument past the package (`npx -y mcp-remote <url>`) would be dropped. */
function npmFormFits(s: Server): boolean {
  const pkg = extractNpxPackage(s);
  if (pkg === "") {
    return false;
  }
  const args = (s.args ?? []).map((a) => a.trim()).filter((a) => a !== "");
  return args.length === 2 && args[0] === "-y" && args[1] === pkg;
}

// Remote panel: Streamable HTTP or legacy SSE, emitted as the ACP `type` discriminator.

/** Anything but "http" or "sse" falls back to "http". */
function remoteTransport(v: string | undefined): Transport {
  return v === "sse" ? "sse" : "http";
}

function initRemotePanel(existing: Server | null): void {
  const name = byId<HTMLInputElement>("mcp-remote-name");
  const url = byId<HTMLInputElement>("mcp-remote-url");
  const transportSel = byId<HTMLSelectElement>("mcp-remote-transport");
  const oauthClientID = byId<HTMLInputElement>("mcp-remote-oauth-client-id");
  const issuer = byId<HTMLInputElement>(OAUTH_ISSUER_ID);
  const issuerRow = byId<HTMLLabelElement>("mcp-remote-oauth-issuer-row");
  const clientSecret = byId<HTMLInputElement>(CLIENT_SECRET_ID);
  const headers = byId<HTMLDivElement>("mcp-remote-headers");
  const errEl = byId<HTMLParagraphElement>("mcp-remote-error");
  errEl.classList.add("hidden");
  errEl.textContent = "";

  if (existing !== null) {
    name.value = existing.name;
    url.value = existing.url ?? "";
    oauthClientID.value = existing.oauth_client_id ?? "";
    issuer.value = existing.oauth_issuer ?? "";
    renderKeyPairList(headers, existing.headers ?? [], "header");
  } else {
    name.value = "";
    url.value = "";
    oauthClientID.value = "";
    issuer.value = "";
    renderKeyPairList(headers, [], "header");
  }
  // Write-only: kiro-cli never returns the secret, so the field opens empty.
  clientSecret.value = "";
  const secretCleared = byId<HTMLSpanElement>("mcp-remote-client-secret-cleared");
  secretCleared.classList.add("hidden");
  const recipient = (): Readonly<Record<"url" | "clientId" | "issuer", string>> => ({
    url: url.value.trim(),
    clientId: oauthClientID.value.trim(),
    issuer: withoutTrailingSlashes(issuer.value.trim()),
  });
  // The url, client ID and issuer the secret was typed for: one of them changing means another registration.
  let typedFor: ReturnType<typeof recipient> | null = null;
  clientSecret.oninput = (): void => {
    typedFor = clientSecret.value === "" ? null : recipient();
    secretCleared.classList.add("hidden");
  };
  const recipientChanged = (): boolean => {
    if (typedFor === null || clientSecret.value === "") {
      return false;
    }
    const was = typedFor;
    const now = recipient();
    return (["url", "clientId", "issuer"] as const).some((k) => was[k] !== "" && was[k] !== now[k]);
  };
  byId<HTMLDivElement>("mcp-remote-client-secret-row").classList.toggle(
    "hidden",
    !clientSecretsAvailable.peek(),
  );
  const stored = byId<HTMLDivElement>("mcp-remote-client-secret-stored");
  stored.classList.toggle(
    "hidden",
    existing === null || statusSignalFor(existing.name).peek().clientSecretStored !== true,
  );
  byId<HTMLButtonElement>("mcp-remote-client-secret-remove").onclick = (): void => {
    if (existing === null) {
      return;
    }
    void clearClientSecret.dispatch(
      {
        server: existing.name,
        url: existing.url ?? "",
        clientId: existing.oauth_client_id ?? "",
        issuer: existing.oauth_issuer ?? "",
      },
      {
        onSuccess: () => {
          stored.classList.add("hidden");
          void mcpState.refetchStatus();
        },
      },
    );
  };
  // A stdio server never reaches this panel, so the stored transport is http or sse.
  transportSel.value = remoteTransport(existing?.transport);
  const signIn = signInChoice();
  const modes = offeredModes(
    identityProviderConfigured(),
    clientSecretsAvailable.peek(),
    existing?.oauth_mode,
  );
  signIn.select.replaceChildren(...modes.map((m) => el("option", { value: m }, SIGN_IN_LABELS[m])));
  signIn.select.value = oauthModeOf(existing?.oauth_mode ?? "") ?? "";
  signIn.row.classList.toggle("hidden", modes.length < 2);

  // kiro-cli refuses a secret for a new issuer on a url and client ID whose secret it pinned to the old one, until a
  // connect fails and the row asks again; so the field is closed and nothing is sent.
  const issuerMoved = (): boolean =>
    existing !== null &&
    (existing.oauth_issuer ?? "") !== "" &&
    !issuerRow.classList.contains("hidden") &&
    issuer.value.trim() !== "" &&
    withoutTrailingSlashes(issuer.value.trim()) !==
      withoutTrailingSlashes(existing.oauth_issuer ?? "") &&
    secretStoredFor(existing, url.value.trim(), oauthClientID.value.trim());
  const syncSignInFields = (): void => {
    const cc = signIn.select.value === "client-credentials";
    issuerRow.classList.toggle("hidden", signIn.select.value === "enterprise");
    const aux = cc ? "(required)" : "(optional, advanced)";
    for (const id of [
      "mcp-remote-oauth-issuer-aux",
      "mcp-remote-oauth-client-id-aux",
      "mcp-remote-client-secret-aux",
    ]) {
      byId<HTMLSpanElement>(id).textContent = aux;
    }
    clientSecret.placeholder = cc
      ? "The secret your authorization server issued for this client"
      : "Only for a confidential client";
    if (recipientChanged()) {
      clientSecret.value = "";
      typedFor = null;
      secretCleared.classList.remove("hidden");
      recheckUnsaved();
    }
    const moved = issuerMoved();
    if (moved && clientSecret.value !== "") {
      clientSecret.value = "";
      recheckUnsaved();
    }
    clientSecret.disabled = moved;
    byId<HTMLSpanElement>("mcp-remote-client-secret-hint").classList.toggle("hidden", moved);
    byId<HTMLSpanElement>("mcp-remote-client-secret-moved").classList.toggle("hidden", !moved);
  };
  signIn.select.onchange = syncSignInFields;
  for (const field of [url, oauthClientID, issuer]) {
    field.oninput = syncSignInFields;
  }
  syncSignInFields();

  byId<HTMLButtonElement>("mcp-remote-add-header").onclick = (): void => {
    appendKeyPair(headers, { name: "", value: "" }, "header");
  };

  // The submit event: the remote panel is a real <form> (its password fields need one), so Enter submits too.
  // `preventDefault` is required, or the form navigates.
  remotePanel().onsubmit = (ev: SubmitEvent): void => {
    ev.preventDefault();
    const body: Partial<Server> = {
      ...formCarry(existing),
      transport: remoteTransport(transportSel.value),
      name: name.value.trim(),
      url: url.value.trim(),
      headers: collectKeyPairs(headers),
      enabled: existing?.enabled ?? true,
    };
    const oauthID = oauthClientID.value.trim();
    if (oauthID !== "") {
      body.oauth_client_id = oauthID;
    }
    // Sent as typed: edge whitespace can be part of a secret, so the trim only decides whether one was entered.
    const secret = clientSecret.value;
    const hasSecret = secret.trim() !== "";
    if (hasSecret && oauthID === "") {
      clearFieldMarks();
      errEl.textContent = "A client secret needs the OAuth client ID it belongs to.";
      errEl.classList.remove("hidden");
      return;
    }
    if (!signIn.row.classList.contains("hidden")) {
      delete body.oauth_mode;
      const mode = oauthModeOf(signIn.select.value);
      if (mode !== undefined) {
        body.oauth_mode = mode;
      }
    }
    const issuerURL = issuer.value.trim();
    if (issuerURL !== "" && !issuerRow.classList.contains("hidden")) {
      body.oauth_issuer = issuerURL;
    }
    // kiro-cli ignores a redirect URI under both, and the server refuses one beside them; the form has no field for it.
    if (body.oauth_mode === "enterprise" || body.oauth_mode === "client-credentials") {
      delete body.oauth_redirect_uri;
    }
    if (
      body.oauth_mode === "client-credentials" &&
      clientSecretsAvailable.peek() &&
      !hasSecret &&
      !secretStoredFor(existing, body.url ?? "", oauthID)
    ) {
      clearFieldMarks();
      clientSecret.classList.add(CLS_FIELD_INVALID);
      clientSecret.setAttribute("aria-invalid", "true");
      errEl.textContent = "Client credentials need the OAuth client secret.";
      errEl.classList.remove("hidden");
      return;
    }
    // After the save: kiro-cli files the secret under the url and client ID the record now holds, which the server
    // checks are still the ones sent here, with the issuer.
    const storeSecret = async (saved: Server): Promise<boolean> => {
      if (!hasSecret) {
        return true;
      }
      const o = await setClientSecret.dispatch({
        server: saved.name,
        url: saved.url ?? "",
        clientId: saved.oauth_client_id ?? "",
        issuer: saved.oauth_issuer ?? "",
        secret,
      }).outcome;
      if (o.status === "success") {
        return true;
      }
      // The server is saved, so the form reopens on it: a retry updates it, with the secret still typed.
      setEditing({ id: saved.id });
      initModal({ mode: "remote", server: saved });
      clientSecret.value = secret;
      clientSecret.dispatchEvent(new Event("input", { bubbles: true }));
      const mayHaveRun =
        o.status === "error"
          ? o.error.mayHaveRun === true
          : o.status === "cancelled" && o.mayHaveRun === true;
      errEl.textContent = mayHaveRun
        ? inDoubt(
            { mayHaveRun },
            "The server is saved, but storing its client secret did not finish",
          )
        : "The server is saved, but its client secret is not stored: " +
          (o.status === "error" ? o.error.message : "the request was cancelled");
      errEl.classList.remove("hidden");
      return false;
    };
    void submitServer(body, errEl, byId<HTMLButtonElement>("mcp-remote-save"), storeSecret);
  };
}

/** A Sign-in option's value; KAS's `browser` is its default, so it is the empty option. */
type SignInOption = "" | "enterprise" | "auto" | "client-credentials";

const SIGN_IN_LABELS: Readonly<Record<SignInOption, string>> = {
  "": "In the browser, the default",
  enterprise: "Organization sign-in only",
  auto: "Organization sign-in when the server supports it",
  "client-credentials": "Client credentials, no browser",
};

function oauthModeOf(v: string): Server["oauth_mode"] {
  return v === "enterprise" || v === "auto" || v === "client-credentials" ? v : undefined;
}

/**
 * The Sign-in options the remote form offers, the browser default first; the choice is shown only when it offers
 * more. With no provider, enterprise only fails and auto behaves as the browser; with no credential store, client
 * credentials have nowhere to keep the secret. A stored choice stays offered so it can be changed.
 */
export function offeredModes(
  providerSet: boolean,
  clientSecrets: boolean,
  stored: Server["oauth_mode"],
): SignInOption[] {
  const out: SignInOption[] = [""];
  for (const m of ["enterprise", "auto"] as const) {
    if (providerSet || stored === m) {
      out.push(m);
    }
  }
  if (clientSecrets || stored === "client-credentials") {
    out.push("client-credentials");
  }
  return out;
}

/** KAS compares issuers with trailing slashes stripped. */
function withoutTrailingSlashes(issuer: string): string {
  return issuer.replace(/\/+$/, "");
}

/**
 * Whether kiro-cli holds a client secret for this url and client ID, the pair it files a secret under. A connected
 * or failed report says so; with no report, a record already on client credentials counts as holding one, and if it
 * does not, kiro-cli's row asks for it.
 */
function secretStoredFor(existing: Server | null, url: string, clientId: string): boolean {
  if (
    existing === null ||
    (existing.url ?? "") !== url ||
    (existing.oauth_client_id ?? "") !== clientId
  ) {
    return false;
  }
  const status = statusSignalFor(existing.name).peek();
  if (status.clientSecretStored === true) {
    return true;
  }
  return (
    status.state !== "connected" &&
    status.state !== "failed" &&
    existing.oauth_mode === "client-credentials"
  );
}

interface SignInChoice {
  readonly row: HTMLLabelElement;
  readonly select: HTMLSelectElement;
}

/** The Sign-in choice, built once under the OAuth client ID field. */
function signInChoice(): SignInChoice {
  const known = maybeEl(OAUTH_MODE_ID);
  if (known instanceof HTMLSelectElement) {
    const row = known.closest("label");
    if (row === null) {
      throw new Error("mcp: Sign-in choice outside its label");
    }
    return { row, select: known };
  }
  const select = el("select", {
    id: OAUTH_MODE_ID,
    className: "tool-form-input",
  }) as HTMLSelectElement;
  const row = el(
    "label",
    { className: "tool-form-label" },
    "Sign-in",
    select,
    el(
      "span",
      { className: "tool-form-hint" },
      "How kiro-cli gets this server's access token. Organization sign-in uses the provider set up under Organization sign-in on the MCP page. Client credentials uses the OAuth client ID and client secret alone, with no browser.",
    ),
  ) as HTMLLabelElement;
  byId<HTMLDivElement>("mcp-remote-client-secret-row").after(row);
  return { row, select };
}

/** Resolved by the same attribute the panel loop uses. */
function remotePanel(): HTMLFormElement {
  const form = queryEl<HTMLFormElement>('form.mcp-mode-panel[data-mcp-mode="remote"]');
  if (form === null) {
    throw new Error("mcp: remote panel form missing");
  }
  return form;
}

function fillRemoteForm(
  name: string,
  url: string,
  fields: InstallField[],
  transportHint?: string,
): void {
  byId<HTMLInputElement>("mcp-remote-name").value = name;
  byId<HTMLInputElement>("mcp-remote-url").value = url;
  byId<HTMLSelectElement>("mcp-remote-transport").value = remoteTransport(transportHint);
  renderKeyPairList(byId<HTMLDivElement>("mcp-remote-headers"), declaredRows(fields), "header");
}

// Registry panel: the catalog supplies the command or url, so only the env and header overrides are editable.

function initRegistryPanel(existing: Server): void {
  const env = byId<HTMLDivElement>("mcp-registry-env");
  const headers = byId<HTMLDivElement>("mcp-registry-headers");
  const errEl = byId<HTMLParagraphElement>("mcp-registry-error");
  errEl.classList.add("hidden");
  errEl.textContent = "";
  renderKeyPairList(env, existing.env ?? [], "env");
  renderKeyPairList(headers, existing.headers ?? [], "header");

  byId<HTMLButtonElement>("mcp-registry-add-env").onclick = (): void => {
    appendKeyPair(env, { name: "", value: "" }, "env");
  };
  byId<HTMLButtonElement>("mcp-registry-add-header").onclick = (): void => {
    appendKeyPair(headers, { name: "", value: "" }, "header");
  };

  registryPanel().onsubmit = (ev: SubmitEvent): void => {
    ev.preventDefault();
    void submitServer(
      {
        ...formCarry(existing),
        transport: "registry",
        name: existing.name,
        env: collectKeyPairs(env),
        headers: collectKeyPairs(headers),
        enabled: existing.enabled,
      },
      errEl,
      byId<HTMLButtonElement>("mcp-registry-save"),
    );
  };
}

function registryPanel(): HTMLFormElement {
  const form = queryEl<HTMLFormElement>('form.mcp-mode-panel[data-mcp-mode="registry"]');
  if (form === null) {
    throw new Error("mcp: registry panel form missing");
  }
  return form;
}

// Paste a README's JSON block. The server translates it (internal/mcp/paste.go); this parses only enough to catch
// invalid JSON. A block naming several servers installs all of them, all-or-nothing; re-pasting a configured server
// is a no-op.

function initRawPanel(existing: Server | null): void {
  const editing = session.editing.id !== "" && existing !== null;
  const textarea = byId<HTMLTextAreaElement>("mcp-raw-input");
  const err = byId<HTMLParagraphElement>("mcp-raw-error");
  err.classList.add("hidden");
  err.textContent = "";
  textarea.value = editing ? storedRecordJSON(existing) : RAW_TEMPLATE;
  showRawEditNote(editing);
  queryEl<HTMLElement>("." + CLS_IMPORT_NOTES)?.remove();

  const saveBtn = byId<HTMLButtonElement>("mcp-raw-save");
  setSaveLabel(saveBtn, editing ? "Save" : "Connect");
  saveBtn.onclick = (): void => {
    err.classList.add("hidden");
    err.textContent = "";
    let parsed: unknown;
    try {
      parsed = JSON.parse(textarea.value);
    } catch {
      // A parser's message quotes the text around the fault, which can be a pasted secret.
      showPasteError(err, "This is not valid JSON. Check its quotes, commas and brackets.");
      return;
    }
    if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
      showPasteError(err, "Paste a JSON object: either an mcpServers block or one server.");
      return;
    }
    if (editing) {
      // The box's fields go out as they are: the server validates. `enabled` comes from the record, or the PUT would read
      // an absent field as off.
      void submitServer(
        { ...(parsed as Partial<Server>), enabled: existing.enabled },
        err,
        saveBtn,
      );
      return;
    }
    void submitPaste(parsed as Record<string, unknown>, err, saveBtn);
  };
}

/** The store's own and derived fields, the enable switch, and the chip section's tool list; everything else reaches
 *  the box. */
const RAW_EDIT_OMIT = new Set([
  "id",
  "created_at",
  "updated_at",
  "enabled",
  "disabled_tools",
  "unresolved_refs",
]);

function storedRecordJSON(s: Server): string {
  const rec = s as unknown as Record<string, unknown>;
  const out: Record<string, unknown> = {};
  for (const key of Object.keys(rec)) {
    if (!RAW_EDIT_OMIT.has(key)) {
      out[key] = rec[key];
    }
  }
  return JSON.stringify(out, null, 2) + "\n";
}

const CLS_RAW_EDIT = "mcp-raw-edit-note";

/** The box holds this server's stored record, and saving replaces it. */
function showRawEditNote(editing: boolean): void {
  const panel = queryEl<HTMLDivElement>('.mcp-mode-panel[data-mcp-mode="raw"]');
  if (panel === null) {
    return;
  }
  panel.querySelector("." + CLS_RAW_EDIT)?.remove();
  if (!editing) {
    return;
  }
  const note = el(
    "p",
    { className: `mcp-mode-hint ${CLS_RAW_EDIT}` },
    "This is the server's stored configuration. Saving replaces it. Secrets read ",
    el("code", {}, SECRET_MASK),
    "; leave them as they are to keep the stored values.",
  );
  panel.querySelector(".mcp-mode-hint")?.after(note);
}

function setSaveLabel(btn: HTMLButtonElement, label: string): void {
  for (const node of btn.childNodes) {
    if (node.nodeType === Node.TEXT_NODE && (node.textContent ?? "").trim() !== "") {
      node.textContent = label;
      return;
    }
  }
}

function showPasteError(err: HTMLParagraphElement, msg: string): void {
  err.replaceChildren();
  err.textContent = msg;
  err.classList.remove("hidden");
}

async function submitPaste(
  block: Record<string, unknown>,
  err: HTMLParagraphElement,
  saveBtn: HTMLButtonElement,
): Promise<void> {
  clearFieldMarks();
  queryEl<HTMLElement>("." + CLS_IMPORT_NOTES)?.remove();
  const unbind = bindLoadingSpinner("mcp.import_servers", saveBtn);
  const o = await importServers.dispatch(block, {
    onSettled: () => {
      unbind();
    },
  }).outcome;
  if (o.status !== "success") {
    // A pasted block can be wrong in several fields with no input to mark, so the list under the box is the answer.
    showSubmitError(err, o, "Connect failed.");
    return;
  }
  mcpState.refetchServers();
  void mcpState.refetchStatus();
  // The notes are what the user must read to fix the block, so the box stays open while there are any.
  if (o.value.notes.length === 0) {
    closeModal($.mcpModal);
    return;
  }
  showImportNotes(o.value.notes);
}

const CLS_IMPORT_NOTES = "mcp-import-notes";

/** List each note under the paste box, in the paste's key order: the key as code, then what Kiro does instead.
 *  Exported for its test. */
export function renderImportNotes(notes: readonly ImportNote[]): HTMLElement {
  const list = el("ul", { className: "mcp-error-list" });
  for (const n of notes) {
    const item = el("li", {}, el("code", {}, n.key), ": ", n.text);
    if (n.server !== undefined) {
      item.append(` (${n.server})`);
    }
    list.appendChild(item);
  }
  return el(
    "div",
    { className: `mcp-mode-hint ${CLS_IMPORT_NOTES}`, role: "status" },
    el("span", {}, "Connected. Not taken as pasted:"),
    list,
  );
}

function showImportNotes(notes: readonly ImportNote[]): void {
  const panel = queryEl<HTMLDivElement>('.mcp-mode-panel[data-mcp-mode="raw"]');
  if (panel === null) {
    return;
  }
  panel.querySelector("." + CLS_IMPORT_NOTES)?.remove();
  byId<HTMLParagraphElement>("mcp-raw-error").before(renderImportNotes(notes));
}

const RAW_TEMPLATE = `{
  "mcpServers": {
    "my-server": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem"],
      "env": {
        "MY_TOKEN": "..."
      }
    }
  }
}
`;

/** The chip editor over a server's blocked tool names: chips, a typed adder,
 *  and the runtime discovery suggestions. */
interface ToolListSection {
  readonly sectionID: string;
  readonly chipsID: string;
  readonly inputID: string;
  readonly removeTitle: string;
  stored(server: Server): string[] | undefined;
  read(): string[];
  write(names: string[]): void;
}

const SECTION_DISABLED: ToolListSection = {
  sectionID: "mcp-disabled-tools",
  chipsID: "mcp-disabled-chips",
  inputID: "mcp-disabled-input",
  removeTitle: "Unblock",
  stored: (s) => s.disabled_tools,
  read: () => session.disabledToolsList,
  write: (names) => {
    session.disabledToolsList = names;
  },
};

interface ToolListRow {
  readonly row: AddForm;
  /** The open server's handler, swapped on every open. */
  submit: () => void;
}

/** Each add row, wired on its form's first open. */
const toolListRows = new WeakMap<HTMLFormElement, ToolListRow>();

function formOf(cfg: ToolListSection, input: HTMLInputElement): HTMLFormElement {
  if (input.form === null) {
    throw new Error(`#${cfg.inputID} is not in its add form`);
  }
  return input.form;
}

function toolListRow(cfg: ToolListSection, input: HTMLInputElement): ToolListRow {
  const form = formOf(cfg, input);
  const known = toolListRows.get(form);
  if (known !== undefined) {
    return known;
  }
  const entry: ToolListRow = {
    row: wireAddForm(form, {
      onSubmit: () => {
        entry.submit();
      },
      refuse: () => alreadyListed(cfg, input),
    }),
    submit: () => undefined,
  };
  toolListRows.set(form, entry);
  return entry;
}

function alreadyListed(cfg: ToolListSection, input: HTMLInputElement): string | null {
  return cfg.read().includes(input.value.trim()) ? "Already blocked." : null;
}

/** Re-check the typed name after the list changed under it (a chip removed, a suggestion taken). */
function recheckToolInput(cfg: ToolListSection): void {
  const input = byId<HTMLInputElement>(cfg.inputID);
  const row = toolListRows.get(formOf(cfg, input))?.row;
  row?.setError(alreadyListed(cfg, input), input);
  row?.sync();
}

function initToolListSection(cfg: ToolListSection, server: Server | null): void {
  const section = byId<HTMLDivElement>(cfg.sectionID);
  const chips = byId<HTMLDivElement>(cfg.chipsID);
  const input = byId<HTMLInputElement>(cfg.inputID);

  if (server === null) {
    section.classList.add("hidden");
    cfg.write([]);
    return;
  }

  section.classList.remove("hidden");
  cfg.write([...(cfg.stored(server) ?? [])]);
  // Tool names come from the runtime status (what the connected server advertises), not the config; empty until a
  // chat has connected it.
  const knownTools = discoverySignalFor(server.name).peek().tools;
  renderToolChips(cfg, chips, section, knownTools);

  const entry = toolListRow(cfg, input);
  input.value = "";
  entry.row.setError(null);
  entry.row.sync();
  entry.submit = (): void => {
    const name = input.value.trim();
    input.value = "";
    entry.row.sync();
    cfg.write([...cfg.read(), name]);
    renderToolChips(cfg, chips, section, knownTools);
    renderToolSuggestions(cfg, section, knownTools, chips);
  };

  renderToolSuggestions(cfg, section, knownTools, chips);
}

function renderToolSuggestions(
  cfg: ToolListSection,
  section: HTMLDivElement,
  knownTools: string[],
  chips: HTMLDivElement,
): void {
  section.querySelector(".mcp-tool-suggestions")?.remove();
  const available = knownTools.filter((t) => !cfg.read().includes(t));
  if (available.length === 0) {
    return;
  }

  const label = el("span", { className: "mcp-tool-suggestions-label" }, "Available:");
  const suggestionsEl = el("div", { className: "mcp-tool-suggestions" }, label);

  for (const name of available) {
    const pill = el("button", { type: "button", className: "action-pill mono" }, name);
    pill.addEventListener("click", () => {
      if (!cfg.read().includes(name)) {
        cfg.write([...cfg.read(), name]);
        renderToolChips(cfg, chips, section, knownTools);
        renderToolSuggestions(cfg, section, knownTools, chips);
        recheckToolInput(cfg);
      }
    });
    suggestionsEl.appendChild(pill);
  }
  section.appendChild(suggestionsEl);
}

function renderToolChips(
  cfg: ToolListSection,
  container: HTMLDivElement,
  section: HTMLDivElement,
  knownTools: string[],
): void {
  container.replaceChildren();
  for (const name of cfg.read()) {
    container.appendChild(
      buildChip({
        label: name,
        code: true,
        chipClass: "chip mono",
        removeTitle: cfg.removeTitle,
        onRemove: () => {
          cfg.write(cfg.read().filter((n) => n !== name));
          renderToolChips(cfg, container, section, knownTools);
          renderToolSuggestions(cfg, section, knownTools, container);
          recheckToolInput(cfg);
        },
      }),
    );
  }
}
