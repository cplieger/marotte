import { apiAction, retryNetwork, RETRY_STANDARD } from "./index.js";
import { decodeBotSetup } from "../wire/decoders.gen.js";
import type { BotSetup } from "../wire/types.gen.js";
import { seg } from "../path-segment.js";

/** What the Bot holds (its rules, its memory file); null when the read failed. */
export const loadBotSetup = apiAction<string, BotSetup>({
  name: "bot.load_setup",
  effect: "read",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: (id) => ({ method: "GET", path: `/api/bots/${seg(id)}/setup` }),
  decode: decodeBotSetup,
  error: "Could not read this Bot",
});
