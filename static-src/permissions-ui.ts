// "Permissions" section in the Settings panel.

import { patchSettings, settingsAsShown } from "./persist.js";
import type { EffectiveSettings } from "./persist.js";
import { maybeEl } from "./dom.js";
import { splitGlobList } from "./glob-list.js";
import { apiGet } from "./api-client.js";
import { buildChip } from "./chip.js";
import { wireAddForm } from "./add-form.js";
import type { AddForm } from "./add-form.js";
import { registerCleanup, bindLoadingState } from "./actions/index.js";
import { editNativeRule, explainPolicy, setSecurityProfile } from "./actions/permissions.js";
import { reconcile } from "./reconcile.js";
import { paintIfChanged, sigChanged } from "./paint-sig.js";
import { join } from "@cplieger/keyenc";
import { onSSE } from "./bus.js";
import { shownEngineStatus } from "./engine-status.js";
import { engineRead, type EngineRead } from "./engine-read.js";
import { confirm } from "./confirm.js";
import {
  CUSTOM_PROFILE,
  LOOSEST_PROFILE_HINT,
  confirmLoosest,
  profileDescription,
  profileLabel,
} from "./security-profiles.js";
import type { PolicyView, PolicyRule, SecurityProfile } from "./types.js";
// `types.js` re-exports the Policy* shapes the panel renders and not these two, which only an
// explain result and a view's load errors carry.
import type { PolicyErrorItem, PolicyRuleCore } from "./wire/types.gen.js";

/** One row of the policy table: a scope's heading, or one rule under it. */
type PolicyEntry =
  | { readonly kind: "label"; readonly scope: string }
  | { readonly kind: "rule"; readonly scope: string; readonly rule: PolicyRule };

/** A row's stable IDENTITY — everything about a rule except its effect, which is the one field
 *  an edit moves and the one the row is repainted for. `keyenc` join because a capability, a
 *  glob and a source path are all free-form text, so a "|"-joined key would let one field's
 *  content impersonate a boundary and two distinct rules collide into one row. */
function policyEntryKey(e: PolicyEntry): string {
  if (e.kind === "label") {
    return join("label", e.scope);
  }
  return join(
    "rule",
    e.scope,
    e.rule.capability,
    e.rule.source,
    join(...(e.rule.match ?? [])),
    join(...(e.rule.exclude ?? [])),
  );
}
import { ICON_CLOSE } from "./icons.js";
import { iconEl } from "./icon-el.js";
import { el, subscribe } from "@cplieger/reactive";
import { holdUnsaved } from "./unsaved.js";

/** The add rows' fields start empty and are cleared when their entry lands, so any text is unsent.
 *  `init` runs on every panel load, so each owner is held once. */
const typedHolds = new Set<string>();
function holdTyped(owner: string, ids: readonly string[]): void {
  if (typedHolds.has(owner)) {
    return;
  }
  typedHolds.add(owner);
  holdUnsaved(owner, () => ids.some((id) => (maybeEl<HTMLInputElement>(id)?.value ?? "") !== ""));
}

// Agent ignore files: the floor, and the entry rule KAS enforces.

/** Sent to kiro-cli whatever the user's list holds, so a trusted engine always enforces a `.kiroignore` at the
 *  workspace root. Mirrors `settings.AgentIgnoreFloor`; the panel renders it as a fixed row the
 *  user cannot remove. */
export const AGENT_IGNORE_FLOOR = ".kiroignore";

/** The reason this entry cannot be ADDED to the list, or null when it can. Every arm but one
 *  mirrors `settings.ValidAgentIgnoreEntry`, because an entry KAS refuses is one it SKIPS —
 *  offering to add one would claim a filter the agent never applies. */
export function agentIgnoreEntryError(entry: string): string | null {
  if (entry === "") {
    return "An entry cannot be empty.";
  }
  if (entry === AGENT_IGNORE_FLOOR) {
    return "It is always in the list.";
  }
  if (entry !== entry.trim()) {
    return "Leading or trailing whitespace.";
  }
  if (entry === ".") {
    return '"." is not a filename.';
  }
  if (/[/\\]/.test(entry) || entry.includes("..")) {
    return "Name a file at the workspace root, not a path.";
  }
  if (/[*?[\]{}]/.test(entry)) {
    return "Put a glob pattern inside an ignore file, not in this list.";
  }
  return null;
}

// PermissionsUIController — encapsulates all module-level state.

class PermissionsUIController {
  private ignoreFiles: string[] = [];

