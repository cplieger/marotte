package marotte

import (
	"encoding/json"
	"testing"
)

func TestChatThinkingIsOff_ReportThenChoiceThenModelDefault(t *testing.T) {
	tests := []struct {
		name       string
		choice     string
		active     string
		defaultOff bool
		want       bool
	}{
		{name: "choice off, no report", choice: ThinkingOff, want: true},
		{name: "choice on, no report", choice: ThinkingOn, want: false},
		{name: "no choice, no report, model default on", want: false},
		{name: "no choice, no report, model default off", defaultOff: true, want: true},
		{name: "choice on beats a default-off model", choice: ThinkingOn, defaultOff: true, want: false},
		{name: "a report of on beats a default-off model", active: ThinkingOn, defaultOff: true, want: false},
		{name: "choice off, session reports on", choice: ThinkingOff, active: ThinkingOn, want: false},
		{name: "choice on, session reports off", choice: ThinkingOn, active: ThinkingOff, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &Chat{Thinking: tc.choice, ThinkingActive: tc.active}
			if got := c.ThinkingIsOff(tc.defaultOff); got != tc.want {
				t.Errorf("Chat{Thinking: %q, ThinkingActive: %q}.ThinkingIsOff(%v) = %v, want %v",
					tc.choice, tc.active, tc.defaultOff, got, tc.want)
			}
		})
	}
}

func TestCapEffortForThinkingOff_LowersOnlyTheTiersKASCaps(t *testing.T) {
	five := []SessionEffortLevel{{ID: "low"}, {ID: "medium"}, {ID: "high"}, {ID: "xhigh"}, {ID: "max"}}
	tests := []struct {
		name   string
		level  string
		levels []SessionEffortLevel
		want   string
	}{
		{name: "max caps to high", level: "max", levels: five, want: "high"},
		{name: "xhigh caps to high", level: "xhigh", levels: five, want: "high"},
		{name: "high is untouched", level: "high", levels: five, want: "high"},
		{name: "low is untouched", level: "low", levels: five, want: "low"},
		{
			name: "a shorter vocabulary caps to its own top", level: "max",
			levels: []SessionEffortLevel{{ID: "low"}, {ID: "medium"}, {ID: "max"}}, want: "medium",
		},
		{
			name: "no lower tier leaves the level", level: "max",
			levels: []SessionEffortLevel{{ID: "xhigh"}, {ID: "max"}}, want: "max",
		},
		{name: "no vocabulary leaves the level", level: "max", want: "max"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := CapEffortForThinkingOff(tc.level, tc.levels); got != tc.want {
				t.Errorf("CapEffortForThinkingOff(%q, %v) = %q, want %q", tc.level, tc.levels, got, tc.want)
			}
		})
	}
}

func TestModelChoiceMetaThinkingDefaultOff_AbsentMeansOn(t *testing.T) {
	tests := []struct {
		raw  string
		want bool
	}{
		{raw: `{"kiro":{}}`, want: false},
		{raw: `{"kiro":{"defaultThinkingEnabled":true}}`, want: false},
		{raw: `{"kiro":{"defaultThinkingEnabled":false}}`, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			var m ModelChoiceMeta
			if err := json.Unmarshal([]byte(tc.raw), &m); err != nil {
				t.Fatalf("Unmarshal(%s): %v", tc.raw, err)
			}
			if got := m.thinkingDefaultOff(); got != tc.want {
				t.Errorf("ModelChoiceMeta(%s).thinkingDefaultOff() = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestModelChoiceMetaSessionModel_CapsAsKASDoesForThinkingOff(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{raw: `{"kiro":{"effortLevels":["low","medium","high","xhigh","max"]}}`, want: "high"},
		{raw: `{"kiro":{"effortLevels":["low","medium","max"]}}`, want: "medium"},
		{raw: `{"kiro":{"effortLevels":["xhigh","max"]}}`, want: ""},
		{raw: `{"kiro":{}}`, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			var m ModelChoiceMeta
			if err := json.Unmarshal([]byte(tc.raw), &m); err != nil {
				t.Fatalf("Unmarshal(%s): %v", tc.raw, err)
			}
			if got := m.SessionModel("m", "m", "").ThinkingOffEffortCap; got != tc.want {
				t.Errorf("ModelChoiceMeta(%s).SessionModel().ThinkingOffEffortCap = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestChatNextModelAndEffort_AreWhatTheNextTurnRunsOn(t *testing.T) {
	tests := []struct {
		name                  string
		chat                  Chat
		wantModel, wantEffort string
	}{
		{name: "nothing parked", chat: Chat{Model: "a", Effort: "low"}, wantModel: "a", wantEffort: "low"},
		{name: "thinking chosen off", chat: Chat{Model: "a", Effort: "low", Thinking: ThinkingOff}, wantModel: "a", wantEffort: string(SwitchEffortOff)},
		{name: "thinking chosen on", chat: Chat{Model: "a", Effort: "low", Thinking: ThinkingOn}, wantModel: "a", wantEffort: "low"},
		{
			name:      "a pick parked with its tier",
			chat:      Chat{Model: "a", Effort: "low", Thinking: ThinkingOff, PendingModel: "b", PendingEffort: "high"},
			wantModel: "b", wantEffort: "high",
		},
		{name: "a pick parked with no tier", chat: Chat{Model: "a", Effort: "low", PendingModel: "b"}, wantModel: "b", wantEffort: "low"},
		{
			name:      "a pick parked with no tier while thinking is off",
			chat:      Chat{Model: "a", Effort: "low", Thinking: ThinkingOff, PendingModel: "b"},
			wantModel: "b", wantEffort: string(SwitchEffortOff),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.chat.NextModel(); got != tc.wantModel {
				t.Errorf("NextModel() = %q, want %q", got, tc.wantModel)
			}
			if got := tc.chat.NextEffort(); got != tc.wantEffort {
				t.Errorf("NextEffort() = %q, want %q", got, tc.wantEffort)
			}
		})
	}
}

// A pick replaces the parked pick, and a row KAS's move made stays beside it.
func TestChatParkSwitch_APickReplacesAPickAndKeepsAMove(t *testing.T) {
	var c Chat
	move := EntryModelSwitched{From: "m-default", To: "m1", Reason: ModelSwitchReasonDefaultUnavailable}
	c.ParkSwitch(&EntryModelSwitched{From: "m1", To: "m1", Effort: "low"})
	c.ParkSwitch(&move)
	c.ParkSwitch(&EntryModelSwitched{From: "m1", To: "m2", Effort: "high"})

	want := []EntryModelSwitched{move, {From: "m1", To: "m2", Effort: "high"}}
	if len(c.ParkedSwitches) != len(want) || c.ParkedSwitches[0].EntryModelSwitched != want[0] ||
		c.ParkedSwitches[1].EntryModelSwitched != want[1] {
		t.Errorf("ParkedSwitches = %+v, want %+v", c.ParkedSwitches, want)
	}
	if id0, id1 := c.ParkedSwitches[0].ID, c.ParkedSwitches[1].ID; id0 == "" || id1 == "" || id0 == id1 {
		t.Errorf("parked ids = %q, %q, want two distinct ids", id0, id1)
	}
}
