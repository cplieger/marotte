// Typed-command intercepts: the verbs marotte owns, checked before send. A slash command KAS does
// not parse reaches the MODEL as prose, which answers as though it ran (`/compact` "done" with no
// summarization), so a deterministic verb owns its handler here. slash-menu.ts lists these.

import { compactChat, editContext } from "./actions/chat.js";
import { saidOr } from "./actions/server-sentence.js";
import { addKnowledge, cancelKnowledgeIndexing, reindexKnowledge } from "./actions/knowledge.js";
import { mayStillApply } from "./actions/still-applying.js";
import { dropTurnLocally, get, isBusy, isEmptyChat } from "./store.js";
import { queuedCompaction } from "./run-order.js";
import { chatNotice } from "./notice-subject.js";
import { loadSettings } from "./persist.js";
import { getCachedModels } from "./model-list.js";
import { setComposerValue } from "./composer-value.js";
import { tangentRefusal } from "./tangent-refusal.js";
import type { ContextSubcommand } from "./transport.js";
import type { Session } from "./types.js";
import type { EditContextResult } from "./wire/types.gen.js";

const IN_MODE_PILL = "Switch modes and agents with the mode pill in the prompt bar.";
const IN_MODEL_PILL =
  "Switch the model and reasoning effort with the model pill in the prompt bar.";
const IN_CONTEXT_PILL =
  "The context pill in the prompt bar shows this chat's context use and credits.";
const CONTEXT_FORMS =
  "marotte's /context takes add <path>, remove <path>, clear or show, so this was not sent to the agent. /context alone shows this chat's context use.";
const KNOWLEDGE_FORMS =
  "marotte's /knowledge takes add [<name>] <path>, update <name>, remove <name>, cancel <name>, clear or show, so this was not sent to the agent.";
/** How many pinned files a `/context show` notice names before it counts the rest. */
const SHOWN_PINS = 10;
const IN_PERMISSIONS = "Set what the agent's tools may do in Settings > Permissions.";
const IN_MCP = "Manage MCP servers under MCP integrations in Settings > Tools.";
const IN_HISTORY = "Open a past chat from History, or start a new one with /clear.";
const IN_WORKFLOWS =
  "Ask the agent to start a workflow. Pause, resume and cancel a run on its own tab.";
const IN_SETTINGS = "Open Settings from the sidebar.";

/** Returns true when it consumed the input, so the caller must NOT also send it as a prompt. */
type TypedHandler = (chatID: string) => boolean;

/** The table: the verb, case-insensitive after the slash, matched only when the input is the verb
 *  ALONE (`/rewind the auth change` is a sentence) unless it has `runWithArguments`. A two-word verb
 *  (`/tangent merge`) matches with any run of spaces between its words. */
interface Verb {
  readonly description: string;
  readonly run: TypedHandler;
  /** `/verb <args>`, the first word alone: true when it consumed the input. */
  readonly runWithArguments?: (chatID: string, args: string) => boolean;
  /** The notice refusing an argument form `runWithArguments` did not consume, for a kiro-cli
   *  command name whose argument forms would reach the model as prose. Absent, the argument form
   *  is a sentence and is sent. */
  readonly refuseArguments?: (args: string) => string;
}

/** `refuseArguments` for a verb that takes none; `pointer` names the control for the rest. */
function noArguments(name: string, pointer: string): () => string {
  return () =>
    `marotte's /${name} takes no arguments, so this was not sent to the agent. ${pointer}`;
}

/** The longest instructions the server accepts, in UTF-16 units (`marotte.MaxCompactInstructionUnits`). */
const MAX_COMPACT_INSTRUCTIONS = 4000;

/** Offers a refused press's instructions back to the chat's draft; `giveBackComposerText` keeps a newer draft on
 *  this device. */
function giveBackCompact(chatID: string, instructions: string): void {
  // Lazy: composer-state reaches the DOM and actions/chat.ts.
  void import("./composer-state.js").then(({ giveBackComposerText }) => {
    giveBackComposerText(chatID, `/compact ${instructions}`);
  });
}

/** `/compact` and `/compact <instructions>`: the chat's compaction, unless `compactRefusal` refuses it. The
 *  instructions of a press the client or the server refuses are offered back to the draft (`giveBackCompact`). */
