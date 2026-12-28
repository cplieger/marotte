package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
)

type respondingBridge struct {
	*fakeBridge

	done chan struct{}
	// respondErr fails the write itself, as a bridge that died mid-turn does.
	respondErr error
	response   struct {
		result any
		err    error
		id     int64
	}
	respMu sync.Mutex
}

func newRespondingBridge() *respondingBridge {
	return &respondingBridge{
		fakeBridge: newFakeBridge(),
		done:       make(chan struct{}, 1),
	}
}

func (b *respondingBridge) Respond(_ context.Context, id int64, result any, err error) error {
	b.respMu.Lock()
	b.response.id = id
	b.response.result = result
	b.response.err = err
	writeErr := b.respondErr
	b.respMu.Unlock()
	select {
	case b.done <- struct{}{}:
	default:
	}
	return writeErr
}

func hubForFSTest(t *testing.T, workDir string, opts ...Option) (*Runtime, *respondingBridge) {
	t.Helper()
	return hubForFSTestOn(t, workDir, newTestChatStore(t), opts...)
}

// hubForFSTestOn is hubForFSTest on the chat store cs.
func hubForFSTestOn(t *testing.T, workDir string, cs *testChatStore, opts ...Option) (*Runtime, *respondingBridge) {
	t.Helper()
	br := newRespondingBridge()
	factory := func() engineSession { return br }
	h := newRuntimeOn(t.Context(), workDir, fakeEngineOf(factory, nil), cs, opts...)
	cs.wire(h)
	awaitBoot(h)
	_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true })
	sb, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil {
		t.Fatalf("Setup: OpenBridge(c1): %v", err)
	}
	sb.attach(br) // ensure the map entry uses our respondingBridge
	h.bridge.mgr.mu.Lock()
	h.bridge.mgr.bridges["c1"] = sb
	h.bridge.mgr.mu.Unlock()
	return h, br
}

func TestResolveInsideWorkDir(t *testing.T) {
	t.Parallel()

	type tc struct {
		setupFn  func(t *testing.T, work string)
		wantPath func(work string) string
		name     string
		input    string
		wantErr  bool
		skipWin  bool
	}

	cases := []tc{
		{
			name:    "rejects empty path",
			input:   "",
			wantErr: true,
		},
		{
			name:    "rejects dot-dot escape",
			input:   "../etc/passwd",
			wantErr: true,
		},
		{
			name:  "accepts inside path",
			input: "sub/file.txt",
			wantPath: func(work string) string {
				return filepath.Join(work, "sub", "file.txt")
			},
		},
		{
			name:    "follows symlink inside workdir",
			skipWin: true,
			setupFn: func(t *testing.T, work string) {
				target := filepath.Join(work, "real.txt")
				if err := os.WriteFile(target, []byte("hello"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, filepath.Join(work, "link.txt")); err != nil {
					t.Fatal(err)
				}
			},
			input: "link.txt",
			wantPath: func(work string) string {
				return filepath.Join(work, "real.txt")
			},
		},
		{
			name:    "rejects symlink escaping workdir",
			skipWin: true,
			setupFn: func(t *testing.T, work string) {
				outside := t.TempDir()
				outsideFile := filepath.Join(outside, "secret.txt")
				if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outsideFile, filepath.Join(work, "escape.txt")); err != nil {
					t.Fatal(err)
				}
			},
			input:   "escape.txt",
			wantErr: true,
		},
		{
			name:    "rejects symlinked parent escaping workdir",
			skipWin: true,
			setupFn: func(t *testing.T, work string) {
				outside := t.TempDir()
				if err := os.Symlink(outside, filepath.Join(work, "escape-dir")); err != nil {
					t.Fatal(err)
				}
			},
			input:   "escape-dir/new.txt",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skipWin && runtime.GOOS == "windows" {
				t.Skip("symlinks need admin on windows")
			}
			work := t.TempDir()
			if tc.setupFn != nil {
				tc.setupFn(t, work)
			}
			h, _ := hubForFSTest(t, work)
			got, err := h.lifecycle.resolveInsideWorkDir(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Error("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantPath != nil {
				if want := tc.wantPath(work); got != want {
					t.Errorf("got %q, want %q", got, want)
				}
			}
		})
	}
}

