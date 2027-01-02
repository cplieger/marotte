// The one client owner of the governance snapshot (GET /api/governance plus the governance_state SSE), the
// org-policy disclosure, the gateway banners and the setting locks.

import { el } from "@cplieger/reactive";
import { saidOr } from "./actions/server-sentence.js";
import { BUS_RECONCILE, onBus, onSSE } from "./bus.js";
import { apiGetTyped } from "./api-client.js";
import { decodeGovernanceStatePayload } from "./wire/decoders.gen.js";
import type { GovernanceStatePayload, GovernanceFeatures, GovernanceLock } from "./types.js";
import { maybeEl } from "./dom.js";
import { apiAction, ENGINE_DOWN } from "./actions/index.js";
import { buildAddForm, wireAddForm } from "./add-form.js";
import { formatShortDate } from "./locale-time.js";
import type { GovernanceGateway } from "./wire/types.gen.js";
import { holdFields } from "./unsaved.js";
import { GLOBAL_BANNER, clearBannerCodes, clearBannerFamily, showBanner } from "./banner-stack.js";
import { join } from "@cplieger/keyenc";
import { openSetting } from "./settings-highlight.js";

let current: GovernanceStatePayload | null = null;
const listeners = new Set<(g: GovernanceStatePayload) => void>();

/** The latest known governance state, or null before the first read. */
export function currentGovernance(): GovernanceStatePayload | null {
  return current;
}

/** True only when governance is known and the feature is off. The all-false zero value means unknown, not off. */
export function featureDisabled(key: keyof GovernanceFeatures): boolean {
  return current !== null && current.known && !current.features[key];
}

/**
 * The lock an administrator places on a setting, by the server's Lock* constants, or undefined. Not gated on
 * `known`: the machine administrator's rules lock settings on any account.
 */
function settingLock(key: string): GovernanceLock | undefined {
  return current?.locks?.[key];
}

/**
 * Why KAS's `disabledReason` says a feature is off. `admin`: the organization turned it off, or the reason is absent
 * or unknown. `unavailable`: KAS failed closed reading the organization's settings, which must not read as an
 * administrator decision. The raw token is never shown.
 */
type GovernanceReasonKind = "admin" | "unavailable";

export function governanceReasonKind(reason: string | undefined): GovernanceReasonKind {
  return reason === "api_failure" || reason === "no_endpoint" ? "unavailable" : "admin";
}

/** The sentence an `unavailable` reason reads as. */
export const GOVERNANCE_UNAVAILABLE = "Couldn't load your organization's settings.";

/**
 * Why kiro-cli refuses every command and local MCP server, by the server's `sandbox_block`: `organization` when the
 * organization requires the sandbox, otherwise kiro-cli requiring it because it cannot read the organization's settings.
 */
function sandboxSentence(kind: string): string {
  return kind === "organization"
    ? "Your organization requires Kiro's command sandbox, which Marotte's container cannot run, so the agent's commands and local MCP servers are refused. Your organization's administrator controls this."
    : "Kiro could not read your organization's settings, so it requires its command sandbox until it can. Marotte's container cannot run that sandbox, so the agent's commands and local MCP servers are refused until the settings load.";
}

const SANDBOX_BANNER = "sandbox_block";

/**
 * One app-wide banner per block kind. A dismissal holds while that kind does; a new kind or the block clearing
 * forgets it, so the banner returns with the next block.
 */
function paintSandboxBanner(kind: string | undefined): void {
  if (kind === undefined) {
    clearBannerFamily(GLOBAL_BANNER, SANDBOX_BANNER, null);
    return;
  }
  const code = join(SANDBOX_BANNER, kind);
  clearBannerFamily(GLOBAL_BANNER, SANDBOX_BANNER, code);
  showBanner(GLOBAL_BANNER, code, sandboxSentence(kind), "warning", true);
}

/**
 * Subscribe to governance changes. Fires immediately when a state is known, then on every update. No unsubscribe:
 * the consumers live for the app's lifetime.
 */
export function onGovernanceChange(fn: (g: GovernanceStatePayload) => void): void {
  listeners.add(fn);
  if (current !== null) {
    fn(current);
  }
}

function set(g: GovernanceStatePayload): void {
  current = g;
  renderOrgPolicy(g);
  paintSandboxBanner(g.sandbox_block);
  paintGatewayBanners(g);
  paintSettingLocks();
  maybeEl("security-profile-admin")?.classList.toggle("hidden", g.admin_restricted !== true);
  for (const fn of listeners) {
    fn(g);
  }
}