function compactNow(chatID: string, instructions?: string): boolean {
  const refusal = compactRefusal(get(chatID));
  if (refusal !== null) {
    chatNotice(chatID, refusal, "error");
    if (instructions !== undefined) {
      giveBackCompact(chatID, instructions);
    }
    return true;
  }
  if (instructions === undefined) {
    void compactChat.dispatch({ chatID });
    return true;
  }
  // The server can still refuse, as when another tab's compaction got there first.
  void compactChat.dispatch({ chatID, instructions }).outcome.then((outcome) => {
    if (outcome.status !== "success") {
      giveBackCompact(chatID, instructions);
    }
  });
  return true;
}

/** `/model <id>`: a model whose id is `id`, ignoring case, switches through the pill's own path. */
function pickTypedModel(chatID: string, id: string): boolean {
  const wanted = id.toLowerCase();
  const model = getCachedModels().find((m) => m.model_id.toLowerCase() === wanted);
  if (model === undefined) {
    return false;
  }
  const modelID = model.model_id;
  chatNotice(
    chatID,
    isBusy(chatID)
      ? `The model switches to ${modelID} when this turn ends.`
      : `Model set to ${modelID}.`,
  );
  // Lazy, as for each pill opener: the pills' modules reach chat.ts, which imports this one.
  void import("./model-switcher.js").then(({ pickModel }) => {
    pickModel(modelID, chatID);
  });
  return true;
}

function openContext(): boolean {
  void import("./context-card.js").then(({ openContextCard }) => {
    openContextCard();
  });
  return true;
}

/** `text` split into words, a double- or single-quoted run one word with its quotes dropped, or null for an unclosed
 *  quote. `literal` marks a word that was quoted, which is never a flag. */
function splitWords(text: string): { word: string; literal: boolean }[] | null {
  const words: { word: string; literal: boolean }[] = [];
  const re = /"([^"]*)"|'([^']*)'|(["'])|(\S+)/g;
  for (const m of text.matchAll(re)) {
    if (m[3] !== undefined) {
      return null;
    }
    const quoted = m[1] ?? m[2];
    words.push(
      quoted === undefined ? { word: m[4] ?? "", literal: false } : { word: quoted, literal: true },
    );
  }
  return words;
}

/** The `/context` forms marotte runs, keyed by the word the TUI takes. */
const CONTEXT_SUBCOMMANDS = new Map<string, ContextSubcommand>([
  ["add", "add"],
  ["rm", "remove"],
  ["remove", "remove"],
  ["clear", "clear"],
  ["show", "show"],
]);

interface ContextForm {
  readonly subcommand: ContextSubcommand;
  readonly paths: string[];
  readonly force: boolean;
}

/** `/context <args>` as the form it runs, or null for a form marotte does not take: add and remove need a path, `-f`
 *  or `--force` goes with add only, and clear and show take nothing. */
function contextForm(args: string): ContextForm | null {
  const words = splitWords(args);
  const first = words?.[0];
  if (words === null || first === undefined || first.literal) {
    return null;
  }
  const subcommand = CONTEXT_SUBCOMMANDS.get(first.word.toLowerCase());
  if (subcommand === undefined) {
    return null;
  }
  let force = false;
  const paths: string[] = [];
  for (const { word, literal } of words.slice(1)) {
    if (!literal && (word === "-f" || word === "--force")) {
      force = true;
    } else {
      paths.push(word);
    }
  }
  const takesPaths = subcommand === "add" || subcommand === "remove";
  if (takesPaths !== paths.length > 0 || (force && subcommand !== "add")) {
    return null;
  }
  return { subcommand, paths, force };
}

function runContext(chatID: string, args: string): boolean {
  const form = contextForm(args);
  if (form === null) {
    return false;
  }
  void editContextNotices(chatID, form);
  return true;
}

/** A server sentence as a notice opens one. */
function sentence(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1);
}

