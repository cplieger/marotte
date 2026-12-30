// Path resolution for the file handler; every layer must pass: (1) mount match plus
// sensitive-prefix check on the lexically cleaned path, unknown roots denied; (2) symlink
// evaluation of the target (of its folder alone for an action on the entry itself, resolveEntry),
// or of its parent when absent, then (1) again on the real path; (3) the per-mount os.Root for
// every operation, so a later swap cannot escape; (4) per-action guards for containers the
// lexical layer protects only as leaves.

package filebrowse

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cplieger/go/core/pathinside"
	"github.com/cplieger/marotte/internal/pathless"
)

// mount is one granted browse root: a cleaned absolute directory plus
// its kernel-confined os.Root handle.
type mount struct {
	root *os.Root
	dir  string // clean, absolute, no trailing slash, never "/"
	name string // dir without the leading slash — the synthetic root entry name
}

// loc is a fully resolved location: the granted mount that owns it and
// the real (symlink-evaluated) absolute path inside it. All filesystem
// operations derive from a loc so they run through the mount's os.Root.
type loc struct {
	m   *mount
	abs string
}

// rel returns the path relative to the owning mount, in the form
// os.Root operations expect ("." for the mount directory itself).
func (l loc) rel() string {
	rel := strings.TrimPrefix(l.abs, l.m.dir)
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		return "."
	}
	return rel
}

// relOf converts sibling absolute path p (must be inside l's mount —
// true by construction at its call site, which joins a basename onto
// a directory already resolved into this mount) to root-relative form.
func (l loc) relOf(p string) string {
	return loc{m: l.m, abs: p}.rel()
}

// isMountPoint reports whether the location is the granted root
// itself, which create/rename/delete refuse to touch.
func (l loc) isMountPoint() bool { return l.abs == l.m.dir }

// errOutsideRoots is the uniform denial for paths outside every
// granted mount. Symlink-probe failures and plain out-of-tree requests
// share one message so an attacker can't distinguish them.
var errOutsideRoots = errors.New("access denied: outside granted roots")

// mountFor returns the granted mount owning the cleaned absolute path, or nil; mounts are sorted
// longest-first, so a nested grant wins. pathinside.Inside keeps a lookalike sibling
// ("/workspace-evil") out.
func (h *Handler) mountFor(clean string) *mount {
	for i := range h.mounts {
		m := &h.mounts[i]
		if pathinside.Root(m.dir).Contains(clean) {
			return m
		}
	}
	return nil
}

// Applied to both the lexical and the real-path forms by resolvePath so they enforce identical
// policy — any drift would create a symlink-based bypass.
func (h *Handler) enforce(clean string) (*mount, error) {
	m := h.mountFor(clean)
	if m == nil {
		return nil, errOutsideRoots
	}
	if h.deny().Blocks(clean) {
		return nil, errors.New("access denied: protected path")
	}
	return m, nil
}

// A symlink escaping the mounts or landing on a sensitive path gets the lexical error. A target
// that does not exist yet is resolved through its parent. The loc carries the mount owning the REAL
// path.
func (h *Handler) resolvePath(reqPath string) (loc, error) {
	clean := filepath.Clean("/" + reqPath)
	if _, err := h.enforce(clean); err != nil {
		return loc{}, err
	}
	realPath, err := resolveRealPath(clean)
	if err != nil {
		return loc{}, err
	}
	m, err := h.enforce(realPath)
	if err != nil {
		return loc{}, err
	}
	l := loc{m: m, abs: realPath}
	if err := h.refuseProtectedObject(l); err != nil {
		return loc{}, err
	}
	return l, nil
}

// resolveEntry is resolvePath for an action on the entry reqPath names rather than on its
// content (rename, delete): only the folder is resolved and the final name kept, so a symlink is
// acted on itself, as mv(1) and rm(1) do. A granted root resolves as resolvePath does, so the
// mount-point refusals still see it.
func (h *Handler) resolveEntry(reqPath string) (loc, error) {
	clean := filepath.Clean("/" + reqPath)
	m, err := h.enforce(clean)
	if err != nil {
		return loc{}, err
	}
	if m.dir == clean {
		return h.resolvePath(clean)
	}
	parent, err := h.resolvePath(filepath.Dir(clean))
	if err != nil {
		return loc{}, err
	}
	abs := filepath.Join(parent.abs, filepath.Base(clean))
	if m, err = h.enforce(abs); err != nil {
		return loc{}, err
	}
	l := loc{m: m, abs: abs}
	if err := h.refuseProtectedObject(l); err != nil {
		return loc{}, err
	}
	return l, nil
}

// For a target that does not exist it walks up to the first ancestor that resolves and recomposes
// the missing suffix, so a symlinked ancestor over a deep missing leaf cannot leak an unresolved
// segment past enforce.
func resolveRealPath(clean string) (string, error) {
	if realPath, err := filepath.EvalSymlinks(clean); err == nil {
		return realPath, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	// Walk up until an ancestor resolves; at "/" every component was missing and the validated
	// lexical path is safe.
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean, nil
		}
		tail = append(tail, filepath.Base(cur))
		realParent, err := filepath.EvalSymlinks(parent)
		if err == nil {
			out := realParent
			for _, t := range slices.Backward(tail) {
				out = filepath.Join(out, t)
			}
			return out, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		cur = parent
	}
}

