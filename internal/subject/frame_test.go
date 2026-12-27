package subject

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

type framePayload struct {
	Upserts []*Row[testRow] `json:"upserts"`
	Removed []string        `json:"removed"`
}

func TestChangeEvent_StampsAChangeThatFits(t *testing.T) {
	var v Versions
	r := newTestRows(&v)
	c, _ := r.Apply(map[string]testRow{"a": {"a", 1}}, []string{"gone"})
	evt := marotte.NewEvent(marotte.EventLiveRun, "", framePayload{Upserts: c.Upserts, Removed: c.Removed})
	evt.Topic = "t"

	got, err := ChangeEvent(c, evt)
	if err != nil {
		t.Fatalf("ChangeEvent: %v", err)
	}
	if got.Type != marotte.EventLiveRun || got.Topic != "t" {
		t.Errorf("event = %s on %q, want the writer's %s on %q", got.Type, got.Topic, marotte.EventLiveRun, "t")
	}
	if got.Subject == nil || *got.Subject != c.Stamp() {
		t.Errorf("stamp = %+v, want the change's %+v", got.Subject, c.Stamp())
	}
	if _, ok := got.Payload.(framePayload); !ok {
		t.Errorf("payload = %T, want the writer's rows", got.Payload)
	}
}

// A change whose rows encode past the bound goes out as its stamp alone on the same topic, and the
// reader reads `?since`; one at the bound still carries its rows.
func TestChangeEvent_ChangeOverTheBoundCarriesItsVersionOnly(t *testing.T) {
	for _, tc := range []struct {
		name      string
		extra     int
		rowsGoOut bool
	}{
		{"at the bound", 0, true},
		{"one byte over", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var v Versions
			r := newTestRows(&v)
			c, _ := r.Apply(map[string]testRow{"a": {"x", 1}}, nil)
			payload := framePayload{Upserts: c.Upserts}
			base, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			pad := FrameRowsBytes - len(base) + tc.extra
			row := *c.Upserts[0]
			row.Value.Name = "x" + strings.Repeat("y", pad)
			payload.Upserts = []*Row[testRow]{&row}
			evt := marotte.NewEvent(marotte.EventLiveRun, "", payload)
			evt.Topic = "t"

			got, err := ChangeEvent(c, evt)
			if err != nil {
				t.Fatalf("ChangeEvent: %v", err)
			}
			if got.Subject == nil || *got.Subject != c.Stamp() || got.Topic != "t" {
				t.Fatalf("event = %+v on %q, want the change's stamp %+v on %q", got.Subject, got.Topic, c.Stamp(), "t")
			}
			if tc.rowsGoOut {
				if got.Type != marotte.EventLiveRun {
					t.Errorf("type = %s, want the rows' %s at exactly %d bytes", got.Type, marotte.EventLiveRun, FrameRowsBytes)
				}
				return
			}
			if got.Type != marotte.EventSubjectChanged {
				t.Errorf("type = %s, want %s past %d bytes", got.Type, marotte.EventSubjectChanged, FrameRowsBytes)
			}
			if _, ok := got.Payload.(marotte.SubjectChangedPayload); !ok {
				t.Errorf("payload = %T, want the empty subject_changed payload", got.Payload)
			}
		})
	}
}

func TestChangeEvent_AnUnencodablePayloadFails(t *testing.T) {
	var v Versions
	r := newTestRows(&v)
	c, _ := r.Apply(map[string]testRow{"a": {"a", 1}}, nil)
	if _, err := ChangeEvent(c, marotte.NewEvent(marotte.EventLiveRun, "", func() {})); err == nil {
		t.Fatal("ChangeEvent encoded a func payload; want its encoding error")
	}
}
