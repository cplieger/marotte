package powers

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/slogx/capture"
)

const refusalMarker = "review-marker"

func assertNoMarker(t *testing.T, errs []error, wants ...string) {
	t.Helper()
	if len(errs) == 0 {
		t.Fatal("legacyServers reported nothing")
	}
	var all []string
	for _, err := range errs {
		all = append(all, err.Error())
	}
	text := strings.Join(all, "\n")
	if strings.Contains(text, refusalMarker) {
		t.Errorf("the report quotes a server key: %s", text)
	}
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("the report lacks %q: %s", w, text)
		}
	}
}

func TestLegacyServers_AMistypedServerIsReportedWithoutItsKey(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "local", "mcp.json"), `{"mcpServers":{"`+refusalMarker+`":1}}`, 0o644)
	_, errs := legacyServers(dir)
	assertNoMarker(t, errs, "power local", "at byte 32")
}

func TestLegacyServers_ACollisionNamesEachServerByPosition(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a-b", "mcp.json"), `{"mcpServers":{"`+refusalMarker+`":{"command":"x"}}}`, 0o644)
	writeFile(t, filepath.Join(dir, "a", "mcp.json"),
		`{"mcpServers":{"keep":{"command":"y"},"b-`+refusalMarker+`":{"command":"z"}}}`, 0o644)
	servers, errs := legacyServers(dir)
	if _, ok := servers["power-a-keep"]; !ok || len(servers) != 1 {
		t.Errorf("servers = %v, want only power-a-keep", sortedNames(servers))
	}
	assertNoMarker(t, errs, "power a: mcpServers entry 2 ", "power a-b: mcpServers entry 1 ")
}

// Not parallel: it swaps the process-wide slog default.
func TestSync_AMistypedLocalPowerIsLoggedWithoutItsKey(t *testing.T) {
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, nil)))
	m, _, _, installed := newTestManager(t, 0)
	writeFile(t, filepath.Join(installed, "local", "mcp.json"), `{"mcpServers":{"`+refusalMarker+`":1}}`, 0o644)
	if err := m.Sync(t.Context(), fixedMode(ServersActive)); err == nil {
		t.Fatal("Sync over a mistyped mcp.json = nil, want a PartialError")
	}
	if strings.Contains(buf.String(), refusalMarker) || !strings.Contains(buf.String(), "at byte 32") {
		t.Errorf("the warning quotes the key or lacks its offset:\n%s", buf)
	}
}
