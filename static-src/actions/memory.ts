// Memory actions (Docs → Memories). kiro-cli's store is refetched after every mutation, so no
// optimistic state. Addressed by id: a title can repeat across scopes.

import { ActionError, API_TIMEOUT_MS, apiAction, defineAction } from "./index.js";
import { apiPostRawOrError } from "../api-client.js";
import { readDownload } from "./download.js";
import { failureText } from "./server-sentence.js";
import { stillOr } from "./still-applying.js";
import { seg } from "../path-segment.js";

const MEMORY_API = "/api/memory";

/** The fields an edit may change; an absent one is left as it is. */
export interface MemoryEdit {
  title?: string;
  summary?: string;
  content?: string;
}

interface UpdateArgs {
  id: string;
  edit: MemoryEdit;
}

// No auto-retry on either: a timed-out write may have landed.
export const updateMemory = apiAction<UpdateArgs>({
  name: "memory.update",
  effect: "write",
  dedupe: (args) => `memory.update:${args.id}`,
  request: ({ id, edit }) => ({
    method: "PATCH",
    path: `${MEMORY_API}/${seg(id)}`,
    body: edit,
  }),
  error: stillOr("saving the memory", "Couldn't save the memory"),
});

interface DeleteArgs {
  id: string;
}

export const deleteMemory = apiAction<DeleteArgs>({
  name: "memory.delete",
  effect: "write",
  dedupe: (args) => `memory.delete:${args.id}`,
  request: ({ id }) => ({
    method: "DELETE",
    path: `${MEMORY_API}/${seg(id)}`,
  }),
  error: stillOr("deleting the memory", "Couldn't delete the memory"),
});

interface SyncArgs {
  on: boolean;
}

/** Writes the account's cloudMemory choice; the section refetches on memory_sync_changed. */
export const setMemorySync = apiAction<SyncArgs>({
  name: "memory.sync",
  effect: "write",
  dedupe: () => "memory.sync",
  request: (body) => ({ method: "PUT", path: `${MEMORY_API}/sync`, body }),
  error: stillOr("changing memory sync", "Couldn't change memory sync"),
});

// Past the server's bound on one memory call (memoryCallTimeout, 45 s, extended up to the bridge's 120 s
// stallExtendCeiling), so a slow cloud pull before the plan ends in the server's answer, not a browser abort that
// cancels the call. A preview is a read and never answers still_applying the way an import does.
const PREVIEW_TIMEOUT_MS = 170_000;

/** Posts the same raw body to kiro-cli's preview, which plans the import without adding anything; resolves to
 *  the server's plan, unread. */
export const previewMemoryImport = defineAction<{ content: string }, unknown>({
  name: "memory.import_preview",
  effect: "read",
  run: async ({ content }, signal) => {
    const r = await apiPostRawOrError(
      `${MEMORY_API}/import-preview`,
      content,
      "text/plain; charset=utf-8",
      signal,
      PREVIEW_TIMEOUT_MS,
    );
    if (r.ok) {
      return r.data;
    }
    if (r.status !== 0) {
      throw new ActionError(r.error, {
        status: r.status,
        ...(r.code !== undefined && { code: r.code }),
      });
    }
    if (r.code === "cancelled") {
      throw new ActionError("Request cancelled", { code: "cancelled" });
    }
    if (r.code === "timeout") {
      throw new ActionError("Request timed out", { status: 0, code: "timeout" });
    }
    throw new ActionError(r.error, { status: 0, code: "network" });
  },
  error: (_args, err) => failureText(err, "Couldn't preview the import"),
});

/** Posts another assistant's JSONL answer as the raw body; resolves to the server's import report, unread. */
export const importMemories = apiAction<{ content: string }>({
  name: "memory.import",
  effect: "write",
  dedupe: () => "memory.import",
  request: ({ content }) => ({
    method: "POST",
    path: `${MEMORY_API}/import`,
    rawBody: content,
    headers: { "Content-Type": "text/plain; charset=utf-8" },
  }),
  error: stillOr("importing memories", "Couldn't import the memories"),
});

function localDate(d: Date): string {
  const pad = (n: number): string => String(n).padStart(2, "0");
  return `${String(d.getFullYear())}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

/** Downloads kiro-cli's JSON Lines memory export (`GET /api/memory/export`) through a blob, so a failure is a toast. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
export const downloadMemoryExport = defineAction<Record<string, never>, void>({
  name: "memory.export",
  effect: "read",
  dedupe: () => "memory.export",
  run: async (_args, signal) => {
    const blob = await readDownload(
      { method: "GET", path: `${MEMORY_API}/export` },
      signal,
      API_TIMEOUT_MS,
    );
    if (signal.aborted) {
      return;
    }
    const url = URL.createObjectURL(blob);
    try {
      const a = document.createElement("a");
      a.href = url;
      a.download = `kiro-memories-${localDate(new Date())}.jsonl`;
      document.body.appendChild(a);
      a.click();
      a.remove();
    } finally {
      URL.revokeObjectURL(url);
    }
  },
  error: (_args, err) => `Couldn't export the memories: ${err.message}`,
});