/** Counts governance_state frames, so a read that one overtook is not applied over it. */
let frames = 0;

function reread(signal?: AbortSignal): void {
  const at = frames;
  void apiGetTyped<GovernanceStatePayload>(
    "/api/governance",
    decodeGovernanceStatePayload,
    signal,
  ).then((g) => {
    // A cold Known=false snapshot still carries the locks; consumers gate on `known` themselves.
    if (g !== null && frames === at) {
      set(g);
    }
  });
}

/**
 * Fetch the snapshot and subscribe to live updates, re-reading it on a reconcile (frames were missed); call once from
 * app.ts. The snapshot may be Known=false until a session pushes the policy over SSE.
 */
export function initGovernance(): void {
  // A dismissal lasts for the page: forget the ones an earlier page of this device left.
  clearBannerFamily(GLOBAL_BANNER, SANDBOX_BANNER, null);
  onSSE("governance_state", (_chatID, p) => {
    frames += 1;
    set(p);
  });
  onBus(BUS_RECONCILE, ({ signal }) => {
    reread(signal);
  });
  reread();
}

/** A locked switch shows the required value, cannot be flipped, and names who set it. */
const lockableSwitches: readonly { key: string; inputID: string }[] = [
  { key: "workflows_enabled", inputID: "flag-workflows" },
  { key: "content_collection_enabled", inputID: "flag-content-collection" },
  { key: "telemetry.enabled", inputID: "flag-telemetry" },
];

/**
 * Write a switch's stored value: the only writer besides the user's click. While a lock pins the switch the value is
 * held on the element, and `paintSettingLocks` restores it on unlock; the attribute marks a switch painted locked.
 */
export function writeSwitch(input: HTMLInputElement, value: boolean): void {
  if (input.dataset["heldValue"] !== undefined) {
    input.dataset["heldValue"] = String(value);
    return;
  }
  input.checked = value;
}

/**
 * Paint every lockable switch from the current governance, on every change and after each load, so a lock always
 * wins over a stored value.
 */
export function paintSettingLocks(): void {
  for (const row of lockableSwitches) {
    const input = maybeEl<HTMLInputElement>(row.inputID);
    const text = input?.closest(".section-option")?.querySelector<HTMLElement>(":scope > div");
    if (input === null || text === null || text === undefined) {
      continue;
    }
    const lock = settingLock(row.key);
    const noteID = `${row.inputID}-lock`;
    let note = maybeEl(noteID);
    input.disabled = lock !== undefined;
    if (lock === undefined) {
      const held = input.dataset["heldValue"];
      if (held !== undefined) {
        input.checked = held === "true";
        delete input.dataset["heldValue"];
      }
      note?.remove();
      linkLockNote(input, noteID, false);
      continue;
    }
    input.dataset["heldValue"] ??= String(input.checked);
    input.checked = lock.value;
    if (note === null) {
      note = el("p", { className: "section-hint setting-lock", id: noteID });
      text.appendChild(note);
    }
    note.textContent = lock.reason;
    linkLockNote(input, noteID, true);
  }
}

/** Add or drop only the lock note's id: the row's hint and the engine-restart hint share the attribute. */
function linkLockNote(input: HTMLInputElement, noteID: string, linked: boolean): void {
  const ids = (input.getAttribute("aria-describedby") ?? "")
    .split(" ")
    .filter((t) => t !== "" && t !== noteID);
  if (linked) {
    ids.push(noteID);
  }
  if (ids.length === 0) {
    input.removeAttribute("aria-describedby");
  } else {
    input.setAttribute("aria-describedby", ids.join(" "));
  }
}

/** mcp_enabled has its own affordance in Settings → Tools. Privacy flags first, then capability flags with no surface. */
const POLICY_ROWS: readonly { key: keyof GovernanceFeatures; label: string }[] = [
  { key: "prompt_logging", label: "Prompt logging" },
  { key: "usage_analytics", label: "Usage analytics" },
  { key: "content_collection", label: "Content collection" },
  { key: "web_tools_enabled", label: "Built-in web tools" },
  { key: "autonomous_agents", label: "Autonomous agents" },
  { key: "code_reference_tracker", label: "Code-reference tracking" },
];

/**
 * Shown for a known enterprise policy, whose flags it lists, and for a sandbox block on any account. On a personal
 * account no organization controls the flags.
 */
