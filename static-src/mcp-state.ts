// MCP state: wire types, secret sentinel, in-memory state, server fetch.

import { apiGetTyped, CancellableSlot } from "./api-client.js";
import { registerCleanup } from "./actions/index.js";
import { configStanding } from "./config-standing.js";
import type { ConfigStanding } from "./wire/types.gen.js";
import {
  SignalMap,
  computed,
  createCollection,
  signal,
  untracked,
  type ReadonlySignal,
  type Signal,
  type Collection,
} from "@cplieger/reactive";
import { defineSubject } from "./subjects/define.js";
import { createMirror, type MirrorChange } from "./subjects/mirror.js";
import { decodeIdentityProviderResponse, decodeMCPStatusResponse } from "./wire/decoders.gen.js";
import {
  asObject,
  decodeArray,
  optBool,
  optNum,
  optStr,
  reqBool,
  reqNum,
  reqOneOf,
  reqStr,
  type Decoder,
} from "./wire/validators.gen.js";

const decodeKeyPair: Decoder<KeyPair> = (v) => {
  const o = asObject(v, "$.kp");
  return { name: reqStr(o, "name", "$.kp"), value: reqStr(o, "value", "$.kp") };
};

const ENV_REF_CAUSES = ["withheld", "unset", "unsupported"] as const;

const decodeEnvRef: Decoder<EnvRef> = (v) => {
  const o = asObject(v, "$.ref");
  return { name: reqStr(o, "name", "$.ref"), cause: reqOneOf(o, "cause", ENV_REF_CAUSES, "$.ref") };
};

const decodeServer: Decoder<Server> = (v) => {
  const o = asObject(v, "$.server");
  const p = "$.server";
  const out: Server = {
    id: reqStr(o, "id", p),
    name: reqStr(o, "name", p),
    transport: reqStr(o, "transport", p) as Transport,
    enabled: reqBool(o, "enabled", p),
    created_at: reqNum(o, "created_at", p),
    updated_at: reqNum(o, "updated_at", p),
  };
  const command = optStr(o, "command", p);
  if (command !== undefined) {
    out.command = command;
  }
  const url = optStr(o, "url", p);
  if (url !== undefined) {
    out.url = url;
  }
  const oauthClientId = optStr(o, "oauth_client_id", p);
  if (oauthClientId !== undefined) {
    out.oauth_client_id = oauthClientId;
  }
  const oauthMetadataURL = optStr(o, "oauth_client_metadata_url", p);
  if (oauthMetadataURL !== undefined) {
    out.oauth_client_metadata_url = oauthMetadataURL;
  }
  const oauthRedirectURI = optStr(o, "oauth_redirect_uri", p);
  if (oauthRedirectURI !== undefined) {
    out.oauth_redirect_uri = oauthRedirectURI;
  }
  const oauthIssuer = optStr(o, "oauth_issuer", p);
  if (oauthIssuer !== undefined) {
    out.oauth_issuer = oauthIssuer;
  }
  const oauthMode = optStr(o, "oauth_mode", p);
  if (oauthMode !== undefined) {
    out.oauth_mode = oauthMode as OAuthMode;
  }
  const prewarm = optBool(o, "prewarm", p);
  if (prewarm !== undefined) {
    out.prewarm = prewarm;
  }
  const waitForReady = optBool(o, "wait_for_ready", p);
  if (waitForReady !== undefined) {
    out.wait_for_ready = waitForReady;
  }
  const timeoutMS = optNum(o, "timeout_ms", p);
  if (timeoutMS !== undefined) {
    out.timeout_ms = timeoutMS;
  }
  const versionNegotiation = optStr(o, "version_negotiation", p);
  if (versionNegotiation !== undefined) {
    out.version_negotiation = versionNegotiation as VersionNegotiation;
  }
  if (Array.isArray(o["args"])) {
    out.args = (o["args"] as unknown[]).map((x) => String(x));
  }
  if (Array.isArray(o["env"])) {
    out.env = decodeArray(o["env"], decodeKeyPair, `${p}.env`);
  }
  if (Array.isArray(o["headers"])) {
    out.headers = decodeArray(o["headers"], decodeKeyPair, `${p}.headers`);
  }
  if (Array.isArray(o["disabled_tools"])) {
    out.disabled_tools = (o["disabled_tools"] as unknown[]).map((x) => String(x));
  }
  if (Array.isArray(o["oauth_scopes"])) {
    out.oauth_scopes = (o["oauth_scopes"] as unknown[]).map((x) => String(x));
  }
  if (Array.isArray(o["unresolved_refs"])) {
    out.unresolved_refs = decodeArray(o["unresolved_refs"], decodeEnvRef, `${p}.unresolved_refs`);
  }
  return out;
};

