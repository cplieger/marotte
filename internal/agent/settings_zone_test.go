package agent

import (
	"net/http"
	"testing"

	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

// Not parallel: the zone of the rules holds for the process.
func TestSettings_TheTimeZoneReachesTheRulesOfBots(t *testing.T) {
	was := rule.Zone()
	t.Cleanup(func() { rule.SetZone(was) })
	set := settings.Open(t.Context(), openFile{storetest.DB(t, settings.Parts...)}, settings.AgentDirs{}, settings.Past{})
	h := reopenFixtureIn(t, set, nil)
	taps := &zoneRecorder{}
	h.rules = taps
	_, sec := testsupport.CallSettings(t, set, false, http.MethodGet, "general", "", "")
	tag, _ := sec["tag"].(string)
	if status, answer := testsupport.CallSettings(t, set, false, http.MethodPut, "general", tag, `{"value": {"time_zone": "Asia/Tokyo"}}`); status != http.StatusOK {
		t.Fatalf("PUT general = %d %v", status, answer)
	}
	changed, _ := set.TakeLanded()
	h.SettingsWritten(t.Context(), changed)
	h.SettingsWritten(t.Context(), nil)
	if rule.Zone().String() != "Asia/Tokyo" || taps.moved != 1 {
		t.Errorf("the rules go by %v and were told %d times, want Asia/Tokyo and once", rule.Zone(), taps.moved)
	}
}

type zoneRecorder struct {
	tapRecorder
	moved int
}

func (r *zoneRecorder) ZoneMoved() { r.moved++ }
