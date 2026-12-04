// A Bot's setup as `GET /api/bots/{id}/setup` answers it, for the cases that read what a Bot holds.
import type { BotSetup } from "../wire/types.gen.js";

/** The record identity `botSetup` gives a Bot, which its History row carries too. */
export const BOT_RECORD = "r-0123456789abcdef01234567";

/** `rules` rules and, with `memoryBytes` set, a memory file of that size (0 an empty one); null, no file. Memory is on
 *  when `memoryOn`, by default exactly when a file exists. `name` is the record's; empty, the confirm keeps the row's. */
export function botSetup(
  rules: number,
  memoryBytes: number | null,
  memoryOn: boolean = memoryBytes !== null,
  name = "",
): BotSetup {
  return {
    bot: {
      goal: "Keep the inbox tidy.",
      spec_version: 1,
      memory: memoryOn,
      rules: Array.from({ length: rules }, (_, i) => ({
        id: `R${String(i + 1)}`,
        spec: { name: `Rule ${String(i + 1)}`, prompt: "Look.", enabled: true, triggers: [] },
        status: {},
      })),
    },
    ...(memoryBytes === null ? {} : { memory_file: { bytes: memoryBytes, updated_at: 1 } }),
    name,
    record: BOT_RECORD,
    model: "auto",
    effort: "",
    engine: {},
    supervised: false,
  };
}
