package agent

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/botfile"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

// botImportsPerMinute is Import's rate per Bot, one keyed bucket on the chat id: each call can read outside state.
const botImportsPerMinute = 10

const (
	codeBotDraft    errcode.Code = "bot_draft"
	codeBotNotDraft errcode.Code = "bot_not_draft"
	codeBotNotFound errcode.Code = "bot_not_found"
	codeNoModels    errcode.Code = "no_models"

	msgExportQuery     = "Export takes no options"
	msgExportDraft     = "Create the Bot first to export it"
	msgImportStarted   = "This Bot is already created. Import the file into a new Bot."
	msgTooManyImports  = "Too many imports in a minute."
	msgImportType      = "Send the Bot file as application/json"
	msgImportUnread    = "Couldn't read this file"
	msgImportRefused   = "This file can't be imported as it is."
	msgImportNoModels  = "The agent engine is starting. Try again in a moment."
	msgSupervisedKept  = "This file turns Supervised off. It stays on until you turn it off here."
	msgEffortNoSetting = "no effort setting"
	msgDefaultModel    = "the default model"

	msgModelNotOffered  = "This file's model, %s, is not on your plan here, so this Bot uses %s. Pick another above."
	msgEffortNotOffered = "This model does not offer the file's effort, %s, so it uses %s."
)

// msgImportTooLarge names botfile.MaxFileBytes in MB, so the sentence follows the bound.
var msgImportTooLarge = fmt.Sprintf("This file is over %d MB, more than this marotte imports.", botfile.MaxFileBytes>>20)

// handleBotExport serves GET /api/bots/{id}/export: a started Bot's Bot file as a download, encoded from its record.
func (rt *Runtime) handleBotExport(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		httpreply.BadRequest(w, msgExportQuery)
		return
	}
	c, ok := rt.botFileRecord(w, r)
	if !ok {
		return
	}
	if c.Bot.StartedAt == 0 {
		httpreply.Refuse(w, r, http.StatusConflict, codeBotDraft, msgExportDraft)
		return
	}
	f := botfile.FromRecord(c)
	w.Header().Set("Content-Disposition", chat.ExportDisposition(c.Name, marotte.ChatID(c.ID), ".marotte-bot.json"))
	w.Header().Set("Cache-Control", "no-store")
	httpreply.WriteRawJSON(w, botfile.Encode(&f))
}

// handleBotImport serves POST /api/bots/{id}/import: a Bot file read into what a draft would take, writing nothing.
func (rt *Runtime) handleBotImport(w http.ResponseWriter, r *http.Request) {
	draft, ok := rt.botFileRecord(w, r)
	if !ok {
		return
	}
	if draft.Bot.StartedAt != 0 {
		httpreply.Refuse(w, r, http.StatusConflict, codeBotNotDraft, msgImportStarted)
		return
	}
	if ok, wait := rt.botImports.Allow(draft.ID); !ok {
		httpreply.TooManyRequests(w, msgTooManyImports, wait)
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != httpreply.MIMETypeJSON {
		httpserver.WriteJSONStatus(w, http.StatusUnsupportedMediaType, httpreply.ErrorJSON(msgImportType))
		return
	}
	served, known := rt.ServedModelIDs(r.Context())
	if !known || len(served) == 0 {
		httpreply.Refuse(w, r, http.StatusServiceUnavailable, codeNoModels, msgImportNoModels)
		return
	}
	httpserver.LimitBody(w, r, botfile.MaxFileBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			httpserver.WriteJSONStatus(w, http.StatusRequestEntityTooLarge, httpreply.ErrorJSON(msgImportTooLarge))
			return
		}
		httpreply.BadRequest(w, msgImportUnread)
		return
	}
	f, errs := botfile.Decode(data)
	if len(errs) == 0 {
		errs = botfile.Check(&f, command.ValidateBotFields, command.ValidateRuleSpec)
	}
	if len(errs) > 0 {
		slog.Info("bot import refused", "chat_id", draft.ID, "bytes", len(data), "first_field", errs[0].Field, "errors", len(errs))
		httpreply.BadRequestFields(w, msgImportRefused, fieldErrors(errs))
		return
	}
	notices := rt.coord.normalizeImport(draft, &f, served)
	if rt.gitAccounts != nil {
		if accounts, read := rt.gitAccounts(); read {
			notices = append(notices, botfile.MissingAccounts(&f, accounts)...)
		}
	}
	httpserver.WriteJSON(w, botfile.ImportAnswer{File: f, Notices: notices})
}

// normalizeImport changes f to what the draft takes, never refusing it: a model the plan does not serve becomes the
// draft's, the effort is decided as a model switch landing decides it, Supervised stays on, and every rule that widens
// what a Bot does is turned off. Each change is a notice at its field.
func (bc *bridgeCoordinator) normalizeImport(draft *marotte.Chat, f *botfile.File, served []string) []botfile.Notice {
	var notices []botfile.Notice
	switch {
	case f.Model == "":
		f.Model = draft.NextModel()
	case !slices.Contains(served, f.Model):
		named := f.Model
		f.Model = draft.NextModel()
		uses := msgDefaultModel
		if f.Model != "" {
			uses = bc.catalog.nameOf(f.Model)
		}
		text := fmt.Sprintf(msgModelNotOffered, named, uses)
		notices = append(notices, botfile.Notice{Field: "model", Code: botfile.NoticeModel, Text: text})
	}
	in := bc.effortInputFor(draft, f.Model, marotte.EffortLevel(f.Effort))
	d := resolveEffort(&in)
	f.Effort = d.pref
	if d.unoffered != "" {
		uses := d.pref
		if uses == "" {
			uses = msgEffortNoSetting
		}
		text := fmt.Sprintf(msgEffortNotOffered, d.unoffered, uses)
		notices = append(notices, botfile.Notice{Field: "effort", Code: botfile.NoticeEffort, Text: text})
	}
	if !f.Supervised && draft.SupervisedMode {
		f.Supervised = true
		notices = append(notices, botfile.Notice{Field: "supervised", Code: botfile.NoticeSupervised, Text: msgSupervisedKept})
	}
	return append(notices, botfile.TurnOffWidening(f)...)
}

// fieldErrors is errs in a 400's fields, in their order.
func fieldErrors(errs []rule.FieldError) []httpreply.FieldError {
	out := make([]httpreply.FieldError, len(errs))
	for i, e := range errs {
		out[i] = httpreply.FieldError{Field: e.Field, Error: e.Error}
	}
	return out
}
