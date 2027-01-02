package composition

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/ownedfile"
	"github.com/cplieger/marotte/internal/pathless"
	"github.com/cplieger/marotte/internal/steering"
	"github.com/cplieger/toolbelt/v3"
)

// Reasons a down engine gives the reader; the server log carries the detail behind each.
var (
	errToolsRootUnfit = errors.New("a folder of the tools is no folder, or leads out of the tools folder; " +
		"the server log names each path and how to fix it")
	errToolsStartFailed = errors.New("the tools engine could not start; the server log has the cause")
	errToolsClosed      = errors.New("the tools engine is shutting down")
	errToolsNotStarted  = errors.New("the tools engine has not started")
)

// toolsSlot owns the tools engine for the app's lifetime. A folder or a tools.json the engine cannot start over leaves
// it down with a reason, and the next change of tools.json tries again. Safe for concurrent use.
type toolsSlot struct {
	build func() (*toolbelt.Engine, error)
	// follow gives a running engine the address of the catalog that is saved now.
	follow   func(*toolbelt.Engine) error
	engine   *toolbelt.Engine
	down     error
	manifest string
	// labels name the tools and config folders in a log line without their paths.
	labels folderLabels
	// seen is the read of tools.json the slot last acted on.
	seen   ownedfile.Read
	gate   ownedfile.Gate
	mu     sync.Mutex
	closed bool
}

var _ filebrowse.Owner = (*toolsSlot)(nil)

func newToolsSlot(manifest string, build func() (*toolbelt.Engine, error)) *toolsSlot {
	return &toolsSlot{build: build, manifest: manifest}
}

// start brings the engine up. It returns an error only for a failure the boot must stop on; a
// survivable one is logged and leaves the engine down with its reason.
func (s *toolsSlot) start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen, _, _ = readManifest(s.manifest)
	return s.startLocked()
}

func (s *toolsSlot) startLocked() error {
	if s.closed || s.engine != nil {
		return nil
	}
	engine, err := s.build()
	if err == nil {
		s.engine, s.down = engine, nil
		warnIfNoLSPEnabled(engine)
		return nil
	}
	if s.down = survivableToolsFailure(err, s.manifest); s.down != nil {
		return nil
	}
	s.down = errToolsStartFailed
	return fmt.Errorf("tools engine: %w", err)
}

// catalogMoved lets a running engine fetch its catalog from the address that is saved now. One that is down reads the
// address when it starts.
func (s *toolsSlot) catalogMoved() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.engine == nil {
		return
	}
	err := s.follow(s.engine)
	if err == nil {
		_, err = s.engine.RefreshCatalog()
	}
	if err != nil {
		slog.Warn("tools: the catalog is not fetched from its new address", "error", logsafe.Field(err.Error()))
	}
}

// restartLocked is startLocked after a change of tools.json, which has nobody to answer to.
func (s *toolsSlot) restartLocked() {
	if err := s.startLocked(); err != nil {
		slog.Error("tools: engine still down after a tools.json write", "error", logsafe.Field(err.Error()))
	} else if s.engine != nil {
		slog.Info("tools: engine started after a tools.json write")
	}
}

func (s *toolsSlot) live() (*toolbelt.Engine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.engine != nil:
		return s.engine, nil
	case s.closed:
		return nil, errToolsClosed
	case s.down != nil:
		return nil, s.down
	default:
		return nil, errToolsNotStarted
	}
}

// Engine returns the engine, or nil and why it changes nothing now, worded for the person reading the Tools tab: it is
// down, or it waits for the repair of tools.json. Exactly one of the two is non-nil.
func (s *toolsSlot) Engine() (*toolbelt.Engine, error) {
	engine, down := s.live()
	if engine == nil {
		return nil, down
	}
	if problem := engine.ManifestProblem(); problem != nil {
		return nil, fmt.Errorf("%w. No tool is installed, changed or removed until it is repaired", problem)
	}
	return engine, nil
}

// installedTools is the steering generator's tools snapshot: ok false while the engine is down or
// its inventory fails.
func (s *toolsSlot) installedTools() (steering.ToolsSnapshot, bool) {
	engine, err := s.live()
	if err != nil {
		return steering.ToolsSnapshot{}, false
	}
	inv, err := engine.Inventory()
	if err != nil {
		return steering.ToolsSnapshot{}, false
	}
	return toolsSnapshot(inv), true
}

// toolsSnapshot keeps the rows the live probe reports installed and the system commands present.
// A disabled row is left out: its Installed means only that the engine still owns files the next
// reconcile removes.
func toolsSnapshot(inv *toolbelt.Inventory) steering.ToolsSnapshot {
	var out steering.ToolsSnapshot
	for i := range inv.Tools {
		t := &inv.Tools[i]
		if !t.Installed || t.Disabled {
			continue
		}
		out.Tools = append(out.Tools, steering.InstalledTool{
			Commands: t.Commands, Apt: strings.HasPrefix(t.Source, toolbelt.SourceApt+":"),
		})
	}
	for _, sys := range inv.System {
		if sys.Installed {
			out.System = append(out.System, sys.Name)
		}
	}
	return out
}

