package server

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/httpserver/v3"
)

func TestAccessLog_AnIDStandsInTheLog(t *testing.T) {
	buf := captureLogs(t)
	mux := http.NewServeMux()
	ok := func(http.ResponseWriter, *http.Request) {}
	mux.HandleFunc("POST /api/chats/{id}/subagents/{session}/cancel", ok)
	mux.HandleFunc("GET /api/runs/{id}", ok)
	mux.HandleFunc("/api/of-tomorrow/{key}", ok)
	idem := newIdempotencyCache(idempotencyTTL)
	t.Cleanup(idem.stop)
	h := httpserver.Chain(mux, (&Server{agent: &fakeEngine{}}).middlewareStack(baseCSPPolicy, idem)...)
	for _, tc := range []struct{ method, path, want string }{
		{http.MethodPost, "/api/chats/c-0123/subagents/5b1f/cancel", "/api/chats/c-0123/subagents/5b1f/cancel"},
		{http.MethodGet, "/api/runs/wf_0123", "/api/runs/wf_0123"},
		{http.MethodPost, "/api/of-tomorrow/made-up", "/api/of-tomorrow/{key}"},
		{http.MethodGet, "/api/of-tomorrow/made-up", "/api/of-tomorrow/{key}"},
	} {
		buf.Reset()
		serveStack(h, tc.method, tc.path, "", "Sec-Fetch-Site", "same-origin")
		if !strings.Contains(buf.String(), "path="+tc.want+" ") {
			t.Errorf("%s %s is logged as\n%swant path=%s", tc.method, tc.path, buf, tc.want)
		}
	}
}

// Whoever adds a route with a new part says here whether it can be a key.
func TestAccessLog_EveryPartOfARouteIsNamed(t *testing.T) {
	route := regexp.MustCompile(`"(?:[A-Z]+ )?/api/[^" ]*\{[^" ]*"`)
	part := regexp.MustCompile(`\{([a-z_]+)(?:\.\.\.)?\}`)
	found := 0
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, r := range route.FindAllString(string(src), -1) {
			for _, p := range part.FindAllStringSubmatch(r, -1) {
				found++
				if !slices.Contains(pathParts, p[1]) {
					t.Errorf("%s: %s has the part {%s}, which the log hides. Add it to pathParts when it is no key", path, r, p[1])
				}
			}
		}
		return nil
	})
	if err != nil || found < 40 {
		t.Errorf("%d parts found (%v), want at least 40", found, err)
	}
}
