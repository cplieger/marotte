package bot

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
)

// memoryDir is the folder in a Bot's chat directory that holds its notes, the one folder the Bot's sessions reach.
const memoryDir = "memory"

const memoryName = "memory.md"

// memoryStartingText is a new memory file's text.
const memoryStartingText = "# Memory\n\nYour notes for future turns. Keep this file under 40,000 characters.\n"

var errLinked = errors.New("not a directory or regular file of its own (a link or another kind of file)")

var errNoFolder = errors.New("no memory folder under an absolute chats directory")

// Dir is the Bot id's memory folder, <ChatsDir>/<id>/memory. False when id is not one folder name (ids.ValidChatID)
// or ChatsDir is not absolute.
func Dir(id string, paths Paths) (string, bool) {
	if !ids.ValidChatID(id) || !filepath.IsAbs(paths.ChatsDir) {
		return "", false
	}
	return filepath.Join(paths.ChatsDir, id, memoryDir), true
}

// EnsureMemory makes the Bot rec's memory folder (0700) and memory file (0600, the starting text) where either is
// missing, and keeps what exists. The chat's directory must exist, since the chat store owns it; a link at the chat's
// directory, at memory/ or at the file is refused and nothing is written through it.
func EnsureMemory(rec *marotte.Chat, paths Paths) error {
	root, file, err := openMemoryDir(rec.ID, paths)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return createMemory(root, file, memoryStartingText)
}

// ClearMemory rewrites the Bot rec's memory file to the starting text, making its folder and file where missing,
// with EnsureMemory's link refusals. The new text replaces the file by a rename, so a reader sees the old notes or the
// new text, never a part of either.
func ClearMemory(rec *marotte.Chat, paths Paths) error {
	root, file, err := openMemoryDir(rec.ID, paths)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return createMemory(root, file, memoryStartingText)
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return fmt.Errorf("%s: %w", file, errLinked)
	}
	tmp := file + ".clear"
	_ = root.Remove(tmp)
	if err := createMemory(root, tmp, memoryStartingText); err != nil {
		return err
	}
	if err := root.Rename(tmp, file); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return nil
}

