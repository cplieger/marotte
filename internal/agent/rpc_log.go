package agent

import (
	"errors"

	"github.com/cplieger/marotte/internal/marotte"
)

// rpcFailureAttrs is a failed engine call's log attributes after the caller's own (lead). A refusal's message and data
// are the engine's text and can echo a credential it was sent, so a refusal logs its RPC code and byte count; any other
// error is marotte's own.
func rpcFailureAttrs(err error, lead ...any) []any {
	if e, ok := errors.AsType[*marotte.RPCError](err); ok {
		return append(lead, "rpc_code", e.Code, "message_bytes", len(e.Message)+len(e.Data))
	}
	return append(lead, "error", err)
}