const decodeMCPServersResponseLocal: Decoder<{
  servers: Server[];
  unreadable: number;
  kasUnreadable: string;
}> = (v) => {
  const o = asObject(v, "$.mcp_servers");
  return {
    servers: decodeArray(o["servers"], decodeServer, "$.mcp_servers.servers"),
    unreadable: optNum(o, "unreadable", "$.mcp_servers") ?? 0,
    kasUnreadable: optStr(o, "kas_unreadable", "$.mcp_servers") ?? "",
  };
};

// SSE is the legacy HTTP+SSE remote transport, a first-class stored value sharing the url/headers form with http.
export type { Transport } from "./wire/types.gen.js";
import type {
  IdentityProvider,
  MCPEnterpriseAuth,
  MCPIdentityProviderPayload,
  MCPOrigin,
  MCPPrewarmState,
  MCPPromptInfo,
  MCPResourceInfo,
  MCPResourceTemplateInfo,
  MCPServerStatus,
  MCPSkillInfo,
  MCPSkippedSkill,
  SubjectStamp,
  Transport,
} from "./wire/types.gen.js";

/** KAS's per-server `versionNegotiation` enum. */
type VersionNegotiation = "auto" | "legacy";

/** KAS's per-server `oauth.mode` enum. */
type OAuthMode = "browser" | "enterprise" | "auto" | "client-credentials";

export interface KeyPair {
  name: string;
  value: string;
}

/** A `${NAME}` reference kiro-cli will hand the server as literal text, by name only. `name` is the text between
 *  `${` and `}`, so an unsupported reference keeps its `env:` or `input:` prefix. */
export interface EnvRef {
  name: string;
  /** withheld: marotte's credential screen drops it from kiro-cli's environment; unset: that environment lacks it;
   *  unsupported: kiro-cli never expands the env:/input: forms. */
  cause: (typeof ENV_REF_CAUSES)[number];
}

/** Persisted server record. `value` fields come back as "***" when a
 *  secret is stored; send "***" unchanged to preserve it, any other
 *  string to replace it. */
export interface Server {
  id: string;
  name: string;
  transport: Transport;
  enabled: boolean;
  prewarm?: boolean;
  /** KAS's per-server `waitForReady`, from a pasted config; keeps one server waited on when the Settings switch is off. */
  wait_for_ready?: boolean;
  /** KAS's per-server connect timeout in milliseconds; absent means KAS's
   *  own default. Imported from a pasted config; no form control edits it. */
  timeout_ms?: number;
  /** KAS's per-server `versionNegotiation`, from a paste or the raw edit; absent means kiro-cli's `auto`. No form control edits it. */
  version_negotiation?: VersionNegotiation;
  command?: string;
  args?: string[];
  env?: KeyPair[];
  url?: string;
  headers?: KeyPair[];
  disabled_tools?: string[];
  /**
   * Pre-registered OAuth client id for servers without Dynamic Client Registration, rendered as `oauth.clientId`.
   * Empty falls back to DCR.
   */
  oauth_client_id?: string;
  /** KAS `oauth.clientMetadataUrl`: an https client-ID metadata document. */
  oauth_client_metadata_url?: string;
  /** KAS `oauth.redirectUri`: the pinned loopback callback ("localhost:7778"). */
  oauth_redirect_uri?: string;
  /** KAS `oauth.issuer`: the authorization server the client is pinned to; under client credentials, the one whose
   *  token endpoint receives the client secret. */
  oauth_issuer?: string;
  /** KAS `oauth.mode`: absent is kiro-cli's browser sign-in; enterprise and auto use the organization provider;
   *  client-credentials gets tokens with the client secret alone. */
  oauth_mode?: OAuthMode;
  /** KAS `oauthScopes`, from a paste or the raw edit; no form control edits it. */
  oauth_scopes?: string[];
  /** Derived by the server on every read, never stored: references kiro-cli will not fill. */
  unresolved_refs?: EnvRef[];
  created_at: number;
  updated_at: number;
}

