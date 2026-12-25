package command

import (
	"context"
	"net/http"
	"testing"

	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/marotte"
)

// TestFromProgram_IsHeldToThePagesRules: a program's command that did not come over HTTP is named and refused like one
// that did.
func TestFromProgram_IsHeldToThePagesRules(t *testing.T) {
	d := New()
	var ran []*marotte.ClientCommand
	for _, kind := range []marotte.CommandType{marotte.CmdPrompt, marotte.CmdPermissionResponse} {
		d.register(kind, func(_ context.Context, cmd *marotte.ClientCommand) (any, error) {
			ran = append(ran, cmd)
			return nil, nil
		})
	}
	for _, c := range []struct {
		cmd    marotte.ClientCommand
		status int
		reason string
	}{
		{marotte.ClientCommand{Type: marotte.CmdPermissionResponse, ChatID: "c1"}, http.StatusForbidden, apicaller.ReasonOwnerOnly},
		{marotte.ClientCommand{Type: marotte.CmdPrompt, ChatID: "../x"}, http.StatusBadRequest, ""},
		{marotte.ClientCommand{Type: "no_such", ChatID: "c1"}, http.StatusBadRequest, ""},
	} {
		_, err := d.FromProgram(t.Context(), &c.cmd)
		if status, reason, ok := StatusOf(err); !ok || status != c.status || reason != c.reason {
			t.Errorf("%s in %q = %v, want %d %q", c.cmd.Type, c.cmd.ChatID, err, c.status, c.reason)
		}
	}
	if len(ran) != 0 {
		t.Fatalf("refused commands ran: %+v", ran)
	}
	body, err := d.FromProgram(t.Context(), &marotte.ClientCommand{Type: marotte.CmdPrompt, ChatID: "c1", Caller: "  Ani\nmap "})
	if err != nil || body == nil {
		t.Fatalf("prompt = %v, %v; want the plain ok", body, err)
	}
	if got := ran[0].From; got == nil || got.Label != "Ani map" {
		t.Errorf("sender = %+v, want the cleaned label", got)
	}
}
