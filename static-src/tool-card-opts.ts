// What a tool card is built FROM, and the mapping from a domain tool call to it. Its own
// module so a test mocking `tool-card.js` cannot stub this field copy too and silently
// drop the field the case asserts.

import type { ToolStatus, ToolDiff, TextSpan, ToolCall } from "./types.js";
import type { ToolDenial, ToolDisclosed, ToolInteraction, ToolOffload } from "./types.js";
import type {
  BackgroundJob,
  HookRefusal,
  LoadedResource,
  MCPToolIdentity,
  ToolCodeIndex,
} from "./wire/types.gen.js";
import { jobPaintStatus } from "./job-state.js";

export interface BuildToolCardOpts {
  id: string;
  /** The title the card draws as given: the server's `card_title`. */
  title: string;
  kind: string;
  status: ToolStatus;
  /** The built-in tool's id the server named; absent when it named none. */
  toolName?: string;
  /** The MCP server and tool the server named. */
  mcp?: MCPToolIdentity;
  input?: Record<string, unknown>;
  output?: string;
  /** Style spans for `output`, parsed server-side. */
  outputSpans?: TextSpan[];
  diffs?: ToolDiff[];
  /** Live mode: spinner, start timestamp, raw-input block. */
  live: boolean;
  /** KAS's `_meta.kiro.disclosedContext`: the skill or steering document a
   *  `disclose_context` call loaded. */
  disclosed?: ToolDisclosed | undefined;
  /** What the server says a load call loaded. */
  loaded?: readonly LoadedResource[] | undefined;
  /** KAS's `_meta.kiro.policyDenial`: the rule that refused this call. */
  denial?: ToolDenial | undefined;
  /** Where KAS wrote the full output when it was too large for the model;
   *  `output` is then its preview. */
  offload?: ToolOffload | undefined;
  /** A code index search's state per searched folder. */
  codeIndex?: ToolCodeIndex | undefined;
  /** How the call's approval or question was answered. */
  interaction?: ToolInteraction | undefined;
  /** The background job kiro-cli moved the call into; `status` is then the job's (`jobPaintStatus`). */
  job?: BackgroundJob | undefined;
  /** The tool RAN CORRECTLY AND REFUSED; `status` stays `completed` and the reason is
   *  the tool's own `output`. */
  declined?: boolean;
  /** The hook that refused the call, read off its result by the server. */
  hookRefusal?: HookRefusal | undefined;
  /** A hook card's `output` is the hook's message to the user, not what its command printed. */
  hookMessage?: boolean;
  /** Kiro's safety check let the call run with no ask. */
  classifierApproved?: boolean;
  /** Why Kiro's safety check handed the call to a person. */
  classifierNote?: string;
  /** The workspace-relative file a hook card's hook is defined in. */
  sourcePath?: string;
  /** The session a local create_session call started, which the card's Open chat link opens the chat of. */
  createdSession?: string;
  /** The document ids a steering box loaded, in its title's order. */
  steeringDocs?: readonly string[];
  /** `input`, `output` and `diffs` are a PREVIEW of `GET /api/chats/{id}/turns/{turn}/tools/{id}`;
   *  set only by the transcript read path. */
  hasFull?: boolean;
  /** The full output's byte length, only alongside `hasFull`. */
  outputBytes?: number;
  /** Which chat to fetch the bulk from; absent for a workflow step's card. */
  chatID?: string;
  /** The turn holding the call, which the bulk is addressed by with the chat. */
  turnID?: string;
  /** Build the details region ALREADY OPEN, restoring the reader's state across a
   *  re-mount; its only input is that state. A region opened by an EVENT goes through
   *  `expandToolDetails`, which animates. Never set by `toolCardOptsFor`. */
  detailsOpen?: boolean;
}

/** The Memory tool's commands in kiro-cli 3.8 (its input schema's `command` enum). */
const MEMORY_COMMANDS: ReadonlySet<unknown> = new Set(["list", "get", "add", "update", "delete"]);

