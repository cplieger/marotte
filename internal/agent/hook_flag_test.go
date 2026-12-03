package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/marotte/internal/steering"
	"golang.org/x/sys/unix"
)

const hookDocTwoIndented = `{
  "version": "v1",
  "hooks": [
    {
      "name": "a",
      "trigger": "Manual",
      "action": {"type": "command", "command": "x"}
    },
    {"name": "b", "enabled": true, "trigger": "Manual", "action": {"type": "command", "command": "y"}}
  ]
}
`

// Only the entry's flag bytes change: the file keeps its own formatting and every other entry.
func TestSetEntryEnabled_ChangesOnlyThatFlag(t *testing.T) {
	t.Parallel()
	got, err := setEntryEnabled([]byte(hookDocTwoIndented), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(hookDocTwoIndented, `"enabled": true`, `"enabled": false`, 1); string(got) != want {
		t.Errorf("entry 1 disabled:\n%s\nwant\n%s", got, want)
	}
	got, err = setEntryEnabled([]byte(hookDocTwoIndented), 0, false)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(hookDocTwoIndented, `"command": "x"}`, `"command": "x"}, "enabled": false`, 1)
	if string(got) != want {
		t.Errorf("entry 0 disabled:\n%s\nwant\n%s", got, want)
	}
	if defs := steering.HookDefinitions(got); len(defs) != 2 || defs[0].Enabled {
		t.Errorf("entry 0 after the write = %+v, want it disabled", defs)
	}
	if got, err := setEntryEnabled([]byte(`{"hooks":[{}]}`), 0, true); err != nil || string(got) != `{"hooks":[{"enabled": true}]}` {
		t.Errorf("empty entry: %s %v", got, err)
	}
	// KAS reads the last of a repeated key, as JSON.parse does.
	dup := `{"hooks":[{"enabled":true,"name":"a","enabled":true}]}`
	if got, err := setEntryEnabled([]byte(dup), 0, false); err != nil || string(got) != `{"hooks":[{"enabled":true,"name":"a","enabled":false}]}` {
		t.Errorf("repeated enabled key: %s %v", got, err)
	}
	if _, err := setEntryEnabled([]byte(hookDocTwoIndented), 2, false); !errors.Is(err, errHookChanged) {
		t.Errorf("index past the end: %v, want errHookChanged", err)
	}
}

func hookFileIn(t *testing.T, doc string) (work, file string) {
	t.Helper()
	work = t.TempDir()
	dir := filepath.Join(work, ".kiro", "hooks")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(dir, "h.json")
	if err := os.WriteFile(file, []byte(doc), 0o640); err != nil {
		t.Fatal(err)
	}
	return work, file
}

// The write lands on the claimed entry, keeps the file's permissions and leaves no temporary file.
func TestWriteHookEnabled_WritesTheClaimedEntry(t *testing.T) {
	work, file := hookFileIn(t, hookDocTwoIndented)
	claim := steering.HookEntryIDs([]byte(hookDocTwoIndented))[1]
	if err := writeHookEnabled(work, file, 1, claim, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(file)
	if defs := steering.HookDefinitions(data); len(defs) != 2 || defs[1].Enabled || !defs[0].Enabled {
		t.Errorf("entries after the write = %+v, want only entry 1 disabled", defs)
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", fi.Mode().Perm())
	}
	if ents, _ := os.ReadDir(filepath.Dir(file)); len(ents) != 1 {
		t.Errorf("hooks folder holds %d entries, want only h.json", len(ents))
	}
	if err := writeHookEnabled(work, file, 0, claim, false); !errors.Is(err, errHookChanged) {
		t.Errorf("claim of another entry: %v, want errHookChanged", err)
	}
}

// A file another writer changed between the check and the swap is put back as that writer left
// it, and the toggle answers errHookChanged.
func TestWriteHookEnabled_SwapsBackAnEditMadeDuringTheWrite(t *testing.T) {
	work, file := hookFileIn(t, hookDocTwoIndented)
	claim := steering.HookEntryIDs([]byte(hookDocTwoIndented))[1]
	edited := strings.Replace(hookDocTwoIndented, `"name": "a"`, `"name": "edited"`, 1)
	prev := hookSwapStarting
	hookSwapStarting = func(abs string) {
		if err := os.WriteFile(abs+".edit", []byte(edited), 0o640); err != nil {
			t.Error(err)
		}
		if err := os.Rename(abs+".edit", abs); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { hookSwapStarting = prev })
	if err := writeHookEnabled(work, file, 1, claim, false); !errors.Is(err, errHookChanged) {
		t.Errorf("write during an edit: %v, want errHookChanged", err)
	}
	if data, _ := os.ReadFile(file); string(data) != edited {
		t.Errorf("file after the refusal:\n%s\nwant the other writer's edit", data)
	}
	if ents, _ := os.ReadDir(filepath.Dir(file)); len(ents) != 1 {
		t.Errorf("hooks folder holds %d entries, want only h.json", len(ents))
	}
}

// A FIFO, a symlink or a folder link at the hooks folder is refused without blocking or following.
func TestWriteHookEnabled_RefusesWhatIsNoPlainHookFile(t *testing.T) {
	work, file := hookFileIn(t, hookDocOne)
	claim := steering.HookEntryIDs([]byte(hookDocOne))[0]
	fifo := filepath.Join(filepath.Dir(file), "fifo.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeHookEnabled(work, fifo, 0, claim, false); !errors.Is(err, errHookFileNotRegular) {
		t.Errorf("fifo: %v, want errHookFileNotRegular", err)
	}
	link := filepath.Join(filepath.Dir(file), "link.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if err := writeHookEnabled(work, link, 0, claim, false); err == nil {
		t.Error("a symlinked hook file was written through")
	}
	other := t.TempDir()
	outside := filepath.Join(other, ".kiro", "hooks")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "h.json"), []byte(hookDocOne), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := t.TempDir()
	if err := os.MkdirAll(filepath.Join(linked, ".kiro"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(linked, ".kiro", "hooks")); err != nil {
		t.Fatal(err)
	}
	if err := writeHookEnabled(linked, filepath.Join(linked, ".kiro", "hooks", "h.json"), 0, claim, false); err == nil {
		t.Error("a hooks folder that is a link out was written through")
	}
	if data, _ := os.ReadFile(filepath.Join(outside, "h.json")); string(data) != hookDocOne {
		t.Errorf("the linked-to file changed: %s", data)
	}
}

// A filesystem with no atomic exchange refuses the toggle instead of writing blind, and the file
// stays as it was.
func TestWriteHookEnabled_RefusesWithoutAnAtomicExchange(t *testing.T) {
	work, file := hookFileIn(t, hookDocOne)
	claim := steering.HookEntryIDs([]byte(hookDocOne))[0]
	prev := exchangeFiles
	exchangeFiles = func(int, string, string) error { return unix.EINVAL }
	t.Cleanup(func() { exchangeFiles = prev })
	if err := writeHookEnabled(work, file, 0, claim, false); !errors.Is(err, errNoExchange) {
		t.Errorf("write without the exchange: %v, want errNoExchange", err)
	}
	if data, _ := os.ReadFile(file); string(data) != hookDocOne {
		t.Errorf("file after the refusal: %s", data)
	}
	if ents, _ := os.ReadDir(filepath.Dir(file)); len(ents) != 1 {
		t.Errorf("hooks folder holds %d entries, want only h.json", len(ents))
	}
}

// A toggle keeps the hook file's permission bits whatever the process umask strips.
func TestWriteHookEnabled_KeepsTheFileMode(t *testing.T) {
	work, file := hookFileIn(t, hookDocOne)
	if err := os.Chmod(file, 0o666); err != nil {
		t.Fatal(err)
	}
	claim := steering.HookEntryIDs([]byte(hookDocOne))[0]
	if err := writeHookEnabled(work, file, 0, claim, false); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o666 {
		t.Errorf("mode = %v after the toggle, want 0666", fi.Mode().Perm())
	}
}
