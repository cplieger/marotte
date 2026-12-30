package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/core/filesafe"
)

func writeConfig(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, Filename), []byte(body), 0o600); err != nil {
		t.Fatalf("seed config.json: %v", err)
	}
}

func readConfig(t *testing.T, dir string) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, Filename))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse config.json (%s): %v", data, err)
	}
	return doc
}

func setKey(key, value string) func(map[string]json.RawMessage) error {
	return func(doc map[string]json.RawMessage) error {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		doc[key] = raw
		return nil
	}
}

// TestUpdate_ConcurrentWritersLoseNoKey pins the lock: each writer names its OWN key, so the
// document is complete only if every read saw every earlier write.
func TestUpdate_ConcurrentWritersLoseNoKey(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"theme":"dark"}`)

	const writers = 8
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Go(func() {
			key := "k" + strconv.Itoa(i)
			if _, err := Update(t.Context(), dir, setKey(key, key), nil); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Update: %v", err)
	}

	doc := readConfig(t, dir)
	for i := range writers {
		key := "k" + strconv.Itoa(i)
		if got := string(doc[key]); got != `"`+key+`"` {
			t.Errorf("%s = %s, want %q; a concurrent writer's key was lost", key, got, key)
		}
	}
	if got := string(doc["theme"]); got != `"dark"` {
		t.Errorf("theme = %s, want \"dark\"; a writer replaced the document", got)
	}
}

// TestUpdate_RefusesAnUnreadableDocument pins refuse-on-unreadable: a merge over an empty map
// would destroy the rest.
func TestUpdate_RefusesAnUnreadableDocument(t *testing.T) {
	tests := []struct {
		desc string
		body string
	}{
		// A trailing comma is the shape a hand-edit produces on this volume.
		{desc: "a trailing comma", body: `{"theme":"dark",}`},
		{desc: "a top-level null", body: `null`},
		{desc: "a top-level array", body: `[]`},
		// Python's utf-8-sig decodes one mark; the second is content JSON rejects.
		{desc: "two byte order marks", body: "\uFEFF\uFEFF{}"},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, tc.body)

			_, err := Update(t.Context(), dir, setKey(KeyTheme, "light"), nil)

			if !errors.Is(err, ErrUnreadable) {
				t.Fatalf("Update over %s = %v, want ErrUnreadable", tc.desc, err)
			}
			data, rErr := os.ReadFile(filepath.Join(dir, Filename))
			if rErr != nil {
				t.Fatalf("read back: %v", rErr)
			}
			if string(data) != tc.body {
				t.Errorf("config.json =\n%s\nwant it untouched:\n%s", data, tc.body)
			}
		})
	}
}

// TestUpdate_ReadsABOMPrefixedDocument pins the hand-edit a Windows editor produces: a UTF-8
// byte order mark before a valid document merges, and the rewrite carries no mark.
func TestUpdate_ReadsABOMPrefixedDocument(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "\uFEFF{\"theme\":\"dark\",\"x\":1}")

	if _, err := Update(t.Context(), dir, setKey(KeyLastMergeMethod, "squash"), nil); err != nil {
		t.Fatalf("Update over a BOM-prefixed document: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, Filename))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if len(data) == 0 || data[0] != '{' {
		t.Errorf("rewritten config.json starts %q, want '{' with no byte order mark", data[:min(len(data), 4)])
	}
	doc := readConfig(t, dir)
	for key, want := range map[string]string{KeyTheme: `"dark"`, "x": `1`, KeyLastMergeMethod: `"squash"`} {
		if got := string(doc[key]); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
}

// TestStored_ReadsABOMPrefixedDocument pins the GET path's reader beside the write's.
func TestStored_ReadsABOMPrefixedDocument(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "\uFEFF{\"theme\":\"dark\"}")

	doc, err := Stored(dir)
	if err != nil {
		t.Fatalf("Stored over a BOM-prefixed document: %v", err)
	}
	if got := string(doc[KeyTheme]); got != `"dark"` {
		t.Errorf("theme = %s, want \"dark\"", got)
	}
}

// TestStored_AbsentFileIsAnEmptyDocument pins the fresh-volume answer GET resolves defaults over.
func TestStored_AbsentFileIsAnEmptyDocument(t *testing.T) {
	doc, err := Stored(t.TempDir())
	if err != nil {
		t.Fatalf("Stored with no file: %v", err)
	}
	if doc == nil || len(doc) != 0 {
		t.Errorf("Stored with no file = %v, want an empty non-nil map", doc)
	}
}

// TestUpdate_AbsentFileIsNotAFailure is the half the refusals must not swallow: a
// fresh volume has no config.json, and its first write is ordinary.
func TestUpdate_AbsentFileIsNotAFailure(t *testing.T) {
	dir := t.TempDir()

	merged, err := Update(t.Context(), dir, setKey(KeyTheme, "light"), nil)
	if err != nil {
		t.Fatalf("Update with no file: %v", err)
	}
	if got := string(merged[KeyTheme]); got != `"light"` {
		t.Errorf("returned theme = %s, want \"light\"", got)
	}
	if got := string(readConfig(t, dir)[KeyTheme]); got != `"light"` {
		t.Errorf("stored theme = %s, want \"light\"", got)
	}
}

// TestUpdate_ReturnsTheMergedDocument pins the reason Update answers with one: a
// caller broadcasts the change and syncs preferences off this value rather than
// reading the file it just wrote.
func TestUpdate_ReturnsTheMergedDocument(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"theme":"dark"}`)

	merged, err := Update(t.Context(), dir, setKey(KeyLastMergeMethod, "squash"), nil)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := string(merged[KeyTheme]); got != `"dark"` {
		t.Errorf("merged theme = %s, want the stored value \"dark\"", got)
	}
	if got := string(merged[KeyLastMergeMethod]); got != `"squash"` {
		t.Errorf("merged last_merge_method = %s, want \"squash\"", got)
	}
}

