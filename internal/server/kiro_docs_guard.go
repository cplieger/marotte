// What the `.kiro` docs scan may open: every read, listing and stat goes through one os.Root per boundary, so a link
// out of the tree fails in the kernel, and the path the kernel holds for each opened entry is checked against
// filebrowse.Sensitive, the file browser's own deny list.

package server

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cplieger/go/core/filesafe"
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

// rootGuard is the scan's view of one boundary: an fs.FS over an os.Root opened on it, so every read, listing and
// stat stays inside it in the kernel, and a pathGuard (allow) for the rows' verdicts. Its zero root refuses everything.
type rootGuard struct {
	root *os.Root
	// base is the tree the scan's names are relative to: the boundary itself, or a skills-only source's directory.
	base string
	// dir is the boundary's path as the kernel resolved the open root.
	dir string
	// category names the tree in the log line, so a refusal is attributable
	// without the operator having to guess which walk produced it.
	category string
	// sensitive is the file browser's own deny list.
	sensitive filebrowse.Sensitive
	// skipSensitive is set for a home skills source's own skills/ only (newSkillsGuard).
	skipSensitive bool
}

var (
	_ fs.StatFS    = (*rootGuard)(nil)
	_ fs.ReadDirFS = (*rootGuard)(nil)
)

// newRootGuard opens dir as the boundary of a `.kiro` tree's scan; one that cannot be opened yields a guard that
// refuses everything. The caller releases it once the scan ends.
func newRootGuard(dir, category string, sensitive filebrowse.Sensitive) *rootGuard {
	g := &rootGuard{category: category, sensitive: sensitive}
	root, err := os.OpenRoot(dir)
	if err != nil {
		slog.Warn("kiro docs: root not resolvable, skipping", "dir", dir, "error", logsafe.Field(err.Error()))
		return g
	}
	at, err := rootPath(root)
	if err != nil {
		_ = root.Close()
		slog.Warn("kiro docs: root not resolvable, skipping", "dir", dir, "error", logsafe.Field(err.Error()))
		return g
	}
	g.root, g.base, g.dir = root, at, at
	return g
}

// newSkillsGuard confines a skills-only source to its skills/ directory. A home source whose skills/ is its own skips
// the sensitive list, which denies the whole container HOME: the confinement keeps its credential files out, and its
// rows are read-only. A skills/ linked elsewhere is judged by the list, and refused whole when it lies in or holds a
// protected tree, so not even a directory name is listed. The caller releases it once the scan ends.
func newSkillsGuard(root kiroRoot, sensitive filebrowse.Sensitive) *rootGuard {
	g := newRootGuard(filepath.Join(root.fsPath, skillsDir), root.prefix, sensitive)
	if g.root == nil {
		return g
	}
	base, err := filepath.EvalSymlinks(root.fsPath)
	if err != nil {
		slog.Warn("kiro docs: root not resolvable, skipping", "dir", root.fsPath, "error", logsafe.Field(err.Error()))
		g.release()
		return g
	}
	own := root.scope == scopeHome && g.dir == filepath.Join(base, skillsDir)
	if !own && sensitive.ExposedBy(g.dir) {
		slog.Warn("kiro docs: refusing a skills source linked into a protected tree", "category", root.prefix)
		g.release()
		return g
	}
	g.base, g.skipSensitive = base, own
	return g
}

// release closes the root; the guard refuses everything after it.
func (g *rootGuard) release() {
	if g.root != nil {
		_ = g.root.Close()
		g.root = nil
	}
}

// errOutside is a name that resolves out of the guard's boundary.
var errOutside = errors.New("kiro docs: a link out of the scanned tree")

// inner maps a scan name to the root-relative name it resolves to now.
func (g *rootGuard) inner(op, name string) (string, error) {
	if g.root == nil {
		return "", &fs.PathError{Op: op, Path: name, Err: errRefused}
	}
	if !fs.ValidPath(name) {
		return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(g.base, filepath.FromSlash(name)))
	if err != nil {
		return "", err
	}
	if resolved == g.dir {
		return ".", nil
	}
	if in, ok := strings.CutPrefix(resolved, g.dir+string(filepath.Separator)); ok {
		return in, nil
	}
	return "", &fs.PathError{Op: op, Path: name, Err: errOutside}
}

// through runs do on name inside the root. A scan name is the root's own name unless the boundary is a skills-only
// source, and a name the root refuses is run again as the root-relative name inner resolves it to now: an os.Root
// follows no absolute link, which an in-tree link may be. A change after that fails in the root or is judged at the
// open.
func through[T any](g *rootGuard, op, name string, do func(in string) (T, error)) (T, error) {
	var zero T
	if g.root == nil || !fs.ValidPath(name) {
		_, err := g.inner(op, name)
		return zero, err
	}
	if g.base == g.dir {
		if v, err := do(name); err == nil {
			return v, nil
		}
	}
	in, err := g.inner(op, name)
	if err != nil {
		return zero, err
	}
	return do(in)
}

