package agent

// A hook toggle names the exact entry the page showed, by the identity steering.HookEntryIDs gives
// it from the file's bytes; writeHookEnabled writes it only while the file still holds it.

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/cplieger/marotte/internal/keyedlock"
)

// maxHookFileBytes bounds one hook file read; KAS's own hook documents are a few KiB.
const maxHookFileBytes = 1 << 20

// jsonNull is JSON's null literal, as a raw value spells it.
const jsonNull = "null"

// errHookFileOutOfReach is a hook id naming a file outside the two hook folders.
var errHookFileOutOfReach = errors.New("hook file is outside the hook folders")

// hookFileLocks orders marotte's toggles of one hook file, so a check and the write it guards are
// never split by another toggle. The list read takes no lock: it only reports.
type hookFileLocks struct {
	l keyedlock.Locks[string]
}

func (l *hookFileLocks) lock(abs string) func() {
	return l.l.Lock(abs)
}

// hookFileOf splits a KAS hook id `<abs file>#hook-N` into its file and index; ok is false for an
// id that names no file, such as an agent profile's.
func hookFileOf(kasID string) (file string, index int, ok bool) {
	// One split, at the last delimiter, so a file named "team#hook-v2.json" keeps its own name.
	file, _, found := strings.CutLast(kasID, "#hook-")
	index = hookIndexOf(kasID)
	if !found || index < 0 || !filepath.IsAbs(file) || filepath.Clean(file) != file {
		return "", 0, false
	}
	return file, index, true
}

// readHookFile reads abs, which must be a .json file directly in workDir's or HOME's .kiro/hooks
// folder, through that folder's trusted root (hookFolderOpen) and as a regular file (readLeaf).
func readHookFile(workDir, abs string) ([]byte, error) {
	folder, name, err := hookFolderOpen(workDir, abs)
	if err != nil {
		return nil, err
	}
	defer func() { _ = folder.Close() }()
	data, _, err := readLeaf(folder, name)
	return data, err
}

// hookEntryAt answers ids[i], or "" when there is no such entry.
func hookEntryAt(ids []string, i int) string {
	if i < 0 || i >= len(ids) {
		return ""
	}
	return ids[i]
}
