package composition

import (
	"path/filepath"
	"slices"
	"strings"
)

// folderLabels names a folder by the setting it lies under and its path below it ("HOME/.ssh"), so a mode warning
// says which folder without writing the operator's path to the log.
type folderLabels []struct{ name, dir string }

// of names path by the deepest labelled folder holding it. A folder between that one and a deeper labelled folder is
// named without its path below, which is a fragment of the deeper setting's value.
func (l folderLabels) of(path string) string {
	if name, rel, ok := l.deepest(path); ok {
		switch {
		case rel == ".":
			return name
		case l.holdsAnother(path):
			return "a folder below " + name
		}
		return name + "/" + rel
	}
	if l.holdsAnother(path) {
		for _, root := range l {
			if _, ok := below(path, filepath.Clean(root.dir)); root.dir != "" && ok {
				return "a folder above " + root.name
			}
		}
	}
	return "a folder outside marotte's settings"
}

// deepest is the name of the deepest labelled folder holding path and path relative to it; ok is false when none does.
func (l folderLabels) deepest(path string) (name, rel string, ok bool) {
	longest := -1
	for _, root := range l {
		if root.dir == "" || len(root.dir) <= longest {
			continue
		}
		if r, in := below(filepath.Clean(root.dir), path); in {
			name, rel, ok, longest = root.name, r, true, len(root.dir)
		}
	}
	return name, rel, ok
}

// holdsAnother reports whether a labelled folder lies strictly below path.
func (l folderLabels) holdsAnother(path string) bool {
	for _, root := range l {
		if rel, ok := below(path, filepath.Clean(root.dir)); root.dir != "" && ok && rel != "." {
			return true
		}
	}
	return false
}

// below answers path's path relative to dir when path is dir or lies below it.
func below(dir, path string) (string, bool) {
	rel, err := filepath.Rel(dir, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return rel, true
}

// replaceIn rewrites each labelled folder's path in text as its label, deepest first, so a reason that names a folder
// keeps saying which one without the path.
func (l folderLabels) replaceIn(text string) string {
	roots := slices.Clone(l)
	slices.SortStableFunc(roots, func(a, b struct{ name, dir string }) int { return len(b.dir) - len(a.dir) })
	for _, root := range roots {
		if root.dir != "" {
			text = strings.ReplaceAll(text, filepath.Clean(root.dir), root.name)
		}
	}
	return text
}
