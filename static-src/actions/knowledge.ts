// Knowledge-base actions. The list is server-canonical (kiro-cli's global store) and refetched
// after every mutation, so no optimistic state.

import { apiAction, RETRY_STANDARD } from "./index.js";
import { retryUnlessStill, stillOr } from "./still-applying.js";
import { seg } from "../path-segment.js";
import { pressAgainReplays } from "./press-again.js";

const KNOWLEDGE_API = "/api/knowledge";

interface AddArgs {
  path: string;
  name?: string;
}

/** Start a background index of a directory. `error: false`: the add form writes the failure
 *  on its row's error line from the dispatch's typed outcome, and its next press resends an add
 *  that may have run (`pressAgainReplays`). */
export const addKnowledge = apiAction<AddArgs, { message?: string }>({
  name: "knowledge.add",
  effect: "write",
  ...pressAgainReplays<AddArgs>(),
  retryable: retryUnlessStill,
  retry: RETRY_STANDARD,
  request: ({ path, name }) => ({
    method: "POST",
    path: KNOWLEDGE_API,
    body: name !== undefined && name !== "" ? { path, name } : { path },
  }),
  error: false,
});

interface RemoveArgs {
  name: string;
}

// No auto-retry: a timed-out DELETE may have succeeded server-side; retrying
// would hit 404 and surface a misleading error.
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
export const removeKnowledge = apiAction<RemoveArgs, void>({
  name: "knowledge.remove",
  effect: "write",
  dedupe: (args) => `knowledge.remove:${args.name}`,
  request: ({ name }) => ({
    method: "DELETE",
    path: `${KNOWLEDGE_API}/${seg(name)}`,
  }),
  error: stillOr("removing the knowledge base", "Could not remove knowledge base"),
});

interface ReindexArgs {
  name: string;
}

// No auto-retry: the server issues an ASYNC kiro-cli `update`, so a timed-out POST may already be
// indexing. `update` matches on the source path, so the name resolves server-side: 404 when no
// settled base holds it, 409 while an entry of that name is still indexing.
export const reindexKnowledge = apiAction<ReindexArgs, { message?: string }>({
  name: "knowledge.reindex",
  effect: "write",
  dedupe: (args) => `knowledge.reindex:${args.name}`,
  request: ({ name }) => ({
    method: "POST",
    path: `${KNOWLEDGE_API}/${seg(name)}/reindex`,
  }),
  error: stillOr("starting the re-index", "Could not re-index knowledge base"),
});

interface CancelArgs {
  name: string;
}

// No auto-retry: a timed-out POST may already have stopped the index; a retry would 404.
export const cancelKnowledgeIndexing = apiAction<CancelArgs, { message?: string }>({
  name: "knowledge.cancel",
  effect: "write",
  dedupe: (args) => `knowledge.cancel:${args.name}`,
  request: ({ name }) => ({
    method: "POST",
    path: `${KNOWLEDGE_API}/${seg(name)}/cancel`,
  }),
  error: stillOr("stopping the index", "Couldn't stop indexing"),
});

// No auto-retry, for removeKnowledge's reason.
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
export const clearKnowledge = apiAction<void, void>({
  name: "knowledge.clear",
  effect: "write",
  request: () => ({ method: "DELETE", path: KNOWLEDGE_API }),
  error: stillOr("clearing the knowledge bases", "Couldn't clear knowledge bases"),
});
