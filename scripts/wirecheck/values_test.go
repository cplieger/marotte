package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

const wireMarker = "review-marker"

func TestParseAndRun_ARefusedFlagIsReportedWithoutItsValue(t *testing.T) {
	cases := map[string][]string{
		"a nonnumeric client revision": {"-client-rev", wireMarker, "-client-min-server", "1"},
		"an unknown flag":              {"-" + wireMarker},
		"a missing manifest":           {"-manifest", filepath.Join(t.TempDir(), wireMarker, "wire-compatibility.json")},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := parseAndRun(args, &stdout, &stderr); code != 2 {
				t.Errorf("parseAndRun(%q) = %d, want exit 2", args, code)
			}
			if strings.Contains(stderr.String(), wireMarker) {
				t.Errorf("stderr = %q, want the flag's value left out", stderr.String())
			}
			if strings.Count(stderr.String(), "\n") != 1 {
				t.Errorf("stderr = %q, want one line", stderr.String())
			}
		})
	}
}
