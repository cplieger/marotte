// Settings actions. Callsites dispatch with { silent: true } and pair showSaving() with
// showSaved()/showError() from the result, so no action sets `success`/`error` for the indicator.
// Saves set no `retryable`: their args hold DOM refs that go stale, and a save is cheap to redo.

import { apiAction, retryNetwork, REPLAY, RETRY_STANDARD } from "./index.js";
import { serverSentence } from "./server-sentence.js";
import { decodeEffectiveSettings } from "../wire/decoders.gen.js";
import type { EffectiveSettings } from "../wire/types.gen.js";
import type { IdentityVerdict } from "../identity.js";
import { seg } from "../path-segment.js";
import {
  decodeSection,
  decodeSections,
  type Section,
  type SectionList,
  type Values,
} from "../settings-calls.js";
import { paintSettingLocks, writeSwitch } from "../governance.js";

/** PUT the whole global-instructions document, guarded by the GET's validator, answering the
 *  write's validator. The server refuses a stale `If-Match` (409) and a missing one (428); an EMPTY
 *  etag sends no header, since inventing one makes a working save a permanent 428. `""` back
 *  means the token could not be read; the caller keeps its own. */
export const saveSteering = apiAction<{ content: string; etag: string }, string>({
  name: "settings.save_steering",
  effect: "write",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  idempotencyKey: true,
  scope: "settings",
  request: ({ content, etag }) => ({
    method: "PUT",
    path: "/api/steering",
    body: { content },
    replay: REPLAY,
    ...(etag === "" ? {} : { headers: { "If-Match": etag } }),
  }),
  decode: (data) => {
    const etag = (data as { etag?: unknown } | null)?.etag;
    return typeof etag === "string" ? etag : "";
  },
  error: "Could not save steering",
});

/** internal/auth/auth_logout.go's answer with the saved sign-in kept, so nothing is signed out, and that of a sign-out
 *  not confirmed in time. */
const SIGN_OUT_NOT_SAVED = "sign_out_not_saved";
const SIGN_OUT_IN_DOUBT = "sign_out_in_doubt";
const SIGN_OUT_UNCONFIRMED =
  "marotte could not confirm the sign-out yet. Check the account menu again in a moment.";

export const logout = apiAction<
  { render: (v: IdentityVerdict) => void; prev: IdentityVerdict },
  unknown,
  IdentityVerdict
>({
  name: "settings.logout",
  effect: "write",
  retryable: retryNetwork,
  request: () => ({ method: "POST", path: "/api/logout", noEffect: [SIGN_OUT_NOT_SAVED] }),
  // INJECTED, not imported: settings.ts imports this action, so importing renderIdentity is a cycle.
  optimistic: ({ render, prev }) => {
    render({ state: "signed_out" });
    return prev;
  },
  // The whole VERDICT, so all three arms are restorable (the address cannot tell `signed_out` from
  // `unavailable`).
  rollback: ({ render }, op) => {
    if (op === undefined) {
      return;
    }
    render(op);
  },
  // A running engine keeps a token it was answered until its lease ends (at most 240 s), so the sign-out queues a
  // restart that runs once nothing is running.
  success:
    "Signed out. The agent engine restarts to drop this account once nothing is running; a reply already running can use it for up to four minutes, and Restart now in Settings stops it at once.",
  error: (_args, err) =>
    err.code === SIGN_OUT_IN_DOUBT
      ? SIGN_OUT_UNCONFIRMED
      : serverSentence(err, "Could not sign out"),
});

/** Remove the saved API key; what was signed in before it signs in again. */
export const removeAPIKey = apiAction<undefined>({
  name: "settings.remove_api_key",
  effect: "write",
  retryable: retryNetwork,
  request: () => ({ method: "DELETE", path: "/api/login/key" }),
  success:
    "The API key is removed. The agent engine restarts without it once nothing is running; Restart now in Settings does it at once.",
  error: (_args, err) => serverSentence(err, "Could not remove the API key"),
});

