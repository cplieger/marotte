package kiro

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/signin"
)

func TestDecodeRecord_RefusalsQuoteNoValue(t *testing.T) {
	const marker = "ghp_s3cr3t"
	bad := testRecord(provider(marker), "")
	badData, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeRecord(signin.Credential{Data: badData}); err == nil || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "provider") {
		t.Errorf("decodeRecord(unknown provider) error = %v, want the provider named as unknown without its value", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(credOf(t, testRecord(providerBuilderID, "")).Data, &raw); err != nil {
		t.Fatal(err)
	}
	raw["clientSecretExpiresAt"] = marker
	data, _ := json.Marshal(raw)
	_, err = decodeRecord(signin.Credential{Data: data})
	if err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Errorf("decodeRecord(bad timestamp) error = %v, want a refusal without the value", err)
	}
}
