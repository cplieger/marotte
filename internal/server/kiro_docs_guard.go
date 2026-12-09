// What the `.kiro` docs scan may open: two layers of one mechanism. (1) Every entry is
// resolved and refused if it leaves the root (os.DirFS does not confine symlinks). (2) The
// resolved path is checked against filebrowse.Sensitive, the file browser's own deny list,
// which matches absolute paths and so needs the resolution to match anything.

package server

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/steering"
)

// docVerdict is the guard's answer about one entry: whether the scan may read it, and
// whether its row may offer a DELETE. There is no writability bit: a save through a
// followed link writes the canonical target, so a symlinked entry is still editable.
type docVerdict struct {
	// resolved is the entry's absolute target once every link is followed; empty when unknown.
	resolved string
	allowed  bool
	// deleteProtected marks an entry whose DELETE must not be offered: its OWN final component
	// is a symlink, so a delete would remove a different row's file (a file under a linked
	// directory is not that case). The delete route refuses such a row.
	deleteProtected bool
}

// A nil guard admits everything (the MapFS tests); a restriction is asserted, never inferred.
type pathGuard func(rel string) docVerdict

func (g pathGuard) allows(rel string) bool {
	return g == nil || g(rel).allowed
}

// verdict answers g's verdict on rel, a nil guard's being an allowed entry of unknown target.
func (g pathGuard) verdict(rel string) docVerdict {
	if g == nil {
		return docVerdict{allowed: true}
	}
	return g(rel)
}

type rootGuard struct {
	// base is the root as EvalSymlinks resolved it (an operator may symlink `.kiro` in); entries
	// are relative to it.
	base string
	// dir is the boundary: base itself, or a skills-only source's skills/ directory.
	dir string
	// category names the tree in the log line, so a refusal is attributable
	// without the operator having to guess which walk produced it.
	category string
	// sensitive is the file browser's own deny list.
	sensitive filebrowse.Sensitive
	// skipSensitive is set for a home skills source's own skills/ only (newSkillsGuard).
	skipSensitive bool
}

// An unresolvable dir yields a guard that refuses everything.
func newRootGuard(dir, category string, sensitive filebrowse.Sensitive) pathGuard {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		slog.Warn("kiro docs: root not resolvable, skipping", "dir", dir, "error", logsafe.Field(err.Error()))
		return func(string) docVerdict { return docVerdict{} }
	}
	g := &rootGuard{base: resolved, dir: resolved, category: category, sensitive: sensitive}
	return g.allow
}

// newSkillsGuard confines a skills-only source to its skills/ directory. A home source whose skills/ is its own skips
// the sensitive list, which denies the whole container HOME: the confinement keeps its credential files out, and its
// rows are read-only. A skills/ linked elsewhere is judged by the list, and refused whole when it lies in or holds a
// protected tree, so not even a directory name is listed.
func newSkillsGuard(root kiroRoot, sensitive filebrowse.Sensitive) pathGuard {
	base, bErr := filepath.EvalSymlinks(root.fsPath)
	bound, err := filepath.EvalSymlinks(filepath.Join(root.fsPath, skillsDir))
	if err = cmp.Or(bErr, err); err != nil {
		slog.Warn("kiro docs: root not resolvable, skipping", "dir", root.fsPath, "error", logsafe.Field(err.Error()))
		return func(string) docVerdict { return docVerdict{} }
	}
	own := root.scope == scopeHome && bound == filepath.Join(base, skillsDir)
	if !own && sensitive.ExposedBy(bound) {
		slog.Warn("kiro docs: refusing a skills source linked into a protected tree", "category", root.prefix)
		return func(string) docVerdict { return docVerdict{} }
	}
	g := &rootGuard{base: base, dir: bound, category: root.prefix, sensitive: sensitive, skipSensitive: own}
	return g.allow
}

func (g *rootGuard) allow(rel string) docVerdict {
	full := filepath.Join(g.base, rel)
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		// Dangling, vanished mid-walk, or a permission wall: unreadable either way.
		return docVerdict{}
	}
	if !g.inRoot(resolved) {
		slog.Warn("kiro docs: refusing a link out of the scanned tree",
			"category", g.category, "path", logsafe.Field(rel), "root", g.dir)
		return docVerdict{}
	}
	if !g.skipSensitive && g.sensitive.Blocks(resolved) {
		slog.Warn("kiro docs: refusing a path on the sensitive denylist",
			"category", g.category, "path", logsafe.Field(rel))
		return docVerdict{}
	}
	// An in-root link is listed and editable; only its delete is withheld (see deleteProtected).
	return docVerdict{resolved: resolved, allowed: true, deleteProtected: finalComponentIsLink(full)}
}

