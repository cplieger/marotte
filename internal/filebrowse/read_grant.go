package filebrowse

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// readGrant is one tree the read routes serve read-only although the deny list blocks it: admits
// answers for a path relative to dir.
type readGrant struct {
	admits func(rel string) bool
	dir    string
}

// allowRead adds a read grant over dir; a relative dir grants nothing, since a request path is absolute.
func (h *Handler) allowRead(dir string, admits func(rel string) bool) {
	if filepath.IsAbs(dir) {
		h.grants = append(h.grants, readGrant{admits: admits, dir: filepath.Clean(dir)})
	}
}

// grantedFile is a file a read grant opened. The caller closes f.
type grantedFile struct {
	f    *os.File
	info fs.FileInfo
	abs  string
}

// openGranted opens the file reqPath names when a read grant admits it; granted is false when none
// does, including for a symlink or non-regular file at any component. Opened once, component by
// component, so the bytes served are the file the shape was checked against.
func (h *Handler) openGranted(reqPath string) (out grantedFile, granted bool, err error) {
	clean := filepath.Clean("/" + reqPath)
	for _, g := range h.grants {
		if g.admitsPath(clean) {
			return openInGrant(g.dir, clean)
		}
	}
	return grantedFile{}, false, nil
}

// admitsPath reports whether the clean absolute path lies under g's dir in a shape g admits.
func (g readGrant) admitsPath(clean string) bool {
	rel, ok := strings.CutPrefix(clean, g.dir+"/")
	return ok && g.admits(rel)
}

func openInGrant(dir, clean string) (out grantedFile, granted bool, err error) {
	// Opened per request because KAS creates its trees after boot.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return grantedFile{abs: clean}, true, err
	}
	defer root.Close()
	f, err := openPinnedRoot(loc{m: &mount{root: root, dir: dir}, abs: clean})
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
	return grantedFile{f: f, info: info, abs: clean}, true, nil
}
