package httpreply

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// oneShotBodyDecode is a request body decoded through a decoder nothing keeps, so no check can
// follow for data after the first value: `{"a":1} {"b":2}` would be accepted as `{"a":1}`.
var oneShotBodyDecode = regexp.MustCompile(`json\.NewDecoder\(r\.Body\)\.Decode\(`)

// Every request body is read as exactly one JSON value (httpserver.DecodeJSONInto or a decoder
// that checks for EOF after it).
func TestRequestBodies_RefuseDataAfterTheFirstValue(t *testing.T) {
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, loc := range oneShotBodyDecode.FindAllIndex(src, -1) {
			line := 1 + strings.Count(string(src[:loc[0]]), "\n")
			t.Errorf("%s:%d decodes a request body with no check for trailing data; use httpserver.DecodeJSONInto", path, line)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/: %v", err)
	}
}
