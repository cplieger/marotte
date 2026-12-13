package bot

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// startingMemory is the text a new memory file starts with.
const startingMemory = "# Memory\n\nYour notes for future turns. Keep this file under 40,000 characters.\n"

// chatPaths is testPaths with ChatsDir and the Bot's chat directory created, as the chat store leaves them once the
// Bot's record is written.
func chatPaths(t *testing.T) Paths {
	t.Helper()
	p := testPaths(t)
	if err := os.MkdirAll(filepath.Join(p.ChatsDir, testChatID), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func perm(t *testing.T, path string) fs.FileMode {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// TestEnsureMemory_CreatesTheDirectoryAndTheStartingFile pins that turning memory on makes <ChatsDir>/<chat id>/memory/
// at 0700 holding memory.md at 0600 with the starting text.
func TestEnsureMemory_CreatesTheDirectoryAndTheStartingFile(t *testing.T) {
	paths := chatPaths(t)
	if err := EnsureMemory(startedBot(true, ""), paths); err != nil {
		t.Fatalf("EnsureMemory: %v", err)
	}
	file := memoryFile(paths)
	if got := readFile(t, file); got != startingMemory {
		t.Errorf("memory.md = %q, want %q", got, startingMemory)
	}
	if got := perm(t, file); got != 0o600 {
		t.Errorf("memory.md mode = %o, want 600", got)
	}
	if got := perm(t, filepath.Dir(file)); got != 0o700 {
		t.Errorf("memory/ mode = %o, want 700", got)
	}
}

// TestEnsureMemory_MakesNoChatDirectory pins that the chat store owns the chat's directory: a Bot whose directory is
// missing gets no memory folder, so no directory names a chat that has no record.
func TestEnsureMemory_MakesNoChatDirectory(t *testing.T) {
	paths := testPaths(t)
	if err := os.Mkdir(paths.ChatsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := EnsureMemory(startedBot(true, ""), paths); err == nil {
		t.Error("EnsureMemory with no chat directory = nil, want an error")
	}
	if exists(t, filepath.Join(paths.ChatsDir, testChatID)) {
		t.Error("EnsureMemory made the chat's directory")
	}
}

// TestEnsureMemory_KeepsAFileThatExists pins that the notes outlive memory turned off, so turning it on again restores
// them rather than the starting text.
func TestEnsureMemory_KeepsAFileThatExists(t *testing.T) {
	paths := chatPaths(t)
	writeFile(t, memoryFile(paths), "- the backlog is at seven\n")
	if err := EnsureMemory(startedBot(true, ""), paths); err != nil {
		t.Fatalf("EnsureMemory: %v", err)
	}
	if got := readFile(t, memoryFile(paths)); got != "- the backlog is at seven\n" {
		t.Errorf("memory.md = %q, want the notes kept", got)
	}
}

// TestEnsureMemory_RefusesALink pins that nothing but the Bot's own memory folder and file is written, so a link at
// the chat's directory, at memory/ or at its file is refused and its target is left as it was.
func TestEnsureMemory_RefusesALink(t *testing.T) {
	for _, tc := range []struct {
		name string
		link func(paths Paths) string
	}{
		{"the chat's directory", func(p Paths) string { return filepath.Join(p.ChatsDir, testChatID) }},
		{"memory/", func(p Paths) string { return filepath.Join(p.ChatsDir, testChatID, "memory") }},
		{"memory.md", func(p Paths) string { return memoryFile(p) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := testPaths(t)
			target := filepath.Join(paths.ChatsDir, "c-other")
			if err := os.MkdirAll(target, 0o700); err != nil {
				t.Fatal(err)
			}
			at := tc.link(paths)
			if tc.name == "memory.md" {
				target = filepath.Join(target, "environment.md")
				writeFile(t, target, "steering")
			}
			if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
				t.Fatal(err)
			}
			// Relative, so it stays in ChatsDir: os.Root refuses an absolute link target itself.
			rel, err := filepath.Rel(filepath.Dir(at), target)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(rel, at); err != nil {
				t.Fatal(err)
			}
			if err := EnsureMemory(startedBot(true, ""), paths); err == nil {
				t.Error("EnsureMemory followed a link, want a refusal")
			}
			if tc.name == "memory.md" {
				if got := readFile(t, target); got != "steering" {
					t.Errorf("the link's target = %q, want it untouched", got)
				}
				return
			}
			if entries, _ := os.ReadDir(target); len(entries) != 0 {
				t.Errorf("the link's target holds %v, want nothing written there", entries)
			}
		})
	}
}

// TestEnsureMemory_RefusesAPathItCannotName pins that an id that is not one folder name, or a relative ChatsDir, names
// no file, so nothing is written.
func TestEnsureMemory_RefusesAPathItCannotName(t *testing.T) {
	paths := chatPaths(t)
	rec := startedBot(true, "")
	rec.ID = "../" + testChatID
	other := filepath.Join(paths.ChatsDir, "c-other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := EnsureMemory(rec, Paths{ChatsDir: other}); err == nil {
		t.Error("EnsureMemory accepted a parent step in the id")
	}
	if err := EnsureMemory(startedBot(true, ""), Paths{ChatsDir: "chats"}); err == nil {
		t.Error("EnsureMemory accepted a relative ChatsDir")
	}
	if exists(t, filepath.Join(paths.ChatsDir, testChatID, "memory")) {
		t.Error("memory/ was created")
	}
}

// TestDir_IsTheChatsMemoryFolder pins that a Bot's directory is <ChatsDir>/<chat id>/memory, named by a server-minted
// id that passes ids.ValidChatID, under an absolute ChatsDir.
func TestDir_IsTheChatsMemoryFolder(t *testing.T) {
	paths := testPaths(t)
	want := filepath.Join(paths.ChatsDir, testChatID, "memory")
	if got, ok := Dir(testChatID, paths); !ok || got != want {
		t.Errorf("Dir = %q, %v; want %q, true", got, ok, want)
	}
	for _, tc := range []struct {
		name, id, chats string
	}{
		{"a parent step", "..", paths.ChatsDir},
		{"the chats directory itself", ".", paths.ChatsDir},
		{"a nested path", "c1/../../steering", paths.ChatsDir},
		{"a dotted id", "c1.md", paths.ChatsDir},
		{"no id", "", paths.ChatsDir},
		{"a relative ChatsDir", testChatID, "chats"},
		{"no ChatsDir", testChatID, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := Dir(tc.id, Paths{ChatsDir: tc.chats}); ok {
				t.Errorf("Dir = %q, want none", got)
			}
		})
	}
}
