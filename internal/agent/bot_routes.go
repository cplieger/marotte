package agent

import (
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/bot"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
)

const (
	msgNoBot         = "This chat is not a Bot."
	msgBotUnreadable = "Couldn't read this Bot"
	msgMemoryOff     = "This Bot's memory is off."
	msgNoMemory      = "Couldn't read this Bot's memory"
)

func (rt *Runtime) registerBotRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/bots/rule-catalog", handleRuleCatalog)
	mux.HandleFunc("GET /api/bots/{id}/setup", rt.handleBotSetup)
	mux.HandleFunc("GET /api/bots/{id}/memory", rt.handleBotMemory)
	mux.HandleFunc("POST /api/bots/{id}/rules/test", rt.handleRuleTest)
	mux.HandleFunc("GET /api/bots/{id}/export", rt.handleBotExport)
	mux.HandleFunc("POST /api/bots/{id}/import", rt.handleBotImport)
}

// handleBotSetup serves GET /api/bots/{id}/setup: the Bot's setup from its record, with its memory file's size and last
// write whenever the file exists, memory on or off, since a delete removes it either way, and the rule engine's
// in-memory facts on it. It stats the file and reads none of it.
func (rt *Runtime) handleBotSetup(w http.ResponseWriter, r *http.Request) {
	c, ok := rt.botRecord(w, r)
	if !ok {
		return
	}
	out := c.BotSetup()
	out.Engine = rt.botEngine(marotte.ChatID(c.ID))
	stat, found, err := bot.StatMemory(c, rt.coord.botPaths)
	if err != nil {
		httpreply.ServerError(w, msgNoMemory, err)
		return
	}
	if found {
		out.MemoryFile = &marotte.BotMemoryStat{Bytes: stat.Bytes, UpdatedAt: stat.UpdatedAt.UnixMilli()}
	}
	httpserver.WriteJSON(w, out)
}

// botEngine is the rule engine's in-memory facts on id; zero before the engine is wired.
func (rt *Runtime) botEngine(id marotte.ChatID) marotte.BotEngine {
	if rt.rules == nil {
		return marotte.BotEngine{}
	}
	st := rt.rules.Status(id)
	var out marotte.BotEngine
	if !st.WriteFailingSince.IsZero() {
		out.State, out.Since = marotte.BotEngineWriteFailing, st.WriteFailingSince.UnixMilli()
	}
	if !st.CeilingUntil.IsZero() {
		out.CeilingUntil = st.CeilingUntil.UnixMilli()
	}
	for _, p := range st.Looks {
		out.Looks = append(out.Looks, marotte.BotLookProblem{
			Rule: p.Rule, Trigger: p.Trigger, Reason: p.Reason, Since: p.Since.UnixMilli(),
		})
	}
	return out
}

// handleBotMemory serves GET /api/bots/{id}/memory: the Bot's notes, empty before its file exists, 404 while memory is
// off whatever the file holds.
func (rt *Runtime) handleBotMemory(w http.ResponseWriter, r *http.Request) {
	c, ok := rt.botRecord(w, r)
	if !ok {
		return
	}
	if !c.Bot.Memory {
		httpreply.NotFound(w, msgMemoryOff)
		return
	}
	read, _, err := bot.ReadMemory(c, rt.coord.botPaths)
	if err != nil {
		httpreply.ServerError(w, msgNoMemory, err)
		return
	}
	httpserver.WriteJSON(w, marotte.BotMemoryText{Text: read.Text, Bytes: read.Bytes, UpdatedAt: unixMilliOrZero(&read)})
}

// botRecord reads the {id} path value's record, answering 400 for an id that is no chat id, 500 for a header the
// store cannot read, and 404 only for no record or a chat with no bot block; false means the reply is written.
func (rt *Runtime) botRecord(w http.ResponseWriter, r *http.Request) (*marotte.Chat, bool) {
	return rt.lookupBot(w, r, func() { httpreply.NotFound(w, msgNoBot) })
}

// botFileRecord is botRecord with its 404 refused under code bot_not_found, as the Bot file routes answer it.
func (rt *Runtime) botFileRecord(w http.ResponseWriter, r *http.Request) (*marotte.Chat, bool) {
	return rt.lookupBot(w, r, func() { httpreply.Refuse(w, r, http.StatusNotFound, codeBotNotFound, msgNoBot) })
}

func (rt *Runtime) lookupBot(w http.ResponseWriter, r *http.Request, notFound func()) (*marotte.Chat, bool) {
	id := r.PathValue("id")
	if !ids.ValidChatID(id) {
		httpreply.BadRequest(w, ids.ErrMsgInvalidChatID)
		return nil, false
	}
	c, found, err := rt.chatStore.Lookup(r.Context(), marotte.ChatID(id))
	if err != nil {
		httpreply.ServerError(w, msgBotUnreadable, err)
		return nil, false
	}
	if !found || c.Bot == nil {
		notFound()
		return nil, false
	}
	return c, true
}

// unixMilliOrZero is the file's last write in unix ms, 0 before the file exists.
func unixMilliOrZero(read *bot.MemoryRead) int64 {
	if read.UpdatedAt.IsZero() {
		return 0
	}
	return read.UpdatedAt.UnixMilli()
}
