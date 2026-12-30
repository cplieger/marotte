package forges

import (
	"reflect"
	"testing"

	"github.com/cplieger/go/core/masked/maskedtest"
)

func TestStaticSource_HoldsNoTokenInClear(t *testing.T) {
	if got := maskedtest.Unmasked(maskedtest.Allow{}, reflect.TypeFor[staticSource]()); len(got) > 0 {
		t.Errorf("staticSource holds text in clear: %v", got)
	}
}