function renderOrgPolicy(g: GovernanceStatePayload): void {
  const section = maybeEl("general-governance-section");
  if (section === null) {
    return;
  }
  const enterprise = g.is_enterprise === true;
  if (!g.known || (!enterprise && g.sandbox_block === undefined)) {
    section.hidden = true;
    section.replaceChildren();
    return;
  }
  section.hidden = false;

  const children: HTMLElement[] = [el("h2", { className: "section-title" }, "Organization policy")];
  if (enterprise) {
    const grid = el("dl", { className: "about-grid governance-grid" });
    for (const row of POLICY_ROWS) {
      grid.appendChild(el("dt", {}, row.label));
      grid.appendChild(policyValue(g.features[row.key]));
    }
    children.push(
      el(
        "p",
        { className: "section-hint" },
        "Controlled by your organization or account. Shown here for transparency, and Marotte cannot change it.",
      ),
      grid,
    );
  }
  if (g.sandbox_block !== undefined) {
    children.push(el("p", { className: "governance-reason" }, sandboxSentence(g.sandbox_block)));
  }
  // The unreadable sandbox sentence already says the settings did not load.
  if (
    g.sandbox_block !== "unreadable" &&
    governanceReasonKind(g.disabled_reason) === "unavailable"
  ) {
    children.push(el("p", { className: "governance-reason" }, GOVERNANCE_UNAVAILABLE));
  }
  if (g.gateway !== undefined) {
    children.push(...gatewayBlock(g.gateway));
  }
  section.replaceChildren(...children);
}

/** The key field a gateway_key turn's "Enter gateway key" action opens Settings at. */
export const GATEWAY_KEY_INPUT_ID = "governance-gateway-key";

const GATEWAY_KEY_API = "/api/governance/gateway-key";

// The url is the one painted: the server refuses 409 when the organization moved the gateway since.
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
const setGatewayKey = apiAction<{ url: string; key: string }, void>({
  name: "governance.set_gateway_key",
  effect: "write",
  sensitive: true,
  scope: () => "governance-gateway-key",
  request: (body) => ({ method: "PUT", path: GATEWAY_KEY_API, body, ...ENGINE_DOWN }),
  error: false,
});

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
const removeGatewayKey = apiAction<{ url: string }, void>({
  name: "governance.remove_gateway_key",
  effect: "write",
  scope: () => "governance-gateway-key",
  request: (body) => ({ method: "DELETE", path: GATEWAY_KEY_API, body, ...ENGINE_DOWN }),
  error: false,
});

// Two codes, because a dismissal is kept per code: one code would let a dismissed grace warning hide the enforced error.
const GATEWAY_REQUIRED_BANNER = "gateway_key_required";
const GATEWAY_GRACE_BANNER = "gateway_grace";

const GATEWAY_REQUIRED_TEXT =
  "Your organization sends AI requests through its gateway and no gateway key is stored, so chats and workflows fail. Enter the key in Settings.";

/** The grace warning's code carries its date: a dismissal, kept across page loads, then covers that date only. */
function graceCode(gw: GovernanceGateway): string {
  return gw.enforced_date === undefined
    ? GATEWAY_GRACE_BANNER
    : join(GATEWAY_GRACE_BANNER, gw.enforced_date);
}

function graceText(gw: GovernanceGateway): string {
  return gw.enforced_date === undefined
    ? "Your organization is moving AI requests to its gateway. Enter its key in Settings."
    : `Your organization requires a gateway key from ${gatewayDate(gw.enforced_date)}. Until then Kiro connects directly; enter the key in Settings before that date.`;
}

/** The app-wide banners for a gateway with no key stored. A snapshot that does not know the policy paints nothing,
 *  so a cold read keeps a grace dismissal. */
function paintGatewayBanners(g: GovernanceStatePayload): void {
  if (!g.known) {
    return;
  }
  const gw = g.gateway;
  const link = {
    label: "Enter gateway key",
    onClick: () => {
      openSetting("general", GATEWAY_KEY_INPUT_ID);
    },
  };
  if (gw?.state === "enforced" && !gw.key_stored) {
    showBanner(GLOBAL_BANNER, GATEWAY_REQUIRED_BANNER, GATEWAY_REQUIRED_TEXT, "error", false, link);
  } else {
    clearBannerCodes(GLOBAL_BANNER, [GATEWAY_REQUIRED_BANNER]);
  }
  if (gw?.state === "grace" && !gw.key_stored) {
    const code = graceCode(gw);
    clearBannerFamily(GLOBAL_BANNER, GATEWAY_GRACE_BANNER, code);
    showBanner(GLOBAL_BANNER, code, graceText(gw), "warning", true, link);
  } else {
    clearBannerFamily(GLOBAL_BANNER, GATEWAY_GRACE_BANNER, null);
  }
}

