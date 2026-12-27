package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The committed topics.gen.ts is the generator's output byte for byte, so `emit` and the page
// cannot spell a topic two ways between regenerations.
func TestTopicsGen_MatchesTheCommittedFile(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("..", "..", "static-src", "wire", topicsFile))
	if err != nil {
		t.Fatalf("read the committed %s: %v", topicsFile, err)
	}
	if got := topicsTS(); !bytes.Equal(got, want) {
		t.Errorf("static-src/wire/%s differs from the topic table; run go run ./cmd/wire-codegen", topicsFile)
	}
}