// open opens name through the root without blocking on a fifo, and answers the path the kernel holds for it. The
// deny list judges that path, so what is refused is the object the caller then reads, whatever its name does later.
func (g *rootGuard) open(name string) (*os.File, string, error) {
	f, err := through(g, "open", name, func(in string) (*os.File, error) {
		return g.root.OpenFile(in, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	})
	if err != nil {
		return nil, "", err
	}
	at, err := boundPath(f)
	if err == nil && g.denies(at) {
		slog.Warn("kiro docs: refusing a path on the sensitive denylist",
			"category", g.category, "path", logsafe.Field(name))
		err = &fs.PathError{Op: "open", Path: name, Err: errRefused}
	}
	if err != nil {
		_ = f.Close()
		return nil, "", err
	}
	return f, at, nil
}

// denies reports whether the deny list refuses the resolved path at, as an entry or as a protected directory itself
// (whose listing would name its contents).
func (g *rootGuard) denies(at string) bool {
	return !g.skipSensitive && (g.sensitive.Blocks(at) || g.sensitive.Blocks(at+"/"))
}

// Open is fs.FS's Open through the root and the deny list.
func (g *rootGuard) Open(name string) (fs.File, error) {
	f, _, err := g.open(name)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Stat is name's info through the root. It reads metadata only, so the deny list is left to the open.
func (g *rootGuard) Stat(name string) (fs.FileInfo, error) {
	return through(g, "stat", name, g.root.Stat)
}

// ReadDir lists the directory open lets through, sorted by name as fs.ReadDirFS requires.
func (g *rootGuard) ReadDir(name string) ([]fs.DirEntry, error) {
	f, _, err := g.open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, err
}

// allow is the guard's pathGuard: rel is admitted when the root opens it past the deny list.
func (g *rootGuard) allow(rel string) docVerdict {
	f, at, err := g.open(rel)
	if err != nil {
		// Dangling, vanished mid-walk, a permission wall or refused by the deny list (logged by open).
		if errors.Is(err, errOutside) {
			slog.Warn("kiro docs: refusing a link out of the scanned tree",
				"category", g.category, "path", logsafe.Field(rel), "root", g.dir)
		}
		return docVerdict{}
	}
	_ = f.Close()
	// An in-root link is listed and editable; only its delete is withheld (see deleteProtected).
	return docVerdict{resolved: at, allowed: true, deleteProtected: g.finalComponentIsLink(rel)}
}

// finalComponentIsLink reports whether the last component of rel is itself a symlink, the
// only shape whose delete removes a DIFFERENT row's file. An error withholds the affordance.
func (g *rootGuard) finalComponentIsLink(rel string) bool {
	fi, err := through(g, "lstat", path.Dir(rel), func(in string) (fs.FileInfo, error) {
		return g.root.Lstat(filepath.Join(in, path.Base(rel)))
	})
	if err != nil {
		return true
	}
	return fi.Mode()&os.ModeSymlink != 0
}

// rootPath is the path the kernel resolved root's directory to.
func rootPath(root *os.Root) (string, error) {
	d, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer d.Close()
	return boundPath(d)
}

// boundPath is the path the kernel holds for f's open file. Control, unlike Fd, leaves a non-blocking file
// non-blocking.
func boundPath(f *os.File) (string, error) {
	conn, err := f.SyscallConn()
	if err != nil {
		return "", err
	}
	var at string
	var rErr error
	if cErr := conn.Control(func(fd uintptr) {
		at, rErr = os.Readlink("/proc/self/fd/" + strconv.FormatUint(uint64(fd), 10))
	}); cErr != nil {
		return "", cErr
	}
	return at, rErr
}

// errRefused is what a guarded read returns for a declined path, on the same channel as an
// unreadable file because every caller does the same thing: no row, keep scanning.
var errRefused = errors.New("kiro docs: path refused by the scan guard")

// readGuardedFS is readCappedFS with the guard in front, returning the verdict and the opened file's mtime with the
// bytes. The read goes through root, which judges the file it opens, so a name repointed after the verdict yields no
// bytes or time from outside the tree or on the deny list.
func readGuardedFS(root fs.FS, name string, guard pathGuard) ([]byte, docVerdict, *time.Time, error) {
	v := guard.verdict(name)
	if !v.allowed {
		return nil, v, nil, errRefused
	}
	data, fi, err := readCappedFS(root, name)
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
// readCappedFile). The mode is checked before the open so a device is never opened; the fstat after it catches a
// swap in between.
func readCappedFS(root fs.FS, name string) ([]byte, fs.FileInfo, error) {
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
