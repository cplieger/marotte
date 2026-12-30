package composition

import (
	"path/filepath"
	"slices"
	"strings"
)

// folderLabels are folders by the setting each comes from, so a log line says which folder it means without the
// operator's path.
type folderLabels []struct{ name, dir string }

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