/** kiro-cli's saved default model, the one a new chat opens on; unset is Kiro's own default. */
export const DEFAULT_MODEL_KEY = "chat.defaultModel";

/** Write kiro-cli's chat.defaultModel, the model a new chat opens on; "" deletes it, so Kiro's own default applies.
 *  The server's sentence says why it refused: a model the account is not offered (400) or a workspace pin (409). */
export const setDefaultModel = apiAction<{ model: string }>({
  name: "settings.set_default_model",
  effect: "write",
  scope: "settings",
  request: ({ model }) => ({
    method: "PUT",
    path: "/api/kiro-settings",
    body: { key: DEFAULT_MODEL_KEY, value: model },
  }),
  error: (_args, err) => serverSentence(err, "Could not save the default model"),
});

/** Restart the agent engine now. 202 admits it; 409 means one is already running, and the server sentence says so. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
export const restartEngine = apiAction<void, true>({
  name: "settings.restart_engine",
  effect: "write",
  request: () => ({ method: "POST", path: "/api/engine/restart" }),
  // The 202 has no body; the engine_status event carries what follows.
  decode: () => true,
  error: (_args, err) => serverSentence(err, "Could not restart the agent engine"),
  success: false,
});

/** A person's word that the key file from before is lost (key-file.ts). */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
export const newKeyFile = apiAction<void, true>({
  name: "settings.new_key",
  effect: "write",
  request: () => ({ method: "POST", path: "/api/key-file/new" }),
  decode: () => true,
  error: (_args, err) => serverSentence(err, "Could not begin with a new key"),
  success: false,
});

/** A person's word that marotte begins with nothing in the place of the data that is gone. marotte starts again after it. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
export const startFresh = apiAction<void, true>({
  name: "store.start_fresh",
  effect: "write",
  request: () => ({ method: "POST", path: "/api/store/start-fresh" }),
  decode: () => true,
  error: (_args, err) => serverSentence(err, "Could not begin with nothing"),
  success: "marotte starts again with nothing. That takes a few seconds.",
});

/** Which settings a yes is about, read after every save sent before it. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
export const readSettingSections = apiAction<void, SectionList>({
  name: "settings.sections",
  effect: "read",
  scope: "settings",
  request: () => ({ method: "GET", path: "/api/settings/sections" }),
  decode: decodeSections,
  // The line that asks says it (settings-confirm.ts).
  error: false,
});

/** The values of one section, read after every save sent before it. */
export const readSettingSection = apiAction<{ section: string }, Section>({
  name: "settings.section",
  effect: "read",
  scope: "settings",
  request: ({ section }) => ({ method: "GET", path: `/api/settings/${seg(section)}` }),
  decode: decodeSection,
  // Whoever reads it says what that means.
  error: false,
});

/** Save a whole section; the code stale_version says that it is another one than at `tag`. */
export const saveSettingSection = apiAction<{ section: string; value: Values; tag: string }, true>({
  name: "settings.save_section",
  effect: "write",
  scope: "settings",
  request: ({ section, value, tag }) => ({
    method: "PUT",
    path: `/api/settings/${seg(section)}`,
    headers: { "If-Match": `"${tag}"` },
    body: { value },
  }),
  decode: () => true,
  // settings-save-one.ts says it.
  error: false,
  success: false,
});

/** Say that the settings are right as they were at `tag`; the code stale_version says that they are others now. */
export const confirmSettings = apiAction<{ tag: string }, true>({
  name: "settings.confirm",
  effect: "write",
  scope: "settings",
  request: ({ tag }) => ({
    method: "POST",
    path: "/api/settings/confirm",
    headers: { "If-Match": `"${tag}"` },
  }),
  // The 204 has no body; settings_updated carries what follows.
  decode: () => true,
  // Values that changed meanwhile are no failure (settings-confirm.ts).
  error: false,
  success: false,
});

/** Write the engine heap limit on its own, so the server's refusal, which names the bounds this container allows,
 *  reaches the reader; answers the settings the write committed. */
