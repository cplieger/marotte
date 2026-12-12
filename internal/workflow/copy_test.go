package workflow

import (
	"encoding/json"
	"encoding/json/jsontext"
	"reflect"
	"testing"
)

// markCapture replaces a string capture with its length, keeping any other whole.
func markCapture(_ string, capture jsontext.Value) []Member {
	if capture.Kind() != '"' {
		return []Member{{Name: "capturedOutput", Value: capture}}
	}
	return []Member{{Name: "captured", Value: json.RawMessage(`true`)}, {Name: "captureBytes", Value: json.RawMessage(`9`)}}
}

const copyFixture = `{"workflowId":"wf","nodePlan":{"capturedOutput":"kept"},"state":{"status":"running","root":` +
	`{"nodeId":"loop","capturedOutput":"top","children":[{"nodeId":"loop#0","children":[` +
	`{"capturedOutput":"a\nb","nodeId":"build","type":"step"},7,{"nodeId":"w","capturedOutput":{"k":1}}],` +
	`"iteration":0}],"type":"repeat"},"pause":null}}`

func TestCopyIndexed(t *testing.T) {
	served, ix, err := CopyIndexed([]byte(copyFixture), markCapture)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("the copy is CopyRead's", func(t *testing.T) {
		read, err := CopyRead([]byte(copyFixture), markCapture)
		if err != nil || string(read) != string(served) {
			t.Errorf("CopyRead = %s (%v), CopyIndexed = %s", read, err, served)
		}
	})
	t.Run("the index is IndexRead of the copy", func(t *testing.T) {
		want, err := IndexRead(served)
		if err != nil || !reflect.DeepEqual(ix, want) {
			t.Errorf("index = %+v, IndexRead of the copy = %+v (%v)", ix, want, err)
		}
	})
	t.Run("a capture's members go last in its node and nowhere else", func(t *testing.T) {
		build := ix.Nodes[PathKey([]string{"loop", "iter-0", "build"})]
		if want := `{"nodeId":"build","type":"step","captured":true,"captureBytes":9}`; string(build.Own) != want {
			t.Errorf("build = %s, want %s", build.Own, want)
		}
		watch := ix.Nodes[PathKey([]string{"loop", "iter-0", "w"})]
		if want := `{"nodeId":"w","capturedOutput":{"k":1}}`; string(watch.Own) != want {
			t.Errorf("w = %s, want %s", watch.Own, want)
		}
		if string(ix.Plan) != `{"capturedOutput":"kept"}` {
			t.Errorf("plan = %s, want its capture kept", ix.Plan)
		}
	})
}

func TestCopyIndexed_ACopyTheIndexRefusesIsStillServed(t *testing.T) {
	for _, raw := range []string{`[1]`, `{"state":[1]}`, `{"state":{"root":null}}`, `{"state":{"root":7,"status":"x"}}`} {
		served, _, err := CopyIndexed([]byte(raw), markCapture)
		if err == nil || string(served) != raw {
			t.Errorf("CopyIndexed(%s) = %s, %v; want the copy and the index's refusal", raw, served, err)
		}
	}
	if served, _, err := CopyIndexed([]byte(`{"state":`), markCapture); err == nil || served != nil {
		t.Errorf("a reply that does not parse answered %q, %v; want no copy and an error", served, err)
	}
}

// FuzzCopyIndexed_indexesItsCopy: whatever a reply holds, CopyIndexed's copy is CopyRead's and its index is
// IndexRead of that copy, or IndexRead refuses the copy too.
func FuzzCopyIndexed_indexesItsCopy(f *testing.F) {
	f.Add([]byte(copyFixture))
	f.Add([]byte(`{"state":{"root":{"nodeId":"r","type":"repeat","children":[{"nodeId":"r#0","iteration":0},{"nodeId":"r#1","iteration":1}]}}}`))
	f.Add([]byte(`{"state":{"root":{"children":"none","capturedOutput":"x","capturedOutput":"y"}},"state":{"a":1}}`))
	f.Add([]byte(`{"nodePlan":1,"nodePlan":[2],"state":{"root":{},"root":{"nodeId":"\u00e9"}}}`))
	f.Add([]byte(`{"state":null}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		read, readErr := CopyRead(raw, markCapture)
		served, ix, err := CopyIndexed(raw, markCapture)
		if readErr != nil {
			if served != nil {
				t.Fatalf("CopyRead refused %q (%v) and CopyIndexed copied it: %q", raw, readErr, served)
			}
			return
		}
		if string(served) != string(read) {
			t.Fatalf("copies of %q differ:\n%q\n%q", raw, read, served)
		}
		want, wantErr := IndexRead(served)
		if (err == nil) != (wantErr == nil) {
			t.Fatalf("CopyIndexed's error %v, IndexRead of its copy %v (%q)", err, wantErr, served)
		}
		if err == nil && !reflect.DeepEqual(ix, want) {
			t.Fatalf("the index of %q:\n%+v\nIndexRead of the copy:\n%+v", served, ix, want)
		}
	})
}
