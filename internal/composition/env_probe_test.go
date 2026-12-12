package composition

import (
	"testing"

	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/mcp"
)

func TestKiroCLIEnvProbe(t *testing.T) {
	t.Setenv("P08_SET", "value")
	t.Setenv("P08_FUNC", " () { echo; }")
	t.Setenv("P08_API_TOKEN", "t")
	t.Setenv("P08_ALLOWED_TOKEN", "t")
	probe := kiroCLIEnvProbe(kirorelease.ParseEnvAllowlist("P08_ALLOWED_TOKEN"))
	tests := []struct {
		name string
		want mcp.EnvRefCause
	}{
		{name: "P08_SET", want: mcp.EnvRefResolved},
		{name: "P08_NEVER_SET", want: mcp.EnvRefUnset},
		{name: "P08_FUNC", want: mcp.EnvRefUnset},
		{name: "P08_API_TOKEN", want: mcp.EnvRefWithheld},
		{name: "P08_UNSET_SECRET", want: mcp.EnvRefWithheld},
		{name: "P08_ALLOWED_TOKEN", want: mcp.EnvRefResolved},
	}
	for _, tt := range tests {
		if got := probe(tt.name); got != tt.want {
			t.Errorf("probe(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}
