// A setting in words, by the label it has in the Settings page.

import { queryAll } from "./dom.js";
import { dayCount } from "./retention.js";
import { profileLabel } from "./security-profiles.js";

/** The settings whose label is not beside their save mark. */
const LABELS: Readonly<Record<string, string>> = {
  chat_retention_days: "Days kept",
  security_profile: "Security profile for new chats",
  theme: "Theme",
  last_merge_method: "Last way of merging",
};

function rowOf(key: string): Element | undefined {
  return queryAll(`[data-save-status="${CSS.escape(key)}"]`)
    .map((mark) => mark.closest(".section-title-status-row"))
    .find((row) => row !== null);
}

/** What the page calls `key`, a path inside it left out. */
export function settingLabel(path: string): string {
  const key = path.replace(/[.[].*$/, "");
  if (Object.hasOwn(LABELS, key)) {
    return LABELS[key] ?? key;
  }
  const label = rowOf(key)?.querySelector(".section-option-label, .section-title")?.textContent;
  return label?.trim() ?? key.replaceAll("_", " ");
}

/** The value of `key` as a person reads it. */
export function settingText(key: string, value: unknown): string {
  if (typeof value === "boolean") {
    return value ? "on" : "off";
  }
  if (key === "chat_retention_days" && typeof value === "number") {
    return value < 0 ? "forever" : dayCount(value);
  }
  if (key === "agent_command_memory_mib" && value === -1) {
    return "the default";
  }
  if (value === null || value === "" || value === undefined) {
    return "the default";
  }
  if (Array.isArray(value)) {
    return value.length === 0 ? "none" : value.map(String).join(", ");
  }
  if (typeof value === "object") {
    return Object.entries(value)
      .map(([k, v]) => `${k} ${String(v)}`)
      .join(", ");
  }
  const text = typeof value === "string" ? value : JSON.stringify(value);
  if (key === "security_profile") {
    return profileLabel(text);
  }
  const choice = rowOf(key)?.parentElement?.querySelector(
    `select option[value="${CSS.escape(text)}"]`,
  );
  return choice?.textContent.trim() ?? text;
}