  initPermissions(initial: EffectiveSettings): void {
    // Supervised-mode default for new chats. (Tool-call approval itself is the native Cedar policy,
    // rendered by NativePolicyController below.)
    const supCheckbox = maybeEl<HTMLInputElement>("supervised-default-checkbox");
    if (supCheckbox !== null) {
      supCheckbox.checked = initial.supervised_default;
      supCheckbox.addEventListener("change", () => {
        void patchSettings(
          { supervised_default: supCheckbox.checked },
          { el: supCheckbox, key: "supervised_default", on: true },
        );
      });
    }
    // Whether a scheduled or triggered run's tool request is approved or refused when nobody
    // answers it. Its own switch rather than a read of the policy above, because approving while
    // watching is a different consent from approving unattended.
    const schedCheckbox = maybeEl<HTMLInputElement>("scheduled-auto-approve-checkbox");
    if (schedCheckbox !== null) {
      schedCheckbox.checked = initial.scheduled_auto_approve;
      schedCheckbox.addEventListener("change", () => {
        void patchSettings(
          { scheduled_auto_approve: schedCheckbox.checked },
          { el: schedCheckbox, key: "scheduled_auto_approve", on: true },
        );
      });
    }
    // The same consent for a turn a Bot's rule starts, kept apart because a rule's prompt can
    // carry text from outside on every fire.
    const botCheckbox = maybeEl<HTMLInputElement>("bot-auto-approve-checkbox");
    if (botCheckbox !== null) {
      botCheckbox.checked = initial.bot_auto_approve;
      botCheckbox.addEventListener("change", () => {
        void patchSettings(
          { bot_auto_approve: botCheckbox.checked },
          { el: botCheckbox, key: "bot_auto_approve", on: true },
        );
      });
    }
    this.initAgentIgnoreUI(initial);
  }

  applyPermissions(shown: EffectiveSettings): void {
    const supCheckbox = maybeEl<HTMLInputElement>("supervised-default-checkbox");
    if (supCheckbox !== null) {
      supCheckbox.checked = shown.supervised_default;
    }
    const schedCheckbox = maybeEl<HTMLInputElement>("scheduled-auto-approve-checkbox");
    if (schedCheckbox !== null) {
      schedCheckbox.checked = shown.scheduled_auto_approve;
    }
    const botCheckbox = maybeEl<HTMLInputElement>("bot-auto-approve-checkbox");
    if (botCheckbox !== null) {
      botCheckbox.checked = shown.bot_auto_approve;
    }
    this.adoptIgnoreFiles(shown.agent_ignore_files);
  }

  /** A config.json edited on disk can repeat an entry the server's write path refuses, so the chips show
   *  each entry once and a remove sends the list without the repeat. */
  private adoptIgnoreFiles(files: readonly string[]): void {
    this.ignoreFiles = [...new Set(files)];
    this.renderIgnoreChips();
  }

  /** Sends next as the whole list, then shows the list as the settings state holds it, so a failed
   *  write leaves what the server holds. */
  private saveIgnoreFiles(next: string[]): void {
    this.ignoreFiles = next;
    this.renderIgnoreChips();
    void patchSettings({ agent_ignore_files: next }).then(() => {
      const shown = settingsAsShown();
      if (shown !== null) {
        this.adoptIgnoreFiles(shown.agent_ignore_files);
      }
    });
  }

  private initAgentIgnoreUI(initial: EffectiveSettings): void {
    // The running engine's trust, not the stored setting: a stored Untrusted waits for the restart.
    registerCleanup(
      subscribe(shownEngineStatus, (s) => {
        this.renderIgnoreFloor(s?.untrusted === true);
      }),
    );
    // No `?? []`. The row is AUTHORITATIVE on write — an add or a remove sends whatever it holds —
    // so a fallback silently persists an empty list whenever the field is missing, discarding
    // entries the server was enforcing.
    this.adoptIgnoreFiles(initial.agent_ignore_files);

    const input = maybeEl<HTMLInputElement>("agent-ignore-input");
    const form = input?.form ?? null;
    if (input === null || form === null) {
      return;
    }
    holdTyped("a file to hide from the agent", ["agent-ignore-input"]);
    // A rejected value says which rule refused it on the row's error line; an empty one only disables Add.
    const row = wireAddForm(form, {
      refuse: () => {
        const val = input.value.trim();
        return val === "" ? null : agentIgnoreEntryError(val);
      },
      onSubmit: () => {
        const val = input.value.trim();
        if (!this.ignoreFiles.includes(val)) {
          this.saveIgnoreFiles([...this.ignoreFiles, val]);
        }
        input.value = "";
        // Refocus for repeat entry (adding several files in a row).
        input.focus();
        row.sync();
      },
    });
  }

  /** The floor, above the user's own chips; an untrusted engine enforces no ignore file. A fixed row rather than a
   *  chip: `buildChip` requires an `onRemove` and this entry has none. */
  private renderIgnoreFloor(untrusted: boolean): void {
    const note = maybeEl("agent-ignore-untrusted-hint");
    if (note !== null) {
      note.hidden = !untrusted;
    }
    const host = maybeEl("agent-ignore-floor");
    if (host === null) {
      return;
    }
    host.replaceChildren(
      el(
        "span",
        { class: "chip mono chip-fixed" },
        el("code", { class: "chip-label" }, AGENT_IGNORE_FLOOR),
        el(
          "span",
          { class: "chip-note" },
          untrusted ? "not enforced while Untrusted" : "always enforced",
        ),
      ),
    );
  }

