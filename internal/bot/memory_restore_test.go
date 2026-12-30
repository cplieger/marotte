package bot

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Notes from a backup take the file's place, and those that stood there stay beside it, also when the restore runs again
// after it was cut off.
func TestRestoreMemory_KeepsTheNotesItReplaces(t *testing.T) {
	paths := Paths{ChatsDir: t.TempDir()}
	const id = "c-robot"
	dir, _ := Dir(id, paths)
	if err := RestoreMemory(id, "- from the backup\n", paths); err != nil {
		t.Fatalf("RestoreMemory with no folder there: %v", err)
	}
	if got := notesBefore(t, dir); len(got) != 0 {
		t.Errorf("the notes from before = %q, want none", got)
	}

	for i, newer := range []string{"- newer\n", "- newest\n"} {
		if err := os.WriteFile(filepath.Join(dir, memoryName), []byte(newer), 0o600); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := RestoreMemory(id, "- from the backup\n", paths); err != nil {
				t.Fatalf("RestoreMemory: %v", err)
			}
		}
		if got := readFile(t, filepath.Join(dir, memoryName)); got != "- from the backup\n" {
			t.Errorf("the memory = %q", got)
		}
		if got, want := notesBefore(t, dir), []string{"- newer\n", "- newest\n"}[:i+1]; !slices.Equal(got, want) {
			t.Errorf("the notes from before = %q, want %q", got, want)
		}
	}
}

// notesBefore are the texts restores have kept, the oldest first.
func notesBefore(t *testing.T, dir string) (all []string) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "memory.before-restore-*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		all = append(all, readFile(t, name))
	}
	return all
}

func TestRestoreMemory_RefusesALink(t *testing.T) {
	outside := t.TempDir()
	for name, link := range map[string]string{"the chat's folder": "c-robot", "the memory's folder": "c-robot/memory", "the file": "c-robot/memory/memory.md"} {
		t.Run(name, func(t *testing.T) {
			paths := Paths{ChatsDir: t.TempDir()}
			at := filepath.Join(paths.ChatsDir, link)
			if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.Symlink(outside, at)); err != nil {
				t.Fatal(err)
			}
			if err := RestoreMemory("c-robot", "- from the backup\n", paths); !errors.Is(err, errLinked) {
				t.Errorf("RestoreMemory = %v, want a refusal", err)
			}
			if left, _ := os.ReadDir(outside); len(left) != 0 {
				t.Errorf("written through the link: %v", left)
			}
		})
	}
}
