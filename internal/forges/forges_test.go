package forges

import (
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// TestKindHelpers locks in the Kind metadata.
func TestKindHelpers(t *testing.T) {
	cases := []struct {
		kind  Kind
		host  string
		valid bool
	}{
		{kindGitHub, "github.com", true},
		{kindGitLab, "gitlab.com", true},
		{kindCodeberg, "codeberg.org", true},
		{kindGitea, "", true},
		{Kind("nope"), "", false},
	}
	for _, c := range cases {
		if got := c.kind.valid(); got != c.valid {
			t.Errorf("%s.Valid() = %v", c.kind, got)
		}
		if got := c.kind.defaultHost(); got != c.host {
			t.Errorf("%s.DefaultHost() = %q", c.kind, got)
		}
	}
}

// parseIDSeeds are the ids parseID reads back and the ones it refuses, shared
// with FuzzParseID as its seeds.
var parseIDSeeds = struct {
	parse  map[string][2]string
	refuse map[string]string
}{
	parse: map[string][2]string{
		"a public instance":  {"github:github.com", "github.com"},
		"a host with a port": {"gitea:git.example.com:3000", "git.example.com:3000"},
		"a bracketed IPv6":   {"gitea:[::1]:3000", "[::1]:3000"},
	},
	refuse: map[string]string{
		"an unknown kind":                    "bitbucket:bitbucket.org",
		"one field":                          "github",
		"an escaped colon":                   `gitea:git.example.com\\:3000`,
		"an empty host":                      "gitea:",
		"no kind":                            ":git.example.com",
		"a host with a slash":                "gitea:x.test/p",
		"a backslash":                        `gitea:x\\y.test`,
		"a 260-byte host":                    "gitea:" + strings.Repeat("a", 254) + ":65535",
		"userinfo":                           "gitea:u@git.example.com",
		"an address that lacks its brackets": "gitea:::1:3000",
	},
}

// TestParseID_ReadsBackOnlyWhatMakeIDMints pins the seeds by name: a parsed id
// is one makeID mints from its parts, and every other spelling is refused.
func TestParseID_ReadsBackOnlyWhatMakeIDMints(t *testing.T) {
	for name, tc := range parseIDSeeds.parse {
		t.Run(name, func(t *testing.T) {
			kind, host, ok := parseID(tc[0])
			if !ok || host != tc[1] || makeID(kind, host) != tc[0] {
				t.Errorf("parseID(%q) = %q, %q, %v; want the host %q", tc[0], kind, host, ok, tc[1])
			}
		})
	}
	for name, id := range parseIDSeeds.refuse {
		t.Run(name, func(t *testing.T) {
			if kind, host, ok := parseID(id); ok {
				t.Errorf("parseID(%q) = %q, %q, true; want it refused", id, kind, host)
			}
		})
	}
}

// TestMakeID_HostDefaulting verifies makeID fills in the kind's default host for
// an empty host, and that an address with a port stands in the id as it is.
func TestMakeID_HostDefaulting(t *testing.T) {
	if got := makeID(kindGitHub, ""); got != "github:github.com" {
		t.Errorf("makeID(kindGitHub, \"\") = %q, want %q", got, "github:github.com")
	}
	if got := makeID(kindGitHub, "self.example"); got != "github:self.example" {
		t.Errorf("makeID(kindGitHub, %q) = %q, want %q", "self.example", got, "github:self.example")
	}
	if got, want := makeID(kindGitea, "git.test:3000"), "gitea:git.test:3000"; got != want {
		t.Errorf("makeID(kindGitea, %q) = %q, want %q", "git.test:3000", got, want)
	}
}

func TestKindFamily(t *testing.T) {
	for kind, want := range map[Kind]forgeapi.Family{
		kindGitHub: forgeapi.FamilyGitHub, kindGitLab: forgeapi.FamilyGitLab, kindGitea: forgeapi.FamilyGitea, kindCodeberg: forgeapi.FamilyGitea,
		"bitbucket": forgeapi.FamilyUnknown,
	} {
		if got := kind.family(); got != want {
			t.Errorf("%s.family() = %v, want %v", kind, got, want)
		}
	}
	if s := specFor(kindCodeberg, "codeberg.org"); s.webBase() != "https://codeberg.org" {
		t.Errorf("webBase() with none given = %q, want https://codeberg.org", s.webBase())
	}
}
