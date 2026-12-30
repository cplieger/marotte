// The banner while the last night has no backup of the chats: a failed one is noticed when it is needed, and nobody
// opens Settings to look.

import { clearBannerCodes, GLOBAL_BANNER, showBanner } from "./banner-stack.js";
import { problemText, readChatBackups } from "./chat-backups.js";
import { openSetting } from "./settings-highlight.js";

const CODE = "chats_not_backed_up";

/** The first look waits until the page has loaded what its reader came for. */
const FIRST_MS = 5 * 60_000;
const QUIET_MS = 3_600_000;
/** While the banner stands, so it goes soon after a backup was made or the switch turned off. */
const STANDING_MS = 300_000;

/** An old backup that could not be deleted fills the disk, but none is missing. */
const NONE_MISSING = "backup_old_stay";

async function look(): Promise<void> {
  const b = await readChatBackups();
  const problem = b?.problem ?? "";
  if (b !== null) {
    if (problem === "" || problem === NONE_MISSING) {
      clearBannerCodes(GLOBAL_BANNER, [CODE]);
    } else {
      showBanner(GLOBAL_BANNER, CODE, problemText(problem), "warning", false, {
        label: "Backup of the chats",
        onClick: () => {
          openSetting("general", "flag-nightly-backup");
        },
      });
    }
  }
  setTimeout(() => void look(), problem === "" ? QUIET_MS : STANDING_MS);
}

/** Look once five minutes have passed, and go on looking. Called once from boot.ts. */
export function initBackupWarning(): void {
  setTimeout(() => void look(), FIRST_MS);
}
