package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/obs"
	"github.com/cplieger/marotte/internal/testsupport"
	"go.yaml.in/yaml/v4"
)

type ruleFile struct {
	Groups []struct {
		Rules []struct {
			Alert string `yaml:"alert"`
			Expr  string `yaml:"expr"`
		} `yaml:"rules"`
	} `yaml:"groups"`
}

// The crash rules leave out exactly the stops marotte asked for, so a new requested-stop cause cannot page as a
// crash, and an outside stop, which has its own rule.
func TestAlerts_theCrashRulesLeaveOutExactlyTheRequestedAndOutsideStops(t *testing.T) {
	rules := readRules(t)
	var want []string
	for _, c := range testsupport.PresetLabelValues("marotte_engine_exits_total", "cause") {
		if obs.RequestedStop(c) {
			want = append(want, c)
		}
	}
	slices.Sort(want)
	for _, alert := range []string{"MarotteEngineCrashed", "MarotteEngineCrashLoop"} {
		t.Run(alert, func(t *testing.T) {
			var excluded []string
			outside := false
			for _, m := range promMatcher.FindAllStringSubmatch(rules[alert], -1) {
				switch label, op, value := m[1], m[2], m[3]; {
				case label == "cause" && op == "!~":
					excluded = append(excluded, strings.Split(value, "|")...)
				case label == "cause" && op == "!=" && value == "external_stop":
					outside = true
				case label == "cause":
					t.Errorf("unexpected matcher cause%s%q", op, value)
				}
			}
			if got := slices.Sorted(slices.Values(excluded)); !slices.Equal(got, want) {
				t.Errorf("cause!~ leaves out %v, want exactly the causes obs.RequestedStop accepts %v", got, want)
			}
			if !outside {
				t.Error(`no cause!="external_stop" matcher`)
			}
		})
	}
}

// Every rule has a row on the monitoring page, so a new one cannot ship undocumented. The rest internal/obs checks.
func TestAlerts_everyRuleHasAPageRow(t *testing.T) {
	page := readFile(t, "docs/monitoring.md")
	for alert := range readRules(t) {
		if !strings.Contains(page, "| `"+alert+"` |") {
			t.Errorf("%s has no row in docs/monitoring.md", alert)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// readRules returns alerts/promql.yaml's expressions by alert name.
func readRules(t *testing.T) map[string]string {
	t.Helper()
	var f ruleFile
	if err := yaml.Unmarshal([]byte(readFile(t, "alerts/promql.yaml")), &f); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, g := range f.Groups {
		for _, r := range g.Rules {
			if _, dup := out[r.Alert]; dup {
				t.Errorf("alert %s twice", r.Alert)
			}
			out[r.Alert] = r.Expr
		}
	}
	if len(out) == 0 {
		t.Fatal("no rules in alerts/promql.yaml")
	}
	return out
}

var promMatcher = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*(=~|!~|!=|=)\s*"([^"]*)"`)
