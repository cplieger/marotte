package agent

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
)

// kasMemoryDeny is the rule kiro-cli 3.10.2 was seen to honour live, refusing a memory add in a session it had decided
// read_write explicitly: capability context, resource memory, effect deny, in the user permissions file.
var kasMemoryDeny = policyfile.Rule{Capability: "context", Match: []string{"memory"}, Effect: "deny"}

// userRules reads the fixture's user permissions file the way KAS reads it.
func userRules(t *testing.T, h *Runtime) []policyfile.Rule {
	t.Helper()
	home, _ := h.config.kiroHomeDir()
	f, err := policyfile.Load(filepath.Join(home, "settings", "permissions.yaml"))
	if err != nil {
		t.Fatalf("load the user permissions file: %v", err)
	}
	return f.Rules
}

func hasRule(rules []policyfile.Rule, want policyfile.Rule) bool {
	return slices.ContainsFunc(rules, func(r policyfile.Rule) bool {
		return r.Capability == want.Capability && r.Effect == want.Effect && slices.Equal(r.Match, want.Match) && len(r.Exclude) == 0
	})
}

// Off holds the deny in the user file, which every session reads live, and any other choice takes it out again,
// leaving the user's own rules.
func TestMemoryMode_OffHoldsTheMemoryDeny(t *testing.T) {
	h, lane := memoryReloadFixture(t)
	recordMemorySets(lane)
	home, _ := h.config.kiroHomeDir()
	own := "rules:\n  - capability: shell\n    effect: allow\n    match: [\"echo *\"]\n"
	if err := os.MkdirAll(filepath.Join(home, "settings"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "settings", "permissions.yaml"), []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	shell := policyfile.Rule{Capability: "shell", Effect: "allow", Match: []string{"echo *"}}
	for _, step := range []struct {
		mode string
		deny bool
	}{{"off", true}, {"off", true}, {"read_only", false}, {"off", true}, {"learn", false}} {
		if rec := putMemoryMode(h, `{"mode":"`+step.mode+`"}`); rec.Code != http.StatusOK {
			t.Fatalf("PUT %s = %d %s", step.mode, rec.Code, rec.Body.String())
		}
		rules := userRules(t, h)
		if got := hasRule(rules, kasMemoryDeny); got != step.deny {
			t.Errorf("after PUT %s the user file holds the memory deny: %v, want %v (rules %+v)", step.mode, got, step.deny, rules)
		}
		want := 1
		if step.deny {
			want = 2
		}
		if !hasRule(rules, shell) || len(rules) != want {
			t.Errorf("after PUT %s the user file holds %+v, want the user's own rule kept and nothing else added", step.mode, rules)
		}
	}
}

// A choice made in kiro-cli reaches marotte as a pushed view, which moves the rule the same way.
func TestMemoryMode_APushedViewMovesTheMemoryDeny(t *testing.T) {
	h, _ := memoryReloadFixture(t)
	if hasRule(userRules(t, h), kasMemoryDeny) {
		t.Fatal("the user file holds the memory deny while the device mode is read_write")
	}
	h.config.cacheConfigurationState(memoryView(deviceMemoryRow("memoryMode", "disabled"), deviceMemoryRow("memoryReflection", "off")))
	if !hasRule(userRules(t, h), kasMemoryDeny) {
		t.Error("a pushed view at disabled left the memory deny out of the user file")
	}
	h.config.cacheConfigurationState(memoryView(deviceMemoryRow("memoryMode", "read_only"), deviceMemoryRow("memoryReflection", "off")))
	if hasRule(userRules(t, h), kasMemoryDeny) {
		t.Error("a pushed view at read_only kept the memory deny in the user file")
	}
}

// A user file KAS cannot parse is never written over, and the PUT says open chats may still use memory.
func TestMemoryMode_AnUnreadableUserFileFailsTheChange(t *testing.T) {
	h, lane := memoryReloadFixture(t)
	sets := recordMemorySets(lane)
	home, _ := h.config.kiroHomeDir()
	path := filepath.Join(home, "settings", "permissions.yaml")
	broken := []byte("rules: [\n")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	rec := putMemoryMode(h, `{"mode":"off"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"memory_rule_unwritten"`) ||
		!strings.Contains(rec.Body.String(), "chats started before can still add memories") {
		t.Errorf("PUT off over an unreadable user file = %d %s, want 409 memory_rule_unwritten", rec.Code, rec.Body.String())
	}
	if got, _ := os.ReadFile(path); string(got) != string(broken) {
		t.Errorf("the unreadable user file became %q, want it untouched", got)
	}
	if got := sets(); len(got) == 0 || got[0].value != "disabled" {
		t.Errorf("device writes = %+v, want memoryMode disabled stored first", got)
	}
}

// Each 409 says which way the rule failed: a missing Off rule leaves older chats adding memories, a stuck one keeps
// memory off for new chats too.
func TestMemoryMode_ARuleFailureNamesItsDirection(t *testing.T) {
	h, lane := memoryReloadFixture(t)
	recordMemorySets(lane)
	if rec := putMemoryMode(h, `{"mode":"off"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT off = %d %s", rec.Code, rec.Body.String())
	}
	home, _ := h.config.kiroHomeDir()
	if err := os.WriteFile(filepath.Join(home, "settings", "permissions.yaml"), []byte("rules: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ mode, want string }{
		{"read_only", "could not take out the rule that turns memory off"},
		{"off", "Memory is off for new chats"},
	} {
		rec := putMemoryMode(h, `{"mode":"`+step.mode+`"}`)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), step.want) {
			t.Errorf("PUT %s over an unreadable user file = %d %s, want 409 saying %q", step.mode, rec.Code, rec.Body.String(), step.want)
		}
	}
}

// A pushed view retries a rule write that failed although the mode did not move, and a permissions change puts back a
// rule taken out while Memory is Off.
func TestMemoryMode_TheMemoryDenyComesBackWhileOff(t *testing.T) {
	h, _ := memoryReloadFixture(t)
	home, _ := h.config.kiroHomeDir()
	path := filepath.Join(home, "settings", "permissions.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("rules: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	off := memoryView(deviceMemoryRow("memoryMode", "disabled"), deviceMemoryRow("memoryReflection", "off"))
	h.config.cacheConfigurationState(off)
	if err := os.WriteFile(path, []byte("rules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.config.cacheConfigurationState(off)
	if !hasRule(userRules(t, h), kasMemoryDeny) {
		t.Fatal("a second view at disabled left the memory deny out of a user file that is readable again")
	}

	if err := os.WriteFile(path, []byte("rules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.workspaceHandlers[methodV3PolicyChanged](t.Context(), "", nil, 0, &marotte.RPCResponse{Params: json.RawMessage(`{"errors":[]}`)})
	if !hasRule(userRules(t, h), kasMemoryDeny) {
		t.Error("a permissions change while Memory is Off left the memory deny out of the user file")
	}
}
