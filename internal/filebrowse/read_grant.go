package filebrowse

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ReadOnlyReason names the read grant that served a file, which the editor never offers to edit.
type ReadOnlyReason string

const (
	// readOnlyToolOutput is a KAS tool output (AllowToolOutputs).
	readOnlyToolOutput ReadOnlyReason = "tool_output"
	// readOnlyGlobalSteering is a global steering document (AllowKiroSteering).
	readOnlyGlobalSteering ReadOnlyReason = "global_steering"
)

// Values lists ReadOnlyReason's wire members in declaration order.
func (ReadOnlyReason) Values() []string {
	return []string{string(readOnlyToolOutput), string(readOnlyGlobalSteering)}
}

// readGrant is one tree the read routes serve read-only where the mount policy refuses it: admits
// answers for a path relative to dir.
type readGrant struct {
	admits func(rel string) bool
	dir    string
	reason ReadOnlyReason
}

// allowRead adds a read grant over dir; a relative dir grants nothing, since a request path is absolute.
func (h *Handler) allowRead(dir string, reason ReadOnlyReason, admits func(rel string) bool) {
	if filepath.IsAbs(dir) {
		h.grants = append(h.grants, readGrant{admits: admits, dir: filepath.Clean(dir), reason: reason})
	}
}

// grantedFile is a file a read grant opened. The caller closes f.
type grantedFile struct {
	f      *os.File
	info   fs.FileInfo
	abs    string
	reason ReadOnlyReason
}

// openGranted opens the file reqPath names when a read grant admits it; granted is false when none
// does, including for a symlink or non-regular file below the grant's folder. The folder's own path
// is opened as configured, links included. Opened once, component by component, so the bytes
// served are the file the shape was checked against.
func (h *Handler) openGranted(reqPath string) (out grantedFile, granted bool, err error) {
	clean := filepath.Clean("/" + reqPath)
	for _, g := range h.grants {
		if g.admitsPath(clean) {
			return openInGrant(g, clean)
		}
	}
	return grantedFile{}, false, nil
}

// admitsPath reports whether the clean absolute path lies under g's dir in a shape g admits.
func (g readGrant) admitsPath(clean string) bool {
	rel, ok := strings.CutPrefix(clean, g.dir+"/")
	return ok && g.admits(rel)
}

func openInGrant(g readGrant, clean string) (out grantedFile, granted bool, err error) {
	// Opened per request because a grant's tree may appear after boot.
	root, err := os.OpenRoot(g.dir)
	if err != nil {
		return grantedFile{abs: clean}, true, err
	}
	defer root.Close()
	f, err := openPinnedRoot(loc{m: &mount{root: root, dir: g.dir}, abs: clean})
	if err != nil {
		if isSwapRefusal(err) {
			return grantedFile{}, false, nil
		}
		return grantedFile{abs: clean}, true, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return grantedFile{abs: clean}, true, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return grantedFile{}, false, nil
	}
	return grantedFile{f: f, info: info, abs: clean, reason: g.reason}, true, nil
}
