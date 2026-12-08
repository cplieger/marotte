package filebrowse

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/cplieger/go/httpserver/v2"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
)

// --- /api/files (GET directory listing) ---

// codeNotADirectory tags the 400 for a path that names a file; the client's file-vs-directory test reads it.
const codeNotADirectory = "not_a_directory"

type fileEntry struct {
	Name    string `json:"name"`
	Mode    string `json:"mode"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"modTime"`
	IsDir   bool   `json:"isDir"`
}

func (h *Handler) handleFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	reqPath := r.URL.Query().Get("path")
	if reqPath == "" || reqPath == "." {
		reqPath = "/"
	}
	if filepath.Clean("/"+reqPath) == "/" {
		h.listMounts(w)
		return
	}
	l, ok := h.resolveOrForbid(w, reqPath)
	if !ok {
		return
	}
	// O_NONBLOCK so a FIFO at the path cannot park the handler in open(2);
	// O_DIRECTORY makes it, or a file, a refusal instead.
	f, err := l.m.root.OpenFile(l.rel(), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if os.IsNotExist(err) {
			httpreply.NotFound(w, "not found")
			return
		}
		if errors.Is(err, syscall.ENOTDIR) {
			httpserver.WriteJSONStatus(w, http.StatusBadRequest,
				httpreply.ErrorJSONWithCode("not a directory", codeNotADirectory))
			return
		}
		slog.Warn("filebrowse: readdir failed", "path", logsafe.Field(l.abs), "error", logsafe.Field(err.Error()))
		httpserver.WriteJSONStatus(w, http.StatusInternalServerError,
			httpreply.ErrorJSON(errReadFailed))
		return
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		slog.Warn("filebrowse: readdir failed", "path", logsafe.Field(l.abs), "error", logsafe.Field(err.Error()))
		httpserver.WriteJSONStatus(w, http.StatusInternalServerError,
			httpreply.ErrorJSON(errReadFailed))
		return
	}
	files := listEntries(r.Context(), entries, l.abs, h.sensitive)
	httpserver.WriteJSON(w, map[string]any{
		respPath:   reqPath,
		"files":    files,
		"writable": isWritable(l),
	})
}

// listMounts writes the synthetic root listing: one directory entry per
// granted mount. The root itself is never writable: mounts are configuration, not filesystem
// entries.
func (h *Handler) listMounts(w http.ResponseWriter) {
	files := make([]fileEntry, 0, len(h.mounts))
	for i := range h.mounts {
		m := &h.mounts[i]
		e := fileEntry{Name: m.name, IsDir: true, Mode: os.ModeDir.String()}
		if info, err := m.root.Stat("."); err == nil {
			e.Mode = info.Mode().String()
			e.ModTime = info.ModTime().UnixMilli()
		}
		files = append(files, e)
	}
	slices.SortFunc(files, func(a, b fileEntry) int { return strings.Compare(a.Name, b.Name) })
	httpserver.WriteJSON(w, map[string]any{
		respPath:   "/",
		"files":    files,
		"writable": false,
	})
}

// listEntries filters DirEntries: sensitive paths are hidden, and so is a name that is not valid
// UTF-8, which JSON would carry as the U+FFFD spelling a valid sibling can hold, so an action on
// its row would reach that sibling.
func listEntries(ctx context.Context, entries []os.DirEntry, resolved string, sensitive Sensitive) []fileEntry {
	files := make([]fileEntry, 0, len(entries))
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			break
		}
		name := e.Name()
		if !utf8.ValidString(name) || sensitive.Blocks(filepath.Join(resolved, name)) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			// Races, EACCES and transient NFS errors land here; Debug, so agent directory churn is
			// not noise.
			slog.Debug("filebrowse: listEntries entry stat failed",
				"dir", logsafe.Field(resolved), "name", logsafe.Field(name), "error", logsafe.Field(err.Error()))
			continue
		}
		files = append(files, fileEntry{
			Name:    name,
			IsDir:   e.IsDir(),
			Size:    info.Size(),
			Mode:    info.Mode().String(),
			ModTime: info.ModTime().UnixMilli(),
		})
	}
	return files
}

// isWritable probes write access by creating and removing a zero-byte ".marotte-probe-*" file
// (O_EXCL, random suffix) through the mount's kernel-confined root handle.
func isWritable(l loc) bool {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		// crypto/rand cannot fail on supported platforms; treat an
		// impossible failure as "unknown", i.e. not writable.
		return false
	}
	rel := l.relOf(filepath.Join(l.abs, fmt.Sprintf(".marotte-probe-%x", suffix)))
	f, err := l.m.root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false
	}
	if closeErr := f.Close(); closeErr != nil {
		slog.Debug("filebrowse: probe close failed", "path", logsafe.Field(rel), "error", logsafe.Field(closeErr.Error()))
	}
	if rmErr := l.m.root.Remove(rel); rmErr != nil {
		slog.Warn("filebrowse: probe cleanup failed", "path", logsafe.Field(rel), "error", logsafe.Field(rmErr.Error()))
	}
	return true
}