async function editContextNotices(chatID: string, form: ContextForm): Promise<void> {
  const out = await editContext.dispatch({ chatID, ...form }).outcome;
  if (out.status !== "success") {
    if (out.status === "error") {
      chatNotice(chatID, sentence(saidOr(out.error, "Could not change the context")), "error");
    }
    return;
  }
  const lines = out.value.lines;
  if (lines.length > 1) {
    // One notice for the batch: one per path would overrun the toast stack, which drops the overflow.
    const failed = lines.some((l) => !l.success);
    chatNotice(chatID, lines.map(lineText).join("; "), failed ? "error" : "info");
    return;
  }
  for (const line of lines) {
    if (form.subcommand === "show" && line.success) {
      chatNotice(chatID, pinnedFiles(out.value));
    } else {
      chatNotice(chatID, line.message, line.success ? "info" : "error");
    }
  }
}

/** A batch line, labelled with its own path: a message mentioning a path names no line by it ("/" is in every one). */
function lineText(line: { path?: string; message: string }): string {
  const path = line.path ?? "";
  return path === "" ? line.message : `${path}: ${line.message}`;
}

/** `/context show`'s answer: the pinned paths as they were added, a missing one marked, past SHOWN_PINS counted. */
function pinnedFiles(res: EditContextResult): string {
  const entries = res.entries ?? [];
  if (entries.length === 0) {
    return "No files are pinned to this chat's context. Pin one with /context add <path>.";
  }
  const named = entries
    .slice(0, SHOWN_PINS)
    .map((e) => (e.matched ? e.path : `${e.path} (not found)`));
  const more = entries.length - named.length;
  return `Pinned to this chat's context: ${named.join(", ")}${more > 0 ? `, and ${String(more)} more` : ""}.`;
}

function openKnowledge(): boolean {
  void import("./settings-highlight.js").then(({ openSetting }) => {
    openSetting("instructions", "knowledge-section");
  });
  return true;
}

/** `/knowledge <args>`, each form through the Custom instructions panel's own action or confirm. A name is one word or
 *  a quoted run. */
function runKnowledge(chatID: string, args: string): boolean {
  const words = splitWords(args)?.map((w) => w.word);
  const verb = words?.[0]?.toLowerCase();
  const rest = words?.slice(1) ?? [];
  switch (verb) {
    case "show":
      return rest.length === 0 && openKnowledge();
    case "add": {
      const [first, second] = rest;
      if (first === undefined || rest.length > 2) {
        return false;
      }
      void addKnowledgeNotice(
        chatID,
        second === undefined ? { path: first } : { name: first, path: second },
      );
      return true;
    }
    case "update":
    case "cancel":
    case "remove":
    case "clear":
      return knowledgeByName(chatID, verb, rest);
    default:
      return false;
  }
}

function knowledgeByName(
  chatID: string,
  verb: "update" | "cancel" | "remove" | "clear",
  rest: readonly string[],
): boolean {
  const name = rest[0];
  if (verb === "clear") {
    if (rest.length > 0) {
      return false;
    }
    void import("./knowledge.js").then(async ({ confirmClearKnowledge }) => {
      if (await confirmClearKnowledge()) {
        chatNotice(chatID, "Removed every knowledge base.", "success");
      }
    });
    return true;
  }
  if (name === undefined || rest.length > 1) {
    return false;
  }
  if (verb === "remove") {
    void import("./knowledge.js").then(async ({ confirmRemoveKnowledge }) => {
      if (await confirmRemoveKnowledge(name)) {
        chatNotice(chatID, `Removed knowledge base "${name}".`, "success");
      }
    });
    return true;
  }
  const action = verb === "update" ? reindexKnowledge : cancelKnowledgeIndexing;
  void action.dispatch({ name }).outcome.then((out) => {
    if (out.status === "success") {
      chatNotice(
        chatID,
        out.value.message ??
          (verb === "update"
            ? `Re-indexing "${name}" in the background.`
            : `Stopped indexing "${name}".`),
        "success",
      );
    }
  });
  return true;
}

/** The add's outcome as a notice, its failure in the server's words: the action itself stays silent (`error: false`). */
async function addKnowledgeNotice(
  chatID: string,
  args: { readonly path: string; readonly name?: string },
): Promise<void> {
  const out = await addKnowledge.dispatch(args).outcome;
  const label = args.name ?? args.path;
  if (out.status === "success") {
    chatNotice(chatID, out.value.message ?? `Indexing "${label}" in the background.`, "success");
  } else if (out.status === "error") {
    chatNotice(
      chatID,
      mayStillApply(out.error)
        ? `Still adding "${label}"; the knowledge list updates when it lands.`
        : sentence(saidOr(out.error, `Could not add "${label}"`)),
      "error",
    );
  }
}

