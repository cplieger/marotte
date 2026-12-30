// KAS's own filesystem verbs `_kiro/fs/{stat,read_directory,delete}`, gated on
// `clientCapabilities.fs._meta.kiro.<name>`. Undeclared, KAS serves them itself, so
// declaring one confines an existing capability through confineFor: stat and
// read_directory as reads, delete as a write. No staging gate: KAS restores a rejected
// delete through `fs/write_text_file`. Delete removes only what fs/read_text_file could have
// served KAS's undo snapshot (undoCopyRefusal). Read and write stay undeclared so
// `fs/{read,write}_text_file` keeps every write guardrail.

package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/spec"
)

// File-type strings KAS's NodeFileSystem returns, the only values its consumers read.
const (
	fsTypeFile      = "file"
	fsTypeDirectory = "directory"
	fsTypeSymlink   = "symlink"
)

var errRefusedRootDelete = errors.New("refusing to delete the workspace or an additional directory itself")

// kiroFSParams is `{sessionId, path}`, shared by all three verbs. KAS sends the path already
// absolute, so the confinement re-checks a claim.
type kiroFSParams struct {
	Path      string            `json:"path"`
	SessionID marotte.SessionID `json:"sessionId"`
}

// kiroStatBody answers `_kiro/fs/stat`. `size` is required by KAS's
// isFSStatCapabilityResponse even though no consumer reads it.
type kiroStatBody struct {
	Type string `json:"type"`
	Size int64  `json:"size"`
}

// kiroDirEntry is one `_kiro/fs/read_directory` entry.
type kiroDirEntry struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// kiroReadDirBody answers `_kiro/fs/read_directory`. Entries is non-nil: KAS calls `.map` on it.
type kiroReadDirBody struct {
	Entries []kiroDirEntry `json:"entries"`
}

// Async under inflight with a fresh runtime context: Respond drops a write on the cancelled
// per-event ctx, and KAS's `extMethod` has no timeout.
func (in *inbound) handleKiroFSRequest(_ context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) bool {
	var handler func(context.Context, marotte.ChatID, acpResponder, *marotte.RPCResponse)
	switch msg.Method {
	case methodKiroFSStat:
		handler = in.respondKiroFSStat
	case methodKiroFSReadDirectory:
		handler = in.respondKiroFSReadDirectory
	case methodKiroFSDelete:
		handler = in.respondKiroFSDelete
	default:
		return false
	}
	in.lifetime.inflight.spawn(func() {
		ctx, cancel := in.lifetime.derivedContext()
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("kiro fs handler panic",
					"chat_id", chatID, "method", msg.Method, "panic_type", fmt.Sprintf("%T", r))
				in.respondBridge(ctx, chatID, origin, msg, nil, errors.New("internal error"))
			}
		}()
		handler(ctx, chatID, origin, msg)
	})
	return true
}

// Each verb confines the path to a root and a root-relative name, never an absolute path, so
// the verdict and the operation share a handle.
func kiroFSPath(msg *marotte.RPCResponse) (kiroFSParams, error) {
	var p kiroFSParams
	if err := parseRequest(msg, &p); err != nil {
		return kiroFSParams{}, fmt.Errorf("decode %s params: %w", msg.Method, err)
	}
	return p, nil
}

func (in *inbound) respondKiroFSStat(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	p, err := kiroFSPath(msg)
	if err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	target, err := in.confineFor(ctx, chatID, p.SessionID, p.Path, fsRead)
	if err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	defer target.release()
	// Root.Stat follows symlinks, like KAS's fs.stat; the symlink type is still reachable via read_directory.
	info, err := target.root.Stat(target.rel)
	if err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	body := kiroStatBody{Type: fsTypeFile, Size: info.Size()}
	if info.IsDir() {
		body.Type = fsTypeDirectory
	}
	in.respondBridge(ctx, chatID, origin, msg, body, nil)
}