  private renderIgnoreChips(): void {
    const container = maybeEl("agent-ignore-chips");
    const hint = maybeEl("agent-ignore-empty-hint");
    if (hint !== null) {
      hint.classList.toggle("hidden", this.ignoreFiles.length > 0);
    }
    if (container === null) {
      return;
    }
    // Ignore entries are immutable strings, so a key-by-entry, mount-only reconcile is sufficient
    // (no update fn needed): add/remove touches only the changed chip and preserves the rest. The
    // empty state is a sibling element (agent-ignore-empty-hint), toggled above.
    reconcile(container, this.ignoreFiles, {
      key: (entry) => entry,
      mount: (entry) =>
        buildChip({
          label: entry,
          code: true,
          chipClass: "chip mono",
          onRemove: () => {
            this.saveIgnoreFiles(this.ignoreFiles.filter((f) => f !== entry));
          },
        }),
    });
  }
}

// Singleton instance — internal to the module.
const controller = new PermissionsUIController();

// NativePolicyController — the native (Cedar) policy VIEW + conservative file-writing editor.

const NATIVE_SCOPE_ORDER = [
  "kiro",
  "administration",
  "organization",
  "user",
  "workspace",
  "agent",
  "session",
];
const NATIVE_SCOPE_LABEL: ReadonlyMap<string, string> = new Map([
  ["kiro", "Kiro built-in, read-only"],
  ["administration", "Administration, read-only"],
  ["organization", "Organization, read-only"],
  ["user", "User, global"],
  ["workspace", "Workspace"],
  ["agent", "Agent, default mode, read-only"],
  ["session", "Session, runtime, read-only"],
]);

/** How narrow each effect keeps the agent; a move to a lower rank widens the rule. */
const EFFECT_RANK: ReadonlyMap<string, number> = new Map([
  ["deny", 3],
  ["ask", 2],
  ["evaluate", 1],
  ["allow", 0],
]);

/** A rule's globs in one vocabulary, shared by the table's rows and the explain box so a rule
 *  reads the same in both: a match is prefixed, an exclusion negated. */
function globLabels(r: { readonly match?: string[]; readonly exclude?: string[] }): string[] {
  return [...(r.match ?? []).map((m) => "+" + m), ...(r.exclude ?? []).map((e) => "\u2212" + e)];
}

/** One line naming a rule: what it grants, and over which globs. */
function ruleSummary(r: PolicyRuleCore): string {
  return [`${r.capability} ${r.effect}`, ...globLabels(r)].join(" ");
}

function shortPath(path: string): string {
  const parts = path.split("/");
  return parts.length <= 2 ? path : ".../" + parts.slice(-2).join("/");
}

/** A preset a file references reads `preset:<id> in <file>`; the preset is the part that says
 *  where the rule came from, so only the path is shortened. */
function shortSource(src: string): string {
  if (src === "") {
    return "";
  }
  const at = src.indexOf(" in ");
  if (src.startsWith("preset:") && at >= 0) {
    return src.slice(0, at) + " in " + shortPath(src.slice(at + " in ".length));
  }
  return shortPath(src);
}

/** The status line for the rules kiro-cli skipped, or "" when it skipped none. */
function loadErrorsText(errors: readonly PolicyErrorItem[]): string {
  const msgs = errors
    .map((e) => (e.scope !== undefined && e.scope !== "" ? `${e.scope}: ${e.message}` : e.message))
    .filter((m) => m !== "");
  return msgs.length === 0 ? "" : "kiro-cli did not load part of the policy: " + msgs.join("; ");
}

class NativePolicyController {
  private writable = new Set<string>();
  /** Last render's row keys per rule identity, each with the effect its row showed (retainKeys). */
  private rowKeys = new Map<string, { key: string; effect: string }[]>();
  private keySerial = 0;
  /** A writable rule row's in-place effect move: its class, its select and the rule its controls
   *  act on. */
  private readonly effectMovers = new WeakMap<HTMLElement, (r: PolicyRule) => void>();
  /** The load in flight, null when none is. */
  private ctrl: AbortController | null = null;
  /** permissions_changed frames come in bursts of one per live session; until the panel has
   *  loaded once they fetch nothing, and while a load is in flight they queue one more. */
  private loaded = false;
  private reloadQueued = false;
  private readonly read: EngineRead = engineRead(
    () => {
      this.reloadOnChange();
    },
    () => this.loaded && (maybeEl("native-policy-list")?.offsetParent ?? null) !== null,
  );
  /** Never local constants: the ladder decides what one click grants, and policyfile owns it. */
  private profiles: SecurityProfile[] = [];
  private activeProfile = "";
  /** PolicyView.profile_saved. */
  private profileSaved = false;
  /** PolicyView.run_profile. */
  private runProfile = "";
  /** A transient line under the picker: the outcome of a selection, or a note that Custom is
   *  empty. Carried across the refetch a selection ends in, because that refetch repaints this
   *  same line. */
  private profileNote = "";
  private profileNoteIsError = false;
  /** The rules the last completed read-back reported, kept so the picker's own line can be
   *  repainted without spending another request on the bridge. */
  private lastRules: PolicyRule[] = [];
  /** A profile other than Custom owns the rules, so the add row is locked with the table. */
  private locked = false;
  private addRow: AddForm | null = null;
  private explainRow: AddForm | null = null;

