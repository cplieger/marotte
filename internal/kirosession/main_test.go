package kirosession

import (
	"os"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

func TestMain(m *testing.M) {
	crashAt = os.Getenv(crashEnv)
	os.Exit(testhome.Main(m))
}