/** The built-in the server named, else `memory` for a call saved before the server named Memory: an unnamed,
 *  non-MCP `other` call titled `Memory` that runs one of its commands. */
function toolNameOf(tc: ToolCall): string {
  if (tc.tool_name !== undefined && tc.tool_name !== "") {
    return tc.tool_name;
  }
  const command = (tc.input as Record<string, unknown> | undefined)?.["command"];
  const memory =
    tc.kind === "other" &&
    tc.mcp === undefined &&
    tc.title === "Memory" &&
    MEMORY_COMMANDS.has(command);
  return memory ? "memory" : "";
}

/** The `BuildToolCardOpts` a domain tool call describes. Guarded assignments, not a
 *  spread, because `exactOptionalPropertyTypes` refuses `undefined` for an optional
 *  property. `chatID` is `""` for work no chat owns (a parentless run's step). */
export function toolCardOptsFor(
  tc: ToolCall,
  live: boolean,
  chatID = "",
  turnID = "",
): BuildToolCardOpts {
  const opts: BuildToolCardOpts = {
    id: tc.id,
    title: tc.card_title ?? tc.title,
    kind: tc.kind,
    status: tc.job === undefined ? tc.status : jobPaintStatus(tc.job.end?.status),
    live,
  };
  if (tc.job !== undefined) {
    opts.job = tc.job;
  }
  if (chatID !== "") {
    opts.chatID = chatID;
  }
  if (turnID !== "") {
    opts.turnID = turnID;
  }
  const toolName = toolNameOf(tc);
  if (toolName !== "") {
    opts.toolName = toolName;
  }
  if (tc.mcp !== undefined) {
    opts.mcp = tc.mcp;
  }
  if (tc.has_full === true) {
    opts.hasFull = true;
    if (tc.output_bytes !== undefined) {
      opts.outputBytes = tc.output_bytes;
    }
  }
  const rawInput = tc.input as Record<string, unknown> | undefined;
  if (rawInput !== undefined) {
    opts.input = rawInput;
  }
  if (tc.output !== undefined) {
    opts.output = tc.output;
  }
  if (tc.output_spans !== undefined && tc.output_spans.length > 0) {
    opts.outputSpans = tc.output_spans;
  }
  if (tc.diffs !== undefined && tc.diffs.length > 0) {
    opts.diffs = tc.diffs;
  }
  if (tc.disclosed !== undefined) {
    opts.disclosed = tc.disclosed;
  }
  if (tc.loaded !== undefined) {
    opts.loaded = tc.loaded;
  }
  if (tc.denial !== undefined) {
    opts.denial = tc.denial;
  }
  if (tc.offload !== undefined) {
    opts.offload = tc.offload;
  }
  if (tc.code_index !== undefined) {
    opts.codeIndex = tc.code_index;
  }
  if (tc.interaction !== undefined) {
    opts.interaction = tc.interaction;
  }
  if (tc.declined === true) {
    opts.declined = true;
  }
  if (tc.hook_refusal !== undefined) {
    opts.hookRefusal = tc.hook_refusal;
  }
  if (tc.hook_message === true) {
    opts.hookMessage = true;
  }
  if (tc.classifier_approved === true) {
    opts.classifierApproved = true;
  }
  if (tc.classifier_note !== undefined && tc.classifier_note !== "") {
    opts.classifierNote = tc.classifier_note;
  }
  if (tc.source_path !== undefined && tc.source_path !== "") {
    opts.sourcePath = tc.source_path;
  }
  if (tc.created_session !== undefined && tc.created_session !== "") {
    opts.createdSession = tc.created_session;
  }
  if (tc.steering_docs !== undefined && tc.steering_docs.length > 0) {
    opts.steeringDocs = tc.steering_docs;
  }
  return opts;
}
