package bridge

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// configOptionScript is a fake kiro-cli whose door result offers workflowLaunch at $WL_OFFERED and codeReviewLaunch at
// $CR_OFFERED (no option when empty), and whose set_config_option reply reports the value sent when $OPT_CONFIRM is
// 1, else the offered one, as KAS's setter answers for a value it ignored. $MEM_CONFIG, when set, is the door result's
// _meta.memoryConfig. Every request is appended to $RPC_CAPTURE.
const configOptionScript = `#!/bin/sh
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$RPC_CAPTURE"
  id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  method=$(echo "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  sid=$(echo "$line" | sed -n 's/.*"overrideSessionId":"\([^"]*\)".*/\1/p')
  [ -n "$sid" ] || sid=$(echo "$line" | sed -n 's/.*"sessionId":"\([^"]*\)".*/\1/p')
  opts=''
  if [ -n "$WL_OFFERED" ]; then opts="$opts"',{"id":"workflowLaunch","type":"select","currentValue":"'"$WL_OFFERED"'"}'; fi
  if [ -n "$CR_OFFERED" ]; then opts="$opts"',{"id":"codeReviewLaunch","type":"select","currentValue":"'"$CR_OFFERED"'"}'; fi
  meta=''
  if [ -n "$MEM_CONFIG" ]; then meta=',"_meta":{"memoryConfig":'"$MEM_CONFIG"'}'; fi
  case "$method" in
    initialize)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"serverInfo":{"name":"fake"}}}\n' "$id"
      ;;
    session/new|session/load)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"%s","modes":{"currentModeId":"default","availableModes":[{"id":"default","name":"Default","description":"d"}]},"configOptions":[{"id":"model","currentValue":"m","options":[{"value":"m","name":"M","description":"x","_meta":{"kiro":{"rateMultiplier":1.0}}}]}%s]%s}}\n' "$id" "$sid" "$opts" "$meta"
      ;;
    session/set_config_option)
      cid=$(echo "$line" | sed -n 's/.*"configId":"\([^"]*\)".*/\1/p')
      case "$cid" in
        workflowLaunch|codeReviewLaunch)
          if [ "$cid" = workflowLaunch ]; then got="$WL_OFFERED"; else got="$CR_OFFERED"; fi
          if [ "$OPT_CONFIRM" = 1 ]; then got=$(echo "$line" | sed -n 's/.*"value":"\([^"]*\)".*/\1/p'); fi
          printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"%s","type":"select","currentValue":"%s"}]}}\n' "$id" "$cid" "$got"
          ;;
        *) printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id" ;;
      esac
      ;;
    *)
      if [ -n "$id" ]; then printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"; fi
      ;;
  esac
done
`

// assertedOptionCase is one option the doors assert: its offer variable in configOptionScript, three of its values,
// and the features wanting a value of it.
type assertedOptionCase struct {
	id, offerEnv           string
	initial, wanted, other string
	features               func(want string) marotte.SessionFeatures
}

var assertedOptionCases = []assertedOptionCase{
	{
		id: marotte.ConfigOptionWorkflowLaunch, offerEnv: "WL_OFFERED",
		initial: marotte.WorkflowLaunchWhenAsked, wanted: marotte.WorkflowLaunchDelegateAll, other: marotte.WorkflowLaunchLargeTasks,
		features: func(want string) marotte.SessionFeatures {
			return marotte.SessionFeatures{Workflows: true, WorkflowLaunch: want}
		},
	},
	{
		id: marotte.ConfigOptionCodeReviewLaunch, offerEnv: "CR_OFFERED",
		initial: marotte.CodeReviewLaunchWhenAsked, wanted: marotte.CodeReviewLaunchAutofix, other: marotte.CodeReviewLaunchBeforePR,
		features: func(want string) marotte.SessionFeatures {
			return marotte.SessionFeatures{CodeReview: true, CodeReviewLaunch: want}
		},
	},
}

// openConfigOptionSession opens one session over configOptionScript, as openSessionOn does, with offers naming each
// offer variable's value, and returns it with the capture file's path.
func openConfigOptionSession(t *testing.T, offers map[string]string, confirm bool, opts *marotte.SessionOpts) (s *Session, capture string) {
	t.Helper()
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "fake-kiro-cli")
	if err := os.WriteFile(scriptPath, []byte(configOptionScript), 0o755); err != nil {
		t.Fatalf("write fake script: %v", err)
	}
	testhome.SetVar(t, "HOME", t.TempDir())
	capture = filepath.Join(t.TempDir(), "rpc.jsonl")
	t.Setenv("RPC_CAPTURE", capture)
	t.Setenv("WL_OFFERED", offers["WL_OFFERED"])
	t.Setenv("CR_OFFERED", offers["CR_OFFERED"])
	t.Setenv("MEM_CONFIG", offers["MEM_CONFIG"])
	confirmEnv := "0"
	if confirm {
		confirmEnv = "1"
	}
	t.Setenv("OPT_CONFIRM", confirmEnv)
	s, err := openSessionOn(t, NewEngine(scriptPath, dir), opts)
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	return s, capture
}