/**
 * What a connected server exposes (tools, prompts, resources, resource templates, skills), keyed by server name and
 * arriving together on /api/mcp/status. Tools are a discovery result, not persisted config.
 */
export interface ServerDiscovery {
  tools: string[];
  prompts: MCPPromptInfo[];
  resources: MCPResourceInfo[];
  resource_templates: MCPResourceTemplateInfo[];
  skills: MCPSkillInfo[];
  skipped_skills: MCPSkippedSkill[];
  skills_error: string;
}

export type RuntimeState =
  "connected" | "needs_auth" | "needs_org_sign_in" | "signing_in" | "idle" | "failed" | "disabled";

/**
 * `origin` picks the row a live status belongs to, never editability. `shadows`: marotte's config holds the name, so
 * marotte's row is not the one KAS runs.
 */
interface Provenance {
  origin: MCPOrigin;
  originRoot?: string;
  originPower?: string;
  shadows?: boolean;
  /** The config keys kiro-cli reported it does not use for this server; absent when none. */
  ignoredFields?: readonly string[];
}

/** kiro-cli's organization sign-in report for a server that uses it; absent for every other server. */
interface EnterpriseReport {
  enterprise?: MCPEnterpriseAuth;
}

/** `clientSecretRequired`: the authorization server refused the OAuth client, so its secret must be stored.
 *  `clientSecretStored`: kiro-cli used a stored client secret. Both absent when false. */
interface ClientSecretReport {
  clientSecretRequired?: true;
  clientSecretStored?: true;
}

export type RuntimeStatus = Provenance &
  EnterpriseReport &
  ClientSecretReport &
  (
    | { name: string; state: "connected" }
    /** `error` is why kiro-cli refused the last Sign in, absent when none was refused. */
    | { name: string; state: "needs_auth"; error?: string }
    /** Waits on the organization sign-in; `enterprise` carries kiro-cli's reason, which the row words. */
    | { name: string; state: "needs_org_sign_in" }
    /** `oauth_url` is the consent page of the sign-in the user started. `relayed` rides the status wire, so a reload
     *  or second device does not offer the paste box for a spent code. */
    | { name: string; state: "signing_in"; oauth_url: string; relayed: boolean }
    | { name: string; state: "idle" }
    | { name: string; state: "failed"; error: string }
    | { name: string; state: "disabled" }
  );

export const SECRET_MASK = "***";

const FOREIGN_ORIGINS: ReadonlySet<string> = new Set<Exclude<MCPOrigin, "user">>([
  "workspace",
  "power",
  "bundled",
  "unknown",
]);

/** Defaults to `user`; the server never sends `user` for a name marotte lacks, so the default grants a row nothing. */
function adaptOrigin(raw: string | undefined): MCPOrigin {
  return raw !== undefined && FOREIGN_ORIGINS.has(raw) ? (raw as MCPOrigin) : "user";
}

function adaptProvenance(w: MCPServerStatus): Provenance {
  const p: Provenance = { origin: adaptOrigin(w.origin) };
  if (w.origin_root !== undefined && w.origin_root !== "") {
    p.originRoot = w.origin_root;
  }
  if (w.origin_power !== undefined && w.origin_power !== "") {
    p.originPower = w.origin_power;
  }
  if (w.shadows === true) {
    p.shadows = true;
  }
  if (w.ignored_fields !== undefined && w.ignored_fields.length > 0) {
    p.ignoredFields = w.ignored_fields;
  }
  return p;
}

function adaptClientSecret(w: MCPServerStatus): ClientSecretReport {
  const r: ClientSecretReport = {};
  if (w.client_secret_required === true) {
    r.clientSecretRequired = true;
  }
  if (w.client_secret_stored === true) {
    r.clientSecretStored = true;
  }
  return r;
}

/** Exported for testing: adapt a wire status to the domain type. */
export function adaptStatus(w: MCPServerStatus): RuntimeStatus {
  const prov: Provenance & EnterpriseReport & ClientSecretReport =
    w.enterprise === undefined
      ? { ...adaptProvenance(w), ...adaptClientSecret(w) }
      : { ...adaptProvenance(w), ...adaptClientSecret(w), enterprise: w.enterprise };
  switch (w.state) {
    case "needs_auth":
      return w.error === undefined || w.error === ""
        ? { name: w.name, ...prov, state: "needs_auth" }
        : { name: w.name, ...prov, state: "needs_auth", error: w.error };
    case "signing_in":
      return {
        name: w.name,
        ...prov,
        state: "signing_in",
        oauth_url: w.oauth_url ?? "",
        relayed: w.relayed ?? false,
      };
    case "needs_org_sign_in":
      return { name: w.name, ...prov, state: "needs_org_sign_in" };
    case "failed":
      return { name: w.name, ...prov, state: "failed", error: w.error ?? "" };
    case "connected":
      return { name: w.name, ...prov, state: "connected" };
    case "disabled":
      return { name: w.name, ...prov, state: "disabled" };
    default:
      return { name: w.name, ...prov, state: "idle" };
  }
}

