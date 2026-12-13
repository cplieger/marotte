package kascap

import (
	"os"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

func TestMain(m *testing.M) {
	code := testhome.Main(m)
	removeKeptCLIs()
	os.Exit(code)
}
