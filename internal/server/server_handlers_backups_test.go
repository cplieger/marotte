package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func TestHandleChatBackups(t *testing.T) {
	s := &Server{chatBackups: func(context.Context) marotte.ChatBackups {
		return marotte.ChatBackups{Folder: "/config/backups", Backups: []marotte.ChatBackup{{Name: "marotte-a.db", MadeAt: 7, Bytes: 9}}}
	}}
	for method, want := range map[string]int{http.MethodGet: http.StatusOK, http.MethodPost: http.StatusMethodNotAllowed} {
		rec := httptest.NewRecorder()
		s.handleChatBackups(rec, httptest.NewRequest(method, "/api/backups", nil))
		if rec.Code != want {
			t.Errorf("%s /api/backups = %d, want %d", method, rec.Code, want)
		}
		if body := rec.Body.String(); want == http.StatusOK && !strings.Contains(body, `"name":"marotte-a.db","made_at":7,"bytes":9`) {
			t.Errorf("GET /api/backups = %s", body)
		}
	}
}