export const setEngineHeap = apiAction<{ mib: number }, EffectiveSettings>({
  name: "settings.set_engine_heap",
  effect: "write",
  scope: "settings",
  request: ({ mib }) => ({
    method: "PATCH",
    path: "/api/settings",
    body: { engine_heap_mib: mib },
  }),
  decode: (data) => decodeEffectiveSettings(data),
  error: (_args, err) => serverSentence(err, "Could not save the memory limit"),
  success: false,
});

/** Write the agent command memory limit on its own, so the server's refusal, which names the bounds, reaches the
 *  reader; answers the settings the write committed. */
export const setAgentCommandMemory = apiAction<{ mib: number }, EffectiveSettings>({
  name: "settings.set_agent_command_memory",
  effect: "write",
  scope: "settings",
  request: ({ mib }) => ({
    method: "PATCH",
    path: "/api/settings",
    body: { agent_command_memory_mib: mib },
  }),
  decode: (data) => decodeEffectiveSettings(data),
  error: (_args, err) => serverSentence(err, "Could not save the memory limit"),
  success: false,
});

/** Write the additional-directory list on its own; answers the settings the write committed, or the server's refusal naming the entry and the reason. */
export const setAdditionalDirectories = apiAction<{ dirs: readonly string[] }, EffectiveSettings>({
  name: "settings.set_additional_directories",
  effect: "write",
  scope: "settings",
  request: ({ dirs }) => ({
    method: "PATCH",
    path: "/api/settings",
    body: { additional_directories: dirs },
  }),
  decode: (data) => decodeEffectiveSettings(data),
  error: false,
  success: false,
});

interface KiroSettingArgs {
  key: string;
  value: string;
  input: HTMLInputElement;
}

interface KiroSettingOp {
  prevChecked: boolean;
}

export const setKiroSetting = apiAction<KiroSettingArgs, unknown, KiroSettingOp>({
  name: "settings.set_kiro_setting",
  effect: "write",
  scope: "settings",
  request: ({ key, value }) => ({
    method: "PUT",
    path: "/api/kiro-settings",
    body: { key, value },
  }),
  // Checkbox-only. A number-valued setting needs a focus-time snapshot for rollback: `input.value`
  // is already the refused value when a change event fires.
  optimistic: ({ input }) => {
    return { prevChecked: !input.checked }; // user just toggled, so prev is opposite
  },
  rollback: ({ input }, op) => {
    if (op === undefined) {
      return;
    }
    writeSwitch(input, op.prevChecked);
    paintSettingLocks();
  },
  error: "Could not save setting",
});

// The generated decoder gives EffectiveSettings' required fields runtime force; a decode failure
// (including an empty-body 2xx) resolves null and each caller leaves its UI as it was. No `dedupe`:
// persist.ts decides when a read in flight is shared, and a refresh must not join one sent before its change.
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
export const loadSettings = apiAction<void, EffectiveSettings>({
  name: "settings.load",
  effect: "read",
  retryable: retryNetwork,
  request: () => ({ method: "GET", path: "/api/settings" }),
  decode: (data) => decodeEffectiveSettings(data),
  error: false,
  success: false,
});

/** Write some settings; answers the settings the write committed. The caller repaints what the
 *  write moved (persist.patchSettings). onStart runs when the write leaves the "settings" queue,
 *  just before its request is sent. */
export const patchAppSettings = apiAction<
  { body: Record<string, unknown>; onStart?: () => void },
  EffectiveSettings
>({
  name: "settings.patch",
  effect: "write",
  scope: "settings",
  // The library's one hook that runs after the scope's wait and before the request.
  optimistic: ({ onStart }) => {
    onStart?.();
    return undefined;
  },
  request: ({ body }) => ({
    method: "PATCH",
    path: "/api/settings",
    body,
  }),
  decode: (data) => decodeEffectiveSettings(data),
  error: "Could not save setting",
});