  init(): void {
    this.loaded = false;
    const ruleForm = maybeEl<HTMLButtonElement>("native-rule-add")?.form ?? null;
    if (ruleForm === null) {
      return; // permissions panel not present in this build
    }
    const ruleRow = wireAddForm(ruleForm, {
      busy: () => this.locked,
      onSubmit: () => this.addRule(),
    });
    this.addRow = ruleRow;
    holdTyped("a permission rule being added", ["native-rule-match", "native-rule-exclude"]);
    maybeEl<HTMLButtonElement>("security-profile-customize")?.addEventListener("click", () => {
      void this.customize();
    });
    const explainForm = maybeEl<HTMLButtonElement>("native-explain-run")?.form ?? null;
    if (explainForm !== null) {
      this.explainRow = wireAddForm(explainForm, {
        onSubmit: () => this.runExplain(),
      });
    }
    registerCleanup(
      bindLoadingState("permissions.edit_native_rule", ruleRow.button, {
        disabledFn: () => ruleRow.blocked(),
      }),
    );
    registerCleanup(
      onSSE("permissions_changed", () => {
        this.reloadOnChange();
      }),
    );
    registerCleanup(
      onSSE("policy_error", (_chatID, payload) => {
        const msgs = (payload.errors ?? []).map((e) => e.message).filter((m) => m !== "");
        this.showStatus(
          msgs.length > 0 ? "Policy error: " + msgs.join("; ") : "Policy error.",
          true,
        );
      }),
    );
    registerCleanup(() => {
      this.cancel();
    });
  }

  /** Fetch + render the policy view. Public for the lazy tab loader. */
  refresh(): void {
    this.loaded = true;
    void this.load();
  }

  cancel(): void {
    this.ctrl?.abort();
    this.ctrl = null;
    this.reloadQueued = false;
  }

  private reloadOnChange(): void {
    if (!this.loaded) {
      return;
    }
    if (this.ctrl !== null) {
      this.reloadQueued = true;
      return;
    }
    void this.load();
  }

  private async load(): Promise<void> {
    this.ctrl?.abort();
    const ctrl = new AbortController();
    this.ctrl = ctrl;
    try {
      await this.fetchAndRender(ctrl.signal);
    } finally {
      if (this.ctrl === ctrl) {
        this.ctrl = null;
        if (this.reloadQueued) {
          this.reloadQueued = false;
          void this.load();
        }
      }
    }
  }

  private async fetchAndRender(signal: AbortSignal): Promise<void> {
    const settle = this.read.begin();
    const data = await apiGet<PolicyView>("/api/permissions", signal);
    if (signal.aborted) {
      settle(null);
      return;
    }
    if (data === null) {
      settle(false);
      return;
    }
    // A completed read-back supersedes any note a past selection left. Without this, a failure
    // message outlived the thing it described and got repainted by every later refetch, including
    // ones triggered by another device.
    this.profileNote = "";
    this.profileNoteIsError = false;
    this.writable = new Set(data.writable_scopes);
    this.profiles = data.profiles;
    this.activeProfile = data.profile;
    this.profileSaved = data.profile_saved;
    this.runProfile = data.run_profile;
    this.lastRules = data.rules;
    this.populateCapabilities(data.capabilities);
    if (data.available) {
      this.showStatus(
        loadErrorsText(data.load_errors),
        data.load_errors.some((e) => e.fatal === true),
      );
    } else {
      this.showStatus(
        "Live policy unavailable: kiro-cli did not answer. Showing your saved user and workspace rules only.",
        false,
      );
    }
    this.render(data.rules);
    this.renderProfiles();
    // AFTER render(), which rebuilds the rows this locks: locking first would disable controls that
    // are about to be replaced by fresh, enabled ones.
    this.renderProfileState(data.rules);
    settle(data.available);
  }

  // A selection writes no rule, so the user's own rules survive it. Outside Custom the table is
  // read-only, or a hand-edit would be a second posture beside the picker's. Customize copies the
  // presets in force into the table; picking Custom from the list copies nothing.

  /** One radio per profile, its own description under the label, because what separates two of them
   *  is a sentence rather than a word. */
  private renderProfiles(): void {
    const host = maybeEl("security-profile-list");
    if (host === null) {
      return;
    }
    // The loosest rung is last in the ladder, and the ladder's ORDER is the server's (Custom sits
    // after it). Deriving "loosest" from the position rather than from the id is what keeps this
    // from hardcoding a profile name the server owns.
    const loosest = this.profiles[this.profiles.length - 2]?.id ?? "";
    const paint = (row: HTMLElement, p: SecurityProfile): void => {
      row.classList.toggle("profile-row-loosest", p.id === loosest);
      const input = row.querySelector<HTMLInputElement>(":scope > input");
      if (input !== null) {
        input.checked = p.id === this.activeProfile;
      }
    };
    reconcile(host, this.profiles, {
      key: (p: SecurityProfile) => p.id,
      mount: (p: SecurityProfile) => {
        const input = el("input", { type: "radio", className: "" }) as HTMLInputElement;
        input.type = "radio";
        input.name = "security-profile";
        input.value = p.id;
        input.addEventListener("change", () => {
          if (input.checked) {
            void this.selectProfile(p.id);
          }
        });
        // A click on the checked radio fires no change, and the unsaved default needs it to save.
        input.addEventListener("click", () => {
          if (p.id === this.activeProfile) {
            void this.selectProfile(p.id);
          }
        });
        const row = el("label", { className: "perm-mode profile-row" }, input);
        row.append(el("span", {}, profileLabel(p.id)));
        row.append(el("p", { className: "section-hint profile-desc" }, profileDescription(p.id)));
        paint(row, p);
        return row;
      },
      update: paint,
    });
  }

