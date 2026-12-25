package translate

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

type sizeCall struct {
	perDoc map[string][]marotte.SteeringIssue
	total  *marotte.SteeringIssue
}

// steeringSizeDouble records every SetSize; its documents_changed half is inert.
type steeringSizeDouble struct{ calls []sizeCall }

func (*steeringSizeDouble) Set(map[string][]marotte.SteeringIssue) bool { return false }

func (*steeringSizeDouble) Seen() {}

func (s *steeringSizeDouble) SetSize(perDoc map[string][]marotte.SteeringIssue, total *marotte.SteeringIssue) bool {
	s.calls = append(s.calls, sizeCall{perDoc, total})
	return true
}

// contextUsageWithFiles is KAS's context_usage at 12%, with breakdown.contextFiles set to files unless it is nil.
func contextUsageWithFiles(t *testing.T, files map[string]any) json.RawMessage {
	t.Helper()
	kiro := map[string]any{
		"kind": "context_usage", "usagePercentage": 12.0,
		"contextUsage": map[string]any{"usagePercentage": 12.0, "summarizationThreshold": 80},
	}
	if files != nil {
		kiro["breakdown"] = map[string]any{"contextFiles": files, "tools": map[string]any{"tokens": 6968, "percent": 0.7}}
	}
	return mustJSON(t, map[string]any{"_meta": map[string]any{"kiro": kiro}})
}

func sameIssue(a, b marotte.SteeringIssue) bool {
	return a.Code == b.Code && a.Reference == b.Reference && a.Reason == b.Reason &&
		a.Remediation == b.Remediation && slices.Equal(a.Patterns, b.Patterns)
}

func sizeWarning(chars, limit int, remediation string) map[string]any {
	return map[string]any{"chars": chars, "limit": limit, "remediation": remediation}
}

func TestHandleContextUsage_SizeWarningReachesSteeringIssues(t *testing.T) {
	deps, events, store := depsWithStore(t, "c1")
	roles := rolesOf(deps)
	size := &steeringSizeDouble{}
	roles.SteeringIssues = size
	tr := New(roles)

	tr.HandleSessionInfoUpdate(t.Context(), "c1", contextUsageWithFiles(t, map[string]any{
		"tokens": 40250, "percent": 4,
		"items": []map[string]any{
			{"name": ".kiro/steering/a.md", "uri": "file:///workspace/.kiro/steering/a.md", "tokens": 10250, "sizeWarning": sizeWarning(41000, 40000, "Set inclusion: auto.")},
			{"name": ".kiro/steering/b.md", "uri": "file:///workspace/.kiro/steering/b.md", "tokens": 30000},
		},
		"sizeWarning": sizeWarning(161000, 100000, "Make them smaller."),
	}), FrameAttribution{})

	if len(size.calls) != 1 {
		t.Fatalf("SetSize calls = %d, want 1", len(size.calls))
	}
	want := map[string][]marotte.SteeringIssue{"workspace/.kiro/steering/a.md": {{
		Code: marotte.SteeringIssueAlwaysSize, Reason: "41,000 characters, recommended under 40,000", Remediation: "Set inclusion: auto.",
	}}}
	if got := size.calls[0].perDoc; !maps.EqualFunc(got, want, func(a, b []marotte.SteeringIssue) bool {
		return slices.EqualFunc(a, b, sameIssue)
	}) {
		t.Errorf("per-document findings = %+v, want %+v", got, want)
	}
	wantTotal := marotte.SteeringIssue{Code: marotte.SteeringIssueAlwaysSize, Reason: "161,000 characters, recommended under 100,000", Remediation: "Make them smaller."}
	if got := size.calls[0].total; got == nil || !sameIssue(*got, wantTotal) {
		t.Errorf("total finding = %+v, want %+v", got, wantTotal)
	}
	if !slices.ContainsFunc(*events, func(e marotte.ServerEvent) bool { return e.Type == marotte.EventSteeringIssuesChanged }) {
		t.Error("no steering_issues_changed broadcast after a changed size layer")
	}
	if c, _, _ := store.Lookup(t.Context(), "c1"); contextPctOf(c.Usage) != 12 {
		t.Errorf("usage = %+v, want the frame's 12%% still shown", c.Usage)
	}
}

// KAS re-measures after every steering change: a breakdown with no finding is the all-clear.
func TestHandleContextUsage_BreakdownWithoutWarningClearsSize(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	roles := rolesOf(deps)
	size := &steeringSizeDouble{}
	roles.SteeringIssues = size
	tr := New(roles)

	tr.HandleSessionInfoUpdate(t.Context(), "c1", contextUsageWithFiles(t, map[string]any{
		"tokens": 0, "percent": 0, "items": []map[string]any{{"name": "a.md", "uri": "file:///workspace/a.md", "tokens": 9}},
	}), FrameAttribution{})

	if len(size.calls) != 1 || len(size.calls[0].perDoc) != 0 || size.calls[0].total != nil {
		t.Errorf("SetSize calls = %+v, want one clearing call (no findings, no total)", size.calls)
	}
}

