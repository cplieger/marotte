// Runs vitest with the arguments given, and once more when the stall watchdog says that the browser stopped
// (`BROWSER_STOPPED`), since the same files pass in the next run.

import { spawnSync } from "node:child_process";
import { BROWSER_STOPPED } from "../__test-helpers__/stall-watchdog.ts";

const vitest = (): number =>
  spawnSync("vitest", process.argv.slice(2), { stdio: "inherit" }).status ?? 1;

let status = vitest();
if (status === BROWSER_STOPPED) {
  console.error("The test browser stopped by itself, so the suite runs once more.");
  status = vitest();
}
process.exit(status);
