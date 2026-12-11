// No auto-retry: a timed-out install keeps running on the server, and
// powers_changed repaints the list when it lands.

import { apiAction } from "./index.js";
import type { ActionErrorLike } from "./index.js";
import { failureText } from "./server-sentence.js";
import { seg } from "../path-segment.js";

interface PowerArgs {
  name: string;
}

function failure(verb: string, name: string, err: ActionErrorLike): string {
  // internal/agent/powers.go's 502 after the change was made.
  if (err.code === "render_failed") {
    return `${name} was ${verb === "install" ? "installed" : "removed"}, but its MCP servers could not be configured`;
  }
  if (err.code === "timeout") {
    return `Still ${verb === "install" ? "installing" : "removing"} ${name}; the list updates when it finishes`;
  }
  return failureText(err, `Couldn't ${verb} ${name}`);
}

export const installPower = apiAction<PowerArgs>({
  name: "powers.install",
  effect: "write",
  dedupe: (args) => `powers.install:${args.name}`,
  request: ({ name }) => ({
    method: "POST",
    path: `/api/powers/${seg(name)}/install`,
  }),
  error: (args, err) => failure("install", args.name, err),
});

export const uninstallPower = apiAction<PowerArgs>({
  name: "powers.uninstall",
  effect: "write",
  dedupe: (args) => `powers.uninstall:${args.name}`,
  request: ({ name }) => ({
    method: "DELETE",
    path: `/api/powers/${seg(name)}`,
  }),
  error: (args, err) => failure("uninstall", args.name, err),
});