/** A date kiro-cli sends as an ISO string, read in the reader's locale; the raw text when it does not parse. A
 *  date-only value is that calendar day: Date.parse reads it as UTC midnight, the day before west of UTC. */
function gatewayDate(raw: string): string {
  const day = /^(\d{4})-(\d{2})-(\d{2})$/u.exec(raw);
  const ms =
    day === null
      ? Date.parse(raw)
      : new Date(Number(day[1]), Number(day[2]) - 1, Number(day[3])).getTime();
  return Number.isNaN(ms) ? raw : formatShortDate(ms, { year: true });
}

function gatewayKeyText(gw: GovernanceGateway): string {
  if (!gw.key_stored) {
    return "Not stored";
  }
  const by = gw.key_updated_by === "admin" ? "Stored by your administrator" : "Stored by you";
  const stored = gw.key_updated_at === undefined ? by : `${by}, ${gatewayDate(gw.key_updated_at)}`;
  return gw.key_rejected === true ? `Rejected by the gateway, replace it. ${stored}` : stored;
}

/** The gateway's state and its key, with a masked field to store, replace or remove the key. A new state from the
 *  server repaints the whole section, which the key change itself sends. */
function gatewayBlock(gw: GovernanceGateway): HTMLElement[] {
  const status =
    gw.state === "enforced"
      ? "Enforced"
      : gw.enforced_date === undefined
        ? "Grace period"
        : `Grace period, enforced from ${gatewayDate(gw.enforced_date)}`;
  const grid = el(
    "dl",
    { className: "about-grid governance-grid" },
    el("dt", {}, "Status"),
    el("dd", {}, status),
    el("dt", {}, "Gateway"),
    el("dd", {}, el("code", {}, gw.url)),
    el("dt", {}, "Key"),
    el(
      "dd",
      {
        className: gw.key_stored && gw.key_rejected !== true ? "governance-on" : "governance-off",
      },
      gatewayKeyText(gw),
    ),
  );
  const input = el("input", {
    type: "password",
    id: GATEWAY_KEY_INPUT_ID,
    autocomplete: "off",
    spellcheck: false,
  }) as HTMLInputElement;
  const form = buildAddForm({
    fields: [
      { label: gw.key_stored ? "New gateway key" : "Gateway key", control: input, size: "grow" },
    ],
    label: gw.key_stored ? "Replace key" : "Save key",
    ariaLabel: "Organization gateway key",
    errorId: "governance-gateway-error",
  });
  holdFields("a gateway key", [input]);
  const control = wireAddForm(form, {
    onSubmit: () =>
      setGatewayKey.dispatch(
        { url: gw.url, key: input.value },
        {
          onError: (e) => {
            control.setError(saidOr(e, "Could not store the key"), input);
          },
        },
      ),
  });
  const out: HTMLElement[] = [
    el("h3", { className: "section-subtitle", id: "governance-gateway" }, "Organization gateway"),
    el(
      "p",
      { className: "section-hint" },
      gw.state === "enforced"
        ? "Your organization sends every AI request through its gateway, so prompts fail until a key is stored. kiro-cli keeps the key in its own key file; Marotte never stores or shows it."
        : "Your organization is moving AI requests to its gateway. Store its key before the gateway is enforced. kiro-cli keeps the key in its own key file; Marotte never stores or shows it.",
    ),
    grid,
    form,
  ];
  if (gw.key_stored && gw.state === "grace") {
    const remove = el(
      "button",
      { type: "button", className: "btn btn-small" },
      "Remove key",
    ) as HTMLButtonElement;
    remove.addEventListener("click", () => {
      remove.disabled = true;
      void removeGatewayKey.dispatch(
        { url: gw.url },
        {
          onError: (e) => {
            remove.disabled = false;
            control.setError(saidOr(e, "Could not remove the key"));
          },
        },
      );
    });
    out.push(remove);
  }
  return out;
}

function policyValue(on: boolean): HTMLElement {
  return el("dd", { className: on ? "governance-on" : "governance-off" }, on ? "On" : "Off");
}
