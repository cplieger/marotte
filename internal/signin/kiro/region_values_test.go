package kiro

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/filemode"
	"github.com/cplieger/marotte/internal/signin"
)

// logText flattens every captured record, message and attributes, into one string.
func logText(logs *capture.Recorder) string {
	var b strings.Builder
	for _, r := range logs.Records() {
		b.WriteString(r.Message)
		r.Attrs(func(a slog.Attr) bool { b.WriteString(" " + a.Key + "=" + a.Value.String()); return true })
		b.WriteString("\n")
	}
	return b.String()
}

func TestVaultLoad_ASavedRecordWithARefusedRegionIsLoggedWithoutIt(t *testing.T) {
	const marker = "review-marker"
	r := testRecord(providerBuilderID, "")
	r.Region = marker
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := json.Marshal(map[string]any{"backends": map[string]any{string(ID): map[string]any{"data": json.RawMessage(data)}}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "signin.json"), doc, 0o600); err != nil {
		t.Fatal(err)
	}
	logs := capture.Default(t)
	ctx, cancel := context.WithCancel(context.Background())
	v := signin.Open(ctx, dir, filemode.OS(), New())
	t.Cleanup(func() {
		cancel()
		v.Wait()
	})
	text := logText(logs)
	if strings.Contains(text, marker) {
		t.Errorf("the reload log quotes the region:\n%s", text)
	}
	if !strings.Contains(text, "not a known AWS region") {
		t.Errorf("the reload log does not give the region's reason:\n%s", text)
	}
}

func TestBegin_ARefusedRegionIsRefusedWithoutIt(t *testing.T) {
	for _, tc := range []struct{ region, reason string }{
		{region: "review-marker", reason: "not a known AWS region"},
		{region: "cn-north-1", reason: "not offered in the AWS partition aws-cn"},
	} {
		t.Run(tc.region, func(t *testing.T) {
			h := newVaultHarness(t, "alice")
			logs := capture.Default(t)
			_, err := h.v.StartSignIn(t.Context(), ID, signin.FlowParams{Flow: signin.FlowDevice, StartURL: "https://d-1.awsapps.com/start", Region: tc.region})
			fe, ok := errors.AsType[*signin.FailureError](err)
			if !ok {
				t.Fatalf("StartSignIn = %v, want a FailureError", err)
			}
			st := h.v.Status(ID)
			for what, s := range map[string]string{"text": fe.Text, "error": err.Error(), "status": st.SignIn.Error, "log": logText(logs)} {
				if strings.Contains(s, tc.region) {
					t.Errorf("the %s quotes the region: %s", what, s)
				}
			}
			if !strings.Contains(fe.Text, tc.reason) {
				t.Errorf("text = %q, want the reason %q", fe.Text, tc.reason)
			}
		})
	}
}

func TestBegin_APortalRefusalNamesNoRegion(t *testing.T) {
	const region = "eu-south-2"
	h := newVaultHarness(t, "alice")
	h.aws.set(func(f *fakeAWS) {
		f.authorization = scripted{status: 400, body: `{"error":"invalid_request","error_description":"Invalid request"}`}
	})
	logs := capture.Default(t)
	_, err := h.v.StartSignIn(t.Context(), ID, signin.FlowParams{Flow: signin.FlowDevice, StartURL: "https://d-1.awsapps.com/start", Region: region})
	fe, ok := errors.AsType[*signin.FailureError](err)
	if !ok || !errors.Is(err, signin.ErrInvalidParams) {
		t.Fatalf("StartSignIn = %v, want an invalid-parameters FailureError", err)
	}
	st := h.v.Status(ID)
	for what, s := range map[string]string{"text": fe.Text, "error": err.Error(), "status": st.SignIn.Error, "log": logText(logs)} {
		if strings.Contains(s, region) {
			t.Errorf("the %s quotes the region: %s", what, s)
		}
	}
	if !strings.Contains(fe.Text, "region") {
		t.Errorf("text = %q, want the region advice", fe.Text)
	}
}
