package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
)

func TestDispatcher_MethodNotAllowed(t *testing.T) {
	d := New()
	req := httptest.NewRequest(http.MethodGet, "/api/command", nil)
	w := httptest.NewRecorder()
	d.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("got %d, want 405", w.Code)
	}
}

func TestDispatcher_InvalidJSON(t *testing.T) {
	d := New()
	req := httptest.NewRequest(http.MethodPost, "/api/command", strings.NewReader("{invalid"))
	w := httptest.NewRecorder()
	d.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400", w.Code)
	}
	if got := w.Body.String(); !strings.Contains(got, "invalid json") {
		t.Errorf("body = %q, want it to contain %q", got, "invalid json")
	}
}

func TestDispatcher_InvalidRequestID(t *testing.T) {
	d := New()
	body := `{"type":"test","request_id":"../../etc/passwd"}`
	req := httptest.NewRequest(http.MethodPost, "/api/command", strings.NewReader(body))
	w := httptest.NewRecorder()
	d.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400", w.Code)
	}
}

func TestDispatcher_InvalidChatID(t *testing.T) {
	d := New()
	body := `{"type":"test","chat_id":"has spaces"}`
	req := httptest.NewRequest(http.MethodPost, "/api/command", strings.NewReader(body))
	w := httptest.NewRecorder()
	d.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400", w.Code)
	}
	if got := w.Body.String(); !strings.Contains(got, ids.ErrMsgInvalidChatID) {
		t.Errorf("body = %q, want it to contain %q", got, ids.ErrMsgInvalidChatID)
	}
}

func TestDispatcher_UnknownCommand(t *testing.T) {
	d := New()
	body := `{"type":"nonexistent_command","chat_id":"abc123"}`
	req := httptest.NewRequest(http.MethodPost, "/api/command", strings.NewReader(body))
	w := httptest.NewRecorder()
	d.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400", w.Code)
	}
}

// A prompt pasted from a file can hold a Unicode noncharacter, and it reaches the handler unchanged.
func TestDispatcher_APromptHoldingANoncharacterReachesItsHandler(t *testing.T) {
	d := New()
	var got marotte.PromptCommand
	d.register(marotte.CmdPrompt, func(_ context.Context, cmd *marotte.ClientCommand) (any, error) {
		return nil, json.Unmarshal(cmd.Payload, &got)
	})
	body := "{\"type\":\"prompt\",\"chat_id\":\"c-abc123\",\"payload\":{\"text\":\"a\uffffb\",\"message_id\":\"m1\"}}"
	req := httptest.NewRequest(http.MethodPost, "/api/command", strings.NewReader(body))
	w := httptest.NewRecorder()
	d.ServeHTTP(w, req)
	if w.Code != http.StatusOK || got.Text != "a\uffffb" {
		t.Fatalf("prompt = %d %q, text %q; want 200 and %q", w.Code, w.Body, got.Text, "a\uffffb")
	}
}

func TestDispatcher_BodyTooLarge(t *testing.T) {
	d := New()
	bigBody := bytes.Repeat([]byte("x"), 2*1024*1024)
	req := httptest.NewRequest(http.MethodPost, "/api/command", bytes.NewReader(bigBody))
	w := httptest.NewRecorder()
	d.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge && w.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 413 or 400", w.Code)
	}
}

// TestStatusError_UnwrapsToTheCause pins an Unwrap no code names directly: rpcerr.Text's errors.As
// needs it to reach KAS's `error.data`, else a -32603 renders as the literal "Internal error".
// Red-check: delete (*statusError).Unwrap.
func TestStatusError_UnwrapsToTheCause(t *testing.T) {
	cause := &marotte.RPCError{
		Code:    -32603,
		Message: "Internal error",
		Data:    json.RawMessage(`{"details":"the model refused the tool call"}`),
	}
	wrapped := StatusError(http.StatusBadGateway, cause)

	if got := statusOf(wrapped); got != http.StatusBadGateway {
		t.Errorf("statusOf = %d, want %d", got, http.StatusBadGateway)
	}
	if got := rpcerr.Text(wrapped); got != "the model refused the tool call" {
		t.Errorf("rpcerr.Text(wrapped) = %q, want the error.data details — the status "+
			"wrapper is hiding the cause from errors.As", got)
	}
	if !errors.Is(StatusError(http.StatusNotFound, ErrChatNotFound), ErrChatNotFound) {
		t.Error("errors.Is cannot see ErrChatNotFound through the status wrapper")
	}
}

// postCommand sends cmdType for chat c-abc123 through d with headers and answers the recorder.
func postCommand(d *Dispatcher, cmdType marotte.CommandType, headers map[string]string) *httptest.ResponseRecorder {
	body := `{"type":"` + string(cmdType) + `","chat_id":"c-abc123"}`
	req := httptest.NewRequest(http.MethodPost, "/api/command", strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	d.ServeHTTP(w, req)
	return w
}

// countingDispatcher registers every type in types with a handler that counts its calls.
func countingDispatcher(types ...marotte.CommandType) (*Dispatcher, map[marotte.CommandType]int) {
	d := New()
	calls := make(map[marotte.CommandType]int, len(types))
	for _, ct := range types {
		d.register(ct, func(context.Context, *marotte.ClientCommand) (any, error) {
			calls[ct]++
			return nil, nil
		})
	}
	return d, calls
}

func TestServeHTTP_OwnerCommandFromProgramRefused(t *testing.T) {
	for ct := range ownerCommands {
		t.Run(string(ct), func(t *testing.T) {
			d, calls := countingDispatcher(ct)
			w := postCommand(d, ct, nil)
			if w.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403: %s", w.Code, w.Body)
			}
			var resp errorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode %s: %v", w.Body, err)
			}
			if resp.Reason != apicaller.ReasonOwnerOnly {
				t.Errorf("reason = %q, want %q", resp.Reason, apicaller.ReasonOwnerOnly)
			}
			if calls[ct] != 0 {
				t.Errorf("handler ran %d times, want 0", calls[ct])
			}
		})
	}
}

func TestServeHTTP_OwnerCommandFromPageRuns(t *testing.T) {
	pages := map[string]map[string]string{
		"plain-HTTP page": {"Origin": "http://nas.lan:9847"},
		"https page":      {"Sec-Fetch-Site": "same-origin"},
	}
	for ct := range ownerCommands {
		for name, headers := range pages {
			t.Run(string(ct)+" from a "+name, func(t *testing.T) {
				d, calls := countingDispatcher(ct)
				if w := postCommand(d, ct, headers); w.Code != http.StatusOK {
					t.Errorf("status = %d, want 200: %s", w.Code, w.Body)
				}
				if calls[ct] != 1 {
					t.Errorf("handler ran %d times, want 1", calls[ct])
				}
			})
		}
	}
}

func TestServeHTTP_ProgramKeepsOtherCommands(t *testing.T) {
	for _, ct := range []marotte.CommandType{marotte.CmdPrompt, marotte.CmdUserInputResponse, marotte.CmdSteer} {
		t.Run(string(ct), func(t *testing.T) {
			d, calls := countingDispatcher(ct)
			if w := postCommand(d, ct, nil); w.Code != http.StatusOK {
				t.Errorf("status = %d, want 200: %s", w.Code, w.Body)
			}
			if calls[ct] != 1 {
				t.Errorf("handler ran %d times, want 1", calls[ct])
			}
		})
	}
}