// configOptionSets returns the value of every set_config_option of option id in the capture, in order.
func configOptionSets(t *testing.T, capture, id string) []string {
	t.Helper()
	data, err := os.ReadFile(capture)
	if err != nil {
		t.Fatalf("read rpc capture: %v", err)
	}
	var values []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if !strings.Contains(line, `"method":"session/set_config_option"`) || !strings.Contains(line, `"configId":"`+id+`"`) {
			continue
		}
		params := digObject(t, "the "+id+" set_config_option params", line, "params")
		v, _ := params[keyConfigValue].(string)
		values = append(values, v)
	}
	return values
}

func TestNewSession_AssertsConfigOptionWhenOfferedAndDifferent(t *testing.T) {
	for _, oc := range assertedOptionCases {
		t.Run(oc.id, func(t *testing.T) {
			_, capture := openConfigOptionSession(t, map[string]string{oc.offerEnv: oc.initial}, true,
				&marotte.SessionOpts{Model: "m", Features: oc.features(oc.wanted)})
			if got := configOptionSets(t, capture, oc.id); len(got) != 1 || got[0] != oc.wanted {
				t.Errorf("session/new offering %q with want %q sent %s values %q, want exactly [%q]",
					oc.initial, oc.wanted, oc.id, got, oc.wanted)
			}
		})
	}
}

func TestLoadSession_ReAssertsConfigOption(t *testing.T) {
	for _, oc := range assertedOptionCases {
		t.Run(oc.id, func(t *testing.T) {
			_, capture := openConfigOptionSession(t, map[string]string{oc.offerEnv: oc.initial}, true,
				&marotte.SessionOpts{Model: "m", SessionID: "sess_opt_load", Features: oc.features(oc.other)})
			if got := configOptionSets(t, capture, oc.id); len(got) != 1 || got[0] != oc.other {
				t.Errorf("session/load offering %q with want %q sent %s values %q, want exactly [%q]",
					oc.initial, oc.other, oc.id, got, oc.other)
			}
		})
	}
}

func TestSessionDoors_SendNoConfigOptionWhenNotOfferedOrEqual(t *testing.T) {
	for _, oc := range assertedOptionCases {
		cases := []struct {
			name    string
			offered string
			want    string
		}{
			{"not offered", "", oc.wanted},
			{"already at the wanted value", oc.other, oc.other},
			{"no wanted value", oc.initial, ""},
		}
		for _, tc := range cases {
			for _, verb := range []string{"new", "load"} {
				t.Run(oc.id+" "+tc.name+" on "+verb, func(t *testing.T) {
					opts := &marotte.SessionOpts{Model: "m", Features: oc.features(tc.want)}
					if verb == "load" {
						opts.SessionID = "sess_opt_quiet"
					}
					_, capture := openConfigOptionSession(t, map[string]string{oc.offerEnv: tc.offered}, true, opts)
					if got := configOptionSets(t, capture, oc.id); len(got) != 0 {
						t.Errorf("session/%s sent %s values %q, want none", verb, oc.id, got)
					}
				})
			}
		}
	}
}

func TestHealConfigOption_StopsAfterAnUnconfirmedReply(t *testing.T) {
	for _, oc := range assertedOptionCases {
		t.Run(oc.id, func(t *testing.T) {
			s, capture := openConfigOptionSession(t, map[string]string{oc.offerEnv: oc.initial}, false,
				&marotte.SessionOpts{Model: "m", Features: oc.features(oc.wanted)})
			if got := configOptionSets(t, capture, oc.id); len(got) != 1 {
				t.Fatalf("the door sent %s values %q, want one assert", oc.id, got)
			}
			if err := s.HealConfigOption(t.Context(), oc.id, oc.initial); err != nil {
				t.Errorf("HealConfigOption(%s) after the refused door assert = %v, want nil", oc.id, err)
			}
			if got := configOptionSets(t, capture, oc.id); len(got) != 1 {
				t.Errorf("a heal after an unconfirmed door assert sent %s values %q, want only the door's one", oc.id, got)
			}
		})
	}
}

func TestHealConfigOption_AssertsOnceTheOptionAppears(t *testing.T) {
	for _, oc := range assertedOptionCases {
		t.Run(oc.id, func(t *testing.T) {
			s, capture := openConfigOptionSession(t, nil, true, &marotte.SessionOpts{Model: "m", Features: oc.features(oc.wanted)})
			if got := configOptionSets(t, capture, oc.id); len(got) != 0 {
				t.Fatalf("a door result without the option sent %s values %q, want none", oc.id, got)
			}
			// The option appears on a mode switch; the session confirms, and its own echo then sends nothing.
			for _, reported := range []string{oc.initial, oc.wanted} {
				if err := s.HealConfigOption(t.Context(), oc.id, reported); err != nil {
					t.Errorf("HealConfigOption(%s, %q) = %v, want nil", oc.id, reported, err)
				}
			}
			if got := configOptionSets(t, capture, oc.id); len(got) != 1 || got[0] != oc.wanted {
				t.Errorf("heals sent %s values %q, want exactly [%q]", oc.id, got, oc.wanted)
			}
		})
	}
}

