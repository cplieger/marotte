package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"slices"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
)

// RegisterRoutes wires the MCP config endpoints: GET/POST /api/mcp (list masked with the count of
// record entries that could not be read as `unreadable` and, while the last read of KAS's file was
// refused, its hint as `kas_unreadable`; create), POST
// /api/mcp/import (every server of a pasted README block), GET, PUT and DELETE
// /api/mcp/identity-provider (the organization provider with its live sign-in status), and GET
// (masked), PUT (keeps "***" values), PATCH ({"enabled": bool}) and DELETE on /api/mcp/{id}.
func (s *Store) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/mcp", s.handleCollection)
	mux.HandleFunc("/api/mcp/import", s.handleImport)
	mux.HandleFunc("/api/mcp/identity-provider", s.handleIdentityProvider)
	mux.HandleFunc("/api/mcp/", s.handleOne)
}

// IdentityProviderResponse is GET /api/mcp/identity-provider's reply. Config is nil when no provider is configured;
// Unreadable says the record holds one marotte could not read, still in force. Subject stamps Status.
type IdentityProviderResponse struct {
	Config     *IdentityProvider                  `json:"config"`
	Subject    *marotte.SubjectStamp              `json:"subject,omitempty"`
	Status     marotte.MCPIdentityProviderPayload `json:"status"`
	Unreadable bool                               `json:"unreadable,omitempty"`
}

// handleIdentityProvider serves the organization provider: GET it with its status, PUT one (200 with the stored
// provider, 400 with field errors, 500 when the previous sign-in could not be deleted), DELETE it (200, also when
// none was set; 500 when the sign-in could not be deleted).
func (s *Store) handleIdentityProvider(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		httpserver.WriteJSON(w, s.identityProviderView(r.Context()))
	case http.MethodPut:
		var in IdentityProvider
		if !httpreply.DecodeJSON(w, r, &in) {
			return
		}
		saved, err := s.putIdentityProvider(r.Context(), &in)
		if err != nil {
			s.writeErr(w, err)
			return
		}
		httpserver.WriteJSON(w, servedIdentityProvider(saved))
	case http.MethodDelete:
		if err := s.deleteIdentityProvider(r.Context()); err != nil {
			s.writeErr(w, err)
			return
		}
		httpserver.OK(w)
	default:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPut, http.MethodDelete)
	}
}

func (s *Store) identityProviderView(ctx context.Context) IdentityProviderResponse {
	cfg, unreadable := s.getIdentityProvider()
	out := IdentityProviderResponse{Config: servedIdentityProvider(cfg), Unreadable: unreadable}
	s.mu.RLock()
	status := s.identityProviderStatus
	s.mu.RUnlock()
	if status != nil {
		out.Status, out.Subject = status(ctx, cfg)
	}
	return out
}

// handleImport handles POST /api/mcp/import: translate a pasted publisher block
// (or a single publisher-shaped server object) and create every server in it.
//
// 200 {"results":[{"name","outcome"}],"notes":[...]} on success. `notes` carries
// what the translation had to say about keys marotte recognises and cannot
// store, and about a name it had to adjust — so an accepted `timeout` does not
// read as a silently-dropped field.
func (s *Store) handleImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	var raw json.RawMessage
	if !httpreply.DecodeJSON(w, r, &raw) {
		return
	}
	req, err := parseImportBody(raw)
	if err != nil {
		slog.Debug("mcp: import parse failed", "error", err)
		writeValidationErr(w, err)
		return
	}
	results, err := s.importServers(r.Context(), req)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.handOffClientSecrets(r.Context(), req)
	noteMissingClientSecrets(req, results)
	httpserver.WriteJSON(w, map[string]any{"results": results, "notes": req.notes})
}

