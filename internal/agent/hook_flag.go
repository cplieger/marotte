package agent

// marotte writes a hook's enabled flag itself: KAS's setEnabled rewrites the whole file at the
// index its cache holds, with no expected revision, so it cannot refuse a file changed since the
// page read it. The write here changes only the entry's flag bytes and swaps the file in with
// renameat2(RENAME_EXCHANGE), which hands back exactly the version it replaced: when that is not
// the version checked, it is swapped back. KAS picks the file up as it does a hand edit.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/cplieger/marotte/internal/steering"
	"golang.org/x/sys/unix"
)

var (
	// errHookChanged is a hook file that no longer holds the entry the page showed.
	errHookChanged = errors.New("the hook file changed since it was shown")
	// errNoExchange is a filesystem with no atomic exchange, where the write would be blind.
	errNoExchange = errors.New("this filesystem cannot swap files atomically, so the hook was not changed; edit its file instead")
	// errHookFileTooLarge is a hook document past maxHookFileBytes.
	errHookFileTooLarge = errors.New("hook file is too large")
	// errHookFileNotRegular is a hook path holding something other than a regular file.
	errHookFileNotRegular = errors.New("hook file is not a regular file")
)

// hookSwapStarting runs after the check and before the exchange. A var for tests, which change
// the file there as another writer would.
var hookSwapStarting = func(string) {}

// exchangeFiles is renameat2(RENAME_EXCHANGE). A var for tests, which answer EINVAL as a
// filesystem without the exchange does.
var exchangeFiles = func(dfd int, a, b string) error {
	return unix.Renameat2(dfd, a, dfd, b, unix.RENAME_EXCHANGE)
}

// hookFolderOpen is abs's hooks folder, opened through the workspace's or HOME's root so no link
// leads out of it, and abs's name in it.
func hookFolderOpen(workDir, abs string) (*os.File, string, error) {
	dir, name := filepath.Split(filepath.Clean(abs))
	dir = filepath.Clean(dir)
	if !strings.HasSuffix(name, ".json") || strings.ContainsRune(name, '/') {
		return nil, "", errHookFileOutOfReach
	}
	base := ""
	switch home, err := os.UserHomeDir(); {
	case workDir != "" && dir == filepath.Join(workDir, ".kiro", "hooks"):
		base = workDir
	case err == nil && home != "" && dir == filepath.Join(home, ".kiro", "hooks"):
		base = home
	default:
		return nil, "", errHookFileOutOfReach
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = root.Close() }()
	folder, err := root.Open(filepath.Join(".kiro", "hooks"))
	if err != nil {
		return nil, "", err
	}
	if fi, err := folder.Stat(); err != nil || !fi.IsDir() {
		_ = folder.Close()
		return nil, "", errHookFileOutOfReach
	}
	return folder, name, nil
}

