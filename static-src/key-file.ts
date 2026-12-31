// The banner over a key file that is missing or that of another installation, and the way on with a new one.

import { newKeyFile } from "./actions/settings.js";
import { apiGetTyped } from "./api-client.js";
import { clearBannerCodes, GLOBAL_BANNER, showBanner } from "./banner-stack.js";
import { confirm } from "./confirm.js";
import * as toast from "./toast.js";
import { decodeKeyFile } from "./wire/decoders.gen.js";
import type { KeyFault, KeyFile } from "./wire/types.gen.js";

const CODE = "key_file";

type Fault = Exclude<KeyFault, "">;

const FAULTS: Readonly<
  Record<Fault, { what: string; way: (path: string) => string; begin: string }>
> = {
  key_file_missing: {
    what: "marotte's key file is missing",
    way: (path) => `Put it back at ${path}, or begin with a new one.`,
    begin: "Begin with a new key",
  },
  key_file_foreign: {
    what: "marotte's key file is that of another installation",
    way: (path) => `Put the right one back at ${path}, or go on with the one that is there.`,
    begin: "Go on with this key",
  },
};

/** What has to be entered again, by what it is called. */
function again(k: KeyFile): { label: string; value: string }[] {
  const rows: [string, number][] = [
    ["Sign-in to Kiro", k.kiro_sign_ins],
    ["Accounts at git sites", k.git_accounts],
    ["Sign-ins and secrets of MCP servers", k.tool_secrets],
    ["Browsers that get notifications", k.browsers],
  ];
  return rows.filter(([, n]) => n > 0).map(([label, n]) => ({ label, value: String(n) }));
}

async function begin(fault: Fault, after: () => void): Promise<void> {
  const k = await apiGetTyped("/api/key-file", decodeKeyFile);
  if (k === null) {
    toast.error("Could not read what is saved encrypted. Try again.");
    return;
  }
  const details = again(k);
  const yes = await confirm({
    title: `${FAULTS[fault].begin}?`,
    body:
      (details.length === 0
        ? "Nothing has to be entered again."
        : "Then these have to be entered again. What is saved of them now opens only with the key file from before.") +
      (k.browsers > 0 ? " marotte forgets the browsers at once." : "") +
      ` When you still have that file, put it back at ${k.path} instead.`,
    ...(details.length === 0 ? {} : { details }),
    confirmLabel: FAULTS[fault].begin,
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
  const fault = (Object.keys(FAULTS) as Fault[]).find((f) => reasons.includes(f));
  if (fault === undefined) {
    clearBannerCodes(GLOBAL_BANNER, [CODE]);
    return;
  }
  const k = await apiGetTyped("/api/key-file", decodeKeyFile);
  if (call !== latest) {
    return; // a newer look says it
  }
  const { what, way, begin: label } = FAULTS[fault];
  showBanner(
    GLOBAL_BANNER,
    CODE,
    `${what}, so no saved sign-in or secret can be used, and none can be saved. ${way(k?.path ?? "its place")}`,
    "error",
    false,
    { label, onClick: () => void begin(fault, after) },
  );
}
