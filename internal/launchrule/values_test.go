package launchrule

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/slogx/capture"
)

const ruleMarker = "s3cr3t"

func TestNormalize_RefusalsQuoteNoSubmittedValue(t *testing.T) {
	for name, edit := range map[string]func(r *Rule){
		"freq":       func(r *Rule) { r.When.Clock.Freq = Freq("ghp_" + ruleMarker) },
		"minute":     func(r *Rule) { r.When.Clock.Minute = 7654321 },
		"connection": func(r *Rule) { r.When = When{Event: runSpec()}; r.When.Event.Connection = "x" + ruleMarker },
		"author": func(r *Rule) {
			r.When = When{Event: runSpec()}
			r.When.Event.Kind, r.When.Event.Filter = KindIssueOpened, Filter{Authors: []string{"ok", "bad " + ruleMarker}}
		},
		"input name": func(r *Rule) { r.Inputs = map[string]string{"a\x07" + ruleMarker: "x"} },
	} {
		t.Run(name, func(t *testing.T) {
			r := clockRule("bundled://a")
			edit(r)
			err := r.Normalize()
			if err == nil {
				t.Fatal("Normalize() = nil, want a refusal")
			}
			if strings.Contains(err.Error(), ruleMarker) || strings.Contains(err.Error(), "7654321") {
				t.Errorf("Normalize() error = %q, must not quote the submitted value", err)
			}
		})
	}
}

func TestLoadRules_ARefusedStoredRuleIsLoggedWithoutItsValue(t *testing.T) {
	dir := t.TempDir()
	st := openStore(t, dir)
	if _, err := st.Create(t.Context(), clockRule("bundled://seed")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, filepath.Base(st.path))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), `"daily"`, `"ghp_`+ruleMarker+`"`, 1))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	logs := capture.Default(t)
	reopened, _, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	why := reopened.Refused(reopened.List()[0].ID)
	if why == nil || strings.Contains(why.Error(), ruleMarker) {
		t.Errorf("retained refusal = %v, want one that does not quote the stored value", why)
	}
	if logs.AttrContains("launch rule blocked", "error", ruleMarker) {
		t.Error("the load log quotes the stored value")
	}
}

func TestLoadRules_AMalformedIDIsReportedByOneBasedPosition(t *testing.T) {
	dir := t.TempDir()
	st := openStore(t, dir)
	if err := os.WriteFile(st.path, []byte(`[{"id":"bad id"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewStore(dir)
	if err == nil || !strings.Contains(err.Error(), "rule 1 ") {
		t.Errorf("NewStore() error = %v, want rule 1 named", err)
	}
}

func TestDecodeRule_AMistypedInputIsRefusedWithoutItsName(t *testing.T) {
	_, err := DecodeRule([]byte(`{"source":"bundled://x","inputs":{"ghp_` + ruleMarker + `":7}}`))
	if err == nil {
		t.Fatal("DecodeRule() = nil, want a refusal")
	}
	if strings.Contains(err.Error(), ruleMarker) || !strings.Contains(err.Error(), "at byte") {
		t.Errorf("DecodeRule() error = %q, want the byte offset and no input name", err)
	}
}

func TestNewStore_AMistypedStoredInputIsRefusedWithoutItsName(t *testing.T) {
	dir := t.TempDir()
	st := openStore(t, dir)
	if err := os.WriteFile(st.path, []byte(`[{"id":"r1","inputs":{"ghp_`+ruleMarker+`":7}}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewStore(dir)
	if err == nil || strings.Contains(err.Error(), ruleMarker) || !strings.Contains(err.Error(), "at byte") {
		t.Errorf("NewStore() error = %v, want the byte offset and no input name", err)
	}
}

func TestNormalize_ARefusedRunListEntryIsNamedByPosition(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(f *Filter)
		want string
	}{
		"result":       {func(f *Filter) { f.Result = []string{"success", ruleMarker} }, "filter.result entry 2 "},
		"run_triggers": {func(f *Filter) { f.RunTriggers = []string{"push", "manual", ruleMarker} }, "filter.run_triggers entry 3 "},
	} {
		t.Run(name, func(t *testing.T) {
			r := clockRule("bundled://a")
			r.When = When{Event: runSpec()}
			tc.edit(&r.When.Event.Filter)
			err := r.Normalize()
			if err == nil {
				t.Fatal("Normalize() = nil, want a refusal")
			}
			if strings.Contains(err.Error(), ruleMarker) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Normalize() error = %q, want %q and no submitted value", err, tc.want)
			}
		})
	}
}