// readLeaf reads name in folder: a regular file, opened without following a link and without
// blocking on a FIFO, of at most maxHookFileBytes. It answers the file's permission bits too.
func readLeaf(folder *os.File, name string) (data []byte, perm os.FileMode, err error) {
	fd, err := unix.Openat(int(folder.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, 0, &os.PathError{Op: "open", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, errHookFileNotRegular
	}
	data, err = io.ReadAll(io.LimitReader(f, maxHookFileBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if len(data) > maxHookFileBytes {
		return nil, 0, errHookFileTooLarge
	}
	return data, fi.Mode().Perm(), nil
}

// writeHookEnabled sets entry index of abs to enabled if it is still the entry claim names. It
// answers errHookChanged, with the file as another writer left it, when the entry is not the one
// claimed before or at the swap.
func writeHookEnabled(workDir, abs string, index int, claim string, enabled bool) error {
	if claim == "" {
		return errHookChanged
	}
	folder, name, err := hookFolderOpen(workDir, abs)
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()
	old, mode, err := readLeaf(folder, name)
	if err != nil {
		return err
	}
	if hookEntryAt(steering.HookEntryIDs(old), index) != claim {
		return errHookChanged
	}
	updated, err := setEntryEnabled(old, index, enabled)
	if err != nil {
		return err
	}
	if bytes.Equal(updated, old) {
		return nil
	}
	dfd := int(folder.Fd())
	tmp, err := writeSibling(folder, name, updated, mode)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Unlinkat(dfd, tmp, 0) }()
	hookSwapStarting(abs)
	if err := exchangeFiles(dfd, tmp, name); err != nil {
		if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
			return errNoExchange
		}
		return &os.LinkError{Op: "renameat2", Old: tmp, New: name, Err: err}
	}
	// tmp now holds the version the exchange replaced.
	if replaced, _, err := readLeaf(folder, tmp); err == nil && bytes.Equal(replaced, old) {
		return nil
	}
	return swapBack(dfd, folder, tmp, name, updated)
}

// swapBack puts back the version another writer left in place of the one checked, then answers
// errHookChanged. A third writer's version that replaced ours meanwhile is newer still, so it stays.
func swapBack(dfd int, folder *os.File, tmp, name string, ours []byte) error {
	if err := exchangeFiles(dfd, tmp, name); err != nil {
		return fmt.Errorf("%w, and putting it back failed: %w", errHookChanged, err)
	}
	if back, _, err := readLeaf(folder, tmp); err != nil || !bytes.Equal(back, ours) {
		if err := exchangeFiles(dfd, tmp, name); err != nil {
			return fmt.Errorf("%w, and putting it back failed: %w", errHookChanged, err)
		}
	}
	return errHookChanged
}

// writeSibling writes data to a new file beside name in folder and answers its name.
func writeSibling(folder *os.File, name string, data []byte, mode os.FileMode) (string, error) {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	tmp := "." + name + ".marotte-" + hex.EncodeToString(suffix[:])
	fd, err := unix.Openat(int(folder.Fd()), tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, uint32(mode))
	if err != nil {
		return "", &os.PathError{Op: "create", Path: tmp, Err: err}
	}
	f := os.NewFile(uintptr(fd), tmp)
	// fchmod is not subject to the umask that trimmed the create.
	werr := f.Chmod(mode)
	if werr == nil {
		_, werr = f.Write(data)
	}
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = unix.Unlinkat(int(folder.Fd()), tmp, 0)
		return "", werr
	}
	return tmp, nil
}

// setEntryEnabled is data with entry index's exact "enabled" value set, every other byte kept:
// KAS reads the last "hooks" key and the last "enabled" key, as JSON.parse does, so the value
// edited is the last of each; an entry with none gains one after its last member.
func setEntryEnabled(data []byte, index int, enabled bool) ([]byte, error) {
	value := []byte("false")
	if enabled {
		value = []byte("true")
	}
	hooksStart, hooksEnd, ok := lastMember(data, 0, len(data), "hooks")
	if !ok {
		return nil, errHookChanged
	}
	start, end, ok := arrayElement(data, hooksStart, hooksEnd, index)
	if !ok || data[start] != '{' {
		return nil, errHookChanged
	}
	out := make([]byte, 0, len(data)+20)
	if vs, ve, ok := lastMember(data, start, end, "enabled"); ok {
		out = append(append(append(out, data[:vs]...), value...), data[ve:]...)
		return out, nil
	}
	at, empty := lastMemberEnd(data, start, end)
	insert := append([]byte(`, "enabled": `), value...)
	if empty {
		insert = append([]byte(`"enabled": `), value...)
	}
	out = append(append(append(out, data[:at]...), insert...), data[at:]...)
	return out, nil
}

// lastMember is the span of the value of the last member named key in the object at
// data[start:end].
func lastMember(data []byte, start, end int, key string) (vs, ve int, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(data[start:end]))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return 0, 0, false
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return 0, 0, false
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return 0, 0, false
		}
		if name, _ := k.(string); name == key {
			e := start + int(dec.InputOffset())
			vs, ve, ok = e-len(raw), e, true
		}
	}
	return vs, ve, ok
}

// lastMemberEnd is where a member appended to the object at data[start:end] goes: after its last
// member's value, or just after its '{' when it has none (empty).
func lastMemberEnd(data []byte, start, end int) (at int, empty bool) {
	dec := json.NewDecoder(bytes.NewReader(data[start:end]))
	_, _ = dec.Token()
	at, empty = start+int(dec.InputOffset()), true
	for dec.More() {
		if _, err := dec.Token(); err != nil {
			return at, empty
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return at, empty
		}
		at, empty = start+int(dec.InputOffset()), false
	}
	return at, empty
}

// arrayElement is the span of element index of the array at data[start:end].
func arrayElement(data []byte, start, end, index int) (es, ee int, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(data[start:end]))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return 0, 0, false
	}
	for i := 0; dec.More(); i++ {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return 0, 0, false
		}
		if i == index {
			e := start + int(dec.InputOffset())
			return e - len(raw), e, true
		}
	}
	return 0, 0, false
}
