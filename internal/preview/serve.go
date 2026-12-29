package preview

import (
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/htmlinject"
	"github.com/cplieger/marotte/internal/httpreply"
	"golang.org/x/sys/unix"
)

// ServeHTTP answers /preview/<token>/<rel> and its tab form under tabPathPrefix.
// The preview header set goes on first, so every response, a refusal included,
// is sandboxed under its route's policy.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	escaped := r.URL.EscapedPath()
	prefix, tab := PathPrefix, strings.HasPrefix(escaped, tabPathPrefix)
	if tab {
		prefix = tabPathPrefix
	}
	hostOK := len(r.Host) <= maxHostBytes && hostPattern.MatchString(r.Host)
	tok, rel, perr := splitServePath(escaped, prefix)
	src := ""
	if hostOK && len(tok) <= tokenMaxLen && tokenPattern.MatchString(tok) {
		src = "http://" + r.Host + prefix + tok + "/"
	}
	setPreviewHeaders(w.Header(), src, tab)

	folder, ok := h.admit(w, r, hostOK, tok, rel, perr)
	if !ok {
		return
	}
	h.serveFile(w, r, folder, rel)
}

func (h *Handler) admit(w http.ResponseWriter, r *http.Request, hostOK bool, tok string, rel []string, perr error) (string, bool) {
	switch {
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodHead)
		return "", false
	case !hostOK:
		httpreply.BadRequest(w, "bad Host header")
		return "", false
	case h.workFD < 0:
		writePageError(w, refuse(http.StatusServiceUnavailable, "previews are unavailable: the workspace could not be opened"))
		return "", false
	case perr != nil:
		httpreply.BadRequest(w, "malformed preview path")
		return "", false
	}
	capb, err := h.signer.verify(tok)
	if err != nil {
		httpreply.Forbidden(w, "This preview link has expired or is invalid. Reload the preview in marotte.")
		return "", false
	}
	if len(rel) == 0 || rel[len(rel)-1] == "" {
		httpreply.NotFound(w, "no directory listing")
		return "", false
	}
	for _, s := range rel {
		if strings.HasPrefix(s, ".") {
			httpreply.NotFound(w, "not found")
			return "", false
		}
	}
	return capb.Folder, true
}

func (h *Handler) serveFile(w http.ResponseWriter, r *http.Request, folder string, rel []string) {
	folderFD, err := h.openFolder(folder)
	if err != nil {
		writePageError(w, err)
		return
	}
	defer func() { _ = unix.Close(folderFD) }()
	name := rel[len(rel)-1]
	if len(rel) > 1 {
		// openFolder checked the granted folder; a nested file's own directory can be a moved protected one.
		dirFD, dirErr := openDir(folderFD, strings.Join(rel[:len(rel)-1], "/"))
		if dirErr != nil {
			writePageError(w, h.resolveError(dirErr, "not found"))
			return
		}
		dirErr = h.refuseProtectedObject(dirFD)
		_ = unix.Close(dirFD)
		if dirErr != nil {
			writePageError(w, dirErr)
			return
		}
	}
	fd, st, err := openRegular(folderFD, strings.Join(rel, "/"))
	if err != nil {
		writePageError(w, h.resolveError(err, "not found"))
		return
	}
	f := os.NewFile(uintptr(fd), "preview")
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", contentTypeFor(name))
	if !isPageName(name) {
		if st.Size > maxFileBytes {
			httpreply.NotFound(w, "file too large to preview (over 64 MiB)")
			return
		}
		sizeAccepted()
		// ServeContent seeks to the end to size the response, so a file growing
		// after the check would be served past the cap; the section pins it.
		http.ServeContent(w, r, name, time.Time{}, io.NewSectionReader(f, 0, st.Size))
		return
	}
	if st.Size > maxHTMLBytes {
		httpreply.NotFound(w, "page too large to preview (over 8 MiB)")
		return
	}
	servePage(w, r, f)
}

// sizeAccepted runs between the size check and the serve, so a test can grow
// the file inside that window.
var sizeAccepted = func() {}

func servePage(w http.ResponseWriter, r *http.Request, f *os.File) {
	body, err := io.ReadAll(io.LimitReader(f, maxHTMLBytes+1))
	if err != nil || len(body) > maxHTMLBytes {
		httpreply.NotFound(w, "the page could not be read")
		return
	}
	out := htmlinject.Insert(body, storageShim+linkShim)
	w.Header().Set("Content-Length", strconv.Itoa(len(out)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(out)
}

// setPreviewHeaders writes the preview policy over the global baseline, which
// httpserver.SecurityHeaders sets before the handler and documents as overridable.
// src is the granted folder as a CSP source, or "" when the request named none
// worth trusting, in which case every list that would hold only it is 'none'.
// tab is the tab route, whose page may download and renders only top-level, so
// the Preview frame cannot navigate itself into a frame that downloads. The route
// alone decides, never Sec-Fetch-Dest: browsers send no Fetch Metadata to plain
// HTTP off localhost (https://w3c.github.io/webappsec-fetch-metadata/).
func setPreviewHeaders(h http.Header, src string, tab bool) {
	h.Set("Content-Security-Policy", previewCSP(src, tab))
	// A sandboxed document that sends one is to become a network error (wpt coop-csp-sandbox.https.html).
	h.Del("Cross-Origin-Opener-Policy")
	if tab {
		h.Set("X-Frame-Options", "DENY")
	} else {
		h.Set("X-Frame-Options", "SAMEORIGIN")
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	// The sandboxed document's origin is opaque, so its module scripts, fonts and
	// fetches to its own folder are cross-origin CORS requests; none carries
	// credentials.
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Referrer-Policy", "no-referrer")
}

// previewCSP never grants allow-same-origin: the opaque origin keeps a page,
// framed or in its own tab, out of marotte's cookies, storage and API. A click may
// open a tab without this sandbox, in which another site works as usual; a page of
// marotte's previews carries its own there.
func previewCSP(src string, tab bool) string {
	list := func(srcs ...string) string {
		var kept []string
		for _, s := range srcs {
			if s != "" {
				kept = append(kept, s)
			}
		}
		if len(kept) == 0 {
			return "'none'"
		}
		return strings.Join(kept, " ")
	}
	sandbox, ancestors := "sandbox allow-scripts allow-forms allow-modals allow-popups allow-popups-to-escape-sandbox", "'self'"
	if tab {
		sandbox, ancestors = sandbox+" allow-downloads", "'none'"
	}
	return sandbox + "; default-src 'none'" +
		"; script-src " + list(src, "https:", "'unsafe-inline'", "'unsafe-eval'", "'wasm-unsafe-eval'", "blob:") +
		"; style-src " + list(src, "https:", "'unsafe-inline'") +
		"; img-src " + list(src, "https:", "data:", "blob:") +
		"; font-src " + list(src, "https:", "data:") +
		"; media-src " + list(src, "https:", "data:", "blob:") +
		"; connect-src " + list(src) +
		"; worker-src " + list(src, "blob:") +
		"; manifest-src 'none'; object-src 'none'; frame-src 'none'" +
		"; base-uri " + list(src) +
		"; form-action " + list(src) +
		"; frame-ancestors " + ancestors
}