// ParseBrowseRoots normalises a colon-separated MAROTTE_BROWSE_ROOTS list (PATH-style) into
// cleaned absolute directories, each labelled by its one-based position in raw; a duplicate
// collapses into its first entry. Each relative entry, "/" and kernel tree is reported in invalid by its
// position and reason, never its text, so a caller can log it without echoing an operator value.
func ParseBrowseRoots(raw string) (roots []Root, invalid []string) {
	seen := make(map[string]bool)
	for i, entry := range strings.Split(raw, ":") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if !filepath.IsAbs(entry) {
			invalid = append(invalid, fmt.Sprintf("%d (not absolute)", i+1))
			continue
		}
		clean := filepath.Clean(entry)
		if clean == "/" {
			invalid = append(invalid, fmt.Sprintf("%d (root grant defeats the allow-list)", i+1))
			continue
		}
		if underKernelTree(clean) {
			invalid = append(invalid, fmt.Sprintf("%d (%s)", i+1, errKernelTree))
			continue
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		roots = append(roots, Root{Dir: clean, Label: fmt.Sprintf("MAROTTE_BROWSE_ROOTS entry %d", i+1)})
	}
	return roots, invalid
}

const errKernelTree = "kernel trees cannot be browsed"

// underKernelTree reports whether clean is, or resolves to, /proc, /sys, /dev or a path under them: a
// grant there exposes /proc/<pid>/fd and /proc/<pid>/environ of every process of this uid.
func underKernelTree(clean string) bool {
	paths := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		paths = append(paths, resolved)
	}
	for _, p := range paths {
		for _, tree := range []string{"/proc", "/sys", "/dev"} {
			if pathinside.Root(tree).Contains(p) {
				return true
			}
		}
	}
	return false
}

// A directory that cannot be opened is skipped with its error recorded, naming it by its Label and
// never by its path, so a typo'd grant cannot brick the UI or reach the log; the caller fails if
// none survive.
func openMounts(roots []Root) ([]mount, []error) {
	var errs []error
	seen := make(map[string]bool)
	mounts := make([]mount, 0, len(roots))
	for _, r := range roots {
		clean, err := resolveGrant(r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		mountResolved(clean)
		root, err := openResolvedRoot(clean)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.Label, pathless.Cause(err)))
			continue
		}
		mounts = append(mounts, mount{
			root: root,
			dir:  clean,
			name: strings.TrimPrefix(clean, "/"),
		})
	}
	sortMounts(mounts)
	return mounts, errs
}

// resolveGrant is r's directory cleaned and resolved, or the reason it cannot be a root, named by
// r's Label.
func resolveGrant(r Root) (string, error) {
	clean := filepath.Clean(r.Dir)
	if !filepath.IsAbs(clean) || clean == "/" {
		return "", fmt.Errorf("%s: must be an absolute path other than /", r.Label)
	}
	if underKernelTree(clean) {
		return "", fmt.Errorf("%s: %s", r.Label, errKernelTree)
	}
	// Paths reach the client as JSON strings, which carry only valid UTF-8.
	if !utf8.ValidString(clean) {
		return "", fmt.Errorf("%s: must be valid UTF-8", r.Label)
	}
	// A grant is the folder its path names, a link's target included: requests resolve their
	// paths before matching a mount, and the deny list is checked on resolved paths, so a mount
	// kept under a link's spelling would be reachable only through the "/" search, with the
	// deny list missing its target.
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("%s: %w", r.Label, pathless.Cause(err))
	}
	if resolved == "/" || !utf8.ValidString(resolved) {
		return "", fmt.Errorf("%s: resolves to / or to a path that is not valid UTF-8, which cannot be a root", r.Label)
	}
	return resolved, nil
}

// mountResolved runs between a grant's resolution and its open. A var for tests, which swap a
// component there as another writer could.
var mountResolved = func(string) {}

// openResolvedRoot opens dir, a path EvalSymlinks answered, without following any link on the
// way, then roots on exactly that directory: a component replaced by a link since the
// resolution fails the walk, so the deny list's view of the path is the tree the mount holds.
func openResolvedRoot(dir string) (*os.Root, error) {
	cur, err := os.OpenFile("/", pinnedDirFlags, 0)
	if err != nil {
		return nil, err
	}
	for seg := range strings.SplitSeq(strings.TrimPrefix(dir, "/"), "/") {
		next, err := openChild(cur, seg, dir, pinnedDirFlags)
		_ = cur.Close()
		if err != nil {
			return nil, err
		}
		cur = next
	}
	defer func() { _ = cur.Close() }()
	// The descriptor's own /proc entry names the directory it holds, whatever the path does now.
	return os.OpenRoot("/proc/self/fd/" + strconv.Itoa(int(cur.Fd())))
}

// sortMounts puts the longest dir first so nested grants win prefix matching.
func sortMounts(mounts []mount) {
	slices.SortFunc(mounts, func(a, b mount) int {
		if d := len(b.dir) - len(a.dir); d != 0 {
			return d
		}
		return strings.Compare(a.dir, b.dir)
	})
}
