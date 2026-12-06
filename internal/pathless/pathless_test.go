package pathless

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

func TestCause_DropsThePathAndKeepsTheCause(t *testing.T) {
	_, err := os.OpenRoot("/nonexistent-s3cr3t-dir")
	got := Cause(err)
	if strings.Contains(got.Error(), "s3cr3t") {
		t.Errorf("Cause() = %q, want the path omitted", got)
	}
	if !errors.Is(got, fs.ErrNotExist) {
		t.Errorf("Cause() = %v, want it to unwrap to fs.ErrNotExist", got)
	}
}

func TestCause_PassesOtherErrorsThrough(t *testing.T) {
	want := errors.New("boom")
	if got := Cause(want); got != want {
		t.Errorf("Cause() = %v, want %v unchanged", got, want)
	}
}
