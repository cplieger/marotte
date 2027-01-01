package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
)

func (s *Server) handleSteering(w http.ResponseWriter, r *http.Request) {
	path := s.steering.CustomPath()
	switch r.Method {
	case http.MethodGet:
		handleSteeringGet(w, r, path)
	case http.MethodPut:
		handleSteeringPut(w, r, path)
	default:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPut)
	}
}

// handleBotGuide serves GET /api/bots/guide?chat=: how the agent of that chat sets up a Bot, as plain text.
func (s *Server) handleBotGuide(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("chat")
	if !ids.ValidChatID(id) {
		httpreply.BadRequest(w, ids.ErrMsgInvalidChatID)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, s.steering.BotGuide(marotte.ChatID(id))) //nolint:gosec // G705: plain text, and ValidChatID leaves no markup in id.
}

// maxSteeringBytes caps the custom.md read so a runaway file cannot pin memory.
const maxSteeringBytes = 1 << 20

// msgSteeringUnreadable is a steering read's answer when custom.md exists and could not be
// read: unreadable, and nothing was written over it.
const msgSteeringUnreadable = "custom.md could not be read, so your instructions were not overwritten"

// msgSteeringConflict is the 409, answered with the fresh token and the document
// beside it so the reader's box can be re-seeded from the refusal itself.
const msgSteeringConflict = "custom.md changed since you loaded it, so your text was not saved"

// msgSteeringIfMatchRequired is the 428: no validator token was offered, so this
// write cannot be told from one that would overwrite a newer document.
const msgSteeringIfMatchRequired = "If-Match is required to save custom.md"

const (
	headerETag    = "ETag"
	headerIfMatch = "If-Match"
)

// steeringAbsentETag is the token for "no file at custom.md", a real state (an empty document
// is stored as an absent file), so a fresh volume's first save has a token to send.
const steeringAbsentETag = `"absent"`

// steeringDocBody is the GET's payload. ETag is the save token, the identity representation's
// strong tag, which If-Match matches as a current representation's (RFC 9110 section 13.1.1).
// The ETag header is no carrier for it: a gzip-coded answer gets a distinct, weak tag there
// (section 8.8.3.3), and a weak tag never passes If-Match.
type steeringDocBody struct {
	Content string `json:"content"`
	ETag    string `json:"etag"`
}

// steeringConflictBody is the 409 payload: marotte's error envelope plus the two
// values the client needs to recover without a second round trip.
type steeringConflictBody struct {
	Error   string `json:"error"`
	ETag    string `json:"etag"`
	Content string `json:"content"`
}

// steeringSaveBody is a PUT's 200 payload: the ack plus the token for what the write left on
// disk. "" means no token could be read, and the caller keeps what it had. No ETag header: the
// stored document is not the request content (RFC 9110 section 9.3.4).
type steeringSaveBody struct {
	ETag string `json:"etag"`
	OK   bool   `json:"ok"`
}

// An ABSENT file is an empty document. It does NOT fail open (a save PUTs the whole textarea, so an
// empty answer for an unreadable file lets the first keystroke replace it). OpenRegularNoFollow refuses
// symlinks and FIFOs.
func steeringDoc(ctx context.Context, path string) (content, etag string, err error) {
	// Absolute because OpenRegularNoFollow requires it.
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	f, info, err := filesafe.OpenRegularNoFollow(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", steeringAbsentETag, nil
		}
		return "", "", err
	}
	defer func() { _ = f.Close() }()
	data, err := filesafe.ReadBoundedFile(ctx, f, maxSteeringBytes)
	if err != nil {
		return "", "", err
	}
	return string(data), steeringETag(info), nil
}

// Two same-length writes inside one timestamp tick share a token, failing toward accepting the
// second.
func steeringETag(info fs.FileInfo) string {
	return fmt.Sprintf("%q", strconv.FormatInt(info.ModTime().UnixNano(), 10)+"-"+strconv.FormatInt(info.Size(), 10))
}

func handleSteeringGet(w http.ResponseWriter, r *http.Request, path string) {
	content, etag, err := steeringDoc(r.Context(), path)
	if err != nil {
		httpreply.ServerError(w, msgSteeringUnreadable, err)
		return
	}
	w.Header().Set(headerETag, etag)
	httpserver.WriteJSON(w, steeringDocBody{Content: content, ETag: etag})
}

// steeringWriteAllowed gates a save on the caller's If-Match token, the document's whole
// concurrency control: another device or an agent may edit custom.md. The token is compared
// strongly against the stored document's, whatever coding the caller's GET was answered in.
func steeringWriteAllowed(w http.ResponseWriter, r *http.Request, path string) bool {
	if len(entityTags(r.Header, headerIfMatch)) == 0 {
		httpserver.WriteJSONStatus(w, http.StatusPreconditionRequired,
			httpreply.ErrorJSON(msgSteeringIfMatchRequired))
		return false
	}
	content, etag, err := steeringDoc(r.Context(), path)
	if err != nil {
		httpreply.ServerError(w, msgSteeringUnreadable, err)
		return false
	}
	if ifMatchHolds(r, etag) {
		return true
	}
	httpserver.WriteJSONStatus(w, http.StatusConflict, steeringConflictBody{
		Error:   msgSteeringConflict,
		ETag:    etag,
		Content: content,
	})
	return false
}

