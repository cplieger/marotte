package agent

// A hook toggle names the exact entry the page showed, by the identity steering.HookEntryIDs gives
// it from the file's bytes, and the server checks that identity under the file's lock before and
// after KAS writes the flag. KAS's setEnabled writes hooks[N] of whatever the file holds, so
// without the check a file changed between the page's read and the click would have its other
// entry toggled.

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cplieger/marotte/internal/steering"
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
	m sync.Map // abs path -> *sync.Mutex
}

func (l *hookFileLocks) lock(abs string) func() {
	v, _ := l.m.LoadOrStore(abs, &sync.Mutex{})
	mu, _ := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// hookFileOf splits a KAS hook id `<abs file>#hook-N` into its file and index; ok is false for an
// id that names no file, such as an agent profile's.
func hookFileOf(kasID string) (file string, index int, ok bool) {
	file, _, found := strings.Cut(kasID, "#hook-")
	index = hookIndexOf(kasID)
	if !found || index < 0 || !filepath.IsAbs(file) {
		return "", 0, false
	}
	return file, index, true
}

// readHookEntries reads abs and answers its entries' identities (readHookFile).
func readHookEntries(workDir, abs string) ([]string, error) {
	data, err := readHookFile(workDir, abs)
	if err != nil {
		return nil, err
	}
	return steering.HookEntryIDs(data), nil
}

// hookEnabledAt is entry index's enabled flag in a hook document, true when the entry sets none
// (KAS's default); ok is false when there is no such entry.
func hookEnabledAt(data []byte, index int) (enabled, ok bool) {
	// Exact keys, as KAS reads them: encoding/json's struct tags match any case, so an "Enabled"
	// key would pass for the flag KAS ignores. KAS reads `enabled ?? true`, so null is unset too.
	var doc map[string]json.RawMessage
	var hooks []map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil || json.Unmarshal(doc["hooks"], &hooks) != nil ||
		index < 0 || index >= len(hooks) {
		return false, false
	}
	raw, set := hooks[index]["enabled"]
	if !set || string(raw) == jsonNull {
		return true, true
	}
	var flag bool
	if json.Unmarshal(raw, &flag) != nil {
		return false, false
	}
	return flag, true
}

// readHookFile reads abs, which must be a .json file directly in workDir's or HOME's .kiro/hooks
// folder, through that folder's root so no link leads out.
func readHookFile(workDir, abs string) ([]byte, error) {
	dir, name := filepath.Split(filepath.Clean(abs))
	if !strings.HasSuffix(name, ".json") || !hookFolder(workDir, filepath.Clean(dir)) {
		return nil, errHookFileOutOfReach
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, maxHookFileBytes))
}

// hookFolder reports whether dir is workDir's or HOME's .kiro/hooks folder.
func hookFolder(workDir, dir string) bool {
	if workDir != "" && dir == filepath.Join(workDir, ".kiro", "hooks") {
		return true
	}
	home, err := os.UserHomeDir()
	return err == nil && home != "" && dir == filepath.Join(home, ".kiro", "hooks")
}

// hookEntryAt answers ids[i], or "" when there is no such entry.
func hookEntryAt(ids []string, i int) string {
	if i < 0 || i >= len(ids) {
		return ""
	}
	return ids[i]
}