/** Whether marotte holds a credential store, so kiro-cli can keep an OAuth client secret; from GET /api/mcp/status. */
export const clientSecretsAvailable: Signal<boolean> = signal(false);

/** The registry's status rows while a hold holds `mcp_status` (initMCP holds it for the page's
 *  life), ordered by the `mcp_status` version: its `mcp_status` frames and `GET /api/mcp/status`
 *  are the only writers. */
const heldStatus = defineSubject("mcp_status", () =>
  createMirror<string, MCPServerStatus>({
    kind: "mcp_status",
    async fetch(signal) {
      const d = await apiGetTyped("/api/mcp/status", decodeMCPStatusResponse, signal);
      if (d !== null) {
        clientSecretsAvailable.value = d.client_secrets === true;
      }
      if (d?.subject === undefined) {
        return null;
      }
      return { rows: new Map(d.servers.map((s) => [s.name, s])), stamp: d.subject };
    },
  }),
);

/** The held status rows, tracked; none while nothing holds `mcp_status`. */
function statusRows(): readonly (readonly [string, MCPServerStatus])[] {
  return heldStatus("")?.entries() ?? [];
}

function idleStatus(name: string): RuntimeStatus {
  return { name, origin: "user", state: "idle" };
}

/** marotte's organization provider as GET /api/mcp/identity-provider last answered; `unreadable` means the record
 *  holds one marotte could not read, which kiro-cli still uses. */
export interface IdentityProviderConfig {
  readonly config: IdentityProvider | null;
  readonly unreadable: boolean;
}

export const identityProviderConfig: Signal<IdentityProviderConfig> =
  signal<IdentityProviderConfig>({
    config: null,
    unreadable: false,
  });

/** Whether a provider is in force, so the remote form offers organization sign-in. Untracked. */
export function identityProviderConfigured(): boolean {
  const c = identityProviderConfig.peek();
  return c.config !== null || c.unreadable;
}

// One key: kiro-cli keeps one organization sign-in per engine.
const IDP_KEY = "";

/** The organization sign-in's status while a hold holds `mcp_identity_provider`, ordered by its
 *  version like `heldStatus`. */
const heldIdentityProvider = defineSubject("mcp_identity_provider", () =>
  createMirror<string, MCPIdentityProviderPayload>({
    kind: "mcp_identity_provider",
    async fetch(signal) {
      const d = await apiGetTyped(
        "/api/mcp/identity-provider",
        decodeIdentityProviderResponse,
        signal,
      );
      if (d === null) {
        return null;
      }
      identityProviderConfig.value = { config: d.config, unreadable: d.unreadable ?? false };
      if (d.subject === undefined) {
        return null;
      }
      return { rows: new Map([[IDP_KEY, d.status]]), stamp: d.subject };
    },
  }),
);

/** Reactive organization sign-in status; undefined until the first read or frame. */
export const identityProviderStatus: ReadonlySignal<MCPIdentityProviderPayload | undefined> =
  computed(() => heldIdentityProvider("")?.watch(IDP_KEY).value);

function hostOf(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return "";
  }
}

/** The provider's name as kiro-cli shows it (its display name, which defaults to the issuer's host), "" with none.
 *  Reactive. */
export const identityProviderName: ReadonlySignal<string> = computed(() => {
  const st = identityProviderStatus.value?.status;
  if (st !== undefined && st.state !== "invalid-config" && (st.display_name ?? "") !== "") {
    return st.display_name ?? "";
  }
  const cfg = identityProviderConfig.value.config;
  if (cfg === null) {
    return "";
  }
  return (cfg.name ?? "") !== "" ? (cfg.name ?? "") : hostOf(cfg.issuer);
});

/** kiro-cli's standing for a server it loaded but another layer replaced or switched off, undefined while the server
 *  is in use. Distinct from marotte's own Enabled toggle. Reactive inside an effect. */
