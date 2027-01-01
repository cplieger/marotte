// Package workspace provides path-resolution primitives for
// workspace-scoped file operations. These are security primitives that
// prevent symlink escape and ".." traversal.
package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/cplieger/go/core/pathinside"
)

// ErrOutside is a path that none of the roots it was asked for holds.
var ErrOutside = errors.New("path escapes workspace")

// ResolveInsideAbs confines p to absWork, which must already be absolute. It is
// a verdict, not enforcement: the kernel re-resolves the path at the later
// operation, so a caller that touches the filesystem must do so through an
// os.Root rooted at absWork. An empty absWork refuses everything rather than
// confining to the process working directory.
func ResolveInsideAbs(absWork, p string) (string, error) {
	if p == "" {
		return "", errors.New("empty path")
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(absWork, p)
	}
	return confine(absWork, p, true)
}

// ConfineAnyAbs confines p to the FIRST of roots that contains it, answering which root
// won and p's name relative to it ("." for the root), for an os.Root open. Roots must be
// absolute; "" is an inert placeholder. An absolute p tries each root in order (failing
// with roots[0]'s error); a relative p resolves against roots[0] only.
func ConfineAnyAbs(roots []string, p string) (root, rel string, err error) {
	return confineAny(roots, p, true)
}

// ConfineNameAnyAbs is ConfineAnyAbs with p's final component left unresolved, for an operation
// on the name itself: an in-root symlink answers as the link, wherever it points.
func ConfineNameAnyAbs(roots []string, p string) (root, rel string, err error) {
	return confineAny(roots, p, false)
}

func confineAny(roots []string, p string, followFinal bool) (root, rel string, err error) {
	if p == "" {
		return "", "", errors.New("empty path")
	}
	if len(roots) == 0 {
		return "", "", errors.New("no roots configured")
	}
	if !filepath.IsAbs(p) {
		return confineRel(roots[0], filepath.Join(roots[0], p), followFinal)
	}
	var firstErr error
	for _, r := range roots {
		won, name, cErr := confineRel(r, p, followFinal)
		if cErr == nil {
			return won, name, nil
		}
		if firstErr == nil {
			firstErr = cErr
		}
	}
	return "", "", firstErr
}

// confineRel is confine answering the root-relative name instead of the path.
func confineRel(absRoot, p string, followFinal bool) (root, rel string, err error) {
	resolved, err := confine(absRoot, p, followFinal)
	if err != nil {
		return "", "", err
	}
	rel, err = RelPath(absRoot, resolved)
	if err != nil {
		return "", "", err
	}
	return absRoot, rel, nil
}

// The boundary is one pathinside.Root built before any comparison, so no predicate pair can be
// transposed. Every caller shares this body so a symlink-escape fix cannot miss a copy. With
// followFinal false only the parent is resolved, so the answer names p's own final entry.
func confine(absRoot, p string, followFinal bool) (string, error) {
	root := pathinside.Root(absRoot)
	clean := filepath.Clean(p)
	if !root.Contains(clean) {
		return "", ErrOutside
	}
	if followFinal {
		if resolved, resErr := filepath.EvalSymlinks(clean); resErr == nil {
			if !root.Contains(resolved) {
				return "", fmt.Errorf("%w via symlink: %q", ErrOutside, p)
			}
			return resolved, nil
		}
	} else if clean == filepath.Clean(absRoot) {
		// The root's parent lies outside it, so the parent check below would refuse the root.
		return clean, nil
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(clean))
	if err != nil {
		if os.IsNotExist(err) {
			return clean, nil
		}
		return "", err
	}
	if !root.Contains(parent) {
		return "", fmt.Errorf("%w via symlink: %q", ErrOutside, p)
	}
	return filepath.Join(parent, filepath.Base(clean)), nil
}

// RelPath returns the workspace-relative, forward-slash path for abs under workDir, or an
// error when filepath.Rel fails.
func RelPath(workDir, abs string) (string, error) {
	rel, err := filepath.Rel(workDir, abs)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}
