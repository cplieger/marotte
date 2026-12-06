package command

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/marotte"
)

type fakeContextEditor struct {
	err   error
	edits []marotte.EditContextCommand
}

func (f *fakeContextEditor) EditContext(
	_ context.Context, _ marotte.ChatID, edit marotte.EditContextCommand,
) (marotte.EditContextResult, error) {
	f.edits = append(f.edits, edit)
	return marotte.EditContextResult{Lines: []marotte.ContextFileLine{{Message: "ok", Success: true}}}, f.err
}

func editContextCmd(payload string) *marotte.ClientCommand {
	return &marotte.ClientCommand{Type: marotte.CmdEditContext, ChatID: "c1", Payload: json.RawMessage(payload)}
}

func TestCmdEditContext_RefusesABadPayload(t *testing.T) {
	many, _ := json.Marshal(make([]string, marotte.MaxContextPaths+1))
	for _, tc := range []struct{ name, payload string }{
		{"not json", `{`},
		{"an unknown subcommand", `{"subcommand":"frob","paths":["a"]}`},
		{"no subcommand", `{"paths":["a"]}`},
		{"an add with no paths", `{"subcommand":"add"}`},
		{"a remove with no paths", `{"subcommand":"remove","paths":[]}`},
		{"a blank path", `{"subcommand":"add","paths":["  "]}`},
		{"a path past PATH_MAX", `{"subcommand":"add","paths":["` + strings.Repeat("a", maxContextPathBytes+1) + `"]}`},
		{"more paths than the cap", `{"subcommand":"add","paths":` + strings.ReplaceAll(string(many), `""`, `"a"`) + `}`},
		{"a clear with paths", `{"subcommand":"clear","paths":["a"]}`},
		{"a show with force", `{"subcommand":"show","force":true}`},
		{"a remove with force", `{"subcommand":"remove","paths":["a"],"force":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ed := &fakeContextEditor{}

			_, err := cmdEditContext(t.Context(), ed, editContextCmd(tc.payload))

			if code, _, _ := StatusOf(err); code != http.StatusBadRequest {
				t.Errorf("status = %d (%v), want 400", code, err)
			}
			if len(ed.edits) != 0 {
				t.Errorf("the editor ran %+v, want no call", ed.edits)
			}
		})
	}
	t.Run("no chat", func(t *testing.T) {
		ed := &fakeContextEditor{}
		cmd := editContextCmd(`{"subcommand":"show"}`)
		cmd.ChatID = ""

		_, err := cmdEditContext(t.Context(), ed, cmd)

		if code, _, _ := StatusOf(err); code != http.StatusBadRequest || len(ed.edits) != 0 {
			t.Errorf("status = %d, %d edits; want 400 and none", code, len(ed.edits))
		}
	})
}

func TestCmdEditContext_PassesAValidEditAndItsAnswer(t *testing.T) {
	for _, payload := range []string{
		`{"subcommand":"add","paths":["a","b"],"force":true}`,
		`{"subcommand":"remove","paths":["a"]}`,
		`{"subcommand":"clear"}`,
		`{"subcommand":"show"}`,
	} {
		ed := &fakeContextEditor{}

		out, err := cmdEditContext(t.Context(), ed, editContextCmd(payload))

		var want marotte.EditContextCommand
		_ = json.Unmarshal([]byte(payload), &want)
		if err != nil || len(ed.edits) != 1 || ed.edits[0].Subcommand != want.Subcommand ||
			len(ed.edits[0].Paths) != len(want.Paths) || ed.edits[0].Force != want.Force {
			t.Errorf("%s: err %v, edits %+v; want one %+v", payload, err, ed.edits, want)
		}
		if res, ok := out.(marotte.EditContextResult); !ok || len(res.Lines) != 1 {
			t.Errorf("%s: answered %#v, want the editor's result", payload, out)
		}
	}
}

// A program may show, remove or clear a pin but never add one, forced or not.
func TestCmdEditContext_RefusesAProgramsAdd(t *testing.T) {
	for _, payload := range []string{
		`{"subcommand":"add","paths":["../secret.env"]}`,
		`{"subcommand":"add","paths":["a"],"force":true}`,
	} {
		ed := &fakeContextEditor{}
		cmd := editContextCmd(payload)
		cmd.From = &marotte.Caller{}

		_, err := cmdEditContext(t.Context(), ed, cmd)

		if code, reason, _ := StatusOf(err); code != http.StatusForbidden || reason != apicaller.ReasonOwnerOnly || len(ed.edits) != 0 {
			t.Errorf("%s: got %d %q with %d edits, want 403 owner_only and none", payload, code, reason, len(ed.edits))
		}
	}
	for _, payload := range []string{`{"subcommand":"remove","paths":["a"]}`, `{"subcommand":"clear"}`, `{"subcommand":"show"}`} {
		ed := &fakeContextEditor{}
		cmd := editContextCmd(payload)
		cmd.From = &marotte.Caller{}
		if _, err := cmdEditContext(t.Context(), ed, cmd); err != nil || len(ed.edits) != 1 {
			t.Errorf("%s from a program: err %v, %d edits; want it run", payload, err, len(ed.edits))
		}
	}
}

var errUnreadableRecord = errors.New("chat record could not be read")

func TestCmdEditContext_MapsTheEditorsRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		reason string
		want   error
	}{
		{"a chat with no record", ErrChatNotFound, http.StatusNotFound, "", ErrChatNotFound},
		{"a started Bot", ErrBotContextOwned, http.StatusConflict, "bot_context", ErrBotContextOwned},
		{"a draft Bot", BotDraftRefusal(&marotte.Chat{Bot: &marotte.Bot{}}), http.StatusConflict, reasonBotDraft, marotte.ErrBotDraft},
		{"a session that would not open", errors.New("door: load refused by kiro-cli internals"), http.StatusBadGateway, "", errContextNoSession},
		{"an unreadable record", StatusError(http.StatusServiceUnavailable, errUnreadableRecord), http.StatusServiceUnavailable, "", errUnreadableRecord},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cmdEditContext(t.Context(), &fakeContextEditor{err: tc.err}, editContextCmd(`{"subcommand":"clear"}`))

			code, reason, _ := StatusOf(err)
			if code != tc.status || reason != tc.reason || !errors.Is(err, tc.want) {
				t.Errorf("got %d %q %v, want %d %q %v", code, reason, err, tc.status, tc.reason, tc.want)
			}
		})
	}
}
