package mcp

import (
	"slices"
	"testing"
)

// probeOf answers from a fixed table; a name it does not list reads unset.
func probeOf(known map[string]EnvRefCause) EnvProbe {
	return func(name string) EnvRefCause {
		if c, ok := known[name]; ok {
			return c
		}
		return EnvRefUnset
	}
}

func TestUnresolvedRefs(t *testing.T) {
	probe := probeOf(map[string]EnvRefCause{
		"GITHUB_TOKEN": EnvRefWithheld,
		"HOME":         EnvRefResolved,
	})
	stdio := func(args []string, env ...keyPair) *Server {
		return &Server{Transport: TransportStdio, Name: "s", Command: "npx", Args: args, Env: env}
	}
	tests := []struct {
		sv    *Server
		probe EnvProbe
		name  string
		want  []EnvRef
	}{
		{
			name: "a withheld name", probe: probe,
			sv:   stdio(nil, keyPair{Name: "GITHUB_PERSONAL_ACCESS_TOKEN", Value: "${GITHUB_TOKEN}"}),
			want: []EnvRef{{Name: "GITHUB_TOKEN", Cause: EnvRefWithheld}},
		},
		{
			name: "an unset name", probe: probe,
			sv:   stdio([]string{"--dir", "${WORK_DIR}/x"}),
			want: []EnvRef{{Name: "WORK_DIR", Cause: EnvRefUnset}},
		},
		{
			name: "a name the probe resolves", probe: probe,
			sv: stdio([]string{"${HOME}"}),
		},
		{
			name: "an arg resolved by the server's own env", probe: probe,
			sv: stdio([]string{"--key", "${API_KEY}"},
				keyPair{Name: "API_KEY", Value: "k"}),
		},
		{
			name: "an env value expands against the process environment only", probe: probe,
			sv: stdio(nil, keyPair{Name: "API_KEY", Value: "k"},
				keyPair{Name: "OTHER", Value: "${API_KEY}"}),
			want: []EnvRef{{Name: "API_KEY", Cause: EnvRefUnset}},
		},
		{
			name: "env: and input: forms", probe: probe,
			sv:   stdio([]string{"${env:HOME}", "${input:apiKey}"}),
			want: []EnvRef{{Name: "env:HOME", Cause: envRefUnsupported}, {Name: "input:apiKey", Cause: envRefUnsupported}},
		},
		{
			name: "a default-value form is skipped", probe: probe,
			sv: stdio([]string{"${X:-secret}", "${}", "$NAME"}),
		},
		{
			name: "a repeat is reported once", probe: probe,
			sv:   stdio([]string{"${WORK_DIR}", "${WORK_DIR}/y"}, keyPair{Name: "A", Value: "${WORK_DIR}"}),
			want: []EnvRef{{Name: "WORK_DIR", Cause: EnvRefUnset}},
		},
		{
			name: "no probe wired",
			sv:   stdio([]string{"${WORK_DIR}"}, keyPair{Name: "T", Value: "${GITHUB_TOKEN}"}),
		},
		{
			name: "no probe still flags an unsupported form",
			sv:   stdio([]string{"${env:HOME}"}),
			want: []EnvRef{{Name: "env:HOME", Cause: envRefUnsupported}},
		},
		{
			name: "a remote server's url, header and oauth fields", probe: probe,
			sv: &Server{
				Transport: transportHTTP, Name: "r", URL: "https://${HOST}/mcp",
				Headers:       []keyPair{{Name: "Authorization", Value: "Bearer ${GITHUB_TOKEN}"}},
				OAuthClientID: "${CLIENT_ID}",
				OAuthIssuer:   "https://login.example.com/${TENANT}/v2.0",
				// Env is not rendered for a remote server, so it resolves nothing.
				Env: []keyPair{{Name: "HOST", Value: "h"}},
			},
			want: []EnvRef{
				{Name: "HOST", Cause: EnvRefUnset},
				{Name: "GITHUB_TOKEN", Cause: EnvRefWithheld},
				{Name: "CLIENT_ID", Cause: EnvRefUnset},
				{Name: "TENANT", Cause: EnvRefUnset},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := unresolvedRefs(tt.sv, tt.probe); !slices.Equal(got, tt.want) {
				t.Errorf("unresolvedRefs = %v, want %v", got, tt.want)
			}
		})
	}
}

// KAS's mM: an unprefixed ${NAME} the environment holds becomes its value; an unset name, a value starting with
// "()" and an env: or input: spelling stay literal.
func TestExpandLikeKAS(t *testing.T) {
	env := map[string]string{"TENANT": "contoso", "FN": "  () { :; }", "EMPTY": ""}
	lookup := func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
	for in, want := range map[string]string{
		"https://login.example.com/${TENANT}/v2.0":      "https://login.example.com/contoso/v2.0",
		"https://login.example.com/${TENANT}/${TENANT}": "https://login.example.com/contoso/contoso",
		"https://login.example.com/${UNSET}/v2.0":       "https://login.example.com/${UNSET}/v2.0",
		"https://login.example.com/${FN}":               "https://login.example.com/${FN}",
		"https://login.example.com/x${EMPTY}":           "https://login.example.com/x",
		"https://login.example.com/${env:TENANT}":       "https://login.example.com/${env:TENANT}",
		"https://login.example.com/${input:TENANT}":     "https://login.example.com/${input:TENANT}",
		"https://login.example.com":                     "https://login.example.com",
	} {
		if got := ExpandLikeKAS(in, lookup); got != want {
			t.Errorf("ExpandLikeKAS(%q) = %q, want %q", in, got, want)
		}
	}
}
