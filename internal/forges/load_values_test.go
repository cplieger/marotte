package forges

import (
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

const forgeMarker = "s3cr3t"

func TestLoad_RejectedRecordsAndOwnersAreLoggedWithoutTheirValues(t *testing.T) {
	isolateGit(t)
	cfg := t.TempDir()
	owned := specFor(KindGitHub, "ghe.test")
	owned.OwnerScopes = []string{"good", "ghp_" + forgeMarker + "/bad"}
	seedConnections(t, cfg, "bob", owned)
	recs := readRecords(t, cfg)
	recs = append(recs, connectionRecord{ID: "x-" + forgeMarker, Kind: Kind("ghp_" + forgeMarker), Host: forgeMarker + ".test"})
	writeRecords(t, cfg, recs...)
	logs := capture.Default(t)
	m, _ := newManager(t, cfg, nil)
	m.newCore = (&countingCores{}).newCore
	m.Load(t.Context())

	got := string(rendered(t, logs))
	if strings.Contains(got, forgeMarker) {
		t.Errorf("the load log quotes a rejected value:\n%s", got)
	}
	for _, want := range []string{"dropping an invalid connection record", "record=2", "stored owners were normalised", "refused_positions=2"} {
		if !strings.Contains(got, want) {
			t.Errorf("the load log lacks %q:\n%s", want, got)
		}
	}
}
