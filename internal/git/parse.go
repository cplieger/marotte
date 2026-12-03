package git

// porcelain.go owns the status FORMAT and its one git invocation; this file owns what an
// entry means for the UI.

import (
	"context"
)

// OrigPath is set only on a rename or copy entry, carrying the path the content came FROM; every
// other field describes the path it is at now.
type gitFile struct {
	Path     string `json:"path"`
	Display  string `json:"display"`
	Status   string `json:"status"`
	OrigPath string `json:"orig_path,omitempty"`
	Staged   bool   `json:"staged"`
	// unmerged says the row comes from an unmerged record, whatever its status letters.
	unmerged bool
}

// statusLabels covers every status character a porcelain status entry emits, 'T'
// (typechange) included: on git 2.x, `rm f && ln -s /tmp f` reports " T f" unstaged and
// "T  f" staged, so it is an ordinary status a working tree reaches.
var statusLabels = map[byte]string{
	'M': "Modified",
	'T': "Typechange",
	'A': "Added",
	'D': "Deleted",
	'R': "Renamed",
	'C': "Copied",
	'U': "Unmerged",
	'?': "Untracked",
}

func statusLabel(c byte) string {
	if label, ok := statusLabels[c]; ok {
		return label
	}
	// Reachable only if git evolves the porcelain format; a fixed label keeps control bytes out of the UI.
	return "Unknown"
}

// A path both staged and changed yields two rows, one per side, so counting changed FILES means
// counting distinct paths. orig is the rename/copy origin, empty otherwise.
func appendStatusEntries(files []gitFile, x, y byte, path, orig string) []gitFile {
	f := gitFile{Path: path}
	switch {
	case x == '?' && y == '?':
		f.Status = "?"
		f.Display = "Untracked"
	case x != ' ' && x != '?':
		f.Status = string(x)
		f.Staged = true
		f.Display = statusLabel(x)
		if x == 'R' || x == 'C' {
			f.OrigPath = orig
		}
	default:
		f.Status = string(y)
		f.Display = statusLabel(y)
		if y == 'R' || y == 'C' {
			f.OrigPath = orig
		}
	}
	files = append(files, f)
	if x != ' ' && x != '?' && y != ' ' && y != '?' {
		second := gitFile{
			Path: path, Status: string(y), Staged: false,
			Display: statusLabel(y),
		}
		if y == 'R' || y == 'C' {
			second.OrigPath = orig
		}
		files = append(files, second)
	}
	return files
}

// splitTrackedUntracked partitions the given file list by its unstaged change in the current git
// status: tracked (checkout --, from the index), untracked (clean -fd) and conflicted (any
// unmerged path, whatever its letters, which has no clean index side: discardConflicted takes it
// back to HEAD, or removes it when HEAD has none). A path with no unstaged change is in none, so
// its staged change stays. A failed status call yields empty buckets, which makes the
// caller's discard a no-op rather than a guess.
func splitTrackedUntracked(ctx context.Context, dir string, files []string) (tracked, untracked, conflicted []string) {
	st, err := readStatus(ctx, dir)
	if err != nil {
		return nil, nil, nil
	}
	wanted := make(map[string]bool, len(files))
	for _, f := range files {
		wanted[f] = true
	}
	seen := make(map[string]bool, len(files))
	for _, f := range st.Files {
		if f.Staged || !wanted[f.Path] || seen[f.Path] {
			continue
		}
		seen[f.Path] = true
		switch {
		case f.Status == "?":
			untracked = append(untracked, f.Path)
		case f.unmerged:
			conflicted = append(conflicted, f.Path)
		default:
			tracked = append(tracked, f.Path)
		}
	}
	return tracked, untracked, conflicted
}
