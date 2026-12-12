package kirorelease

import (
	"slices"
	"strings"
	"testing"
)

func envNames(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			name = kv
		}
		out = append(out, name)
	}
	return out
}

// A credential-shaped inherited name does not reach the spawn. One case per family: a family the rules miss is the
// mistake that matters.
func TestScreenEnv_DropsCredentialShapedNames(t *testing.T) {
	cases := map[string]struct{ name, value string }{
		"forge token":            {"GITHUB_TOKEN", "ghp_live"},
		"cloud key id":           {"AWS_ACCESS_KEY_ID", "AKIAEXAMPLE"},
		"cloud secret":           {"AWS_SECRET_ACCESS_KEY", "wJalr"},
		"package registry":       {"NPM_TOKEN", "npm_live"},
		"oauth client secret":    {"OIDC_CLIENT_SECRET", "s3cr3t"},
		"an unforeseen spelling": {"SOME_VENDOR_API_TOKEN", "tok"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			env, dropped := ScreenEnv([]string{c.name + "=" + c.value}, nil)
			if len(env) != 0 {
				t.Errorf("env = %v, want the credential dropped", env)
			}
			if !slices.Equal(dropped, []string{c.name}) {
				t.Errorf("dropped = %v, want [%s]", dropped, c.name)
			}
			// Assert on the value, so a mask-the-value shortcut fails.
			for _, kv := range env {
				if strings.Contains(kv, c.value) {
					t.Errorf("value survived in %q", kv)
				}
			}
		})
	}
}

// Each named credential spelling, one at a time, so narrowing a suffix rule to an exact list fails here.
func TestScreenEnv_DropsEveryNameTheDecisionNames(t *testing.T) {
	named := []string{
		"GH_TOKEN", "GITHUB_TOKEN", "GITLAB_TOKEN", "GITEA_SERVER_TOKEN", "NPM_TOKEN",
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_SECURITY_TOKEN",
		"KIRO_API_KEY",
	}
	for _, name := range named {
		t.Run(name, func(t *testing.T) {
			env, dropped := ScreenEnv([]string{name + "=x"}, nil)
			if len(env) != 0 || len(dropped) != 1 {
				t.Errorf("%s: env = %v, dropped = %v, want dropped", name, env, dropped)
			}
		})
	}
}

// The agent's children are compilers, package managers and git; a screen taking an ordinary build variable gets
// switched off.
func TestScreenEnv_KeepsTheAmbientBuildEnvironment(t *testing.T) {
	inherited := []string{
		"PATH=/usr/bin", "HOME=/config/home", "TERM=xterm", "LANG=C.UTF-8", "TZ=UTC",
		"CGO_ENABLED=1", "GOFLAGS=-mod=mod", "GOMODCACHE=/config/go/pkg/mod",
		"CARGO_HOME=/config/cargo", "npm_config_registry=https://registry.npmjs.org",
		"AWS_REGION=eu-west-1", "AWS_PROFILE=default",
		// Names that only contain a credential word are kept.
		"TOKEN_BUCKET_SIZE=64", "SECRET_DIR=/run/secrets", "TOKENIZER=bpe",
		"AWS_DEFAULT_REGION=eu-west-1", "SSH_AUTH_SOCK=/run/ssh-agent",
	}
	env, dropped := ScreenEnv(inherited, nil)
	if len(dropped) != 0 {
		t.Errorf("dropped = %v, want nothing", dropped)
	}
	if !slices.Equal(env, inherited) {
		t.Errorf("env = %v, want the inherited environment unchanged", env)
	}
}

// A name that is only the suffix reaches nobody.
func TestScreenEnv_BareSuffixIsNotACredential(t *testing.T) {
	for _, name := range []string{"_TOKEN", "_SECRET"} {
		env, dropped := ScreenEnv([]string{name + "=x"}, nil)
		if len(dropped) != 0 || len(env) != 1 {
			t.Errorf("%s: env = %v, dropped = %v, want kept", name, env, dropped)
		}
	}
}

// The override keeps a false positive from being a reason to disable the screen.
func TestScreenEnv_OperatorOverridePassesTheNameThrough(t *testing.T) {
	inherited := []string{"BUILDKITE_AGENT_TOKEN=needed", "GITHUB_TOKEN=leak"}
	env, dropped := ScreenEnv(inherited, ParseEnvAllowlist("BUILDKITE_AGENT_TOKEN"))
	if !slices.Equal(envNames(env), []string{"BUILDKITE_AGENT_TOKEN"}) {
		t.Errorf("env = %v, want only the allowed name", env)
	}
	if !slices.Equal(dropped, []string{"GITHUB_TOKEN"}) {
		t.Errorf("dropped = %v, want the unallowed credential", dropped)
	}
}

