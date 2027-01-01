# Extra kiro-cli launch flags

This page is for anyone who needs a `kiro-cli acp` flag that marotte does not pass yet, without waiting for a release. Enter the flags under **Flags for kiro-cli** on the **Permissions** tab in **Settings**, separated by spaces, such as `-v`. marotte adds them to the agent engine's launch command when the engine next restarts.

Only the values are added. Nothing is read as a shell command.

marotte runs one agent engine for everything, so the flags reach every session on it: chats, the sessions that host workflow runs, and the short sessions marotte opens for its own reads, such as the permissions page. When kiro-cli does not start with your flags, marotte logs it, starts the engine without them and says so under the field. Each later restart of the engine tries them again.

These flags are refused when you enter them, because each one breaks the engine or does nothing:

| Flag | Why it is refused |
| --- | --- |
| `--agent-engine` | marotte speaks only the v3 protocol, and kiro-cli's other engines exit at startup |
| `--auth-method`, `--authMethod` | marotte owns the Kiro sign-in and sets the sign-in method itself |
| `--agent` | kiro-cli rejects it and exits at startup, so no chat could open. Pick the role per chat with the mode pill |
| `--trust-all-tools`, `-a`, `--trust-tools` | kiro-cli rejects them and exits at startup, so no chat could open. Tool approval is the policy you edit on the **Permissions** tab in **Settings** |
| `--model`, `--effort` | kiro-cli rejects both and exits at startup, so no chat could open. Pick them per chat in the composer |
| `--workspace-trust` | marotte sets it from **Workspace trust** under **Agent engine** in **Settings**, and kiro-cli exits at startup when it is given twice |
| `--login`, `--help`, `-h` | kiro-cli runs its own sign-in or prints its help, then exits instead of starting, so no chat could open. Sign in to Kiro on the page |

Anything else you set is a starting value the page can still change. The log names how many flags there are, never their text, so a mistyped value cannot leak into it.
