package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// A refusal at any wrapping depth logs its code and size, never its message or data; marotte's own error logs whole.
func TestRPCFailureAttrs(t *testing.T) {
	refusal := &marotte.RPCError{Code: -32603, Message: "M4RK3R", Data: json.RawMessage(`{"details":"M4RK3R"}`)}
	got := rpcFailureAttrs(fmt.Errorf("read the template: %w", refusal))
	if want := []any{"rpc_code", -32603, "message_bytes", 26}; !slices.Equal(got, want) {
		t.Errorf("refusal attrs = %v, want %v", got, want)
	}
	own := errors.New("the engine is not running")
	if got := rpcFailureAttrs(own); len(got) != 2 || got[1] != own {
		t.Errorf("own error attrs = %v, want the error", got)
	}
}
