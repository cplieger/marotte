// Settings → Integrations → SSH hosts: the /api/ssh writes. Every action renders its refusal inline, so none toasts.

import { ActionError, apiAction } from "./index.js";
import { seg } from "../path-segment.js";
import type { ApiErrorDecision, ApiErrorInfo } from "./index.js";

import {
  decodeSSHCheck,
  decodeSSHKey,
  decodeSSHRefusal,
  decodeSSHScan,
  decodeSSHView,
} from "../wire/decoders.gen.js";
import type {
  SSHCheck,
  SSHHostInput,
  SSHKey,
  SSHRefusal,
  SSHScan,
  SSHView,
} from "../wire/types.gen.js";

/** One refused field of a 400 answer. */
interface SSHFieldError {
  field: string;
  error: string;
}

/** What a failed /api/ssh dispatch carries beyond its message: a 400's fields, or a coded refusal. */
export interface SSHFailure {
  fields: SSHFieldError[];
  refusal: SSHRefusal | null;
}

function readFields(body: unknown): SSHFieldError[] {
  if (typeof body !== "object" || body === null || !("fields" in body)) {
    return [];
  }
  const raw: unknown = body.fields;
  if (!Array.isArray(raw)) {
    return [];
  }
  const out: SSHFieldError[] = [];
  for (const entry of raw) {
    if (typeof entry !== "object" || entry === null) {
      continue;
    }
    const e = entry as { field?: unknown; error?: unknown };
    if (typeof e.field === "string" && typeof e.error === "string") {
      out.push({ field: e.field, error: e.error });
    }
  }
  return out;
}

function readRefusal(body: unknown): SSHRefusal | null {
  try {
    return decodeSSHRefusal(body);
  } catch {
    return null;
  }
}

/** Keeps the failure's breakdown on the error's `cause`, read back by sshFailureOf; the dispatch still fails. */
function decodeFailure<T>(info: ApiErrorInfo): ApiErrorDecision<T> {
  const failure: SSHFailure = {
    fields: info.status === 400 ? readFields(info.body) : [],
    refusal: info.status === 400 ? null : readRefusal(info.body),
  };
  return {
    kind: "error",
    error: new ActionError(info.message, {
      status: info.status,
      ...(failure.refusal === null ? {} : { code: failure.refusal.code }),
      cause: failure,
    }),
  };
}

/** The breakdown of a failed dispatch's error; empty for a transport failure. */
export function sshFailureOf(err: { readonly cause?: unknown } | undefined): SSHFailure {
  const c = err?.cause;
  if (typeof c === "object" && c !== null && "fields" in c && "refusal" in c) {
    return c as SSHFailure;
  }
  return { fields: [], refusal: null };
}

function hostPath(alias: string, op?: string): string {
  const base = `/api/ssh/hosts/${seg(alias)}`;
  return op === undefined ? base : `${base}/${op}`;
}

interface CreateKeyArgs {
  name: string;
  /** Present means an import of this private key; absent generates one. */
  privateKey?: string;
}

/** Generate or import a key pair. Sensitive: an import's args hold the private key, so the action log keeps no args. */
export const createKey = apiAction<CreateKeyArgs, SSHKey>({
  name: "ssh.create_key",
  effect: "write",
  sensitive: true,
  request: ({ name, privateKey }) => ({
    method: "POST",
    path: "/api/ssh/keys",
    body: privateKey === undefined ? { name } : { name, private_key: privateKey },
  }),
  decode: (data) => decodeSSHKey(data),
  decodeError: decodeFailure,
  error: false,
});

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no result
export const deleteKey = apiAction<{ name: string }, void>({
  name: "ssh.delete_key",
  effect: "write",
  request: ({ name }) => ({
    method: "DELETE",
    path: `/api/ssh/keys/${seg(name)}`,
  }),
  decodeError: decodeFailure,
  error: false,
});

export const saveHost = apiAction<SSHHostInput, SSHView>({
  name: "ssh.save_host",
  effect: "write",
  request: (input) => ({ method: "POST", path: "/api/ssh/hosts", body: input }),
  decode: (data) => decodeSSHView(data),
  decodeError: decodeFailure,
  error: false,
});

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no result
export const removeHost = apiAction<{ alias: string }, void>({
  name: "ssh.remove_host",
  effect: "write",
  request: ({ alias }) => ({ method: "DELETE", path: hostPath(alias) }),
  decodeError: decodeFailure,
  error: false,
});

export const scanHost = apiAction<{ alias: string }, SSHScan>({
  name: "ssh.scan_host",
  effect: "read",
  request: ({ alias }) => ({ method: "POST", path: hostPath(alias, "scan"), body: {} }),
  decode: (data) => decodeSSHScan(data),
  decodeError: decodeFailure,
  error: false,
});

/** Pin the fingerprints the person confirmed; a 409 `state_moved` carries the fresh scan. */
export const trustHost = apiAction<{ alias: string; fingerprints: readonly string[] }, SSHScan>({
  name: "ssh.trust_host",
  effect: "write",
  request: ({ alias, fingerprints }) => ({
    method: "POST",
    path: hostPath(alias, "trust"),
    body: { fingerprints },
  }),
  decode: (data) => decodeSSHScan(data),
  decodeError: decodeFailure,
  error: false,
});

export const checkHost = apiAction<{ alias: string }, SSHCheck>({
  name: "ssh.check_host",
  effect: "read",
  request: ({ alias }) => ({ method: "POST", path: hostPath(alias, "check"), body: {} }),
  decode: (data) => decodeSSHCheck(data),
  decodeError: decodeFailure,
  error: false,
});
