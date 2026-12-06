// Toggles a workspace hook. The list is server-canonical (.kiro/hooks/*.json via KAS,
// internal/hub/hooks.go) and refetched after every mutation, so no optimistic state.

import { apiAction } from "./index.js";
import { stillOr } from "./still-applying.js";
import { seg } from "../path-segment.js";

const HOOKS_API = "/api/hooks";

interface SetEnabledArgs {
  id: string;
  /** The identity of the entry the page showed; the server refuses a toggle whose entry changed since. */
  entry: string;
  enabled: boolean;
}

/** Flip a hook's enabled flag, persisted to its .kiro/hooks/*.json file. Deduped per hook id. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
export const setHookEnabled = apiAction<SetEnabledArgs, void>({
  name: "hooks.set_enabled",
  effect: "write",
  dedupe: (args) => `hooks.set_enabled:${args.id}`,
  request: ({ id, entry, enabled }) => ({
    method: "POST",
    path: `${HOOKS_API}/${seg(id)}/enabled`,
    body: { enabled, entry },
  }),
  error: stillOr("updating the hook", "Could not update hook"),
});