// Replace is the editor's save of tools.json, through the engine's store while it is up. A document toolbelt refuses,
// or one that drops an essential row while the engine is up, is a SaveRefusalError.
func (s *toolsSlot) Replace(_ context.Context, content []byte, check func([]byte) error) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var expected *[sha256.Size]byte
	if check != nil {
		r, current, problem := readManifest(s.manifest)
		if err := ownedfile.Unseen(r, current, problem); err != nil {
			return nil, err
		}
		if err := check(current); err != nil {
			return nil, err
		}
		if current != nil {
			sum := sha256.Sum256(current)
			expected = &sum
		}
	}
	if err := s.writeLocked(content, expected); err != nil {
		if stale, ok := errors.AsType[*toolbelt.StaleManifestError](err); ok {
			return nil, cmp.Or(check(stale.Current), err)
		}
		return nil, manifestSaveError(err)
	}
	// A hold from before the slot's own write never counts toward a later one.
	s.gate.Reset()
	s.seen = ownedfile.Written(content)
	if s.engine == nil {
		s.restartLocked()
	}
	return content, nil
}

func (s *toolsSlot) writeLocked(content []byte, expected *[sha256.Size]byte) error {
	if s.engine != nil {
		return s.engine.ReplaceManifest(content, expected)
	}
	return toolbelt.WriteManifest(filepath.Dir(s.manifest), content)
}

func manifestSaveError(err error) error {
	if errors.Is(err, toolbelt.ErrManifestInvalid) {
		return filebrowse.SaveRefusalError{Err: fmt.Errorf("tools.json was not saved: %w", err)}
	}
	ess, ok := errors.AsType[*toolbelt.EssentialError](err)
	if !ok {
		return err
	}
	return filebrowse.SaveRefusalError{
		Err: fmt.Errorf("tools.json was not saved: %s is essential to this application; disable it instead", ess.Tool),
	}
}

// tick is one pass of the tools.json watch: it acts on a read ownedfile.Gate lets through and the slot has not acted on
// yet. A file the engine cannot use is left to the engine, which keeps the last good one and waits for the repair.
func (s *toolsSlot) tick(context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	r, data, _ := readManifest(s.manifest)
	if !s.gate.Observe(r) || r == s.seen || r.Kind == ownedfile.Unreadable {
		return
	}
	if s.engine == nil {
		s.seen = r
		s.restartLocked()
		return
	}
	kind := toolbelt.SeenValid
	if r.Kind == ownedfile.Absent {
		kind = toolbelt.SeenAbsent
	}
	if _, err := s.engine.SyncManifest(data, kind); err != nil {
		// Unseen, so the next tick tries again.
		slog.Warn("tools: tools.json change not applied", "file", manifestLabel, "error", logsafe.Field(s.labels.replaceIn(err.Error())))
		return
	}
	s.seen = r
}

// toolsShutdownGrace bounds the engine's stop in close, near the end of a host stop: an install
// still running is killed, and an apt install cut short leaves dpkg interrupted for the next.
const toolsShutdownGrace = time.Second

// close stops the engine within toolsShutdownGrace and keeps it from starting again.
func (s *toolsSlot) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.engine == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), toolsShutdownGrace)
	defer cancel()
	if err := s.engine.Shutdown(ctx); err != nil {
		slog.Warn("tools engine did not stop in time; the commands it still ran were killed", "error", err)
	}
	s.engine = nil
}

// survivableToolsFailure returns the reader-facing reason for a toolbelt.New failure marotte runs on without tools,
// having logged it, or nil when the boot must stop. Each is something the operator repairs from inside the container,
// or a setting they change.
func survivableToolsFailure(err error, manifest string) error {
	if errors.Is(err, errToolsDirUnusable) {
		slog.Error("tools engine disabled: marotte is running without the tools subsystem",
			"error", logsafe.Field(err.Error()))
		return err
	}
	if errors.Is(err, toolbelt.ErrRootIntegrity) {
		logRootIntegrityRefusal(err)
		return errToolsRootUnfit
	}
	// A tools.json with a mistake starts the engine. One that is no file, or that the disk withholds, does not.
	r, _, problem := readManifest(manifest)
	if r.Kind != ownedfile.Unreadable {
		return nil
	}
	problem = fmt.Errorf("tools.json cannot be read: %w", pathless.Cause(problem))
	slog.Error("tools engine disabled: marotte is running without the tools subsystem",
		"file", manifestLabel, "error", logsafe.Field(problem.Error()),
		"hint", "put a readable tools.json there, or delete it to begin with the list marotte ships; the engine then starts by itself")
	return problem
}

// manifestLabel names tools.json in a log line by the setting its folder comes from.
const manifestLabel = configDirVar + "/" + toolsManifestName

// classifyManifest is a var so a test can fail a read of tools.json as a broken mount does.
var classifyManifest = ownedfile.Classify

// readManifest classifies tools.json as the engine reads it (following a final symlink, never blocking on a FIFO).
// problem is nil unless the read is Unreadable. data holds a regular file's bytes and is nil for any other read.
func readManifest(path string) (r ownedfile.Read, data []byte, problem error) {
	r, data, _, problem = classifyManifest(path, ownedfile.Options{FollowFinalSymlink: true}, func(b []byte) error {
		_, err := toolbelt.ParseManifest(b)
		return err
	})
	return r, data, problem
}