// TestUpdate_ANewValueIsVisibleToTheNextRead pins the cache invalidation. The read
// cache is process-wide and keyed on the file's identity, so a write that does not
// drop it can leave Field answering the previous value.
func TestUpdate_ANewValueIsVisibleToTheNextRead(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"debug_logs":false}`)
	if on, _ := Field[bool](t.Context(), dir, KeyDebugLogs); on {
		t.Fatalf("seeded debug_logs = true, want false")
	}

	if _, err := Update(t.Context(), dir, func(doc map[string]json.RawMessage) error {
		doc[KeyDebugLogs] = json.RawMessage(`true`)
		return nil
	}, nil); err != nil {
		t.Fatalf("Update: %v", err)
	}

	if on, ok := Field[bool](t.Context(), dir, KeyDebugLogs); !ok || !on {
		t.Errorf("debug_logs after the write = (%v, %v), want (true, true); the read cache was not invalidated", on, ok)
	}
}

// TestUpdate_RefusesAFifoInsteadOfBlockingForever pins the FIFO refusal under Update's lock.
// Bounded: a revert HANGS rather than fails.
func TestUpdate_RefusesAFifoInsteadOfBlockingForever(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, Filename), 0o600); err != nil {
		t.Skipf("mkfifo unsupported here: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := Update(t.Context(), dir, setKey(KeyTheme, "light"), nil)
		done <- err
	}()

	select {
	case err := <-done:
		// Named: the refusal must come from the file's KIND.
		if !errors.Is(err, filesafe.ErrNotRegular) {
			t.Errorf("Update over a FIFO = %v, want filesafe.ErrNotRegular", err)
		}
		if !errors.Is(err, ErrUnreadable) {
			t.Errorf("Update over a FIFO = %v, want it to match ErrUnreadable too", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Update blocked on a FIFO at config.json; it holds the write lock, so every later settings write is wedged")
	}
}

// TestUpdate_SizeCapIsInclusive keeps the cap where the HTTP path had it: a
// document AT the cap merges, one byte past refuses. Trailing whitespace is legal
// JSON, so the padding leaves it parseable at any size.
func TestUpdate_SizeCapIsInclusive(t *testing.T) {
	tests := []struct {
		name    string
		size    int
		wantErr bool
	}{
		{name: "at_the_cap", size: maxBytes},
		{name: "one_past_the_cap", size: maxBytes + 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			const doc = `{"theme":"dark"}`
			writeConfig(t, dir, doc+spaces(tt.size-len(doc)))

			_, err := Update(t.Context(), dir, setKey(KeyLastMergeMethod, "squash"), nil)

			if tt.wantErr {
				if !errors.Is(err, ErrUnreadable) {
					t.Fatalf("Update over a %d-byte document = %v, want ErrUnreadable", tt.size, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Update over a %d-byte document: %v", tt.size, err)
			}
		})
	}
}

func spaces(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = ' '
	}
	return string(b)
}

// TestUpdate_AFailingMergeWritesNothing pins that fn owns the abort: a merge that
// cannot build the value it wants leaves the stored document exactly as it was.
func TestUpdate_AFailingMergeWritesNothing(t *testing.T) {
	dir := t.TempDir()
	const stored = `{"theme":"dark"}`
	writeConfig(t, dir, stored)
	sentinel := errors.New("nope")

	_, err := Update(t.Context(), dir, func(map[string]json.RawMessage) error { return sentinel }, nil)

	if !errors.Is(err, sentinel) {
		t.Fatalf("Update = %v, want the merge's own error", err)
	}
	data, rErr := os.ReadFile(filepath.Join(dir, Filename))
	if rErr != nil {
		t.Fatalf("read back: %v", rErr)
	}
	if string(data) != stored {
		t.Errorf("config.json =\n%s\nwant it untouched:\n%s", data, stored)
	}
}

// config.json is private state, so a write leaves it owner-only and a config
// directory the write creates is owner-only too.
func TestUpdate_WritesAnOwnerOnlyDocument(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "config")

	if _, err := Update(t.Context(), dir, setKey(KeyTheme, "light"), nil); err != nil {
		t.Fatalf("Update: %v", err)
	}
	for p, want := range map[string]os.FileMode{
		filepath.Join(dir, Filename): 0o600,
		dir:                          0o700,
	} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", p, err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %#o, want %#o", p, got, want)
		}
	}
}

func TestEngineHeapMiB_BoundedByContainerLimit(t *testing.T) {
	fourGiB := func() (int64, string) { return 4 << 30, "cgroup v2" }
	for _, tc := range []struct {
		name string
		mib  int
		ok   bool
	}{
		{"zero keeps kiro-cli's default", 0, true},
		{"under the floor", 1023, false},
		{"the floor", 1024, true},
		{"within the container's limit less the headroom", 3584, true},
		{"past the container's limit less the headroom", 3700, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateEngineHeapMiB(json.RawMessage(strconv.Itoa(tc.mib)), "", fourGiB)
			if (err == nil) != tc.ok {
				t.Errorf("validateEngineHeapMiB(%d) = %v, want ok=%v", tc.mib, err, tc.ok)
			}
		})
	}
	t.Run("no container limit keeps the absolute ceiling", func(t *testing.T) {
		unlimited := func() (int64, string) { return 0, "" }
		if err := validateEngineHeapMiB(json.RawMessage("65536"), "", unlimited); err != nil {
			t.Errorf("65536 with no limit = %v, want accepted", err)
		}
		if err := validateEngineHeapMiB(json.RawMessage("65537"), "", unlimited); err == nil {
			t.Error("65537 with no limit was accepted")
		}
	})
	t.Run("a non-integer is refused", func(t *testing.T) {
		if err := validateEngineHeapMiB(json.RawMessage(`"2048"`), "", fourGiB); err == nil {
			t.Error("a string value was accepted")
		}
	})
}

func TestEngineHeapMiB_RefusedWhenNodeOptionsIsMalformed(t *testing.T) {
	unlimited := func() (int64, string) { return 0, "" }
	err := validateEngineHeapMiB(json.RawMessage("2048"), `--title="unterminated`, unlimited)
	if err == nil || !strings.Contains(err.Error(), "NODE_OPTIONS environment variable is malformed") {
		t.Errorf("a malformed NODE_OPTIONS = %v, want the malformed refusal", err)
	}
	if err := validateEngineHeapMiB(json.RawMessage("0"), `--title="unterminated`, unlimited); err != nil {
		t.Errorf("the default with a malformed NODE_OPTIONS = %v, want accepted: 0 applies nothing", err)
	}
}
