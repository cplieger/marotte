package forges

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/cplieger/go/slogx/capture"
)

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