// RestoreMemory puts text, from a backup, into the memory file of the Bot id, making its folders where they are missing,
// with EnsureMemory's link refusals. Other notes in the file stay beside it, under a name of their own for each restore.
// It can run again after it was cut off, and when it returns nil, the disk holds the file.
func RestoreMemory(id, text string, paths Paths) error {
	if _, ok := Dir(id, paths); !ok {
		return fmt.Errorf("bot %q: %w", id, errNoFolder)
	}
	root, err := os.OpenRoot(paths.ChatsDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	dir := filepath.Join(id, memoryDir)
	for _, name := range []string{id, dir} {
		if dirErr := ownDir(root, name); dirErr != nil {
			return dirErr
		}
	}
	// One byte past text is enough to know another one, whatever an agent wrote there.
	now, found, err := readMemory(&marotte.Chat{ID: id}, paths, int64(len(text))+1)
	if err != nil {
		return err
	}
	if !found || now.Text != text {
		if err := replaceMemory(root, dir, text, found); err != nil {
			return err
		}
	}
	return errors.Join(syncDir(root, dir), syncDir(root, id), syncDir(root, "."))
}

// replaceMemory writes text as the memory file in dir; with keep, the present file stays under another name.
func replaceMemory(root *os.Root, dir, text string, keep bool) error {
	file := filepath.Join(dir, memoryName)
	tmp := file + ".restore"
	_ = root.Remove(tmp)
	if err := createMemory(root, tmp, text); err != nil {
		return err
	}
	if keep {
		before := filepath.Join(dir, "memory.before-restore-"+time.Now().UTC().Format("20060102T150405.000000Z")+".md")
		if err := root.Rename(file, before); err != nil {
			return err
		}
	}
	return root.Rename(tmp, file)
}

// syncDir puts the names in a folder on the disk.
func syncDir(root *os.Root, name string) error {
	d, err := root.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// maxMemoryRead bounds the notes ReadMemory answers: the role asks for under 40,000 characters, and a Bot that
// writes past it must not size an API reply.
const maxMemoryRead = 1 << 20

// MemoryRead is a Bot's memory file as ReadMemory found it.
type MemoryRead struct {
	UpdatedAt time.Time
	Text      string
	// Bytes is the file's size, which is past len(Text) when the file holds more than maxMemoryRead.
	Bytes int64
}

// ReadMemory reads the Bot rec's memory file, found false with no error when there is none. A link at the chat's
// directory, at memory/ or at the file is refused.
func ReadMemory(rec *marotte.Chat, paths Paths) (MemoryRead, bool, error) {
	return readMemory(rec, paths, maxMemoryRead)
}

// maxMemoryKept is the largest memory file a backup takes, far past what are notes, so that a Bot which writes without
// end does not fill the server's memory.
const maxMemoryKept = 32 << 20

var errMemoryTooLarge = fmt.Errorf("the memory file is over %d MB", maxMemoryKept>>20)

// WholeMemory is ReadMemory's text without its bound, for a backup.
func WholeMemory(id marotte.ChatID, paths Paths) (text string, found bool, err error) {
	m, found, err := readMemory(&marotte.Chat{ID: string(id)}, paths, maxMemoryKept)
	if err == nil && m.Bytes > int64(len(m.Text)) {
		return "", false, errMemoryTooLarge
	}
	return m.Text, found, err
}

func readMemory(rec *marotte.Chat, paths Paths, limit int64) (MemoryRead, bool, error) {
	root, file, linked, err := lstatMemory(rec, paths)
	if root == nil || err != nil {
		return MemoryRead{}, false, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(file)
	if err != nil {
		return MemoryRead{}, false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return MemoryRead{}, false, err
	}
	// The file swapped for a link between the Lstat and the open is not the file the Lstat cleared.
	if !os.SameFile(info, linked) {
		return MemoryRead{}, false, fmt.Errorf("%s: %w", file, errLinked)
	}
	text, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return MemoryRead{}, false, err
	}
	return MemoryRead{UpdatedAt: info.ModTime(), Text: string(text), Bytes: info.Size()}, true, nil
}

// StatMemory is the Bot rec's memory file's size and last write, found false with no error when there is none, with
// ReadMemory's link refusals. It reads no content, so a file it can stat but not read still answers.
func StatMemory(rec *marotte.Chat, paths Paths) (MemoryRead, bool, error) {
	root, _, info, err := lstatMemory(rec, paths)
	if root == nil || err != nil {
		return MemoryRead{}, false, err
	}
	_ = root.Close()
	return MemoryRead{UpdatedAt: info.ModTime(), Bytes: info.Size()}, true, nil
}

// lstatMemory opens ChatsDir as a root and Lstats the Bot rec's chat directory, its memory folder and its memory file,
// refusing a link at any of them; the root is nil, with no error, when one of them is missing, and the caller closes it.
func lstatMemory(rec *marotte.Chat, paths Paths) (root *os.Root, file string, info fs.FileInfo, err error) {
	if _, ok := Dir(rec.ID, paths); !ok {
		return nil, "", nil, fmt.Errorf("bot %q: %w", rec.ID, errNoFolder)
	}
	root, err = os.OpenRoot(paths.ChatsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil, nil
	}
	if err != nil {
		return nil, "", nil, err
	}
	dir := filepath.Join(rec.ID, memoryDir)
	file = filepath.Join(dir, memoryName)
	for _, name := range []string{rec.ID, dir, file} {
		info, err = root.Lstat(name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			_ = root.Close()
			return nil, "", nil, nil
		case err != nil:
			_ = root.Close()
			return nil, "", nil, err
		case name == file && !info.Mode().IsRegular(), name != file && !info.IsDir():
			_ = root.Close()
			return nil, "", nil, fmt.Errorf("%s: %w", name, errLinked)
		}
	}
	return root, file, info, nil
}

// openMemoryDir opens ChatsDir as a root, requires the chat id's directory there and makes its memory folder,
// answering the memory file's name in that root.
func openMemoryDir(id string, paths Paths) (*os.Root, string, error) {
	if _, ok := Dir(id, paths); !ok {
		return nil, "", fmt.Errorf("bot %q: %w", id, errNoFolder)
	}
	root, err := os.OpenRoot(paths.ChatsDir)
	if err != nil {
		return nil, "", err
	}
	info, err := root.Lstat(id)
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s: %w", id, errLinked)
	}
	dir := filepath.Join(id, memoryDir)
	if err == nil {
		err = ownDir(root, dir)
	}
	if err != nil {
		_ = root.Close()
		return nil, "", err
	}
	return root, filepath.Join(dir, memoryName), nil
}

// ownDir makes name in root at 0700 unless it exists, then requires it to be a directory and no link: os.Root follows
// a link that stays in root, which would point the Bot's files at another chat's directory.
func ownDir(root *os.Root, name string) error {
	if err := root.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s: %w", name, errLinked)
	}
	return nil
}

// createMemory writes text to a new file at name. O_EXCL refuses an existing name without following a
// link there, so an existing regular file is kept and anything else is refused.
func createMemory(root *os.Root, name, text string) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		info, statErr := root.Lstat(name)
		if statErr != nil {
			return statErr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s: %w", name, errLinked)
		}
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		// A partial file would be kept as the Bot's notes by the next open.
		_ = root.Remove(name)
	}
	return err
}