func TestRespondFSRead_Success(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "hello.txt"), []byte("hi\nworld\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h, br := hubForFSTest(t, work)
	id := int64(1)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSRead,
		Params: mustJSON(t, map[string]any{"path": "hello.txt"}),
	}
	h.inbound.respondFSRead(t.Context(), "c1", h.originOf("c1"), msg)
	<-br.done

	res, ok := br.response.result.(map[string]any)
	if !ok || res["content"] != "hi\nworld\n" {
		t.Errorf("unexpected response: %+v err=%v", br.response.result, br.response.err)
	}
}

func TestRespondFSRead_MissingPath(t *testing.T) {
	t.Parallel()
	h, br := hubForFSTest(t, t.TempDir())
	id := int64(2)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSRead,
		Params: mustJSON(t, map[string]any{}),
	}
	h.inbound.respondFSRead(t.Context(), "c1", h.originOf("c1"), msg)
	<-br.done

	if br.response.err == nil {
		t.Error("expected error for missing path")
	}
}

func TestRespondFSRead_LineLimitWindow(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "file.txt"), []byte("a\nb\nc\nd\ne\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h, br := hubForFSTest(t, work)
	id := int64(3)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSRead,
		Params: mustJSON(t, map[string]any{"path": "file.txt", "line": 2, "limit": 2}),
	}
	h.inbound.respondFSRead(t.Context(), "c1", h.originOf("c1"), msg)
	<-br.done

	res, ok := br.response.result.(map[string]any)
	if !ok || res["content"] != "b\nc\n" {
		t.Errorf("unexpected response: %+v", br.response.result)
	}
}

func TestRespondFSRead_SizeCapRejects(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	huge := make([]byte, fsReadCap+1)
	if err := os.WriteFile(filepath.Join(work, "big.txt"), huge, 0o644); err != nil {
		t.Fatal(err)
	}
	h, br := hubForFSTest(t, work)
	id := int64(4)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSRead,
		Params: mustJSON(t, map[string]any{"path": "big.txt"}),
	}
	h.inbound.respondFSRead(t.Context(), "c1", h.originOf("c1"), msg)
	<-br.done

	// The sentinel: respondFSError classifies it as routine, so this also pins the log level.
	if !errors.Is(br.response.err, errCapExceeded) {
		t.Errorf("respondFSWrite(%d bytes) response.err = %v, want %v", fsWriteCap+1, br.response.err, errCapExceeded)
	}
}

// The cap is the largest write accepted, not the first refused.
func TestRespondFSWrite_AcceptsAWriteExactlyAtTheCap(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	h, br := hubForFSTest(t, work)
	id := int64(9)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSWrite,
		Params: mustJSON(t, map[string]any{"path": "at-cap.txt", "content": strings.Repeat("x", fsWriteCap)}),
	}
	h.inbound.respondFSWrite(t.Context(), "c1", h.originOf("c1"), msg)
	select {
	case <-br.done:
	case <-time.After(10 * time.Second):
		t.Fatal("respondFSWrite did not respond")
	}

	br.respMu.Lock()
	gotErr := br.response.err
	br.respMu.Unlock()
	if gotErr != nil {
		t.Fatalf("respondFSWrite(%d bytes) response.err = %v, want nil at the cap", fsWriteCap, gotErr)
	}
	data, err := os.ReadFile(filepath.Join(work, "at-cap.txt"))
	if err != nil {
		t.Fatalf("read back the at-cap write: %v", err)
	}
	if len(data) != fsWriteCap {
		t.Errorf("wrote %d bytes, want %d", len(data), fsWriteCap)
	}
}

func TestRespondFSWrite_Success(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	h, br := hubForFSTest(t, work)
	id := int64(5)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSWrite,
		Params: mustJSON(t, map[string]any{"path": "out.txt", "content": "written"}),
	}
	h.inbound.respondFSWrite(t.Context(), "c1", h.originOf("c1"), msg)
	<-br.done

	if br.response.err != nil {
		t.Fatalf("unexpected error: %v", br.response.err)
	}
	data, err := os.ReadFile(filepath.Join(work, "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "written" {
		t.Errorf("got %q, want 'written'", string(data))
	}
}