  /** Paint the Customize button with its hint and the status line, and lock the table outside
   *  Custom. The button is present only on a named profile, because on Custom you are already
   *  there and a control that does nothing teaches a reader to distrust every other one. */
  private renderProfileState(rules: PolicyRule[]): void {
    const custom = this.activeProfile === CUSTOM_PROFILE;
    maybeEl("security-profile-customize")?.classList.toggle("hidden", custom);
    maybeEl("security-profile-customize-hint")?.classList.toggle("hidden", custom);
    this.lockPolicyTable(!custom);
    const status = maybeEl("security-profile-status");
    if (status === null) {
      return;
    }
    let text = this.profileNote;
    if (text === "" && custom && rules.filter((r) => this.writable.has(r.scope)).length === 0) {
      // An empty Custom policy is not a neutral state and the picker has to say so: Custom sends no
      // presets, so with no rules of its own the agent asks before it may even read a file. Saying
      // nothing here would leave that to be discovered one prompt at a time.
      text =
        "Custom, with no rules. Every capability asks, including reading a file. " +
        "Add rules below, or pick a profile to start from one.";
    }
    if (text === "" && !this.profileSaved) {
      // The unsaved default checks the same radio as a saved pick of it, but parentless runs follow
      // only a saved profile (policyfile.DefaultRunProfile).
      text =
        `No saved profile is in use. New chats start on ${profileLabel(this.activeProfile)}, and ` +
        `workflow runs not started from a chat use ${profileLabel(this.runProfile)} until you click a profile to save it.`;
    }
    status.textContent = text;
    status.classList.toggle("hidden", text === "");
    status.classList.toggle("native-policy-status-error", this.profileNoteIsError);
  }

  private lockPolicyTable(locked: boolean): void {
    maybeEl("native-policy-section")?.classList.toggle("native-policy-locked", locked);
    const scope = maybeEl("native-policy-section");
    if (scope === null) {
      return;
    }
    this.locked = locked;
    for (const control of scope.querySelectorAll<HTMLButtonElement | HTMLSelectElement>(
      "#native-policy-list select, #native-policy-list button",
    )) {
      control.disabled = locked;
    }
    for (const field of this.addRow?.form.querySelectorAll<HTMLInputElement | HTMLSelectElement>(
      "input, select",
    ) ?? []) {
      field.disabled = locked;
    }
    this.addRow?.sync();
  }

  /** The leaving-Custom confirm says the user's own rules SURVIVE, because a grant outliving a
   *  narrowing is the surprise this screen can produce. */
  private async selectProfile(id: string): Promise<void> {
    if (id === this.activeProfile && this.profileSaved) {
      return;
    }
    this.profileNote = "";
    this.profileNoteIsError = false;
    const leavingCustom = this.activeProfile === CUSTOM_PROFILE;
    const editable = this.lastRules.filter((r) => this.writable.has(r.scope)).length;
    if (leavingCustom && editable > 0) {
      const ok = await confirm({
        title: `Switch to ${profileLabel(id)}?`,
        body:
          `Your ${String(editable)} custom ` +
          `${editable === 1 ? "rule STAYS" : "rules STAY"} on disk and ${editable === 1 ? "keeps" : "keep"} ` +
          `applying alongside that profile, so the agent can end up with more than its name suggests. ` +
          `Remove them in the table first if that is not what you want.`,
        confirmLabel: "Switch anyway",
        variant: "destructive",
      });
      if (!ok) {
        void this.load();
        return;
      }
    }
    if (id === LOOSEST_PROFILE_HINT && !(await confirmLoosest())) {
      void this.load();
      return;
    }
    await this.applyProfile(id, false);
  }

  /** Copy the profile in force into the editable table and switch to Custom. The starting-point
   *  door, as opposed to the blank one. */
  private async customize(): Promise<void> {
    this.profileNote = "";
    this.profileNoteIsError = false;
    await this.applyProfile(CUSTOM_PROFILE, true);
  }

  /** One writer for both doors. */
  private async applyProfile(id: string, seed: boolean): Promise<void> {
    this.setPickerInert(true);
    try {
      const res = await setSecurityProfile.dispatch({ profile: id, seed });
      // Repaint from the server FIRST, so the picker shows what is actually in force, then write
      // the failure over it. The other order loses the message: load() clears the note by design,
      // so a note set before it never survives.
      await this.load();
      if (res === null || res.error !== undefined) {
        this.profileNote = res?.error ?? "The profile was not changed.";
        this.profileNoteIsError = true;
        this.renderProfileState(this.lastRules);
      }
    } finally {
      this.setPickerInert(false);
    }
  }

  /** Make every control that can START a selection inert for one write: Customize snapshots the
   *  user file first, so an overlapping one could restore the wrong rules. Re-queried on
   *  release, so a radio load() mounted meanwhile is enabled. */
  private setPickerInert(inert: boolean): void {
    const btn = maybeEl<HTMLButtonElement>("security-profile-customize");
    if (btn !== null) {
      btn.disabled = inert;
    }
    const host = maybeEl("security-profile-list");
    if (host === null) {
      return;
    }
    for (const radio of host.querySelectorAll<HTMLInputElement>("input[name='security-profile']")) {
      radio.disabled = inert;
    }
  }

