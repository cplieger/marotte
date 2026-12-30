package composition

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/jsonfault"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/ownedfile"
	"github.com/cplieger/marotte/internal/pathless"
	"github.com/cplieger/marotte/internal/steering"
	"github.com/cplieger/toolbelt/v3"
)

// Reasons a down engine gives the reader; the server log carries the detail behind each.
var (
	errToolsRootUnfit = errors.New("a managed tools directory failed the integrity check; " +
		"the server log names each path and how to fix it")
	errToolsStartFailed = errors.New("the tools engine could not start; the server log has the cause")
	errToolsClosed      = errors.New("the tools engine is shutting down")
	errToolsNotStarted  = errors.New("the tools engine has not started")
)

// toolsSlot owns the tools engine for the app's lifetime and is tools.json's one writer while the
// engine is down. A refusal marotte survives (an unfit managed root, a tools.json toolbelt
// rejects) leaves it down with a reason, and the next valid tools.json write starts it. Safe for
// concurrent use.
type toolsSlot struct {
	build  func() (*toolbelt.Engine, error)
	engine *toolbelt.Engine
	// retired is open while tick stops an engine the slot took down, and closed once it has
	// stopped. That engine's jobs still write tools.json and tools-state.json until then, so
	// Replace waits on it before it writes or starts an engine.
	retired  chan struct{}
	down     error
	manifest string
	// labels name the tools and config folders in a log line without their paths.
	labels folderLabels
	// seen is the read of tools.json the slot last acted on; markSeen is its one setter.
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
	r, _, _ := readManifest(s.manifest)
	err := s.startLocked()
	s.markSeen(r)
	return err
}

func (s *toolsSlot) startLocked() error {
	if s.closed || s.engine != nil {
		return nil
	}
	engine, err := s.build()
	if err != nil && !errors.Is(err, toolbelt.ErrRootIntegrity) && !errors.Is(err, errToolsDirUnusable) {
		if r, _, _ := readManifest(s.manifest); r.Kind != ownedfile.Unreadable {
			// A repair that landed after toolbelt.New read the file gets one more try.
			engine, err = s.build()
		}
	}
	if err == nil {
		s.engine, s.down = engine, nil
		warnIfNoLSPEnabled(engine)
		return nil
	}
	if reason := survivableToolsFailure(err, s.manifest, s.labels); reason != nil {
		s.down = reason
		return nil
	}
	s.down = errToolsStartFailed
	return fmt.Errorf("tools engine: %w", err)
}

