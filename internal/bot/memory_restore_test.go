package bot

import (
	"errors"
	"os"
	"path/filepath"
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
	if _, err := os.Lstat(filepath.Join(dir, memoryBeforeRestore)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Lstat(%s) = %v, want none: there were no notes before", memoryBeforeRestore, err)
	}
	if err := os.WriteFile(filepath.Join(dir, memoryName), []byte("- newer\n"), 0o600); err != nil {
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
	if got := readFile(t, filepath.Join(dir, memoryBeforeRestore)); got != "- newer\n" {
		t.Errorf("the notes from before = %q", got)
	}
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
