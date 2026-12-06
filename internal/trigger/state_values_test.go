package trigger

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/launchrule"
)

func TestDecodeState_ARefusalQuotesNoStoredValue(t *testing.T) {
	const marker = "review-marker"
	for _, tc := range []struct {
		st   launchrule.State
		want string
	}{
		{launchrule.State{Queue: []json.RawMessage{[]byte(`{"key":"a"}`), []byte(`{"key":"b","inputs":{"` + marker + `":7}}`)}}, "queue entry 2"},
		{launchrule.State{Queue: []json.RawMessage{[]byte(`{"key":"a","observed_at":"` + marker + `"}`)}}, "queue entry 1"},
		{launchrule.State{Cursor: []byte(`{"` + marker + `":7}`)}, "cursor: a value has the wrong type"},
		{launchrule.State{Launched: []byte(`[{"inputs":{"` + marker + `":7}}]`)}, "launched: a value has the wrong type"},
		{launchrule.State{Superseded: []byte(`"` + marker + `"`)}, "superseded: a value has the wrong type"},
	} {
		_, err := decodeState(&tc.st)
		if err == nil || strings.Contains(err.Error(), marker) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("decodeState() error = %v, want %q and no stored value", err, tc.want)
		}
	}
}
