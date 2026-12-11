// Settings → Integrations → Remote environments: the account's persistent Kiro sandboxes
// (internal/agent/environments.go). A verb's effect arrives as the next environments_changed push.

import { apiAction } from "./index.js";
import type { ActionErrorLike } from "./index.js";
import { saidOr } from "./server-sentence.js";
import { seg } from "../path-segment.js";
import { decodeEnvironmentNetwork, decodeEnvironmentsView } from "../wire/decoders.gen.js";
import type {
  EnvironmentCreateRequest,
  EnvironmentNetwork,
  EnvironmentsView,
  EnvironmentUpdateRequest,
} from "../wire/types.gen.js";

const serverSays = (_args: unknown, e: ActionErrorLike): string =>
  saidOr(e, "Could not change the environment");

/** KAS refused the call (internal/agent/environments.go writeEnvironmentErr), so this copy changed nothing. */
const KAS_REFUSED = ["environments_unavailable", "ssh_unavailable"];
const NOTHING_RAN = { noEffect: KAS_REFUSED, preLookup: KAS_REFUSED };
/** The shell's 502 when the Session Manager plugin is missing, answered before any call (shell_remote.go). */
const SHELL_REFUSED = [...KAS_REFUSED, "plugin_missing"];

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void as the args type for an action taking none, per notify.ts
export const loadEnvironments = apiAction<void, EnvironmentsView>({
  name: "environments.list",
  effect: "read",
  request: () => ({ method: "GET", path: "/api/environments" }),
  decode: (data) => decodeEnvironmentsView(data),
  error: false,
});

/** The form shows the refusal on its own error line, so none toasts. */
export const createEnvironment = apiAction<EnvironmentCreateRequest>({
  name: "environments.create",
  effect: "write",
  request: (body) => ({ method: "POST", path: "/api/environments", body, ...NOTHING_RAN }),
  error: false,
});

/** The rename form shows the refusal on its own error line, so none toasts. */
export const updateEnvironment = apiAction<{ id: string; changes: EnvironmentUpdateRequest }>({
  name: "environments.update",
  effect: "write",
  request: ({ id, changes }) => ({
    method: "PATCH",
    path: `/api/environments/${seg(id)}`,
    body: changes,
    ...NOTHING_RAN,
  }),
  error: false,
});

export const deleteEnvironment = apiAction<{ id: string }>({
  name: "environments.delete",
  effect: "write",
  request: ({ id }) => ({
    method: "DELETE",
    path: `/api/environments/${seg(id)}`,
    ...NOTHING_RAN,
  }),
  error: serverSays,
});

export const resumeEnvironment = apiAction<{ id: string }>({
  name: "environments.resume",
  effect: "write",
  request: ({ id }) => ({
    method: "POST",
    path: `/api/environments/${seg(id)}/resume`,
    ...NOTHING_RAN,
  }),
  error: serverSays,
});

export const stopEnvironment = apiAction<{ id: string }>({
  name: "environments.stop",
  effect: "write",
  request: ({ id }) => ({
    method: "POST",
    path: `/api/environments/${seg(id)}/stop`,
    ...NOTHING_RAN,
  }),
  error: serverSays,
});

export const loadEnvironmentNetwork = apiAction<{ id: string }, EnvironmentNetwork>({
  name: "environments.network",
  effect: "read",
  request: ({ id }) => ({ method: "GET", path: `/api/environments/${seg(id)}/network` }),
  decode: (data) => decodeEnvironmentNetwork(data),
  error: false,
});

/** Open the sandbox's shell, minting its session or attaching to the live one (204). A refusal is the house
 *  `{error, code}`; `environment_not_ready` on a first try means kiro-cli is starting the sandbox. */
export const openEnvironmentShell = apiAction<{ id: string; retry: boolean }>({
  name: "environments.shell",
  effect: "write",
  request: ({ id }) => ({
    method: "POST",
    path: `/api/environments/${seg(id)}/shell`,
    noEffect: SHELL_REFUSED,
    preLookup: SHELL_REFUSED,
  }),
  error: ({ retry }, e) =>
    e.code === "environment_not_ready" && !retry
      ? "The sandbox is starting. Its shell opens once it is running."
      : saidOr(e, "Could not open the shell"),
});
