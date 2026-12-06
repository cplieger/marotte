package securityprofile

import (
	"os"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

func TestMain(m *testing.M) {
	os.Exit(testhome.Main(m))
}
