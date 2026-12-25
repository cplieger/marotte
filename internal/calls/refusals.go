package calls

import (
	"log/slog"
	"net/http"

	"github.com/cplieger/go/api"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/rpcerr"
)

// The refusals of calls that change a chat. The first ones are the core's reasons (command.StatusOf) under the same
// name; the last four stand for what the core refuses with a status and a sentence alone.
var (
	noSuchChat  = api.Code{Name: "chat_not_found", Status: http.StatusNotFound, About: "No chat has this id."}
	chatClosed  = api.Code{Name: "chat_closed", Status: http.StatusGone, About: "The chat was closed. A person can open it again on the page."}
	noSuchTurn  = api.Code{Name: "turn_not_found", Status: http.StatusNotFound, About: "The chat has no such turn; a rewind may have taken it."}
	idInUse     = api.Code{Name: "id_in_use", Status: http.StatusConflict, About: "This message_id went out with other words. Make a new one for each new message."}
	queueFull   = api.Code{Name: "full", Status: http.StatusConflict, About: "Too many messages wait in this chat. Wait until some are read."}
	starting    = api.Code{Name: "starting", Status: http.StatusConflict, About: "The chat is starting its reply. Send again in a moment."}
	resent      = api.Code{Name: "resent", Status: http.StatusConflict, About: "marotte sent this message again by itself after a sign-in. Nothing more to do."}
	promptOnly  = api.Code{Name: "prompt_only", Status: http.StatusConflict, About: "This text cannot join a running reply. Send it with when: after."}
	noTurn      = api.Code{Name: "no_turn", Status: http.StatusConflict, About: "The chat runs no reply this could join."}
	botDraft    = api.Code{Name: "bot_draft", Status: http.StatusConflict, About: "This Bot was not started yet. A person starts it on the page."}
	tabsFull    = api.Code{Name: "tabs_full", Status: http.StatusConflict, About: "No more chats can be open at once. Close one first."}
	unreadable  = api.Code{Name: "chat_unreadable", Status: http.StatusServiceUnavailable, About: "The chat's file could not be read. Nothing was done."}
	still       = api.Code{Name: "still_applying", Status: http.StatusGatewayTimeout, About: "Kiro has not answered yet. The change takes effect when it does; read the chat to see."}
	ownerOnly   = api.Code{Name: "owner_only", Status: http.StatusForbidden, About: "Only a person can do this, on marotte's page."}
	notAccepted = api.Code{Name: "not_accepted", Status: http.StatusBadRequest, About: "Something in the request cannot be taken; the message says what."}
	notNow      = api.Code{Name: "not_now", Status: http.StatusConflict, About: "The chat's state does not allow this now; the message says why."}
	tooLong     = api.Code{Name: "too_long", Status: http.StatusRequestEntityTooLarge, About: "The message says what is too long or too many."}
	unavailable = api.Code{Name: "unavailable", Status: http.StatusServiceUnavailable, About: "Kiro or marotte's storage did not answer. Read the chat to see what was done; marotte's log says why."}
)

// changing are the refusals every call that changes a chat can give.
var changing = []api.Code{
	noSuchChat, chatClosed, idInUse, queueFull, starting, resent, promptOnly, noTurn, botDraft, tabsFull, unreadable, still,
	ownerOnly, notAccepted, notNow, tooLong, unavailable,
}

// byReason finds a refusal by the core's reason.
var byReason = func() map[string]api.Code {
	out := map[string]api.Code{"session_closed": chatClosed}
	for _, c := range changing {
		out[c.Name] = c
	}
	return out
}()

// refusal names an error of the core. A nil answer leaves it an internal error, whose text goes to the log alone.
func refusal(err error) *api.Error {
	status, reason, ok := command.StatusOf(err)
	if !ok {
		return nil
	}
	if code, ok := byReason[reason]; ok {
		return api.Refuse(code, "")
	}
	text := rpcerr.Text(err)
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return api.Refuse(notAccepted, text)
	case http.StatusNotFound:
		return api.Refuse(noSuchChat, "")
	case http.StatusConflict:
		return api.Refuse(notNow, text)
	case http.StatusRequestEntityTooLarge:
		return api.Refuse(tooLong, text)
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		// The text can carry a path or an engine's own words, so it goes to the log alone.
		slog.Warn("a call failed on something it needs", "status", status, "reason", reason, "error", text)
		return api.Refuse(unavailable, "")
	}
	return nil
}