func TestRespondFSWrite_CreatesParentDirs(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	h, br := hubForFSTest(t, work)
	id := int64(6)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSWrite,
		Params: mustJSON(t, map[string]any{"path": "nested/deeply/out.txt", "content": "ok"}),
	}
	h.inbound.respondFSWrite(t.Context(), "c1", h.originOf("c1"), msg)
	<-br.done

	if br.response.err != nil {
		t.Fatalf("unexpected error: %v", br.response.err)
	}
	if _, err := os.Stat(filepath.Join(work, "nested", "deeply", "out.txt")); err != nil {
		t.Errorf("file not created: %v", err)
	}
}

func TestRespondFSWrite_RejectsSymlinkEscape(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need admin on windows")
	}
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "target.txt")
	if err := os.WriteFile(outsideFile, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	link := filepath.Join(work, "escape.txt")
	if err := os.Symlink(outsideFile, link); err != nil {
		t.Fatal(err)
	}
	h, br := hubForFSTest(t, work)
	id := int64(7)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSWrite,
		Params: mustJSON(t, map[string]any{"path": "escape.txt", "content": "HIJACKED"}),
	}
	h.inbound.respondFSWrite(t.Context(), "c1", h.originOf("c1"), msg)
	<-br.done

	if br.response.err == nil {
		t.Fatal("expected symlink escape to be rejected")
	}
	// The outside file must be unchanged.
	data, err := os.ReadFile(outsideFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "original" {
		t.Errorf("outside file was written through symlink: %q", string(data))
	}
}

func TestRespondFSWrite_CapRejects(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	h, br := hubForFSTest(t, work)
	id := int64(8)
	huge := strings.Repeat("x", fsWriteCap+1)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSWrite,
		Params: mustJSON(t, map[string]any{"path": "out.txt", "content": huge}),
	}
	h.inbound.respondFSWrite(t.Context(), "c1", h.originOf("c1"), msg)
	<-br.done

	if br.response.err == nil || !strings.Contains(br.response.err.Error(), "cap") {
		t.Errorf("expected cap error, got %v", br.response.err)
	}
}

func TestHandleFSRequest_ReturnsFalseForNonFSMethod(t *testing.T) {
	t.Parallel()
	h, _ := hubForFSTest(t, t.TempDir())
	id := int64(9)
	msg := &marotte.RPCResponse{ID: &id, Method: "session/update", Params: json.RawMessage(`{}`)}
	if h.inbound.handleFSRequest(t.Context(), "c1", h.originOf("c1"), msg) {
		t.Error("handleFSRequest claimed non-fs method")
	}
}

func TestHandleFSRequest_DispatchesFSRead(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "hi.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	h, br := hubForFSTest(t, work)
	id := int64(10)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSRead,
		Params: mustJSON(t, map[string]any{"path": "hi.txt"}),
	}
	if !h.inbound.handleFSRequest(t.Context(), "c1", h.originOf("c1"), msg) {
		t.Fatal("handleFSRequest returned false for fs/read_text_file")
	}
	<-br.done
	if br.response.err != nil {
		t.Errorf("unexpected error: %v", br.response.err)
	}
}

// A missing file answers in KAS's not-found dialect, so a create's undo snapshot reads as empty.
func TestRespondFSRead_MissingFileSaysPathDoesNotExist(t *testing.T) {
	t.Parallel()
	h, br := hubForFSTest(t, t.TempDir())
	id := int64(901)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSRead,
		Params: mustJSON(t, map[string]any{"path": "ghost.txt"}),
	}
	h.inbound.respondFSRead(t.Context(), "c1", h.originOf("c1"), msg)
	<-br.done
	if err := br.response.err; err == nil || !strings.HasPrefix(err.Error(), kasNotFoundPrefix) {
		t.Errorf("respondFSRead(missing file) err = %v, want a message starting %q", err, kasNotFoundPrefix)
	}
}

