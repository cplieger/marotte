package forges

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

// overflowingSlot is a records file whose slot overflows an int: encoding/json's
// refusal quotes the number, which a hand edit may have pasted from anywhere.
const overflowingSlot = `{"connections":[{"id":"github:github.com","kind":"github","host":"github.com","slot":76543219876543219876543210}]}`

func TestConnectionRecords_AnOverflowingSlotIsMovedAsideWithoutItsValue(t *testing.T) {
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	dir := t.TempDir()
	f := newRecordsFile(dir)
	if err := os.WriteFile(f.path, []byte(overflowingSlot), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := f.load(); err != nil {
		t.Fatalf("load() over an overflowing slot = %v, want it moved aside", err)
	}
	if strings.Contains(buf.String(), "765432") {
		t.Errorf("log = %q, want no slot value", buf)
	}
	if !strings.Contains(buf.String(), "at byte") {
		t.Errorf("log = %q, want the byte offset of the refusal", buf)
	}
}

func TestRunCredentialHelper_AnOverflowingSlotIsReportedWithoutItsValue(t *testing.T) {
	cfgDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(cfgDir, credentialStoreDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, connectionsFileName), []byte(overflowingSlot), 0o600); err != nil {
		t.Fatal(err)
	}

	code, out, diag := runHelper(t, cfgDir, "get", "protocol=https\nhost=github.com\n\n")
	if code != 0 || out != "" {
		t.Errorf("RunCredentialHelper over an overflowing slot = %d, out %q; want 0 and nothing for git", code, out)
	}
	if strings.Contains(diag, "765432") || !strings.Contains(diag, "at byte") {
		t.Errorf("diag = %q, want the byte offset and no slot value", diag)
	}
}

func TestOwnersRoute_AMalformedOwnerIsRefusedInMarottesOwnWords(t *testing.T) {
	gh := githubRecord()
	_, mux := ownersRoutes(t, gh)
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))

	rec := putOwners(t, mux, gh.ID, ownersBodyOf("acme", "review-marker/sub"))

	body := decodeBody(t, rec)
	msg, _ := body["error"].(string)
	if want := "owners entry 2 is not a single user or organization name"; msg != want {
		t.Errorf("refusal message = %q, want %q", msg, want)
	}
	if strings.Contains(rec.Body.String()+buf.String(), "review-marker") {
		t.Errorf("response %s and log %q, want neither to carry the owner", rec.Body, buf)
	}
}