export function standingFor(name: string): ConfigStanding | undefined {
  return configStanding.value.servers.get(name);
}

const statusSignals = new Map<string, ReadonlySignal<RuntimeStatus>>();

/** Reactive per-server runtime status, idle while the server has no row. */
export function statusSignalFor(name: string): ReadonlySignal<RuntimeStatus> {
  let sig = statusSignals.get(name);
  if (sig === undefined) {
    sig = computed(() => {
      const r = heldStatus("")?.watch(name).value;
      return r === undefined ? idleStatus(name) : adaptStatus(r);
    });
    statusSignals.set(name, sig);
  }
  return sig;
}

const EMPTY_DISCOVERY: ServerDiscovery = {
  tools: [],
  prompts: [],
  resources: [],
  resource_templates: [],
  skills: [],
  skipped_skills: [],
  skills_error: "",
};
const discoverySignals = new Map<string, ReadonlySignal<ServerDiscovery>>();

function discoveryOf(row: MCPServerStatus | undefined): ServerDiscovery {
  const tools = row?.tools ?? [];
  const prompts = row?.prompts ?? [];
  const resources = row?.resources ?? [];
  const templates = row?.resource_templates ?? [];
  const skills = row?.skills ?? [];
  const skipped = row?.skipped_skills ?? [];
  const skillsError = row?.skills_error ?? "";
  if (
    tools.length === 0 &&
    prompts.length === 0 &&
    resources.length === 0 &&
    templates.length === 0 &&
    skills.length === 0 &&
    skipped.length === 0 &&
    skillsError === ""
  ) {
    // The shared frozen empty value, so idle servers do not churn their readers.
    return EMPTY_DISCOVERY;
  }
  return {
    tools,
    prompts,
    resources,
    resource_templates: templates,
    skills,
    skipped_skills: skipped,
    skills_error: skillsError,
  };
}

/** Reactive per-server discovery (empty while the server advertises nothing), from its status row. */
export function discoverySignalFor(name: string): ReadonlySignal<ServerDiscovery> {
  let sig = discoverySignals.get(name);
  if (sig === undefined) {
    sig = computed(() => discoveryOf(heldStatus("")?.watch(name).value));
    discoverySignals.set(name, sig);
  }
  return sig;
}

export type PrewarmState = "none" | "installing" | "failed";

const prewarmMap = new SignalMap<PrewarmState>();

/** Reactive per-server prewarm-state signal (created lazily as "none"). */
export function prewarmSignalFor(id: string): ReadonlySignal<PrewarmState> {
  return prewarmMap.ensure(id, "none");
}

/** Set a server's prewarm state ("done" clears the badge -> "none"). */
export function setPrewarm(id: string, state: MCPPrewarmState): void {
  prewarmMap.ensure(id, "none").value = state === "done" ? "none" : state;
}

/** The configured MCP servers: field changes fire `signalFor(id)`, add/remove/reorder fire `ids`. */
export const servers: Collection<Server> = createCollection<Server>((s) => s.id);

function sameNames(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((n, i) => n === b[i]);
}

/** The status rows a foreign server needs its own row for, sorted. */
function foreignNames(
  rows: readonly (readonly [string, MCPServerStatus])[],
  configured: readonly Server[],
): string[] {
  const names = new Set(configured.map((s) => s.name));
  const out: string[] = [];
  for (const [name, row] of rows) {
    // A foreign server gets its own row unless marotte's config has the name, except when it SHADOWS that name: then
    // marotte's row is not in use and the running server needs its own.
    if (adaptOrigin(row.origin) !== "user" && (!names.has(name) || row.shadows === true)) {
      out.push(name);
    }
  }
  return out.sort();
}

/**
 * Names the status rows hold that the config list does not (a Power's server, or an unreadable config), sorted, and
 * recomputed when either input moves. Such a server has no persisted id, so its rows are read-only.
 */
export const unconfiguredNames: ReadonlySignal<readonly string[]> = computed(
  () => foreignNames(statusRows(), servers.items()),
  // An equal list must not rebuild every read-only row.
  { equals: sameNames },
);

/** One skill a connected MCP server serves, with its server's name. */
interface ServedSkill {
  readonly server: string;
  readonly skill: MCPSkillInfo;
}

