package push

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

const pushMarker = "review-marker"

func pushLogs(t *testing.T) *strings.Builder {
	t.Helper()
	buf := &strings.Builder{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

func TestLoadSubs_ADisallowedEndpointIsLoggedByPosition(t *testing.T) {
	dir := t.TempDir()
	writeSubsFile(t, dir, "https://fcm.googleapis.com/fcm/send/ok", "https://"+pushMarker+".invalid/x")
	logs := pushLogs(t)
	s := &Service{dir: dir, subs: make(map[string]marotte.PushSubscription)}
	s.loadSubs()
	out := logs.String()
	if strings.Contains(out, pushMarker) || !strings.Contains(out, "entry=2") {
		t.Errorf("drop line must name entry 2 and no host; logs:\n%s", out)
	}
}

func TestLoadSubs_AMalformedFileIsReportedByOffset(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "push-subs.json"), []byte(`[{"endpoint":`+pushMarker+`}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := pushLogs(t)
	s := &Service{dir: dir, subs: make(map[string]marotte.PushSubscription)}
	s.loadSubs()
	out := logs.String()
	if strings.Contains(out, pushMarker) || strings.Contains(out, "invalid character") || !strings.Contains(out, "at byte 14") {
		t.Errorf("read-subs line must give the byte offset and quote nothing; logs:\n%s", out)
	}
}

func TestLoadKeys_AMalformedKeysFileIsReportedByOffset(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vapid-keys.json"), []byte(`{"privateKey":`+pushMarker+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := pushLogs(t)
	s := New(t.Context(), dir, testSubject)
	defer s.Close()
	out := logs.String()
	if strings.Contains(out, pushMarker) || strings.Contains(out, "invalid character") || !strings.Contains(out, "at byte 15") {
		t.Errorf("unusable-keys line must give the byte offset and quote nothing; logs:\n%s", out)
	}
}
