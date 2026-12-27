package forges

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/slogx/capture"
)

const forgeMarker = "s3cr3t"

// rendered is every record logs captured, in slog's text form.
func rendered(t *testing.T, logs *capture.Recorder) []byte {
	t.Helper()
	var buf bytes.Buffer
	text := slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	for _, r := range logs.Records() {
		if err := text.Handle(t.Context(), r); err != nil {
			t.Fatalf("Setup: rendering a captured record: %v", err)
		}
	}
	return buf.Bytes()
}

// rawSettings is doc as a record's settings, written past settingsOf's checks.
func rawSettings(t *testing.T, doc map[string]any) creds.Settings {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	set, err := creds.NewSettings(data)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func TestLoad_RejectedRecordsAndOwnersAreLoggedWithoutTheirValues(t *testing.T) {
	isolateGit(t)
	cfg := t.TempDir()
	owned := specFor(KindGitHub, "ghe.test")
	owned.OwnerScopes = []string{"good", "ghp_" + forgeMarker + "/bad"}
	refused := specFor(KindGitHub, "refused.test")
	stray := specFor(KindGitHub, "stray.test")
	withStore(t, cfg, func(store *creds.FileStore) {
		putRecord(t, store, owned.ID, staticCredential(t, &owned, "bob", "test-token"))
		rec := staticCredential(t, &refused, "bob", "test-token")
		rec.Settings = rawSettings(t, map[string]any{"web_base_url": "https://" + forgeMarker + ".example"})
		putRecord(t, store, refused.ID, rec)
		putRecord(t, store, "x-"+forgeMarker, staticCredential(t, &stray, "bob", "test-token"))
	})
	logs := capture.Default(t)
	m, _ := loadedManager(t, cfg)

	got := string(rendered(t, logs))
	if strings.Contains(got, forgeMarker) {
		t.Errorf("the load log quotes a rejected value:\n%s", got)
	}
	for _, want := range []string{"saved settings are refused", "stored owners were normalised", "refused_positions=2"} {
		if !strings.Contains(got, want) {
			t.Errorf("the load log lacks %q:\n%s", want, got)
		}
	}
	if row := viewFor(t, m, refused.ID); row.Status != forgeReconnect || row.Error == nil || strings.Contains(row.Error.Message, forgeMarker) {
		t.Errorf("the refused row = %+v, want reconnect without the refused value", row)
	}
	keys, err := liveStore(t, m).Keys()
	if err != nil || slices.Contains(keys, "x-"+forgeMarker) {
		t.Errorf("store keys after the load = %q, %v; want the stray key removed", keys, err)
	}
}