// noteMissingClientSecrets notes each client-credentials server the paste created with no secret: kiro-cli cannot
// get it a token until one is added. A server the paste found configured may already hold one.
func noteMissingClientSecrets(req *importRequest, results []importResult) {
	for _, sv := range req.servers {
		if _, pasted := req.clientSecrets[sv]; pasted || sv.OAuthMode != oauthModeClientCredentials {
			continue
		}
		if !slices.Contains(results, importResult{Name: sv.Name, Outcome: importCreated}) {
			continue
		}
		req.notes = append(req.notes, importNote{
			Server: sv.Name, Key: "oauth.clientSecret",
			Text: "Not stored: the paste has none, and the server cannot connect until you add it from its settings.",
		})
	}
}

// handOffClientSecrets gives kiro-cli each pasted client secret once its record landed, a refusal becoming a note:
// the server is configured either way, and its form takes the secret again.
func (s *Store) handOffClientSecrets(ctx context.Context, req *importRequest) {
	if len(req.clientSecrets) == 0 {
		return
	}
	s.mu.RLock()
	setter := s.clientSecrets
	s.mu.RUnlock()
	for _, sv := range req.servers {
		secret, ok := req.clientSecrets[sv]
		if !ok {
			continue
		}
		reason := "marotte cannot hand it to kiro-cli"
		if setter != nil {
			err := setter.SetMCPClientSecret(ctx, OAuthClient{URL: sv.URL, ClientID: sv.OAuthClientID, Issuer: sv.OAuthIssuer}, secret)
			if err == nil {
				continue
			}
			reason = err.Error()
		}
		slog.Warn("mcp: a pasted OAuth client secret was not stored", "server", logsafe.Field(sv.Name), "reason", reason)
		req.notes = append(req.notes, importNote{
			Server: sv.Name, Key: "oauth.clientSecret",
			Text: "Not stored: " + reason + ". Add it from the server's settings.",
		})
	}
}

func (s *Store) handleCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		out := map[string]any{"servers": s.list(r.Context()), "unreadable": len(s.unreadable)}
		if notice := s.kasUnreadableNotice(); notice != "" {
			out["kas_unreadable"] = notice
		}
		httpserver.WriteJSON(w, out)
	case http.MethodPost:
		var in Server
		if !httpreply.DecodeJSON(w, r, &in) {
			return
		}
		created, err := s.Create(r.Context(), &in)
		if err != nil {
			s.writeErr(w, err)
			return
		}
		httpserver.WriteJSON(w, created)
	default:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (s *Store) handleOne(w http.ResponseWriter, r *http.Request) {
	// Mux registers "/api/mcp/" as this handler, so path.Base on the
	// bare route yields "mcp" which we explicitly reject. id == "" is
	// unreachable from path.Base on any real URL (it always returns
	// "." on empty input), so only the "mcp" case needs a guard.
	raw := path.Base(r.URL.Path)
	if raw == "mcp" {
		httpreply.NotFound(w, "server not found")
		return
	}
	id, err := parseServerID(raw)
	if err != nil {
		httpreply.BadRequest(w, "invalid server id")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.writeOne(w, r, id)
	case http.MethodPut:
		s.putOne(w, r, id)
	case http.MethodPatch:
		s.patchOne(w, r, id)
	case http.MethodDelete:
		s.deleteOne(w, r, id)
	default:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete)
	}
}

// writeOne handles GET /api/mcp/{id}: 200 with the masked record, or 404.
func (s *Store) writeOne(w http.ResponseWriter, r *http.Request, id serverID) {
	got := s.get(r.Context(), id)
	if got == nil {
		httpreply.NotFound(w, "server not found")
		return
	}
	httpserver.WriteJSON(w, got)
}

