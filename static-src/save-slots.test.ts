// Structural guard for the per-setting save-status slots (static/index.html).

import { describe, it, expect } from "vitest";
import indexHtml from "../static/index.html?raw";
import settingsSrc from "./settings.ts?raw";
import settingsActionsSrc from "./actions/settings.ts?raw";
import { settingsPayload } from "./__test-helpers__/settings.js";

/** Every field of the settings payload the client reads. */
const SETTINGS_FIELDS = new Set(Object.keys(settingsPayload()));

/** Every setting that owns a slot, with the key its own write carries. */
const EXPECTED_KEYS = [
  // Notifications (settings-notifications.ts)
  "notifications_enabled",
  "notify_agent_finished",
  "notify_bot_rule",
  "notify_bot_setup",
  "notify_pr_status",
  "notify_run_outcome",
  "notify_sign_in",
  "vapid_subject",
  // Chat and run retention — one value, two controls, so one slot on the section title
  "chat_retention_days",
  // Its step-log prune switch (settings.ts panelSwitches)
  "prune_step_logs",
  // Backup of the chats (settings.ts panelSwitches)
  "nightly_backup",
  // History in the sidebar (settings.ts initHistoryWindowControl)
  "history_window_hours",
  // Chat (settings.ts initDefaultModelControl): kiro-cli's default model
  "chat.defaultModel",
  // Composer (settings.ts initInterruptModeControl)
  "interrupt_mode",
  // Links (settings.ts panelSwitches)
  "guard_payload_links",
  "mcp_wait_for_ready",
  // Automatic compaction (settings.ts initAutoCompactionControls): switch and threshold
  "auto_compaction_enabled",
  "auto_compact_pct",
  // Agent capabilities (settings.ts agentCapabilities)
  "knowledge_enabled",
  "knowledge_index_type",
  "knowledge_include_patterns",
  "knowledge_exclude_patterns",
  "knowledge_max_files",
  "knowledge_chunking",
  "model_fallback_enabled",
  "rate_limit_retry_enabled",
  "spec_planning",
  "spec_planning_ask_first",
  "steering_reminders_enabled",
  "code_analysis_enabled",
  "code_intelligence_enabled",
  "code_review_enabled",
  "code_review_launch",
  "background_jobs",
  "background_jobs_auto_move",
  "default_v2",
  "workflows_enabled",
  "workflow_launch",
  "workflow_creator_effort",
  "chat_messaging_enabled",
  "chat_message_delivery_limit",
  "chat_awareness_enabled",
  "chat_local_sessions_enabled",
  "work_validation",
  "auto_routing",
  "auto_delegation",
  "cloudformation_safety_check",
  "output_style",
  "terminal_command_timeout_ms",
  "time_zone",
  "backup_hour",
  "backups_nightly",
  "backups_by_hand",
  // Data sharing: marotte's content-collection switch and kiro-cli's telemetry
  "content_collection_enabled",
  "telemetry.enabled",
  // Experimental features: two kiro-cli keys plus marotte's own debug_logs and high_throughput_optimizations
  "hooks.showStatus",
  "chat.disableInheritingDefaultResources",
  "debug_logs",
  "high_throughput_optimizations",
  // Agent engine (settings.ts): the engine and agent command memory limits
  "engine_heap_mib",
  "agent_command_memory_mib",
  // Agent engine (workspace-trust.ts)
  "workspace_trust",
  // Permissions, the text boxes of server-options.ts first, and the tool catalog beside the tools
  "browse_roots",
  "bridge_env",
  "acp_args",
  "tool_catalog_url",
  "supervised_default",
  "bot_auto_approve",
  "bots_by_agents_enabled",
  "agent_ignore_files",
  "additional_directories",
  // Custom instructions
  "steering",
  "compaction_instructions",
] as const;

/** Written by `patchSettings` but deliberately slotless: set from outside Settings,
 *  where the control the user moved is the confirmation. */
const NO_SLOT_KEYS = ["theme"] as const;

function slots(): HTMLElement[] {
  const host = document.createElement("div");
  host.innerHTML = indexHtml;
  return [...host.querySelectorAll<HTMLElement>("[data-save-status]")];
}

describe("per-setting save slots (static/index.html)", () => {
  it("declares exactly the reviewed set of keys, each once", () => {
    const found = slots().flatMap((s) => (s.dataset["saveStatus"] ?? "").split(/\s+/));
    expect([...found].sort()).toEqual([...EXPECTED_KEYS].sort());
  });

  it("gives every slot the class, the live region and a title row", () => {
    for (const slot of slots()) {
      const key = slot.dataset["saveStatus"];
      expect(slot.classList.contains("settings-save-status"), `${key}: class`).toBe(true);
      // Idle until a write starts: out of the layout, or every settings panel opens with a row of empty boxes
      // reserving space for a state nothing is in, yet never display:none, so the live region is mounted.
      expect(slot.classList.contains("sr-only"), `${key}: starts idle`).toBe(true);
      expect(slot.classList.contains("hidden"), `${key}: never display:none`).toBe(false);
      expect(slot.getAttribute("aria-live"), `${key}: aria-live`).toBe("polite");
      expect(slot.closest(".section-title-status-row"), `${key}: title row`).not.toBeNull();
    }
  });

  it("puts each slot after the label it belongs to, inside that row", () => {
    for (const slot of slots()) {
      const row = slot.closest(".section-title-status-row");
      const label = row?.firstElementChild;
      expect(label, `${slot.dataset["saveStatus"] ?? ""}: row has a label first`).not.toBe(slot);
      expect(
        label?.matches("h2.section-title, label.section-title, .section-option-label"),
        `${slot.dataset["saveStatus"] ?? ""}: row leads with a setting title`,
      ).toBe(true);
    }
  });

  it("names a settings field for every marotte-owned key", () => {
    const dotted = (k: string): boolean => k.includes(".");
    for (const key of EXPECTED_KEYS) {
      if (dotted(key) || key === "steering") {
        continue; // a kiro-cli key, or the steering textarea's own token
      }
      expect(SETTINGS_FIELDS.has(key), `${key} must be an EffectiveSettings field`).toBe(true);
    }
  });

  it("names a kiro-cli setting the client writes for every dotted key", () => {
    for (const key of EXPECTED_KEYS) {
      if (!key.includes(".")) {
        continue;
      }
      // An experimentalFlags row in settings.ts, or the Default model row's key constant, which the
      // action that writes it (actions/settings.ts) declares.
      const named =
        settingsSrc.includes(`key: "${key}"`) || settingsActionsSrc.includes(`_KEY = "${key}"`);
      expect(named, `${key} must be a kiro-cli setting the client writes`).toBe(true);
    }
  });

  it("keeps the slotless keys slotless", () => {
    const found = new Set(slots().flatMap((s) => (s.dataset["saveStatus"] ?? "").split(/\s+/)));
    for (const key of NO_SLOT_KEYS) {
      expect(found.has(key), `${key} is written from outside Settings`).toBe(false);
      expect(SETTINGS_FIELDS.has(key), `${key} must still be a settings field`).toBe(true);
    }
  });
});
