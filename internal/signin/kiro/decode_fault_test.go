package kiro

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An answer that does not decode is described without a value of it: encoding/json quotes the whole number it could not
// take, of any length, and the error reaches the log.
func TestDecode_QuotesNoValueOfTheAnswer(t *testing.T) {
	const number = "94170000000000000000000000000000000000001"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"clientId":"c","clientSecret":"s","clientSecretExpiresAt":` + number + `}`))
	}))
	t.Cleanup(srv.Close)
	for _, tc := range []struct {
		name   string
		decode func() error
	}{
		{"client registration", func() error {
			_, err := New().registerClient(t.Context(), srv.URL)
			return err
		}},
		{"device authorization", func() error {
			_, err := decodeDeviceAuthorization([]byte(`{"deviceCode":"d","expiresIn":` + number + `}`))
			return err
		}},
		{"token", func() error {
			_, err := decodeTokenResponse([]byte(`{"accessToken":"a","expiresIn":` + number + `}`))
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.decode()
			if err == nil {
				t.Fatal("no error for a number the field cannot take")
			}
			if strings.Contains(err.Error(), number) {
				t.Errorf("the error quotes the answer: %v", err)
			}
		})
	}
}