// An exact-name credential yields to the allowlist: a headless API-key deployment opts in by naming it.
func TestScreenEnv_AllowlistedExactNamePassesThrough(t *testing.T) {
	env, dropped := ScreenEnv([]string{KiroAPIKeyVar + "=k"}, ParseEnvAllowlist(KiroAPIKeyVar))
	if !slices.Equal(env, []string{KiroAPIKeyVar + "=k"}) || len(dropped) != 0 {
		t.Errorf("ScreenEnv(allowlisted %s) env = %v, dropped = %v, want it kept", KiroAPIKeyVar, env, dropped)
	}
}

func TestWithholds(t *testing.T) {
	allow := ParseEnvAllowlist("BUILDKITE_AGENT_TOKEN")
	tests := []struct {
		name string
		want bool
	}{
		{name: "GITHUB_TOKEN", want: true},
		{name: "AWS_SECRET_ACCESS_KEY", want: true},
		{name: "AWS_ACCESS_KEY_ID", want: true},
		{name: "CLIENT_SECRET", want: true},
		{name: "BUILDKITE_AGENT_TOKEN", want: false},
		{name: "_TOKEN", want: false},
		{name: "AWS_REGION", want: false},
		{name: "PATH", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Withholds(tt.name, allow); got != tt.want {
				t.Errorf("Withholds(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

func TestParseEnvAllowlist(t *testing.T) {
	cases := map[string]struct {
		raw  string
		want []string
	}{
		"empty":              {"", nil},
		"blank":              {"   ", nil},
		"all separators":     {" , , ", nil},
		"single":             {"GH_TOKEN", []string{"GH_TOKEN"}},
		"several with space": {"GH_TOKEN, NPM_TOKEN ,X_SECRET", []string{"GH_TOKEN", "NPM_TOKEN", "X_SECRET"}},
		"trailing separator": {"GH_TOKEN,", []string{"GH_TOKEN"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := ParseEnvAllowlist(c.raw)
			if len(got) != len(c.want) {
				t.Fatalf("ParseEnvAllowlist(%q) has %d entries, want %d", c.raw, len(got), len(c.want))
			}
			for _, w := range c.want {
				if _, ok := got[w]; !ok {
					t.Errorf("ParseEnvAllowlist(%q) missing %q", c.raw, w)
				}
			}
		})
	}
}

// An entry with no `=` must not make the screen index past the string.
func TestScreenEnv_MalformedEntryIsKeptWhole(t *testing.T) {
	env, dropped := ScreenEnv([]string{"NOTANASSIGNMENT", "ALSO_A_TOKEN"}, nil)
	if !slices.Equal(env, []string{"NOTANASSIGNMENT"}) {
		t.Errorf("env = %v, want the non-assignment kept", env)
	}
	if !slices.Equal(dropped, []string{"ALSO_A_TOKEN"}) {
		t.Errorf("dropped = %v, want the credential-shaped bare name", dropped)
	}
}

// FuzzScreenEnv pins on arbitrary input that no credential-shaped name survives and nothing else is lost.
func FuzzScreenEnv(f *testing.F) {
	f.Add("PATH=/usr/bin\nGITHUB_TOKEN=ghp\nHOME=/config/home")
	f.Add("AWS_SECRET_ACCESS_KEY=x\nAWS_REGION=eu-west-1")
	f.Add("=leading\n_TOKEN=bare\nA_SECRET=y")
	f.Add("no-equals\nGOFLAGS=-mod=mod")
	f.Fuzz(func(t *testing.T, raw string) {
		inherited := strings.Split(raw, "\n")
		env, dropped := ScreenEnv(inherited, nil)
		if len(env)+len(dropped) != len(inherited) {
			t.Fatalf("accounting: %d kept + %d dropped != %d inherited", len(env), len(dropped), len(inherited))
		}
		for _, kv := range env {
			name, _, ok := strings.Cut(kv, "=")
			if !ok {
				name = kv
			}
			if Withholds(name, nil) {
				t.Errorf("credential-shaped name %q survived", name)
			}
		}
		for _, name := range dropped {
			if !Withholds(name, nil) {
				t.Errorf("dropped %q, which is not credential-shaped", name)
			}
		}
	})
}

// ssh resolves the uid's home through nss_wrapper, so the three variables ensure_identity exports reach kiro-cli and
// every ssh it runs.
func TestScreenEnv_KeepsTheIdentityMapping(t *testing.T) {
	inherited := []string{
		"LD_PRELOAD=/opt/marotte/libnss_wrapper.so",
		"NSS_WRAPPER_PASSWD=/data/home/.cache/marotte/nss/passwd",
		"NSS_WRAPPER_GROUP=/data/home/.cache/marotte/nss/group",
	}
	env, dropped := ScreenEnv(inherited, nil)
	if !slices.Equal(env, inherited) || len(dropped) != 0 {
		t.Errorf("ScreenEnv = %q dropped %q, want %q kept", env, dropped, inherited)
	}
}
