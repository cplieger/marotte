package kascap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// consentRead is testdata/consent-read.json: the agent server in which a person last read KAS's fixed asks. It
// covers what fixedAsksExplicit says it cannot see, such as a caller that edits an ask's result.
type consentRead struct {
	Holds     map[string]string `json:"holds"`
	KiroCLI   string            `json:"kiro_cli"`
	ServerSum string            `json:"acp_server_sha256"`
	ReadOn    string            `json:"read_on"`
}

// problem says why rec does not cover the agent server src, "" when it does.
func (rec *consentRead) problem(src string) string {
	for _, a := range fixedAsks {
		if strings.TrimSpace(rec.Holds[a.name]) == "" {
			return fmt.Sprintf("the record says nothing about %s", a.name)
		}
	}
	sum := sha256.Sum256([]byte(src))
	got := hex.EncodeToString(sum[:])
	if got == rec.ServerSum {
		return ""
	}
	return fmt.Sprintf("this agent server (sha256 %s) is not the one read for kiro-cli %s on %s", got, rec.KiroCLI, rec.ReadOn)
}

// TestKASConsentIsReadByHand holds a kiro-cli bump until a person has read the two asks KAS raises itself, which a
// newer agent server can change where TestKASConsentScopeCensus stays green. The same bytes under another version
// pass: they were read.
func TestKASConsentIsReadByHand(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "consent-read.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec consentRead
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("decode testdata/consent-read.json: %v", err)
	}
	forEachBundle(t, func(t *testing.T, b bundle) {
		if p := rec.problem(b.src); p != "" {
			t.Errorf("%s.\nIn this agent server and in the recorded one, read dangerousDeleteAnswer, failedCheckAsk, "+
				"strongestDecision, buildConsentRequest and everything that calls them. If a recursive delete above home or the workspace, "+
				"and a policy check that could not run, are still refused or explicit asks, the first naming no rule and "+
				"the second at most an unconditional ask rule on its capability, write version, sha256, date and one "+
				"sentence for each into testdata/consent-read.json by hand. If not, marotte's unattended "+
				"floors could approve them with no person: do not take this kiro-cli.", p)
		}
	})
}

func TestConsentReadProblem(t *testing.T) {
	const src = "the agent server that was read"
	sum := sha256.Sum256([]byte(src))
	both := map[string]string{"dangerousDeleteAnswer": "asks", "failedCheckAsk": "asks"}
	for _, tc := range []struct {
		name string
		rec  consentRead
		src  string
		want string
	}{
		{"the server that was read", consentRead{Holds: both, ServerSum: hex.EncodeToString(sum[:])}, src, ""},
		{"another server", consentRead{Holds: both, ServerSum: hex.EncodeToString(sum[:])}, src + ";", "is not the one read"},
		{
			"an ask nobody wrote about",
			consentRead{Holds: map[string]string{"dangerousDeleteAnswer": "asks", "failedCheckAsk": " "}, ServerSum: hex.EncodeToString(sum[:])},
			src, "says nothing about failedCheckAsk",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.rec.problem(tc.src)
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("problem = %q, want %q in it", got, tc.want)
			}
		})
	}
}
