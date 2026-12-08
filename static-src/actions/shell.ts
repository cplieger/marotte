import { apiAction } from "./index.js";

/** Kill the target's PTY and install a fresh one: terminal.Handler is single-use, so an exited child or a wedged
 *  foreground process leaves a session that never starts again. A sandbox target mints a new session (204); Local
 *  answers `{ok}`. No success toast (the new prompt is the feedback); the caller confirms first. */
export const restartShell = apiAction<{ readonly target: string }, { ok?: boolean } | undefined>({
  name: "shell.restart",
  effect: "write",
  request: ({ target }) => ({
    method: "POST",
    path:
      target === "local"
        ? "/api/shell/restart"
        : `/api/shell/restart?target=${encodeURIComponent(target)}`,
  }),
  success: false,
  error: "Shell restart failed",
});