// TestHealConfigOption_EachOptionLatchesOnItsOwn pins the per-option refusal: one option's unconfirmed assert leaves
// the other still asserted when it appears.
func TestHealConfigOption_EachOptionLatchesOnItsOwn(t *testing.T) {
	wl, cr := assertedOptionCases[0], assertedOptionCases[1]
	features := wl.features(wl.wanted)
	features.CodeReview, features.CodeReviewLaunch = true, cr.wanted
	s, capture := openConfigOptionSession(t, map[string]string{wl.offerEnv: wl.initial}, false,
		&marotte.SessionOpts{Model: "m", Features: features})
	if got := configOptionSets(t, capture, wl.id); len(got) != 1 {
		t.Fatalf("the door sent %s values %q, want one refused assert", wl.id, got)
	}
	if err := s.HealConfigOption(t.Context(), cr.id, cr.initial); err == nil {
		t.Errorf("HealConfigOption(%s) against a setter that ignores the value = nil, want the unconfirmed error", cr.id)
	}
	if got := configOptionSets(t, capture, cr.id); len(got) != 1 || got[0] != cr.wanted {
		t.Errorf("after %s was refused, %s sent %q, want exactly [%q]", wl.id, cr.id, got, cr.wanted)
	}
	if err := s.HealConfigOption(t.Context(), "outputStyle", "concise"); err != nil {
		t.Errorf("HealConfigOption(an option the session does not assert) = %v, want nil", err)
	}
}

// TestSessionDoors_CarryCodeReviewLaunch pins When to review on both doors: KAS stores settings.codeReview.launch as
// the session's codeReviewLaunch, so a new session starts at the user's choice with no set_config_option after it.
func TestSessionDoors_CarryCodeReviewLaunch(t *testing.T) {
	features := marotte.SessionFeatures{CodeReview: true, CodeReviewLaunch: marotte.CodeReviewLaunchBeforePR}
	want := map[string]any{"enabled": true, "launch": marotte.CodeReviewLaunchBeforePR}
	for method, opts := range map[string]*marotte.SessionOpts{
		"session/new":  {Model: "m", Features: features},
		"session/load": {Model: "m", SessionID: "sess_launch_door", Features: features},
	} {
		t.Run(method, func(t *testing.T) {
			line := captureRequest(t, method, opts)
			if got := metaKiroSettings(t, line)["codeReview"]; !reflect.DeepEqual(got, want) {
				t.Errorf("%s codeReview = %#v, want %#v", method, got, want)
			}
		})
	}
}

// TestLoadSession_StopsReflectionOnARecordThatKeptMemoryOn pins that a load stating a device memory that writes nothing,
// answered with a record still at read_write and reflecting, turns the session's reflection off: KAS keeps an explicit
// record's config whatever a load states, and reflection is the one member a client can still change.
func TestLoadSession_StopsReflectionOnARecordThatKeptMemoryOn(t *testing.T) {
	learning := `{"mode":"read_write","reflection":true}`
	for _, tc := range []struct {
		name, device, reply, sessionID string
		fromDevice                     bool
		want                           []string
	}{
		{name: "explicit record learns under off", device: "disabled", reply: learning, sessionID: "sess_mem_load", fromDevice: true, want: []string{"off"}},
		{name: "explicit record learns under use only", device: "read_only", reply: learning, sessionID: "sess_mem_load", fromDevice: true, want: []string{"off"}},
		{name: "record took the load", device: "disabled", reply: `{"mode":"disabled","reflection":false}`, sessionID: "sess_mem_load", fromDevice: true},
		{name: "record writes without reflecting", device: "disabled", reply: `{"mode":"read_write","reflection":false}`, sessionID: "sess_mem_load", fromDevice: true},
		{name: "device learns", device: "read_write", reply: learning, sessionID: "sess_mem_load", fromDevice: true},
		{name: "device unread", reply: learning, sessionID: "sess_mem_load", fromDevice: true},
		{name: "new session", device: "disabled", reply: learning, fromDevice: true},
		{name: "door off", device: "disabled", reply: learning, sessionID: "sess_mem_load"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, capture := openConfigOptionSession(t, map[string]string{"MEM_CONFIG": tc.reply}, true, &marotte.SessionOpts{
				Model: "m", SessionID: tc.sessionID, MemoryFromDevice: tc.fromDevice, DeviceMemoryMode: tc.device,
			})
			if got := configOptionSets(t, capture, "memoryReflection"); !slices.Equal(got, tc.want) {
				t.Errorf("memoryReflection sets = %q, want %q", got, tc.want)
			}
		})
	}
}