/** Every connected server's served skills, in inventory order. */
export const servedSkills: ReadonlySignal<readonly ServedSkill[]> = computed(() =>
  statusRows()
    .filter(([, row]) => row.state === "connected")
    .flatMap(([server, row]) => (row.skills ?? []).map((skill) => ({ server, skill }))),
);

/** How many entries of marotte's record could not be read at boot, from GET /api/mcp. */
export const unreadableEntries: Signal<number> = signal(0);

/** Why the last read of kiro-cli's ~/.kiro/settings/mcp.json was refused, from GET /api/mcp; "" while it reads. */
export const kasUnreadable: Signal<string> = signal("");

/** Snapshot of the configured servers (non-reactive). */
export function configuredServers(): Server[] {
  return servers.items();
}

class MCPStateController {
  private readonly serversSlot = new CancellableSlot();
  private serversFetchPending = false;

  abort(): void {
    this.serversSlot.abort();
    this.serversFetchPending = false;
  }

  /** Apply one `mcp_status` frame (an absent row: the server left the inventory). Answers the
   *  change, or `undefined` when the frame is not newer than the row held. */
  applyStatusFrame(
    name: string,
    row: MCPServerStatus | undefined,
    stamp: SubjectStamp | undefined,
  ): MirrorChange<string, MCPServerStatus> | undefined {
    return untracked(() => heldStatus(""))?.applyFrame(name, row, stamp);
  }

  refetchServers(): void {
    if (this.serversFetchPending) {
      return;
    }
    this.serversFetchPending = true;
    queueMicrotask(() => {
      this.serversFetchPending = false;
      void this.doRefetchServers();
    });
  }

  private async doRefetchServers(): Promise<void> {
    // Named `abort` to avoid shadowing reactive's `signal`.
    const abort = this.serversSlot.start();
    const d = await apiGetTyped("/api/mcp", decodeMCPServersResponseLocal, abort);
    if (abort.aborted) {
      return;
    }
    servers.setAll(d?.servers ?? []);
    unreadableEntries.value = d?.unreadable ?? 0;
    kasUnreadable.value = d?.kasUnreadable ?? "";
  }

  /** Read the status inventory again (`Mirror.refetch`); nothing while no hold holds it. */
  refetchStatus(signal?: AbortSignal): Promise<void> {
    return untracked(() => heldStatus(""))?.refetch(signal) ?? Promise.resolve();
  }

  /** Apply one `mcp_identity_provider` frame; a frame older than the status held changes nothing. */
  applyIdentityProviderFrame(p: MCPIdentityProviderPayload, stamp: SubjectStamp | undefined): void {
    untracked(() => heldIdentityProvider(""))?.applyFrame(IDP_KEY, p, stamp);
  }

  /** Read the organization provider and its status again; nothing while no hold holds it. */
  refetchIdentityProvider(signal?: AbortSignal): Promise<void> {
    return untracked(() => heldIdentityProvider(""))?.refetch(signal) ?? Promise.resolve();
  }
}

const instance = new MCPStateController();
export const mcpState = instance;
registerCleanup(() => {
  instance.abort();
});

/** Patch a configured entry in-place. Returns the previous entry for rollback. */
export function updateConfiguredEntry(id: string, patch: Partial<Server>): Server | undefined {
  const prev = servers.get(id);
  if (prev === undefined) {
    return undefined;
  }
  const snapshot = { ...prev };
  servers.update(id, (cur) => ({ ...cur, ...patch }));
  return snapshot;
}

/** @internal Remove a configured entry by id. Returns [entry, index] for rollback. */
export function removeConfiguredEntry(id: string): [Server, number] | undefined {
  const idx = servers.ids.peek().indexOf(id);
  if (idx === -1) {
    return undefined;
  }
  const entry = servers.get(id);
  if (entry === undefined) {
    return undefined;
  }
  servers.remove(id);
  return [entry, idx];
}

/** Re-insert a previously removed entry at its original position when available. */
export function insertConfiguredEntry(entry: Server, atIndex?: number): void {
  if (servers.has(entry.id)) {
    return;
  }
  const arr = servers.items();
  let pos: number;
  if (atIndex !== undefined && atIndex >= 0 && atIndex <= arr.length) {
    pos = atIndex;
  } else {
    // No positional hint: id ordering.
    pos = arr.findIndex((s) => s.id > entry.id);
    if (pos === -1) {
      pos = arr.length;
    }
  }
  arr.splice(pos, 0, entry);
  servers.setAll(arr);
}
