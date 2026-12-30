package agent

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/marotte/internal/marotte"
)

// A pick the account does not serve is refused in the log and on the bus without the pick. Not parallel: it swaps
// the slog default.
func TestSwitchModel_AnUnservedPickIsRefusedWithoutIt(t *testing.T) {
	logs := captureLogs(t)
	h, cs, _ := newTestHub(t)
	_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model, c.ServedModelIDs = "A", "m-old", []string{"m-old"}
		return true
	})
	before := h.bus.fanout.Position(sse.All()).Head

	rec := postCmd(t, h, marotte.ClientCommand{
		Type: "switch_model", ChatID: "c1", Payload: json.RawMessage(`{"model":"review-marker-pick"}`),
	})

	if rec.Code != http.StatusConflict {
		t.Fatalf("code = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}
	payloads := errorPayloadsSince(t, h, before)
	if len(payloads) != 1 || payloads[0].Code != marotte.ErrCodeModelNotServed {
		t.Fatalf("error payloads = %+v, want one model_not_served", payloads)
	}
	if strings.Contains(payloads[0].Message, "review-marker") || strings.Contains(rec.Body.String(), "review-marker") {
		t.Errorf("refusal quotes the pick: broadcast %q, body %q", payloads[0].Message, rec.Body.String())
	}
	if strings.Contains(logs.String(), "review-marker") {
		t.Errorf("log quotes the pick\nlog:\n%s", logs.String())
	}
}

// A swap the session refused is logged without the pick. Not parallel: it swaps the slog default.
func TestSwitchModel_ARefusedSwapIsLoggedWithoutThePick(t *testing.T) {
	logs := captureLogs(t)
	h, cs, br := newTestHub(t)
	_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name, c.Model = "A", "m-old"; return true })
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}
	br.mu.Lock()
	br.setModelFailures = 1
	br.mu.Unlock()

	rec := postCmd(t, h, marotte.ClientCommand{
		Type: "switch_model", ChatID: "c1", Payload: json.RawMessage(`{"model":"review-marker-pick"}`),
	})

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
	}
	got := logs.String()
	if !strings.Contains(got, "the session refused the swap") {
		t.Fatalf("log has no refused-swap line\nlog:\n%s", got)
	}
	if strings.Contains(got, "review-marker") {
		t.Errorf("log quotes the refused pick\nlog:\n%s", got)
	}
}

// A saved model the account no longer serves is withheld at the door, or cleared after a load, without the log
// naming it. Not parallel: it swaps the slog default.
func TestOpenBridge_AnUnservedSavedModelIsLoggedWithoutIt(t *testing.T) {
	cases := map[string]func(c *marotte.Chat){
		"withheld at the door": func(c *marotte.Chat) { c.ServedModelIDs = []string{"fake-model"} },
		"dropped by the load":  func(c *marotte.Chat) { c.RecordSession("sess_saved"); c.TurnCount = 1 },
	}
	for name, seed := range cases {
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			h, cs, rb := newRecordingStartHub(t)
			rb.catalog = []marotte.SessionModel{{ID: "fake-model"}}
			_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
				c.Name, c.Model = "A", "review-marker-saved"
				seed(c)
				return true
			})

			if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
				t.Fatalf("OpenBridge: %v", err)
			}

			got := logs.String()
			if !strings.Contains(got, "model") {
				t.Fatalf("log has no line about the unserved model\nlog:\n%s", got)
			}
			if strings.Contains(got, "review-marker") {
				t.Errorf("log quotes the saved model\nlog:\n%s", got)
			}
		})
	}
}