const HANDLERS: Readonly<Record<string, Verb>> = {
  agent: {
    description: "Pick this chat's mode or custom agent",
    run: () => {
      void import("./role-picker.js").then(({ openModeCard }) => {
        openModeCard();
      });
      return true;
    },
    refuseArguments: noArguments("agent", IN_MODE_PILL),
  },
  clear: {
    description: "Start a fresh chat; this one stays in its tab",
    run: () => {
      // Lazy: chat.ts imports submit.ts, which imports this module.
      void import("./chat.js").then(({ createSession }) => createSession());
      return true;
    },
  },
  compact: {
    description: "Compact the context now, or /compact <text> to say what the summary keeps",
    run: (chatID) => compactNow(chatID),
    runWithArguments: (chatID, args) =>
      args.length <= MAX_COMPACT_INSTRUCTIONS && compactNow(chatID, args),
    refuseArguments: () =>
      `marotte's /compact takes instructions of at most ${MAX_COMPACT_INSTRUCTIONS} characters, so this was not sent to the agent.`,
  },
  context: {
    description: "Show this chat's context use, or pin a file with /context add <path>",
    run: openContext,
    runWithArguments: runContext,
    refuseArguments: () => CONTEXT_FORMS,
  },
  drop: { description: "Stop waiting on a turn that is not answering", run: dropTurn },
  help: {
    description: "List the commands this chat takes",
    run: () => {
      // After the composer's own clear of the consumed text, which follows this call.
      queueMicrotask(() => {
        setComposerValue("/");
      });
      return true;
    },
    refuseArguments: noArguments("help", "Type / to list the commands this chat takes."),
  },
  knowledge: {
    description: "Manage knowledge bases",
    run: openKnowledge,
    runWithArguments: runKnowledge,
    refuseArguments: () => KNOWLEDGE_FORMS,
  },
  mcp: {
    description: "Manage MCP servers",
    run: () => {
      void import("./settings-highlight.js").then(({ openSetting }) => {
        openSetting("tools", "mcp-section");
      });
      return true;
    },
    refuseArguments: noArguments("mcp", IN_MCP),
  },
  memories: {
    description: "Open the agent's memories",
    run: (chatID) => {
      void openMemories(chatID);
      return true;
    },
  },
  model: {
    description: "Pick the model and reasoning effort, or switch with /model <id>",
    run: () => {
      void import("./model-switcher.js").then(({ openModelCard }) => {
        openModelCard();
      });
      return true;
    },
    runWithArguments: pickTypedModel,
    refuseArguments: (id) =>
      `No model named ${id} is in the model list, so this was not sent to the agent.`,
  },
  rewind: { description: "Rewind the last turn and its file changes", run: rewindLatest },
  stats: {
    description: "Show this chat's context use and credits",
    run: openContext,
    refuseArguments: noArguments("stats", IN_CONTEXT_PILL),
  },
  tangent: {
    description: "Start a tangent from this conversation",
    run: (chatID) => {
      const refusal = tangentRefusal(get(chatID));
      if (refusal !== null) {
        chatNotice(chatID, refusal);
        return true;
      }
      // Lazy: chat.ts imports submit.ts, which imports this module.
      void import("./chat.js").then(({ openTangentChat }) => openTangentChat(chatID));
      return true;
    },
  },
  "tangent merge": {
    description: "Merge this tangent into the chat it came from",
    run: (chatID) => {
      if (get(chatID)?.tangent !== true) {
        chatNotice(
          chatID,
          "This chat has no parent chat to merge into. Start a tangent with /tangent.",
        );
        return true;
      }
      if (isBusy(chatID)) {
        chatNotice(chatID, "Wait for this turn to finish, then merge.");
        return true;
      }
      void import("./tangent-merge.js").then(({ mergeTangentChat }) => mergeTangentChat(chatID));
      return true;
    },
  },
  tools: {
    description: "Set what the agent's tools may do",
    run: () => {
      // Lazy: route-apply reaches the whole page graph.
      void import("./route-apply.js").then(({ applyRoute }) =>
        applyRoute({ kind: "settings", tab: "permissions" }),
      );
      return true;
    },
    refuseArguments: noArguments("tools", IN_PERMISSIONS),
  },
  usage: {
    description: "Show this chat's context use and credits",
    run: openContext,
    refuseArguments: noArguments("usage", IN_CONTEXT_PILL),
  },
};

