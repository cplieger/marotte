package nodeopts

import (
	"errors"
	"strings"
	"testing"
)

// NODE_OPTIONS can carry anything the operator set; a refusal names the rule, never the token.
func TestWithHeapLimit_RefusalOmitsTheToken(t *testing.T) {
	_, err := WithHeapLimit("--title=x --max-old-space-size=s3cr3t", 512)
	if !errors.Is(err, errHeapFlagValue) {
		t.Fatalf("WithHeapLimit() error = %v, want errHeapFlagValue", err)
	}
	if strings.Contains(err.Error(), "s3cr3t") {
		t.Errorf("error = %q, must not echo the token", err)
	}
}