// A missing directory answers an empty list, matching KAS's NodeFileSystem.
func (in *inbound) respondKiroFSReadDirectory(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	p, err := kiroFSPath(msg)
	if err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	target, err := in.confineFor(ctx, chatID, p.SessionID, p.Path, fsRead)
	if err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	defer target.release()
	dirEntries, err := readDirInRoot(target.root, target.rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			in.respondBridge(ctx, chatID, origin, msg, kiroReadDirBody{Entries: []kiroDirEntry{}}, nil)
			return
		}
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	hidden := in.lifetime.sensitive.Now().EntryFilter(filepath.Join(target.root.Name(), target.rel))
	dirEntries = slices.DeleteFunc(dirEntries, func(e os.DirEntry) bool { return hidden(e.Name()) })
	in.respondBridge(ctx, chatID, origin, msg, kiroReadDirBody{
		Entries: dirEntriesToWire(dirEntries),
	}, nil)
}

// readDirInRoot lists the directory at rel (os.Root has no ReadDir). O_DIRECTORY refuses a
// non-directory; O_NONBLOCK keeps a reader-less FIFO from blocking open(2).
func readDirInRoot(root *os.Root, rel string) ([]os.DirEntry, error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.ReadDir(-1)
}

// Every entry travels: KAS's ignore evaluators cover the listed directory, not its entry names.
func dirEntriesToWire(dirEntries []os.DirEntry) []kiroDirEntry {
	out := make([]kiroDirEntry, 0, len(dirEntries))
	for _, e := range dirEntries {
		entryType := fsTypeFile
		switch {
		case e.IsDir():
			entryType = fsTypeDirectory
		case e.Type()&os.ModeSymlink != 0:
			// File.ReadDir does not follow symlinks, so this branch is live.
			entryType = fsTypeSymlink
		}
		out = append(out, kiroDirEntry{Name: e.Name(), Type: entryType})
	}
	return out
}

// respondKiroFSDelete answers `_kiro/fs/delete` with `{}`. It refuses a root itself and what
// undoCopyRefusal refuses, because KAS's delete_file goes on to delete after its undo snapshot
// read failed, with no undo copy.
func (in *inbound) respondKiroFSDelete(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	p, err := kiroFSPath(msg)
	if err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	target, err := in.confineFor(ctx, chatID, p.SessionID, p.Path, fsUnlink)
	if err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	defer target.release()
	root, rel := target.root, target.rel
	// The root itself, which has exactly one root-relative spelling.
	if rel == "." {
		in.respondFSError(ctx, chatID, origin, msg, errRefusedRootDelete)
		return
	}
	// A lost delete race is unrecoverable, so the parent is pinned with
	// filesafe.OpenParentInRoot (Lstat each component, refuse symlinks, os.SameFile), and only
	// the final element is unlinked; root.Remove would follow an in-root link.
	parent, base, err := filesafe.OpenParentInRoot(root, rel)
	if err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	defer func() { _ = parent.Close() }()

	info, err := parent.Lstat(base)
	if err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	if err = undoCopyRefusal(parent, base, info); err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	// Remove unlinks a symlink rather than following it, matching KAS's fs.rm; RemoveFileInRoot
	// would refuse it (ErrNotRegular).
	if err = parent.Remove(base); err != nil {
		in.respondFSError(ctx, chatID, origin, msg, err)
		return
	}
	slog.Info("agent deleted a path", "chat_id", chatID)
	if specDir, ok := spec.DirOf(rel); ok && target.inWorkspace {
		in.specs.Mark(specDir)
	}
	// KAS's isFSDeleteCapabilityResponse throws on a non-empty `message`, so success is an empty object.
	in.respondBridge(ctx, chatID, origin, msg, struct{}{}, nil)
}

// undoCopyRefusal refuses what KAS's undo snapshot, read through fs/read_text_file, cannot hold:
// a directory, an unreadable file, or one over fsReadCap. A FIFO, socket, device or symlink holds
// no content to lose and passes unopened.
func undoCopyRefusal(parent *os.Root, base string, info os.FileInfo) error {
	if info.IsDir() {
		return errNoUndoDirectory
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	f, fi, err := filesafe.OpenRegularInRootNoFollow(parent, base)
	if err != nil {
		return fmt.Errorf("not deleted: delete_file cannot read it for its undo copy: %w", err)
	}
	_ = f.Close()
	if fi.Size() > fsReadCap {
		return errNoUndoTooLarge
	}
	return nil
}