  /** Fill both capability pickers, rebuilding only when the SET moved. */
  private populateCapabilities(caps: string[]): void {
    for (const id of ["native-rule-capability", "native-explain-capability"]) {
      const sel = maybeEl<HTMLSelectElement>(id);
      if (sel === null || caps.length === 0) {
        continue;
      }
      const chosen = sel.value;
      const painted = paintIfChanged(sel, caps, () =>
        caps.map((c) => {
          const opt = el("option", { value: c }, c) as HTMLOptionElement;
          opt.value = c; // set the property explicitly so the value is usable everywhere
          return opt;
        }),
      );
      if (painted && caps.includes(chosen)) {
        sel.value = chosen;
      }
    }
    this.addRow?.sync();
    this.explainRow?.sync();
  }

  private render(rules: PolicyRule[]): void {
    const emptyHint = maybeEl("native-policy-empty-hint");
    if (emptyHint !== null) {
      emptyHint.classList.toggle("hidden", rules.length > 0);
    }
    const list = maybeEl("native-policy-list");
    if (list === null) {
      return;
    }
    const groups = new Map<string, PolicyRule[]>();
    for (const r of rules) {
      const g = groups.get(r.scope) ?? [];
      g.push(r);
      groups.set(r.scope, g);
    }
    const order = [
      ...NATIVE_SCOPE_ORDER,
      ...[...groups.keys()].filter((s) => !NATIVE_SCOPE_ORDER.includes(s)),
    ];
    // ONE flat keyed list over both element kinds — a scope's label and the rules under it — so a
    // row is preserved without each group boundary needing a container. A writable row holds a
    // `<select>`, and this runs on every `permissions_changed` refetch plus after every edit.
    const rows: PolicyEntry[] = [];
    for (const scope of order) {
      const grp = groups.get(scope);
      if (grp === undefined || grp.length === 0) {
        continue;
      }
      rows.push({ kind: "label", scope });
      for (const r of grp) {
        rows.push({ kind: "rule", scope, rule: r });
      }
    }
    const keyed = this.retainKeys(rows);
    reconcile(list, keyed, {
      key: (k) => k.key,
      mount: ({ e }) => {
        if (e.kind === "label") {
          return el(
            "div",
            { className: "native-policy-scope-label" },
            NATIVE_SCOPE_LABEL.get(e.scope) ?? e.scope,
          );
        }
        const row = this.ruleRow(e.rule);
        // Recorded at mount, or the first update repaints a row that has not moved.
        sigChanged(row, [e.rule.effect, String(e.rule.editable)]);
        return row;
      },
      // The effect and whether the rule is writable are the fields not in the key, so they are the
      // ones a kept row can be stale about. An effect change on a writable rule moves in place, so a
      // focused select stays the one focused; a change of writability rebuilds the row's controls,
      // since a read-only rule keeps neither the select nor Remove.
      update: (row: HTMLElement, { e }) => {
        if (e.kind !== "rule" || !sigChanged(row, [e.rule.effect, String(e.rule.editable)])) {
          return;
        }
        const moveTo = this.effectMovers.get(row);
        if (moveTo !== undefined && e.rule.editable) {
          moveTo(e.rule);
        } else {
          this.ruleRow(e.rule, row);
        }
      },
    });
  }

  /** Keys `rows` so a row keeps its key across renders. One file can hold a rule twice with two
   *  effects (the add row upserts by rule and effect), so one identity (policyEntryKey) can name
   *  several rows. Within an identity a row takes the key last render gave a row with its effect,
   *  else a key left over there (an effect moved in place), else a new one. So a row never takes
   *  over a sibling's key when that sibling goes or moves. */
  private retainKeys(rows: PolicyEntry[]): { e: PolicyEntry; key: string }[] {
    const effectOf = (e: PolicyEntry): string => (e.kind === "rule" ? e.rule.effect : "");
    const keyed = rows.map((e) => ({ e, key: "" }));
    const byIdentity = new Map<string, { e: PolicyEntry; key: string }[]>();
    for (const k of keyed) {
      const id = policyEntryKey(k.e);
      const group = byIdentity.get(id);
      if (group === undefined) {
        byIdentity.set(id, [k]);
      } else {
        group.push(k);
      }
    }
    const next = new Map<string, { key: string; effect: string }[]>();
    for (const [id, group] of byIdentity) {
      // Last render's keys for this identity, queued per effect and once more in order for the leftovers; each is
      // taken at most once, so a refresh costs one pass over the rows whatever a hand-edited file repeats.
      const prior = this.rowKeys.get(id) ?? [];
      const byEffect = new Map<string, string[]>();
      for (const p of prior) {
        const queue = byEffect.get(p.effect);
        if (queue === undefined) {
          byEffect.set(p.effect, [p.key]);
        } else {
          queue.push(p.key);
        }
      }
      const heads = new Map<string, number>();
      const used = new Set<string>();
      for (const k of group) {
        const effect = effectOf(k.e);
        const queue = byEffect.get(effect) ?? [];
        const at = heads.get(effect) ?? 0;
        const key = queue[at];
        if (key !== undefined) {
          heads.set(effect, at + 1);
          used.add(key);
          k.key = key;
        }
      }
      let left = 0;
      for (const k of group) {
        if (k.key !== "") {
          continue;
        }
        while (left < prior.length && used.has(prior[left]?.key ?? "")) {
          left++;
        }
        const leftover = prior[left]?.key;
        if (leftover !== undefined) {
          left++;
          used.add(leftover);
          k.key = leftover;
        } else {
          k.key = join(id, String(++this.keySerial));
        }
      }
      next.set(
        id,
        group.map((k) => ({ key: k.key, effect: effectOf(k.e) })),
      );
    }
    this.rowKeys = next;
    return keyed;
  }

