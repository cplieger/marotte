package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/spec"
	"github.com/cplieger/marotte/internal/specapproval"
)

const headerIfNoneMatch = "If-None-Match"

// specApprovalReader is the approval record as this endpoint uses it: stored approvals with
// Stale unset.
type specApprovalReader interface {
	For(ctx context.Context, dir string) (map[string]marotte.SpecApproval, error)
}

// handleSpec answers GET /api/specs?dir=<dir>, dir a workspace-relative spec directory.
func (s *Server) handleSpec(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodGet) {
		return
	}
	dir, ok := httpreply.QueryValue(w, r, "dir")
	if !ok {
		return
	}
	roots, rootsErr := spec.Roots(s.workDir)
	root, name, ok := spec.Address(roots, dir)
	if !ok {
		if spec.Unread(rootsErr, dir) {
			slog.Warn("spec: roots unread", "error", logsafe.Field(rootsErr.Error()))
			httpreply.Unavailable(w, "the spec could not be read", nil)
			return
		}
		httpreply.NotFound(w, "spec not found")
		return
	}
	sp, err := spec.Load(r.Context(), root, name, spec.MaxFileBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, spec.ErrNoDocs):
		httpreply.NotFound(w, "spec not found")
		return
	case err != nil:
		slog.Warn("spec: load failed", "dir", logsafe.Field(root.Rel+"/specs/"+name), "error", logsafe.Field(err.Error()))
		httpreply.Unavailable(w, "the spec could not be read", nil)
		return
	}
	// Stale is DERIVED per read against this load's hashes, never stored, so a doc rewritten
	// after sign-off reports itself changed. A nil reader carries no approvals.
	if s.specApprovals != nil {
		approvals, err := s.specApprovals.For(r.Context(), sp.Dir)
		if err != nil {
			slog.Warn("spec: the approvals could not be read, so none shows", "error", err)
		}
		sp.Approvals = specapproval.Derive(approvals, sp.Docs)
	}
	etag := specETag(sp.Docs, sp.Approvals)
	w.Header().Set(headerETag, etag)
	if ifNoneMatchHolds(r, etag) {
		// The 200's Content-Type, so the compressor names Accept-Encoding in the 304's Vary as it
		// would in the 200's (RFC 9110 section 15.4.5); net/http drops the type itself on a 304.
		httpserver.JSONHeaders(w)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	httpserver.WriteJSON(w, sp)
}

// specETag is the weak tag (RFC 9110 section 8.8.1) of the hex sha256 over each doc's NAME and
// hash, then the approvals: it names the spec's content, not one coding's bytes, so the gzip and
// identity answers and their 304 carry one tag. The name is needed because an over-size doc's
// hash is empty. Approvals contribute phase, hash, derived Stale (a doc disappearing would
// otherwise cancel), At and User (the badge renders them), iterated over specapproval.Phases()
// for a stable order. NUL separates fields.
func specETag(docs []marotte.SpecDoc, approvals map[string]marotte.SpecApproval) string {
	h := sha256.New()
	for _, d := range docs {
		h.Write([]byte(d.File))
		h.Write([]byte{0})
		h.Write([]byte(d.Hash))
		h.Write([]byte{0})
	}
	for _, phase := range specapproval.Phases() {
		a, ok := approvals[string(phase)]
		if !ok {
			continue
		}
		h.Write([]byte(phase))
		h.Write([]byte{0})
		h.Write([]byte(a.Hash))
		h.Write([]byte{0})
		h.Write([]byte(strconv.FormatInt(a.At.UnixNano(), 10)))
		h.Write([]byte{0})
		h.Write([]byte(a.User))
		h.Write([]byte{0})
		if a.Stale {
			h.Write([]byte{1})
		}
		h.Write([]byte{0})
	}
	return `W/"` + hex.EncodeToString(h.Sum(nil)) + `"`
}
