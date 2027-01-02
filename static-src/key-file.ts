// The banner over a key file that is missing, that of another installation, one from before or of no use, and the way on
// with a new one.

import { newKeyFile } from "./actions/settings.js";
import { apiGetTyped } from "./api-client.js";
import { clearBannerCodes, GLOBAL_BANNER, showBanner } from "./banner-stack.js";
import { confirm } from "./confirm.js";
import { formatShortDate } from "./locale-time.js";
import * as toast from "./toast.js";
import { decodeKeyFile } from "./wire/decoders.gen.js";
import type { KeyFault, KeyFile } from "./wire/types.gen.js";

type Fault = Exclude<KeyFault, "">;

const COST = "so no saved sign-in or secret can be used, and none can be saved.";

/** What each fault says, and what the button over it does, null where no new key can be made. */
const FAULTS: Readonly<
  Record<Fault, { says: (path: string, k: KeyFile | null) => string; begin: string | null }>
> = {
  key_file_missing: {
    says: (path) =>
      `marotte's key file is missing, ${COST} Put it back at ${path}, or begin with a new one.`,
    begin: "Begin with a new key",
  },
  key_file_foreign: {
    says: (path) =>
      `marotte's key file is that of another installation, ${COST} Put the right one back at ${path}, or go on with the one that is there.`,
    begin: "Go on with this key",
  },
  key_file_older: {
    says: (path, k) =>
      `marotte's key file is one from before. The one it needs is of ${day(k)}, ${COST} Put that one back at ${path}, or go on with the one that is there.`,
    begin: "Go on with this key",
  },
  key_file_unusable: {
    says: (path, k) =>
      `marotte cannot use its key file ${path}, ${COST} ${k?.reason ?? "marotte's log says why"}.`,
    begin: null,
  },
};

/** Since when marotte has had the key that is missing. */
function day(k: KeyFile | null): string {
  return k === null ? "a later day" : formatShortDate(k.later_key_at, { year: true });
}

const CODES = Object.keys(FAULTS) as Fault[];

/** What has to be entered again, by what it is called. */
function again(k: KeyFile): { label: string; value: string }[] {
  const rows: [string, number][] = [
    ["Sign-in to Kiro", k.kiro_sign_ins],
    ["API key for Kiro", k.api_keys],
    ["Accounts at git sites", k.git_accounts],
    ["Sign-ins and secrets of MCP servers", k.tool_secrets],
    ["Browsers that get notifications", k.browsers],
  ];
  return rows.filter(([, n]) => n > 0).map(([label, n]) => ({ label, value: String(n) }));
}

async function begin(label: string, after: () => void): Promise<void> {
  const k = await apiGetTyped("/api/key-file", decodeKeyFile);
  if (k === null) {
    toast.error("Could not read what is saved encrypted. Try again.");
    return;
  }
  const older = k.fault === "key_file_older";
  const details = older ? [] : again(k);
  const yes = await confirm({
    title: `${label}?`,
    body:
      (older
        ? `Each sign-in and secret saved since ${day(k)} has to be entered again, and opens only with the key file of then. What is older opens.`
        : details.length === 0
          ? "Nothing has to be entered again."
          : "Then these have to be entered again. What is saved of them now opens only with the key file from before.") +
      (k.browsers > 0 && !older ? " marotte forgets the browsers at once." : "") +
      ` When you still have that file, put it back at ${k.path} instead.`,
    ...(details.length === 0 ? {} : { details }),
    confirmLabel: label,
    variant: "destructive",
  });
  if (yes && (await newKeyFile.dispatch()) !== null) {
    after();
  }
}

let latest = 0;

/** Show the fault among the reasons of /healthz, or take the banner away. `after` runs once a new key counts. */
export async function showKeyFile(reasons: readonly string[], after: () => void): Promise<void> {
  latest += 1;
  const call = latest;
  const fault = CODES.find((f) => reasons.includes(f));
  clearBannerCodes(
    GLOBAL_BANNER,
    CODES.filter((f) => f !== fault),
  );
  if (fault === undefined) {
    return;
  }
  const k = await apiGetTyped("/api/key-file", decodeKeyFile);
  if (call !== latest) {
    return; // a newer look says it
  }
  const { says, begin: label } = FAULTS[fault];
  showBanner(
    GLOBAL_BANNER,
    fault,
    says(k?.path ?? "its place", k),
    "error",
    false,
    label === null ? undefined : { label, onClick: () => void begin(label, after) },
  );
}
