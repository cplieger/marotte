package spec

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

// Root is one .kiro tree in scope: the workspace root's own, or a first-level
// repository's.
type Root struct {
	// Dir is the absolute path of the .kiro directory.
	Dir string
	// Rel is the workspace-relative path of that directory: ".kiro" or
	// "<repo>/.kiro".
	Rel string
}

var specDirRe = regexp.MustCompile(`^(?:([^/.][^/]*)/)?\.kiro/specs/([^/]+)(?:/|$)`)

// RootsError is Roots' error: the trees it could not inspect, by Rel, and whether the
// workspace listing itself failed, which leaves every repository tree uninspected.
type RootsError struct {
	Rels    []string
	errs    []error
	Listing bool
}

func (e *RootsError) Error() string   { return errors.Join(e.errs...).Error() }
func (e *RootsError) Unwrap() []error { return e.errs }

// Roots enumerates the .kiro trees under workDir: the workspace's own first,
// then one per non-dot first-level subdirectory that holds a .kiro directory,
// in directory order. A tree it could not inspect is a *RootsError beside the
// roots it did read; Unread says which spec directories that leaves unknown.
// A missing workDir holds no roots.
func Roots(workDir string) ([]Root, error) {
	var roots []Root
	var re RootsError
	if ok, err := isDir(filepath.Join(workDir, ".kiro")); err != nil {
		re.Rels, re.errs = append(re.Rels, ".kiro"), append(re.errs, err)
	} else if ok {
		roots = append(roots, Root{Dir: filepath.Join(workDir, ".kiro"), Rel: ".kiro"})
	}
	entries, err := os.ReadDir(workDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		entries = nil
	case err != nil:
		re.Listing, re.errs = true, append(re.errs, fmt.Errorf("spec: list %s: %w", workDir, err))
	}
	for _, e := range entries {
		// A name that is not valid UTF-8 reaches the client as the U+FFFD spelling a valid
		// sibling can hold, so its rows would act on that sibling's files.
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || !utf8.ValidString(e.Name()) {
			continue
		}
		rel := e.Name() + "/.kiro"
		dir := filepath.Join(workDir, e.Name(), ".kiro")
		if ok, err := isDir(dir); err != nil {
			re.Rels, re.errs = append(re.Rels, rel), append(re.errs, err)
		} else if ok {
			roots = append(roots, Root{Dir: dir, Rel: rel})
		}
	}
	if len(re.errs) == 0 {
		return roots, nil
	}
	return roots, &re
}

// Unread reports whether err, Roots' error, leaves the tree of the spec directory
// dir uninspected, so a dir Address did not resolve is unknown rather than absent.
// An error of another type leaves every dir unknown.
func Unread(err error, dir string) bool {
	if err == nil {
		return false
	}
	var re *RootsError
	if !errors.As(err, &re) {
		return true
	}
	m := specDirRe.FindStringSubmatch(dir)
	if len(m) == 0 {
		return false
	}
	if m[1] == "" {
		return slices.Contains(re.Rels, ".kiro")
	}
	return re.Listing || slices.Contains(re.Rels, m[1]+"/.kiro")
}

// isDir answers false with no error only when p is proven not a directory: it
// is missing, a component of its path is not a directory, or it is another kind.
func isDir(p string) (bool, error) {
	info, err := os.Stat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("spec: stat %s: %w", p, err)
	}
	return info.IsDir(), nil
}

// Address resolves a workspace-relative spec directory against roots: dir must equal
// <root.Rel>/specs/<name> for one root, name a single segment other than "." or "..".
// Shared by the GET and the approve command, so the two agree on what is addressable.
func Address(roots []Root, dir string) (Root, string, bool) {
	for _, root := range roots {
		name, found := strings.CutPrefix(dir, root.Rel+"/specs/")
		if !found || name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
			continue
		}
		return root, name, true
	}
	return Root{}, "", false
}

// DirOf names the spec directory a workspace-relative, slash-separated path is
// in or is: ".kiro/specs/<name>" or "<repo>/.kiro/specs/<name>". The
// directory itself counts, so a delete of the directory marks it too. It is
// purely lexical and touches no filesystem.
func DirOf(rel string) (dir string, ok bool) {
	m := specDirRe.FindStringSubmatch(rel)
	if len(m) == 0 || m[2] == "." || m[2] == ".." {
		return "", false
	}
	prefix := ""
	if m[1] != "" {
		prefix = m[1] + "/"
	}
	return prefix + ".kiro/specs/" + m[2], true
}
