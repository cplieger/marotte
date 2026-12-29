package agent

import (
	"net/http"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport"
)

// TestBotRoutes_AnUnreadableRecordIsAServerFaultNotAbsence pins that a header the store cannot read answers 5xx:
// the Bot may still exist, so the client must not read the answer as a deletion.
func TestBotRoutes_AnUnreadableRecordIsAServerFaultNotAbsence(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub(t)
	seedSetupBot(t, cs, true)
	testsupport.SpoilChatHead(t, cs.Dir(), "c1")
	for _, path := range []string{"/api/bots/c1/setup", "/api/bots/c1/memory"} {
		t.Run(path, func(t *testing.T) {
			rec := getRoute(t, h, path)
			if rec.Code < http.StatusInternalServerError {
				t.Errorf("GET %s over an unreadable header = %d, want 5xx", path, rec.Code)
			}
			if got := decodeBody[map[string]string](t, rec); got["error"] == "" {
				t.Errorf("GET %s body = %s, want an error message", path, rec.Body)
			}
		})
	}
}
