package bridge

import (
	"fmt"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

// JSON-RPC requires an error object's code and message, so a reply missing either is unread, never a refusal.
func TestReadLoop_AnErrorObjectWithNoCodeOrMessageIsUnread(t *testing.T) {
	replies := map[string]string{
		"an empty error object": `{}`,
		"no message":            `{"code":-32603}`,
		"no code":               `{"message":"Internal error"}`,
	}
	for name, errObj := range replies {
		t.Run(name, func(t *testing.T) {
			_ = capture.Default(t)
			e, _, send := parseLoop(t)
			mine := pendingCall(e, 7, "")
			send(`{"jsonrpc":"2.0","id":7,"error":` + errObj + "}\n")
			select {
			case got := <-mine:
				if _, _, err := replyOutcome(got); !marotte.ReplyUnread(err) {
					t.Errorf("the reply = %v, want an unread answer", err)
				}
			default:
				t.Error("the request the malformed error answered was left waiting")
			}
		})
	}
}

// JSON-RPC sets no minimum on a message and reserves only -32768..-32000, so an empty message or code 0 is a refusal.
func TestReadLoop_AnErrorObjectWithAnEmptyMessageOrCodeZeroIsARefusal(t *testing.T) {
	replies := map[string]marotte.RPCError{
		"an empty message": {Code: marotte.RPCCodeInternal, Message: ""},
		"code 0":           {Code: 0, Message: "refused"},
	}
	for name, want := range replies {
		t.Run(name, func(t *testing.T) {
			_ = capture.Default(t)
			e, _, send := parseLoop(t)
			mine := pendingCall(e, 7, "")
			send(fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"error":{"code":%d,"message":%q}}`+"\n", want.Code, want.Message))
			select {
			case got := <-mine:
				if unreadResp(got.resp) || got.resp.Error == nil ||
					got.resp.Error.Code != want.Code || got.resp.Error.Message != want.Message {
					t.Errorf("the reply = %#v, want kiro-cli's refusal %+v", got.resp, want)
				}
			default:
				t.Error("the request the refusal answered was left waiting")
			}
		})
	}
}