// KAS omits the breakdown when its measurement failed, which says nothing about the steering.
func TestHandleContextUsage_NoBreakdownKeepsSize(t *testing.T) {
	for name, raw := range map[string]func(t *testing.T) json.RawMessage{
		"absent": func(t *testing.T) json.RawMessage { return contextUsageWithFiles(t, nil) },
		"null": func(t *testing.T) json.RawMessage {
			return mustJSON(t, map[string]any{"_meta": map[string]any{"kiro": map[string]any{
				"kind": "context_usage", "contextUsage": map[string]any{"usagePercentage": 12.0}, "breakdown": nil,
			}}})
		},
		"without contextFiles": func(t *testing.T) json.RawMessage {
			return mustJSON(t, map[string]any{"_meta": map[string]any{"kiro": map[string]any{
				"kind": "context_usage", "contextUsage": map[string]any{"usagePercentage": 12.0},
				"breakdown": map[string]any{"tools": map[string]any{"tokens": 1}},
			}}})
		},
		"undecodable": func(t *testing.T) json.RawMessage {
			return mustJSON(t, map[string]any{"_meta": map[string]any{"kiro": map[string]any{
				"kind": "context_usage", "contextUsage": map[string]any{"usagePercentage": 12.0},
				"breakdown": map[string]any{"contextFiles": map[string]any{"items": "x"}},
			}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			deps, _, store := depsWithStore(t, "c1")
			roles := rolesOf(deps)
			size := &steeringSizeDouble{}
			roles.SteeringIssues = size
			tr := New(roles)

			tr.HandleSessionInfoUpdate(t.Context(), "c1", raw(t), FrameAttribution{})

			if len(size.calls) != 0 {
				t.Errorf("SetSize calls = %+v, want none", size.calls)
			}
			if c, _, _ := store.Lookup(t.Context(), "c1"); contextPctOf(c.Usage) != 12 {
				t.Errorf("usage = %+v, want 12%% persisted", c.Usage)
			}
		})
	}
}

func TestReadSteeringSize_HoldsItsBounds(t *testing.T) {
	read := func(t *testing.T, files map[string]any) (map[string][]marotte.SteeringIssue, *marotte.SteeringIssue, bool) {
		t.Helper()
		return readSteeringSize(mustJSON(t, map[string]any{"contextFiles": files}))
	}
	t.Run("a finding with no positive count is ignored", func(t *testing.T) {
		perDoc, total, ok := read(t, map[string]any{
			"items": []map[string]any{
				{"name": "a.md", "uri": "file:///w/a.md", "sizeWarning": sizeWarning(-5, 40000, "r")},
				{"name": "b.md", "uri": "file:///w/b.md", "sizeWarning": sizeWarning(0, 40000, "r")},
				{"name": "c.md", "uri": "file:///w/c.md", "sizeWarning": sizeWarning(41000, -1, "r")},
			},
			"sizeWarning": sizeWarning(-1, 100000, "r"),
		})
		if !ok || len(perDoc) != 0 || total != nil {
			t.Errorf("read = (%+v, %+v, %v), want no findings and ok", perDoc, total, ok)
		}
	})
	t.Run("a count past JSON's float range fails the read", func(t *testing.T) {
		if _, _, ok := readSteeringSize(json.RawMessage(`{"contextFiles":{"sizeWarning":{"chars":1e400,"limit":1,"remediation":"r"}}}`)); ok {
			t.Error("ok = true, want an undecodable breakdown to change nothing")
		}
	})
	t.Run("a non-file uri is keyed by its sanitised name", func(t *testing.T) {
		perDoc, _, _ := read(t, map[string]any{"items": []map[string]any{
			{"name": "team\x1b[31m.md", "uri": "kiro-cloud://steering/team", "sizeWarning": sizeWarning(50000, 40000, "Change it\x07 there.")},
			{"name": "", "uri": "kiro-cloud://steering/nameless", "sizeWarning": sizeWarning(50000, 40000, "r")},
		}})
		got := perDoc["team [31m.md"]
		if len(perDoc) != 1 || len(got) != 1 || got[0].Remediation != "Change it  there." {
			t.Errorf("findings = %+v, want one keyed by the sanitised name with a sanitised remediation", perDoc)
		}
	})
	t.Run("findings are capped", func(t *testing.T) {
		items := make([]map[string]any, maxSizeFindings+5)
		for i := range items {
			items[i] = map[string]any{"name": "x", "uri": fmt.Sprintf("file:///w/%d.md", i), "sizeWarning": sizeWarning(41000, 40000, "r")}
		}
		if perDoc, _, _ := read(t, map[string]any{"items": items}); len(perDoc) != maxSizeFindings {
			t.Errorf("findings = %d, want the cap %d", len(perDoc), maxSizeFindings)
		}
	})
}
