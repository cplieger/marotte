// Remote environments: the account's persistent Kiro sandboxes (internal/agent/environments.go). Each refusal toasts
// kiro-cli's own sentence.

import { apiAction } from "./index.js";
import { seg } from "../path-segment.js";
import { decodeEnvironmentNetwork, decodeEnvironmentsView } from "../wire/decoders.gen.js";
import type {
  EnvironmentCreateRequest,
  EnvironmentNetwork,
  EnvironmentsView,
  EnvironmentUpdateRequest,
} from "../wire/types.gen.js";

const kiroSays = (_args: unknown, e: { message: string }): string => e.message;

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void as the args type for an action taking none, per notify.ts
export const loadEnvironments = apiAction<void, EnvironmentsView>({
  name: "environments.list",
  effect: "read",
  request: () => ({ method: "GET", path: "/api/environments" }),
  decode: (data) => decodeEnvironmentsView(data),
  error: false,
});

export const createEnvironment = apiAction<EnvironmentCreateRequest>({
  name: "environments.create",
  effect: "write",
  request: (body) => ({ method: "POST", path: "/api/environments", body }),
  error: kiroSays,
});

export const updateEnvironment = apiAction<{ id: string; changes: EnvironmentUpdateRequest }>({
  name: "environments.update",
  effect: "write",
  request: ({ id, changes }) => ({
    method: "PATCH",
    path: `/api/environments/${seg(id)}`,
    body: changes,
  }),
  error: kiroSays,
});

export const deleteEnvironment = apiAction<{ id: string }>({
  name: "environments.delete",
  effect: "write",
  request: ({ id }) => ({ method: "DELETE", path: `/api/environments/${seg(id)}` }),
  error: kiroSays,
});

export const resumeEnvironment = apiAction<{ id: string }>({
  name: "environments.resume",
  effect: "write",
  request: ({ id }) => ({ method: "POST", path: `/api/environments/${seg(id)}/resume`, body: {} }),
  error: kiroSays,
});

export const stopEnvironment = apiAction<{ id: string }>({
  name: "environments.stop",
  effect: "write",
  request: ({ id }) => ({ method: "POST", path: `/api/environments/${seg(id)}/stop`, body: {} }),
  error: kiroSays,
});

export const loadEnvironmentNetwork = apiAction<{ id: string }, EnvironmentNetwork>({
  name: "environments.network",
  effect: "read",
  request: ({ id }) => ({ method: "GET", path: `/api/environments/${seg(id)}/network` }),
  decode: (data) => decodeEnvironmentNetwork(data),
  error: false,
});

/** Mint a session and open the sandbox as a Shell panel target. A 409 is a sandbox kiro-cli is starting; the caller
 *  tries again once the list shows it running. */
export const openEnvironmentShell = apiAction<{ id: string }>({
  name: "environments.shell",
  effect: "write",
  request: ({ id }) => ({ method: "POST", path: `/api/environments/${seg(id)}/shell`, body: {} }),
  error: (_args, e) =>
    e.status === 409 ? "The sandbox is starting. Its shell opens once it is running." : e.message,
});