// finalComponentIsLink reports whether the last component of full is itself a symlink, the
// only shape whose delete removes a DIFFERENT row's file. An error withholds the affordance.
func finalComponentIsLink(full string) bool {
	fi, err := os.Lstat(full)
	if err != nil {
		return true
	}
	return fi.Mode()&os.ModeSymlink != 0
}

// inRoot reports whether an already-resolved absolute path is the root or beneath it. The
// separator is part of the comparison: without it `/workspace/.kiro-evil` would pass.
func (g *rootGuard) inRoot(resolved string) bool {
	return resolved == g.dir || strings.HasPrefix(resolved, g.dir+string(filepath.Separator))
}

// errRefused is what a guarded read returns for a declined path, on the same channel as an
// unreadable file because every caller does the same thing: no row, keep scanning.
var errRefused = errors.New("kiro docs: path refused by the scan guard")

// readGuardedFS is readCappedFS with the guard in front, returning the verdict and the opened file's mtime with the
// bytes. The opened file must be the one the verdict judged: a link repointed between the two is refused, so its
// new target's bytes and time never reach a row.
func readGuardedFS(root fs.FS, name string, guard pathGuard) ([]byte, docVerdict, *time.Time, error) {
	v := guard.verdict(name)
	if !v.allowed {
		return nil, v, nil, errRefused
	}
	data, fi, err := readCappedFS(root, name, v.resolved)
	if err != nil {
		return nil, v, nil, err
	}
	return data, v, stamp(fi), nil
}

// stamp is fi's mtime in UTC, nil when unknown.
func stamp(fi fs.FileInfo) *time.Time {
	if fi == nil || fi.ModTime().IsZero() {
		return nil
	}
	t := fi.ModTime().UTC()
	return &t
}

// Refuse AT the directory: a listing is itself a disclosure, since skills and agents rows are built
// from the names.
func readGuardedDir(root fs.FS, name string, guard pathGuard) ([]fs.DirEntry, error) {
	if !guard.allows(name) {
		return nil, errRefused
	}
	return fs.ReadDir(root, name)
}

// readCappedFS reads at most steering.FrontMatterReadCap bytes of name from root and answers the opened file's info,
// refusing anything not a regular file with filesafe.ErrNotRegular (an fs.FS twin of internal/steering's
// readCappedFile), and, when judged is set, any file that is not judged's. The mode is checked before the open
// because an fs.FS open of a fifo can block; the fstat after it catches a swap in between, which kiroDirFS's open
// survives.
func readCappedFS(root fs.FS, name, judged string) ([]byte, fs.FileInfo, error) {
	if err := requireRegular(fs.Stat(root, name)); err != nil {
		return nil, nil, err
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	fi, statErr := f.Stat()
	if regErr := requireRegular(fi, statErr); regErr != nil {
		return nil, nil, regErr
	}
	if judged != "" {
		if jfi, jErr := os.Stat(judged); jErr != nil || !os.SameFile(fi, jfi) {
			return nil, nil, errRefused
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, steering.FrontMatterReadCap))
	return data, fi, err
}

func requireRegular(fi fs.FileInfo, err error) error {
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is %v", filesafe.ErrNotRegular, fi.Name(), fi.Mode().Type())
	}
	return nil
}

// kiroDirFS is os.DirFS(dir) whose Open does not block on a fifo, so readCappedFS's fstat can
// refuse one that appeared after its mode check.
type kiroDirFS string

func (d kiroDirFS) path(op, name string) (string, error) {
	if !fs.ValidPath(name) {
		return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	return filepath.Join(string(d), filepath.FromSlash(name)), nil
}

func (d kiroDirFS) Open(name string) (fs.File, error) {
	p, err := d.path("open", name)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (d kiroDirFS) Stat(name string) (fs.FileInfo, error) {
	p, err := d.path("stat", name)
	if err != nil {
		return nil, err
	}
	return os.Stat(p)
}

func (d kiroDirFS) ReadDir(name string) ([]fs.DirEntry, error) {
	p, err := d.path("readdir", name)
	if err != nil {
		return nil, err
	}
	return os.ReadDir(p)
}
