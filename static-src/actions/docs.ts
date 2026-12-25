// Actions for the Kiro configuration browser (/docs).

import { apiAction, retryNetwork, REPLAY, RETRY_STANDARD } from "./index.js";
import { asObject, reqStr } from "../wire/validators.gen.js";
import { serverSentence } from "./server-sentence.js";
import { pressAgainReplays } from "./press-again.js";

/** Delete what one `.kiro` row stands for, which the server decides. `path` is the row's `doc.path`
 *  verbatim. */
export const deleteDoc = apiAction<{ path: string; name: string }>({
  name: "docs.delete",
  effect: "write",
  scope: (args) => "doc:" + args.path,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  idempotencyKey: true,
  request: (args) => ({
    method: "POST",
    path: "/api/workspace/kiro-docs/delete",
    body: { path: args.path },
    replay: REPLAY,
  }),
  success: (args) => `Deleted ${args.name}`,
  error: (args, err) => serverSentence(err, `Could not delete ${args.name}`),
});

export interface NewDocRequest {
  category: "steering" | "skill" | "prompt" | "agent" | "hook";
  name: string;
  inclusion?: "always" | "manual";
  description?: string;
  trigger?: string;
  matcher?: string;
  action?: "command" | "agent";
  content?: string;
  timeout?: number;
  async?: boolean;
}

const NP = "$.created";

/** `error: false`: the form shows the server's refusal in place, and the person's next press resends
 *  a create that may have run (`pressAgainReplays`). */
export const createDoc = apiAction<NewDocRequest, { path: string }>({
  name: "docs.create",
  effect: "write",
  ...pressAgainReplays<NewDocRequest>(),
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: (body) => ({ method: "POST", path: "/api/workspace/kiro-docs/new", body }),
  decode: (data) => ({ path: reqStr(asObject(data, NP), "path", NP) }),
  error: false,
});
