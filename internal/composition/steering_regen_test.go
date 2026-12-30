package composition

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/steering"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

func TestRegenerateSteering(t *testing.T) {
	writeFailed := fmt.Errorf("steering: write environment.md: %w", syscall.ENOTDIR)
	cases := []struct {
		name    string
		cancel  bool // the ctx is cancelled before generate returns
		err     error
		wantLog bool
	}{
		{name: "a cancelled ctx is a quiet stop", cancel: true, err: fmt.Errorf("stopped: %w", context.Canceled)},
		{name: "an expired ctx is a quiet stop", err: fmt.Errorf("stopped: %w", context.DeadlineExceeded)},
		{name: "a write failure with a live ctx logs", err: writeFailed, wantLog: true},
		{name: "a write failure racing a cancel logs", cancel: true, err: writeFailed, wantLog: true},
		{name: "a success logs nothing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := &lockedBuffer{}
			capture.SwapDefault(t, slog.New(slog.NewTextHandler(logs, nil)))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			regenerateSteering(ctx, func(context.Context) error {
				if tc.cancel {
					cancel()
				}
				return tc.err
			})

			logged := strings.Contains(logs.String(), `level=ERROR msg="steering: environment.md not written"`)
			if logged != tc.wantLog {
				t.Errorf("logged an ERROR: %v, want %v:\n%s", logged, tc.wantLog, logs.String())
			}
		})
	}
}

func TestRegenerateSteering_ACancelBeforeTheRenderLogsNothing(t *testing.T) {
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	logs := &lockedBuffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(logs, nil)))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	regenerateSteering(ctx, steering.New(steering.Config{WorkDir: t.TempDir(), ConfigDir: t.TempDir()}).Generate)

	if out := logs.String(); out != "" {
		t.Errorf("a regeneration cancelled before its render logged:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".kiro", "steering", "environment.md")); !os.IsNotExist(err) {
		t.Errorf("a cancelled regeneration wrote environment.md (stat error %v)", err)
	}
}

// The engine trust hook rewrites environment.md for the trust of the spawn it runs before.
func TestSteeringTrustHook_RewritesEnvironmentForTheSpawnsTrust(t *testing.T) {
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	workDir := t.TempDir()
	repo := filepath.Join(workDir, "cloned")
	for path, body := range map[string]string{
		filepath.Join(repo, ".git", "HEAD"):                    "ref: refs/heads/main\n",
		filepath.Join(repo, ".kiro", "steering", "planted.md"): "---\ninclusion: always\n---\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hook := steeringTrustHook(steering.New(steering.Config{WorkDir: workDir, ConfigDir: t.TempDir(), ToolsDir: t.TempDir()}))
	read := func() string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(home, ".kiro", "steering", "environment.md"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	if err := hook(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if out := read(); strings.Contains(out, "planted.md") || !strings.Contains(out, "The agent engine is untrusted") {
		t.Errorf("untrusted spawn: environment.md routes to repository steering or lacks the notice:\n%s", out)
	}
	if err := hook(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if out := read(); !strings.Contains(out, "planted.md") {
		t.Errorf("trusted spawn: environment.md lost the routing table:\n%s", out)
	}
}

// An untrusted render that does not land fails closed: the trust hook fails the spawn and the session-open step
// refuses, since environment.md still holds the trusted routing table. A failed trusted render only logs, because the
// untrusted file it leaves routes to less.
func TestRenderForTrust_AnUnwrittenUntrustedRenderFailsClosed(t *testing.T) {
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(&lockedBuffer{}, nil)))
	steer := steering.New(steering.Config{WorkDir: t.TempDir(), ConfigDir: t.TempDir(), ToolsDir: t.TempDir()})
	hook := steeringTrustHook(steer)
	if err := hook(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	steeringDir := filepath.Join(home, ".kiro", "steering")
	if err := os.RemoveAll(steeringDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(steeringDir, []byte("not a directory\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := hook(t.Context(), true); !errors.Is(err, errUntrustedSteering) {
		t.Errorf("untrusted spawn over a failed write: hook = %v, want errUntrustedSteering", err)
	}
	if err := renderForTrust(t.Context(), steer); !errors.Is(err, errUntrustedSteering) {
		t.Errorf("session open over a failed untrusted write = %v, want errUntrustedSteering", err)
	}
	if err := hook(t.Context(), false); err != nil {
		t.Errorf("trusted spawn over a failed write: hook = %v, want nil", err)
	}

	if err := os.Remove(steeringDir); err != nil {
		t.Fatal(err)
	}
	if err := hook(t.Context(), true); err != nil {
		t.Errorf("untrusted spawn once the write lands: hook = %v, want nil", err)
	}
	if err := renderForTrust(t.Context(), steer); err != nil {
		t.Errorf("session open once the untrusted render landed = %v, want nil", err)
	}
}