// putOne handles PUT /api/mcp/{id}: replace the record (preserving "***"
// secret values), or map the store error to its status via writeErr.
func (s *Store) putOne(w http.ResponseWriter, r *http.Request, id serverID) {
	var in Server
	if !httpreply.DecodeJSON(w, r, &in) {
		return
	}
	updated, err := s.update(r.Context(), id, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	httpserver.WriteJSON(w, updated)
}

// patchOne handles PATCH /api/mcp/{id} with body {"enabled": bool}: a
// missing enabled field is a 400; otherwise toggle and return the record.
func (s *Store) patchOne(w http.ResponseWriter, r *http.Request, id serverID) {
	var patch struct {
		Enabled *bool `json:"enabled"`
	}
	if !httpreply.DecodeJSON(w, r, &patch) {
		return
	}
	if patch.Enabled == nil {
		slog.Debug("mcp: http patch missing enabled field",
			"path", logsafe.Field(r.URL.Path))
		httpreply.BadRequest(w, "enabled required")
		return
	}
	updated, err := s.setEnabled(r.Context(), id, *patch.Enabled)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	httpserver.WriteJSON(w, updated)
}

// deleteOne handles DELETE /api/mcp/{id}: 200 ok, or map the store error
// to its status via writeErr.
func (s *Store) deleteOne(w http.ResponseWriter, r *http.Request, id serverID) {
	if err := s.delete(r.Context(), id); err != nil {
		s.writeErr(w, err)
		return
	}
	httpserver.OK(w)
}

// codeSignInNotReset is a provider change refused before it was written, which the client reads as a write that ran
// nothing.
const codeSignInNotReset = "sign_in_not_reset"

// writeErr maps package-level sentinel errors to the right HTTP status.
// errPersist (filesystem failure) becomes 500 with a generic body so
// the browser never sees raw filesystem paths / errnos; full detail
// lands in slog at Error level for ops.
func (*Store) writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNotFound):
		slog.Debug("mcp: http not found", "error", err)
		httpreply.NotFound(w, err.Error())
	case errors.Is(err, errNameConflict):
		slog.Debug("mcp: http name conflict", "error", err)
		httpreply.Conflict(w, err.Error())
	case errors.Is(err, errRecordHeld):
		httpreply.Conflict(w, err.Error())
	case errors.Is(err, ErrKASUnreadable):
		// readKASDoc logged the cause.
		httpreply.Conflict(w, kasRefusalHint(err))
	case errors.Is(err, ErrGrantStoreUnopened):
		// resetGrantLocked logged the cause.
		httpreply.RetryAway(w)
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSONWithCode(errGrantStoreUnopenedText, codeGrantStoreUnopened))
	case errors.Is(err, errSessionReset):
		// resetGrantLocked or the engine's sign-out logged the cause.
		httpreply.WriteNotSaved(w, "the previous organization sign-in could not be deleted, so the provider was not changed", codeSignInNotReset, err)
	case errors.Is(err, errPersist):
		if errors.Is(err, errPersistMarshal) {
			slog.Error("mcp: http persist marshal failure (programmer bug)", "error", err)
		} else {
			slog.Warn("mcp: http persist write failure (infra)", "error", err)
		}
		httpserver.WriteJSONStatus(w, http.StatusInternalServerError,
			httpreply.ErrorJSON("persist failed"))
	default:
		slog.Debug("mcp: http bad request", "error", err)
		writeValidationErr(w, err)
	}
}

// errGrantStoreUnopenedText is the answer to a provider change refused with ErrGrantStoreUnopened.
const errGrantStoreUnopenedText = "MCP sign-ins could not be opened, so the organization provider cannot be " +
	"set up, changed or removed until they open. Look at the key file and the database first"

const codeGrantStoreUnopened = "mcp_sign_ins_unopened"

// validationErrorBody is the 400 a failed validate produces.
//
// `error` is the joined message text, so a client reading only that field
// keeps working unchanged. `fields` is the addition: one entry per
// failure, carrying the wire field name so the form can mark inputs
// individually.
type validationErrorBody struct {
	Error  string       `json:"error"`
	Fields []fieldError `json:"fields,omitempty"`
}

// writeValidationErr answers a 400, carrying the per-field breakdown when the
// error has one. An error with no field attribution (a paste parse failure, a
// store precondition) gets the plain envelope, so a field list on the wire always
// means "these inputs are wrong" rather than "here is an empty array".
func writeValidationErr(w http.ResponseWriter, err error) {
	fields := fieldErrors(err)
	if len(fields) == 0 {
		httpreply.BadRequest(w, err.Error())
		return
	}
	httpserver.WriteJSONStatus(w, http.StatusBadRequest,
		validationErrorBody{Error: err.Error(), Fields: fields})
}