  /** Fills `row` (a new one by default) with `rule`'s controls, replacing any it held. */
  private ruleRow(rule: PolicyRule, row: HTMLElement = el("div")): HTMLElement {
    let r = rule;
    const current = (): PolicyRule => r;
    row.className = `native-rule native-rule-${r.effect}`;
    row.replaceChildren();
    // The outgoing controls' rule becomes this one, so an edit they still have pending sees it
    // overtaken and is dropped (updateEffect).
    this.effectMovers.get(row)?.(rule);
    this.effectMovers.delete(row);
    if (r.editable) {
      const sel = this.effectSelect(current);
      row.append(sel);
      this.effectMovers.set(row, (next) => {
        r = next;
        row.className = `native-rule native-rule-${r.effect}`;
        sel.className = `native-rule-effect eff-${r.effect}`;
        sel.value = r.effect;
      });
    } else {
      row.append(el("span", { className: `native-rule-effect eff-${r.effect}` }, r.effect));
    }
    const words = el(
      "span",
      { className: "native-rule-text" },
      el("span", { className: "native-rule-cap mono" }, r.capability),
    );
    const globs = globLabels(r);
    if (globs.length > 0) {
      words.append(el("span", { className: "native-rule-globs mono" }, globs.join("  ")));
    }
    const src = el("span", { className: "native-rule-src" }, shortSource(r.source));
    if (r.source !== "") {
      // `data-tooltip` rather than a native `title`: the delegated controller styles it like every
      // other hover in the app and republishes it as an accessible description.
      src.setAttribute("data-tooltip", r.source);
      src.setAttribute("aria-label", `Defined in ${r.source}`);
    }
    words.append(src);
    row.append(words);
    if (r.editable) {
      const rm = el(
        "button",
        { type: "button", className: "icon-btn native-rule-remove" },
        iconEl(ICON_CLOSE),
      );
      rm.setAttribute("aria-label", "Remove rule");
      rm.setAttribute("data-tooltip", "Remove rule");
      rm.addEventListener("click", () => {
        void this.removeRule(current, rm);
      });
      row.append(rm);
    }
    return row;
  }

  /** Build the in-place effect editor for a writable rule: a select styled */
  private effectSelect(current: () => PolicyRule): HTMLSelectElement {
    const r = current();
    const sel = el("select", {
      className: `native-rule-effect eff-${r.effect}`,
    }) as HTMLSelectElement;
    for (const eff of ["allow", "evaluate", "ask", "deny"]) {
      const opt = el("option", { value: eff }, eff) as HTMLOptionElement;
      opt.value = eff;
      opt.selected = eff === r.effect;
      sel.append(opt);
    }
    sel.setAttribute("aria-label", `Effect for the ${r.capability} rule`);
    sel.setAttribute("data-tooltip", "Change this rule's effect");
    sel.addEventListener("change", () => {
      void this.updateEffect(current, sel);
    });
    return sel;
  }

  /** Sends the effect `sel` now shows for the row's rule. A refresh can land while the confirm or
   *  the write waits; the row then shows the rule it brought, and an edit it overtook is dropped. */
  private async updateEffect(current: () => PolicyRule, sel: HTMLSelectElement): Promise<void> {
    const r = current();
    const next = sel.value;
    if (next === r.effect) {
      return;
    }
    let confirmFlag = false;
    if ((EFFECT_RANK.get(next) ?? 0) < (EFFECT_RANK.get(r.effect) ?? 0)) {
      const ok = await confirm({
        title: `Change this "${r.capability}" rule from ${r.effect} to ${next}?`,
        body: "That WIDENS what the agent is allowed to do.",
        confirmLabel: "Widen rule",
      });
      // A refresh that replaced the rule, or removed the row, overtook this edit: the select may be gone, and a same
      // rule added back since is not the one the confirm named.
      if (!ok || current() !== r || !sel.isConnected) {
        sel.value = current().effect;
        return;
      }
      confirmFlag = true;
    }
    const res = await editNativeRule.dispatch({
      op: "update",
      scope: r.scope as "user" | "workspace",
      capability: r.capability,
      effect: r.effect,
      new_effect: next,
      match: r.match ?? [],
      exclude: r.exclude ?? [],
      confirm: confirmFlag,
    });
    if (res !== null && res.error === undefined) {
      void this.load();
    } else {
      sel.value = current().effect;
    }
  }