// Exactly fsReadCap bytes reads successfully.
func TestRespondFSRead_ExactCapBoundarySucceeds(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	data := bytes.Repeat([]byte("a"), fsReadCap)
	if err := os.WriteFile(filepath.Join(work, "exact.txt"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	h, br := hubForFSTest(t, work)
	id := int64(902)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSRead,
		Params: mustJSON(t, map[string]any{"path": "exact.txt"}),
	}
	h.inbound.respondFSRead(t.Context(), "c1", h.originOf("c1"), msg)
	<-br.done
	if br.response.err != nil {
		t.Fatalf("respondFSRead(exact cap) err = %v, want nil (boundary is strict >)", br.response.err)
	}
	res, ok := br.response.result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T, want map[string]any", br.response.result)
	}
	content, _ := res["content"].(string)
	if len(content) != fsReadCap {
		t.Errorf("content length = %d, want %d", len(content), fsReadCap)
	}
}

// respondFSWrite reports a write error (a directory at the target) and otherwise answers success.
func TestRespondFSWrite_ErrCheck(t *testing.T) {
	t.Parallel()
	t.Run("write_failure_reports_error", func(t *testing.T) {
		work := t.TempDir()
		if err := os.Mkdir(filepath.Join(work, "dir-target"), 0o755); err != nil {
			t.Fatal(err)
		}
		h, br := hubForFSTest(t, work)
		id := int64(8137)
		msg := &marotte.RPCResponse{
			ID:     &id,
			Method: marotte.MethodFSWrite,
			Params: mustJSON(t, map[string]any{"path": "dir-target", "content": "x"}),
		}
		h.inbound.respondFSWrite(t.Context(), "c1", h.originOf("c1"), msg)
		select {
		case <-br.done:
		case <-time.After(3 * time.Second):
			t.Fatal("respondFSWrite did not respond")
		}
		br.respMu.Lock()
		gotErr := br.response.err
		br.respMu.Unlock()
		if gotErr == nil {
			t.Errorf("respondFSWrite(dir target) response.err = nil, want non-nil")
		}
	})

	t.Run("write_success_reports_result_map", func(t *testing.T) {
		work := t.TempDir()
		h, br := hubForFSTest(t, work)
		id := int64(8138)
		msg := &marotte.RPCResponse{
			ID:     &id,
			Method: marotte.MethodFSWrite,
			Params: mustJSON(t, map[string]any{"path": "ok.txt", "content": "hello"}),
		}
		h.inbound.respondFSWrite(t.Context(), "c1", h.originOf("c1"), msg)
		select {
		case <-br.done:
		case <-time.After(3 * time.Second):
			t.Fatal("respondFSWrite did not respond")
		}
		br.respMu.Lock()
		gotErr := br.response.err
		gotRes := br.response.result
		br.respMu.Unlock()
		if gotErr != nil {
			t.Fatalf("respondFSWrite(success) response.err = %v, want nil", gotErr)
		}
		if _, ok := gotRes.(map[string]any); !ok {
			t.Errorf("respondFSWrite(success) result = %T, want map[string]any", gotRes)
		}
		data, rErr := os.ReadFile(filepath.Join(work, "ok.txt"))
		if rErr != nil || string(data) != "hello" {
			t.Errorf("file content = %q, err=%v, want %q", string(data), rErr, "hello")
		}
	})
}

// respondBridge stays log-silent on success.
func TestRespondBridge_NoErrorLogOnSuccess(t *testing.T) {
	h, _ := hubForFSTest(t, t.TempDir())
	id := int64(903)
	msg := &marotte.RPCResponse{ID: &id, Method: marotte.MethodFSRead, Params: mustJSON(t, map[string]any{})}

	logs := captureLogs(t)
	h.inbound.respondBridge(t.Context(), "c1", h.originOf("c1"), msg, map[string]any{"ok": true}, nil)
	if got := logs.String(); strings.Contains(got, "fs response write failed") {
		t.Errorf("unexpected respond-failure error log on success: %s", got)
	}
}

// droppingBridge refuses every Respond, like a bridge whose stdin is gone.
type droppingBridge struct {
	*fakeBridge
}

func (*droppingBridge) Respond(_ context.Context, _ int64, _ any, _ error) error {
	return errors.New("bridge stdin closed")
}

