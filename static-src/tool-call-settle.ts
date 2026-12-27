// The one join of a tool call's two halves, the call as created and its `tool_result`'s settled value. Pure, so the
// spacer that prices a card before it mounts reads the call the card paints.

import type { EntryToolCall, EntryToolResult, ToolCall } from "./types.js";

/** A tool call as the card should paint it: the call as created, with its `tool_result`'s
 *  settled value over the top. The result carries no id of its own — the pairing is the entry id
 *  (`entry-ids.ts`) — so this is the one place the two halves are joined. */
export function settledToolCall(
  call: EntryToolCall,
  result: EntryToolResult | undefined,
): ToolCall {
  if (result === undefined) {
    return call;
  }
  return {
    ...call,
    // `status` is required on the result, so it always wins: the initial value on the call is a
    // starting state rather than a verdict.
    status: result.status,
    ...(result.title !== undefined && { title: result.title }),
    ...(result.card_title !== undefined && { card_title: result.card_title }),
    ...(result.loaded !== undefined && { loaded: result.loaded }),
    ...(result.kind !== undefined && { kind: result.kind }),
    ...(result.output !== undefined && { output: result.output }),
    ...(result.output_spans !== undefined && { output_spans: result.output_spans }),
    ...(result.diffs !== undefined && { diffs: result.diffs }),
    ...(result.locations !== undefined && { locations: result.locations }),
    ...(result.input !== undefined && { input: result.input }),
    ...(result.duration_ms !== undefined && { duration_ms: result.duration_ms }),
    ...(result.terminal_id !== undefined && { terminal_id: result.terminal_id }),
    ...(result.workflow_id !== undefined && { workflow_id: result.workflow_id }),
    ...(result.created_session !== undefined && { created_session: result.created_session }),
    ...(result.checkpoint !== undefined && { checkpoint: result.checkpoint }),
    ...(result.disclosed !== undefined && { disclosed: result.disclosed }),
    ...(result.denial !== undefined && { denial: result.denial }),
    ...(result.offload !== undefined && { offload: result.offload }),
    ...(result.code_index !== undefined && { code_index: result.code_index }),
    ...(result.mcp_app !== undefined && { mcp_app: result.mcp_app }),
    ...(result.job !== undefined && { job: result.job }),
    ...(result.interaction !== undefined && { interaction: result.interaction }),
    ...(result.declined === true && { declined: true }),
    ...(result.printed === true && { printed: true }),
    ...(result.hook_refusal !== undefined && { hook_refusal: result.hook_refusal }),
    ...(result.classifier_approved === true && { classifier_approved: true }),
    ...(result.classifier_note !== undefined && { classifier_note: result.classifier_note }),
    ...(result.delegate_stop !== undefined && { delegate_stop: result.delegate_stop }),
    ...(result.agent_subtask_id !== undefined && { agent_subtask_id: result.agent_subtask_id }),
    // The served preview marks of the result, whose cut output the card fetches whole on open.
    ...(result.has_full === true && { has_full: true }),
    ...(result.output_bytes !== undefined && { output_bytes: result.output_bytes }),
  };
}