// savedSteeringETag is the token for what the write left on disk, "" when it cannot be read.
func savedSteeringETag(r *http.Request, path string) string {
	_, etag, err := steeringDoc(r.Context(), path)
	if err != nil {
		slog.Warn("steering: saved, but the validator token could not be read back",
			"path", path, "error", logsafe.Field(err.Error()))
		return ""
	}
	return etag
}

func handleSteeringPut(w http.ResponseWriter, r *http.Request, path string) {
	var body struct {
		Content string `json:"content"`
	}
	if err := httpserver.DecodeJSONInto(w, r, &body, httpserver.MaxJSONBody); err != nil {
		httpreply.BadRequest(w, "bad request")
		return
	}
	if !steeringWriteAllowed(w, r, path) {
		return
	}
	// Whitespace-only content removes the file; kiro-cli would otherwise load an empty file.
	if strings.TrimSpace(body.Content) == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			httpreply.InternalError(w, err)
			return
		}
		httpserver.WriteJSON(w, steeringSaveBody{OK: true, ETag: steeringAbsentETag})
		return
	}
	if r.Context().Err() != nil {
		return
	}
	// A non-nil error means the content did NOT land (500); res.Durable==false means it landed
	// with the dir fsync unconfirmed (the library already warned).
	res, err := filesafe.WriteFile(r.Context(), path, []byte(body.Content),
		filesafe.WithMode(0o600), filesafe.WithMkdirMode(0o700))
	if err != nil {
		httpreply.InternalError(w, err)
		return
	}
	if !res.Durable {
		slog.Warn("steering: saved but parent-dir fsync unconfirmed; not guaranteed durable across an immediate crash",
			"path", path)
	}
	httpserver.WriteJSON(w, steeringSaveBody{OK: true, ETag: savedSteeringETag(r, path)})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		httpserver.WriteJSON(w, s.effectiveSettings())
	case http.MethodPatch:
		s.handleSettingsWrite(w, r)
	default:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPatch)
	}
}

// effectiveSettings answers the GET and a PATCH alike: the settings, what kiro-cli resolves, and which additional
// directories are not granted now. While the settings cannot be read it serves the defaults, and a PATCH fails.
func (s *Server) effectiveSettings() marotte.EffectiveSettings {
	e := s.settings.Effective()
	fillKiroDefaults(&e, s.kiroDefaults)
	_, _, e.AdditionalDirectoriesRefused = settings.AgentDirs{Workspace: s.workDir, Config: s.configDir}.Assess(e.AdditionalDirectories)
	e.ToolCatalogURLPending = e.ToolCatalogURL != s.toolCatalogURL
	return e
}

// fillKiroDefaults reports kiro-cli's hooks.showStatus, its saved effort level and fallback per model, the account's
// model picker lists, its device Memory choice and its resolution for the three-state settings left unset; a chosen
// value is never shadowed by one.
func fillKiroDefaults(e *marotte.EffectiveSettings, defaults kiroDefaultsReader) {
	if defaults == nil {
		return
	}
	e.HookStatusShown = defaults.HookStatusShown()
	e.EffortDefaults = defaults.EffortDefaults()
	e.ModelFallbacks = defaults.ModelFallbacks()
	e.ModelPicker = defaults.ModelPicker()
	e.Memory = defaults.DeviceMemory()
	for key, d := range defaults.KiroDefaults() {
		if key == settings.KeyWorkValidation && e.WorkValidation == settings.FeatureFollowKiro {
			e.KiroDefaults[key] = d
		}
	}
}

// tellsTheEngine lets what follows a save come after a call of next that has saved.
func (s *Server) tellsTheEngine(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if changed, saved := s.settings.TakeLanded(); saved {
			s.agent.SettingsWritten(durable.Context(r.Context()), changed)
		}
	})
}

// handleSettingsWrite saves the patch and answers the effective settings.
func (s *Server) handleSettingsWrite(w http.ResponseWriter, r *http.Request) {
	var patch map[string]json.RawMessage
	if err := httpserver.DecodeJSONInto(w, r, &patch, httpserver.MaxJSONBody); err != nil {
		httpreply.BadRequest(w, "invalid json")
		return
	}
	for _, key := range []string{settings.KeySettingsEpoch, settings.KeySettingsRevision} {
		if _, ok := patch[key]; ok {
			httpreply.BadRequest(w, key+" is counted by the server and cannot be written")
			return
		}
	}
	keys := slices.Sorted(maps.Keys(patch))
	if unknown := settings.UnknownKeys(keys); len(unknown) > 0 {
		httpreply.BadRequest(w, "not a marotte setting: "+strings.Join(unknown, ", "))
		return
	}
	if owned := settings.OwnerKeys(keys); len(owned) > 0 && refuseProgram(w, r,
		strings.Join(owned, ", ")+" can be changed only from marotte's page; a program cannot change them") {
		return
	}
	who := settings.ByPage
	if apicaller.Is(r) {
		who = settings.ByProgram
	}
	changed, err := s.settings.Patch(r.Context(), who, patch)
	if refused, ok := errors.AsType[settings.RefusedError](err); ok {
		httpreply.BadRequest(w, refused.Error())
		return
	}
	if err != nil {
		httpreply.ServerError(w, "the settings could not be saved, see marotte's log", err)
		return
	}
	httpserver.WriteJSON(w, s.effectiveSettings())
	// Durable: the save landed, so a closed tab must not leave bridges on the old values.
	s.agent.SettingsWritten(durable.Context(r.Context()), changed)
}