// TestRespondOn_ReportsOnlyAFailureOnALiveBridge pins which refused write is a failure: one on
// the chat's live bridge returns its error, one on a bridge that has ended or exited drops at Debug. No
// t.Parallel: captureLogs swaps the slog default.
func TestRespondOn_ReportsOnlyAFailureOnALiveBridge(t *testing.T) {
	id := int64(904)
	msg := &marotte.RPCResponse{ID: &id, Method: methodTermOutput}
	const droppedLine = "answer dropped: the bridge it arrived on has ended"

	t.Run("live_bridge_refused", func(t *testing.T) {
		h := hubWithBridge(t, t.TempDir(), &droppingBridge{fakeBridge: newFakeBridge()})
		logs := captureLogs(t)
		if err := respondOn(t.Context(), h.bridge.mgr, "c1", h.originOf("c1"), msg, map[string]any{"ok": true}, nil); err == nil {
			t.Error("respondOn(live bridge refuses the write) = nil, want its error")
		}
		if got := logs.String(); strings.Contains(got, droppedLine) {
			t.Errorf("respondOn(live bridge refuses the write) logged %q, want no ended-bridge line", got)
		}
	})

	t.Run("ended_bridge_refused", func(t *testing.T) {
		h := hubWithBridge(t, t.TempDir(), newFakeBridge())
		ended := &droppingBridge{fakeBridge: newFakeBridge()}
		logs := captureLogs(t)
		if err := respondOn(t.Context(), h.bridge.mgr, "c1", ended, msg, map[string]any{"ok": true}, nil); err != nil {
			t.Errorf("respondOn(ended bridge refuses the write) = %v, want nil", err)
		}
		if got := logs.String(); !strings.Contains(got, droppedLine) {
			t.Errorf("respondOn(ended bridge refuses the write) logged %q, want the ended-bridge line", got)
		}
	})

	t.Run("exited_bridge_refused", func(t *testing.T) {
		h := hubWithBridge(t, t.TempDir(), &exitedBridge{fakeBridge: newFakeBridge()})
		logs := captureLogs(t)
		if err := respondOn(t.Context(), h.bridge.mgr, "c1", h.originOf("c1"), msg, map[string]any{"ok": true}, nil); err != nil {
			t.Errorf("respondOn(still-registered bridge refuses because it exited) = %v, want nil", err)
		}
		if got := logs.String(); !strings.Contains(got, droppedLine) {
			t.Errorf("respondOn(still-registered bridge refuses because it exited) logged %q, want the ended-bridge line", got)
		}
	})

	t.Run("accepted", func(t *testing.T) {
		h := hubWithBridge(t, t.TempDir(), newFakeBridge())
		if err := respondOn(t.Context(), h.bridge.mgr, "c1", h.originOf("c1"), msg, map[string]any{"ok": true}, nil); err != nil {
			t.Errorf("respondOn(accepted write) = %v, want nil", err)
		}
	})
}

func TestRespondFSError_BoundsAndNormalizesTheLogAttribute(t *testing.T) {
	h, br := hubForFSTest(t, t.TempDir())
	id := int64(905)
	msg := &marotte.RPCResponse{ID: &id, Method: marotte.MethodFSRead}
	raw := "path\n\t\u202e" + strings.Repeat("x", 400)

	logs := captureLogs(t)
	h.inbound.respondFSError(t.Context(), "c1", h.originOf("c1"), msg, errors.New(raw))
	<-br.done

	var record map[string]any
	if err := json.Unmarshal(bytes.TrimSpace([]byte(logs.String())), &record); err != nil {
		t.Fatalf("decode fs failure log: %v; raw log: %s", err, logs.String())
	}
	got, ok := record["error"].(string)
	if !ok {
		t.Fatalf("fs failure log error attribute type = %T, want string", record["error"])
	}
	if strings.ContainsAny(got, "\n\t\r") {
		t.Errorf("fs failure log error attribute contains a line-breaking control: %q", got)
	}
	if strings.ContainsRune(got, '\u202e') {
		t.Errorf("fs failure log error attribute contains a bidi override: %q", got)
	}
	// logsafe.Field adds textsafe's "..." outside the cap, so a truncated attribute is MaxFieldBytes+3 bytes.
	if maxLen := logsafe.MaxFieldBytes + len("..."); len(got) > maxLen {
		t.Errorf("fs failure log error attribute length = %d, want at most %d bytes", len(got), maxLen)
	}
}