/** One marotte verb as the `/` menu lists it. */
interface MarotteCommand {
  readonly name: string;
  readonly description: string;
}

/** Every verb the table claims, in table order. */
export const MAROTTE_COMMANDS: readonly MarotteCommand[] = Object.entries(HANDLERS).map(
  ([name, v]) => ({ name, description: v.description }),
);

/** `/memories`: Docs withdraws the tab while Memory is Off, so the verb says why instead of landing
 *  on another tab. An unread setting opens it, as Docs does. */
async function openMemories(chatID: string): Promise<void> {
  const settings = await loadSettings();
  if (settings?.memory?.mode === "off") {
    chatNotice(chatID, "Memory is off. Turn it on in Settings > General to review memories.");
    return;
  }
  // Lazy: route-apply reaches the whole page graph.
  const { applyRoute } = await import("./route-apply.js");
  await applyRoute({ kind: "docs", tab: "memories" });
}

/** The compact refusal the client sees before sending: a chat with nothing to compact, a compaction already
 *  queued, or one running at rest (`compacting`: the reader's or kiro-cli's own summary). A press mid-turn, during
 *  kiro-cli's summary inside the turn too, is the server's to queue; KAS's refusals arrive as its toast. */
export function compactRefusal(s: Session | undefined): string | null {
  if (s === undefined || isEmptyChat(s)) {
    return "Send a message first, then compact the conversation";
  }
  if (s.run?.entries.some(queuedCompaction) === true) {
    return "A compaction is already queued.";
  }
  return s.compacting === true && !isBusy(s.id) ? "The context is already being compacted." : null;
}

/** `/rewind` and the composer's Ctrl/Cmd+Up: the newest prompt turn, through the footer's own confirm. */
export function rewindLatest(chatID: string): boolean {
  if (isBusy(chatID)) {
    chatNotice(chatID, "Rewind is unavailable while the agent is working.");
    return true;
  }
  void import("./messages.js").then(async ({ rewindLatestTurn }) => {
    if (!(await rewindLatestTurn(chatID))) {
      chatNotice(chatID, "There is no turn to rewind.");
    }
  });
  return true;
}

/**
 * `/drop`: end the turn CLIENT-SIDE and put the composer back in prompt mode, for a turn the
 * engine stopped answering, where Send would steer or queue and Cancel waits on KAS.
 * `dropTurnLocally` writes the store only and asks the engine for nothing. A turn the server
 * refuses prompts beside loses nothing: the next prompt 409s and goes through the chat's busy
 * mode, a steer or a queued row.
 * KAS's steering buffer is NOT cleared; that is `steer_clear`, the chip row's Discard ×.
 */
function dropTurn(chatID: string): boolean {
  if (!isBusy(chatID)) {
    // Already idle. Claimed anyway rather than passed through: sending "/drop"
    // to the model is worse than doing nothing, and the toast says why nothing
    // happened.
    chatNotice(chatID, "No turn is running on this chat.");
    return true;
  }
  dropTurnLocally(chatID);
  chatNotice(chatID, "Dropped the turn locally. The agent was not told to stop.");
  return true;
}

/**
 * Consume a typed command if the table claims it. Everything else falls through unchanged,
 * including slash text KAS parses; that list is KAS's.
 */
export function handleTypedCommand(chatID: string, text: string): boolean {
  if (chatID === "") {
    return false;
  }
  const verb = typedVerb(text);
  if (verb === null) {
    return false;
  }
  if (Object.hasOwn(HANDLERS, verb)) {
    return HANDLERS[verb]?.run(chatID) ?? false;
  }
  const call = verbCall(text);
  if (call === null || !Object.hasOwn(HANDLERS, call.name)) {
    return false;
  }
  return HANDLERS[call.name]?.runWithArguments?.(chatID, call.args) ?? false;
}

/** `/name args`: the first word lowercased and the trimmed rest as typed, or null when either is
 *  missing. */