  private async addRule(): Promise<void> {
    const scope = (maybeEl<HTMLSelectElement>("native-rule-scope")?.value ?? "workspace") as
      "user" | "workspace";
    const capability = maybeEl<HTMLSelectElement>("native-rule-capability")?.value ?? "";
    const effect = maybeEl<HTMLSelectElement>("native-rule-effect")?.value ?? "ask";
    const match = splitGlobList(maybeEl<HTMLInputElement>("native-rule-match")?.value ?? "");
    const exclude = splitGlobList(maybeEl<HTMLInputElement>("native-rule-exclude")?.value ?? "");
    this.addRow?.setError(null);
    const res = await editNativeRule.dispatch({
      op: "add",
      scope,
      capability,
      effect,
      match,
      exclude,
    });
    if (res !== null && res.error === undefined) {
      const mi = maybeEl<HTMLInputElement>("native-rule-match");
      const xi = maybeEl<HTMLInputElement>("native-rule-exclude");
      if (xi !== null) {
        xi.value = "";
      }
      if (mi !== null) {
        mi.value = "";
        // Refocus for repeat entry (adding several rules in a row).
        mi.focus();
      }
      void this.load();
    } else if (res?.error !== undefined) {
      this.addRow?.setError(res.error);
    }
  }

  /** Removes the row's rule. A refresh landing while the confirm is open, one that moved the rule or removed the row,
   *  drops the removal: the rule the confirm named is no longer the one shown. */
  private async removeRule(current: () => PolicyRule, rm: HTMLElement): Promise<void> {
    const r = current();
    const scope = r.scope as "user" | "workspace";
    let confirmFlag = false;
    if (r.effect === "deny") {
      const ok = await confirm({
        title: `Remove this deny rule for "${r.capability}"?`,
        body: "That WIDENS what the agent is allowed to do.",
        confirmLabel: "Remove deny rule",
      });
      if (!ok || current() !== r || !rm.isConnected) {
        return;
      }
      confirmFlag = true;
    }
    const res = await editNativeRule.dispatch({
      op: "remove",
      scope,
      capability: r.capability,
      effect: r.effect,
      match: r.match ?? [],
      exclude: r.exclude ?? [],
      confirm: confirmFlag,
    });
    if (res !== null && res.error === undefined) {
      void this.load();
    }
  }

  private async runExplain(): Promise<void> {
    const capability = maybeEl<HTMLSelectElement>("native-explain-capability")?.value ?? "";
    const resource = (maybeEl<HTMLInputElement>("native-explain-resource")?.value ?? "").trim();
    const out = maybeEl("native-explain-result");
    if (out === null) {
      return;
    }
    out.textContent = "";
    // Shell decisions are always resource-scoped (there is no command-independent shell decision to
    // simulate).
    if (capability === "shell" && resource === "") {
      this.explainRow?.setError(
        "Enter a command to test the shell capability.",
        maybeEl<HTMLInputElement>("native-explain-resource") ?? undefined,
      );
      return;
    }
    this.explainRow?.setError(null);
    const res = await explainPolicy.dispatch({ capability, resource });
    if (res === null) {
      this.explainRow?.setError("Could not evaluate: kiro-cli did not answer.");
      return;
    }
    // The control is labelled "why?", so the matched RULE is the answer: a scope names only the
    // layer that decided, and the kiro layer holds dozens of globs the reader would then have to
    // find by eye.
    const effect =
      res.effect === "evaluate" ? "evaluate (Kiro's safety check decides)" : res.effect;
    const parts = [`Effect: ${effect}${res.is_explicit_ask ? " (explicit ask)" : ""}`];
    if (res.matched_rule !== undefined) {
      parts.push(`rule: ${ruleSummary(res.matched_rule)}`);
    }
    if (res.scope !== undefined && res.scope !== "") {
      parts.push(`scope: ${res.scope}`);
    }
    if (res.source !== undefined && res.source !== "") {
      parts.push(`source: ${shortSource(res.source)}`);
    }
    out.textContent = parts.join(" \u00b7 ");
  }

  private showStatus(text: string, isError: boolean): void {
    const s = maybeEl("native-policy-status");
    if (s === null) {
      return;
    }
    s.textContent = text;
    s.classList.toggle("hidden", text === "");
    s.classList.toggle("native-policy-status-error", isError);
  }
}

const nativePolicy = new NativePolicyController();

// Public delegate functions preserving the existing module API.
export function initPermissionsUI(initial: EffectiveSettings): void {
  controller.initPermissions(initial);
}

/** Paint the permissions controls from the settings as shown (persist.settingsAsShown). */
export function applyPermissionsPanel(shown: EffectiveSettings): void {
  controller.applyPermissions(shown);
}

/** Initialise the native Cedar policy view + editor: wires the add-rule / explain controls and
 *  the permissions_changed SSE refetch. Does NOT fetch GET /api/permissions — the initial load
 *  is lazy (loadNativePolicy). */
export function initNativePolicyUI(): void {
  nativePolicy.init();
}

/** Load the native policy view. Wired to the Permissions tab's first activation (settings-tabs
 *  loader map) instead of boot, so the bridge-backed /api/permissions endpoint isn't hit for an
 *  invisible panel. Safe to call repeatedly (in-flight loads are aborted). */
export function loadNativePolicy(): void {
  nativePolicy.refresh();
}
