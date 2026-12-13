package bot

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadMemory_AnswersTheNotesWithTheirSizeAndTime(t *testing.T) {
	paths := chatPaths(t)
	notes := "- the backlog is at seven\n"
	writeFile(t, memoryFile(paths), notes)
	at := time.UnixMilli(1_700_000_123_000)
	if err := os.Chtimes(memoryFile(paths), at, at); err != nil {
		t.Fatal(err)
	}

	got, found, err := ReadMemory(startedBot(true, ""), paths)

	if err != nil || !found {
		t.Fatalf("ReadMemory = found %v, %v; want the notes", found, err)
	}
	if got.Text != notes || got.Bytes != int64(len(notes)) {
		t.Errorf("ReadMemory = %q (%d bytes), want %q (%d bytes)", got.Text, got.Bytes, notes, len(notes))
	}
	if !got.UpdatedAt.Equal(at) {
		t.Errorf("updated at %v, want the file's time %v", got.UpdatedAt, at)
	}
}

func TestReadMemory_AMissingFileIsNotFound(t *testing.T) {
	got, found, err := ReadMemory(startedBot(true, ""), chatPaths(t))
	if err != nil || found || got.Text != "" {
		t.Errorf("ReadMemory with no file = %+v, found %v, %v; want not found and no error", got, found, err)
	}
}

func TestReadMemory_RefusesALink(t *testing.T) {
	paths := chatPaths(t)
	secret := filepath.Join(paths.ChatsDir, "c-other", "chat.json")
	writeFile(t, secret, `{"name":"another chat"}`)
	if err := os.MkdirAll(filepath.Dir(memoryFile(paths)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", "c-other", "chat.json"), memoryFile(paths)); err != nil {
		t.Fatal(err)
	}

	got, _, err := ReadMemory(startedBot(true, ""), paths)

	if err == nil {
		t.Error("ReadMemory read through a link, want a refusal")
	}
	if got.Text != "" {
		t.Errorf("ReadMemory answered %q through a link, want nothing", got.Text)
	}
}

func TestStatMemory_AnswersTheSizeAndTimeWithoutTheText(t *testing.T) {
	paths := chatPaths(t)
	notes := "- the backlog is at seven\n"
	writeFile(t, memoryFile(paths), notes)
	at := time.UnixMilli(1_700_000_123_000)
	if err := os.Chtimes(memoryFile(paths), at, at); err != nil {
		t.Fatal(err)
	}

	got, found, err := StatMemory(startedBot(true, ""), paths)

	if err != nil || !found {
		t.Fatalf("StatMemory = found %v, %v; want the file", found, err)
	}
	if got.Text != "" || got.Bytes != int64(len(notes)) || !got.UpdatedAt.Equal(at) {
		t.Errorf("StatMemory = %+v, want %d bytes at %v and no text", got, len(notes), at)
	}
}

// TestMemoryReaders_AMissingFolderIsNotFound pins that a Bot whose memory was never on, or whose chat directory is
// gone, has no notes rather than an error.
func TestMemoryReaders_AMissingFolderIsNotFound(t *testing.T) {
	for name, paths := range map[string]Paths{"no memory folder": chatPaths(t), "no chat directory": testPaths(t)} {
		t.Run(name, func(t *testing.T) {
			if _, found, err := ReadMemory(startedBot(true, ""), paths); found || err != nil {
				t.Errorf("ReadMemory = found %v, %v; want not found and no error", found, err)
			}
			if _, found, err := StatMemory(startedBot(true, ""), paths); found || err != nil {
				t.Errorf("StatMemory = found %v, %v; want not found and no error", found, err)
			}
		})
	}
}

// TestMemoryReaders_RefuseALinkedFolder pins that a link at the chat's directory or at memory/ is refused, so neither
// reader answers another chat's files as the Bot's notes.
func TestMemoryReaders_RefuseALinkedFolder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		at     func(p Paths) string
		target string
	}{
		{"the chat's directory", func(p Paths) string { return filepath.Join(p.ChatsDir, testChatID) }, "c-other"},
		{"memory/", func(p Paths) string { return filepath.Join(p.ChatsDir, testChatID, "memory") }, filepath.Join("..", "c-other", "memory")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := testPaths(t)
			writeFile(t, filepath.Join(paths.ChatsDir, "c-other", "memory", "memory.md"), "another Bot's notes")
			at := tc.at(paths)
			if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(tc.target, at); err != nil {
				t.Fatal(err)
			}
			if got, _, err := ReadMemory(startedBot(true, ""), paths); err == nil || got.Text != "" {
				t.Errorf("ReadMemory = %q, %v; want a refusal", got.Text, err)
			}
			if _, _, err := StatMemory(startedBot(true, ""), paths); err == nil {
				t.Error("StatMemory followed a link, want a refusal")
			}
		})
	}
}