function verbCall(text: string): { name: string; args: string } | null {
  const m = /^\s*\/(\S+)\s+(\S[\s\S]*?)\s*$/.exec(text);
  if (m === null) {
    return null;
  }
  return { name: (m[1] ?? "").toLowerCase(), args: m[2] ?? "" };
}

/** The verb `text` names alone, lowercased with its inner spaces collapsed, or null. */
function typedVerb(text: string): string | null {
  const trimmed = text.trim();
  if (!trimmed.startsWith("/")) {
    return null;
  }
  const verb = trimmed.slice(1).toLowerCase().replace(/\s+/g, " ");
  return verb === "" ? null : verb;
}

/** kiro-cli's own terminal commands that marotte does not serve, each with the control that does
 *  the job here ("" for none). KAS refuses `_kiro.dev/commands/execute`, so without this answer
 *  the name reaches the model as prose and it answers as though the command ran. */
const TERMINAL_ONLY = new Map<string, string>([
  ["autonomous", IN_MODE_PILL],
  ["changelog", ""],
  ["chat", IN_HISTORY],
  [
    "code",
    "Code intelligence is in Settings > Agent capabilities; language servers are in Settings > Tools.",
  ],
  ["config", IN_SETTINGS],
  ["copy", "Copy a reply with the copy buttons at the foot of its turn."],
  ["disconnect", ""],
  ["editor", ""],
  ["effort", IN_MODEL_PILL],
  ["exit", "To leave this chat, close its tab."],
  ["feedback", ""],
  ["fullscreen", ""],
  ["guide", ""],
  ["hooks", "Turn hooks on and off on the Hooks tab of Kiro docs."],
  ["kvim", ""],
  ["lite", ""],
  ["paste", "Paste or drop files into the message box, or attach them from Chat options."],
  ["permissions", IN_PERMISSIONS],
  ["plan", IN_MODE_PILL],
  ["powers", "Powers are on the Powers tab of Kiro docs."],
  ["prompts", "Saved prompts are on the Prompts tab of Kiro docs. Type / to run one."],
  ["quit", "To leave this chat, close its tab."],
  ["reasoning", IN_MODEL_PILL],
  ["reply", ""],
  ["repo", ""],
  ["sandbox", ""],
  ["session-id", ""],
  ["sessions", IN_HISTORY],
  ["settings", IN_SETTINGS],
  ["spawn", ""],
  ["spec", IN_MODE_PILL],
  ["switch", ""],
  ["theme", "Switch the theme from the sidebar."],
  ["title", ""],
  ["transcript", ""],
  ["tui", ""],
  ["upgrade-agent", ""],
  ["verbosity", ""],
  ["voice", ""],
  ["workflow", IN_WORKFLOWS],
  ["workflow-cancel", IN_WORKFLOWS],
  ["workflow-resume", IN_WORKFLOWS],
  ["workflow-run", IN_WORKFLOWS],
  ["workflow-status", IN_WORKFLOWS],
  ["workflows", IN_WORKFLOWS],
]);

/** A refused kiro-cli terminal command: its notice, and whether arguments followed the name, in
 *  which case the composer keeps the text so the typing is not lost. */
interface TerminalRefusal {
  readonly notice: string;
  readonly keepText: boolean;
}

/** The refusal for text whose first word names a kiro-cli terminal command, or for an argument form
 *  a verb refuses (`refuseArguments`), or null. The caller runs `handleTypedCommand` first and
 *  checks KAS's catalog: a saved prompt or steering doc of the same name is sent, not refused. */
export function terminalCommandRefusal(text: string): TerminalRefusal | null {
  const m = /^\s*\/(\S+)(\s+\S)?/.exec(text);
  if (m === null) {
    return null;
  }
  const name = (m[1] ?? "").toLowerCase();
  const pointer = TERMINAL_ONLY.get(name);
  if (pointer !== undefined) {
    const refusal = `marotte has no /${name}, so it was not sent to the agent.`;
    return {
      notice: pointer === "" ? refusal : `${refusal} ${pointer}`,
      keepText: m[2] !== undefined,
    };
  }
  const call = verbCall(text);
  if (call === null || !Object.hasOwn(HANDLERS, call.name)) {
    return null;
  }
  const refuse = HANDLERS[call.name]?.refuseArguments;
  return refuse === undefined ? null : { notice: refuse(call.args), keepText: true };
}
