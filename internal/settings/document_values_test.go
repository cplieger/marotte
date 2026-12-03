package settings

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestLookup_UndecodableValueIsNotQuoted(t *testing.T) {
	const digits = "99999999999999999999999"
	d := Document{raw: map[string]json.RawMessage{"k": json.RawMessage(digits)}}
	_, found, err := Lookup[int](d, "k")
	if found || !errors.Is(err, errKeyParse) {
		t.Fatalf("Lookup() = found %v, err %v; want not found and errKeyParse", found, err)
	}
	if msg := err.Error(); strings.Contains(msg, digits) || !strings.Contains(msg, "k") {
		t.Errorf("Lookup() error = %q, want the key named and the value omitted", msg)
	}
}