// Engine returns the live engine, or nil and why it is down, worded for the person reading the
// Tools tab. Exactly one of the two is non-nil.
func (s *toolsSlot) Engine() (*toolbelt.Engine, error) {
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

// installedTools is the steering generator's tools snapshot: ok false while the engine is down or
// its inventory fails.
func (s *toolsSlot) installedTools() (steering.ToolsSnapshot, bool) {
	engine, err := s.Engine()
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

// Replace is the editor's save of tools.json: through the engine's store lock while it is up,
// and written by the slot, which then starts the engine, while it is down. A save while an engine
// the slot took down is still stopping waits for that stop, or answers ctx's error. A document
// toolbelt refuses, or one that drops an essential row while the engine is up, is a
// SaveRefusalError.
func (s *toolsSlot) Replace(ctx context.Context, content []byte, check func([]byte) error) ([]byte, error) {
	if err := s.lockRetired(ctx); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	if s.engine != nil {
		if err := s.engine.ReplaceManifest(content, check); err != nil {
			return nil, manifestSaveError(err, content)
		}
		s.wroteLocked(content)
		return content, nil
	}
	if check != nil {
		r, current, problem := readManifest(s.manifest)
		if err := ownedfile.Unseen(r, current, problem); err != nil {
			return nil, err
		}
		if err := check(current); err != nil {
			return nil, err
		}
	}
	if err := toolbelt.WriteManifest(filepath.Dir(s.manifest), content); err != nil {
		return nil, manifestSaveError(err, content)
	}
	s.wroteLocked(content)
	if err := s.startLocked(); err != nil {
		slog.Error("tools: engine still down after a tools.json save", "error", logsafe.Field(err.Error()))
	} else if s.engine != nil {
		slog.Info("tools: engine started after a tools.json save")
	}
	return content, nil
}

// lockRetired takes the slot's lock once no engine the slot took down is still stopping, without
// holding the lock while it waits.
func (s *toolsSlot) lockRetired(ctx context.Context) error {
	for {
		s.mu.Lock()
		retired := s.retired
		if retired == nil {
			return nil
		}
		s.mu.Unlock()
		select {
		case <-retired:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// wroteLocked records the slot's own write, so a hold from before it never counts toward a later one.
func (s *toolsSlot) wroteLocked(content []byte) {
	s.gate.Reset()
	s.markSeen(ownedfile.Written(content))
}

func manifestSaveError(err error, content []byte) error {
	if errors.Is(err, toolbelt.ErrManifestInvalid) {
		return filebrowse.SaveRefusalError{Err: fmt.Errorf("tools.json was not saved: %s", manifestRefusal(err, content))}
	}
	ess, ok := errors.AsType[*toolbelt.EssentialError](err)
	if !ok {
		return err
	}
	return filebrowse.SaveRefusalError{
		Err: fmt.Errorf("tools.json was not saved: %s is essential to this application; disable it instead", ess.Tool),
	}
}

// tick is one pass of the tools.json watch: it acts on a read ownedfile.Gate lets through and the
// slot has not acted on yet, through the engine's store while up and by starting it while down.
// An engine the read takes down is stopped after the slot's lock is released, within ctx, so a
// running job's stop grace never holds Engine callers or a host stop.
func (s *toolsSlot) tick(ctx context.Context) {
	stop := s.actOnRead()
	if stop == nil {
		return
	}
	shutdownEngine(ctx, stop)
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.retired)
	s.retired = nil
}

// actOnRead is tick's pass under the slot's lock; it returns the engine it took down, if any.
func (s *toolsSlot) actOnRead() *toolbelt.Engine {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	r, data, problem := readManifest(s.manifest)
	if !s.gate.Observe(r) || r == s.seen {
		return nil
	}
	if s.engine != nil {
		return s.syncLocked(r, data, problem)
	}
	s.manifestChangedLocked(r, problem)
	return nil
}

// syncLocked hands an acting read to the engine's store: an unreadable one takes the engine down
// with its reason and returns it for the caller to stop; an absent one's error is a seed write that
// failed, so the engine stays up and the read stays unseen for the next tick to retry.
func (s *toolsSlot) syncLocked(r ownedfile.Read, data []byte, problem error) *toolbelt.Engine {
	var stop *toolbelt.Engine
	_, err := s.engine.SyncManifest(data, seenKind(r.Kind))
	switch {
	case r.Kind == ownedfile.Unreadable && err != nil:
		stop, s.engine = s.engine, nil
		s.retired = make(chan struct{})
		s.down = refuseManifest(problem)
	case err != nil:
		slog.Warn("tools: tools.json change not applied", "file", manifestLabel, "error", logsafe.Field(s.labels.replaceIn(err.Error())))
		if r.Kind == ownedfile.Absent {
			return nil
		}
	}
	s.markSeen(r)
	return stop
}

// manifestChangedLocked is the down engine's answer to an acting read: a valid or absent file
// starts it (toolbelt.New seeds an absent one), an unreadable one keeps it down with its reason.
func (s *toolsSlot) manifestChangedLocked(r ownedfile.Read, problem error) {
	defer s.markSeen(r)
	if r.Kind == ownedfile.Unreadable {
		s.down = refuseManifest(problem)
		return
	}
	if err := s.startLocked(); err != nil {
		slog.Error("tools: engine still down after a tools.json write", "error", logsafe.Field(err.Error()))
	} else if s.engine != nil {
		slog.Info("tools: engine started after a tools.json write")
	}
}

func (s *toolsSlot) markSeen(r ownedfile.Read) { s.seen = r }

func seenKind(k ownedfile.Kind) toolbelt.SeenKind {
	switch k {
	case ownedfile.Valid:
		return toolbelt.SeenValid
	case ownedfile.Absent:
		return toolbelt.SeenAbsent
	case ownedfile.Unreadable:
	}
	return toolbelt.SeenUnreadable
}

// toolsShutdownGrace bounds the engine's stop in Close, near the end of a host stop: an install
// still running is killed, and an apt install cut short leaves dpkg interrupted for the next.
const toolsShutdownGrace = time.Second

// Close stops the engine within toolsShutdownGrace and keeps it from starting again.
func (s *toolsSlot) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.engine == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), toolsShutdownGrace)
	defer cancel()
	shutdownEngine(ctx, s.engine)
	s.engine = nil
}

// shutdownEngine is a var so a test can hold an engine's stop as a running job's grace does.
var shutdownEngine = func(ctx context.Context, e *toolbelt.Engine) {
	if err := e.Shutdown(ctx); err != nil {
		slog.Warn("tools engine did not stop in time; the commands it still ran were killed", "error", err)
	}
}

// survivableToolsFailure returns the reader-facing reason for a toolbelt.New failure marotte
// runs on without tools, having logged it, or nil when the boot must stop. An unfit root and an
// unusable tools.json are both volume state the operator repairs from inside the container; an
// unusable tools dir is a setting the operator changes.
func survivableToolsFailure(err error, manifest string, labels folderLabels) error {
	if errors.Is(err, errToolsDirUnusable) {
		slog.Error("tools engine disabled: marotte is running without the tools subsystem",
			"error", logsafe.Field(err.Error()))
		return err
	}
	if errors.Is(err, toolbelt.ErrRootIntegrity) {
		logRootIntegrityRefusal(err, labels)
		return errToolsRootUnfit
	}
	// The file is read again for the fault's own words, and to name a read error, which carries no sentinel.
	if r, _, problem := readManifest(manifest); r.Kind == ownedfile.Unreadable {
		return refuseManifest(problem)
	}
	if errors.Is(err, toolbelt.ErrManifestInvalid) || errors.Is(err, filesafe.ErrNotRegular) {
		return refuseManifest(manifestProblem(err, nil, errors.Is(err, toolbelt.ErrManifestInvalid)))
	}
	return nil
}

func refuseManifest(problem error) error {
	slog.Error("tools engine disabled: tools.json is unusable; marotte is running without the tools subsystem",
		"file", manifestLabel, "error", logsafe.Field(problem.Error()),
		"hint", "fix it in Settings -> Tools -> Advanced configuration -> tools.json; a valid save there starts the engine")
	return fmt.Errorf("%w. Saving a valid tools.json starts the tools engine", problem)
}

// manifestLabel names tools.json in a log line by the setting its folder comes from.
const manifestLabel = configDirVar + "/" + toolsManifestName

// classifyManifest is a var so a test can fail a read of tools.json as a broken mount does.
var classifyManifest = ownedfile.Classify

// readManifest classifies tools.json as the engine reads it (following a final symlink, never
// blocking on a FIFO). problem is nil unless the read is Unreadable, and then says why for the
// person reading the Tools tab. data holds a regular file's bytes and is nil for any other read.
func readManifest(path string) (r ownedfile.Read, data []byte, problem error) {
	r, data, _, err := classifyManifest(path, ownedfile.Options{FollowFinalSymlink: true}, func(b []byte) error {
		_, err := toolbelt.ParseManifest(b)
		return err
	})
	if r.Kind == ownedfile.Unreadable {
		problem = manifestProblem(err, data, data != nil)
	}
	return r, data, problem
}

// manifestProblem words why tools.json is unusable: invalid when its bytes were refused. data is the refused document
// when the caller has it.
func manifestProblem(err error, data []byte, invalid bool) error {
	if invalid {
		return fmt.Errorf("tools.json is invalid: %s", manifestRefusal(err, data))
	}
	return fmt.Errorf("tools.json cannot be read: %w", pathless.Cause(err))
}

// manifestRefusal says why toolbelt refused a tools.json document without its text: toolbelt's refusals quote the
// stored version, tool names and versions, and encoding/json's the offending value.
func manifestRefusal(err error, data []byte) string {
	if errors.As(err, new(*json.SyntaxError)) || errors.As(err, new(*json.UnmarshalTypeError)) {
		return jsonfault.Reason(err)
	}
	var head struct {
		Version int `json:"version"`
	}
	if data != nil && json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &head) == nil &&
		head.Version != toolbelt.ManifestVersion {
		return fmt.Sprintf("its version is unsupported; want %d", toolbelt.ManifestVersion)
	}
	// A save is parsed strictly; what the lenient parse accepts was refused for a member alone.
	if _, lenient := toolbelt.ParseManifest(data); lenient == nil {
		return "it has a member tools.json does not define; check each key's spelling"
	}
	return "a tool's name, source, version, python request, requires, version arguments or probe is not accepted"
}
