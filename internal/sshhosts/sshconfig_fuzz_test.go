package sshhosts

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const fuzzDir = "/home/u/.ssh"

// FuzzParseManaged_roundtrip: whatever marotte.conf holds, the hosts it parses re-render to a file that parses
// back to the same hosts with nothing skipped, so a rewrite can never smuggle a line ssh would read differently.
func FuzzParseManaged_roundtrip(f *testing.F) {
	f.Add("Host web1\n  # marotte-note: Staging box\n  HostName 10.0.0.5\n  User deploy\n  Port 22\n  IdentityFile " + fuzzDir + "/k\n  ProxyJump borgcube\n")
	f.Add("Host a\n  HostName=a.example\n  User=root\n  Port=2222\n  IdentityFile " + fuzzDir + "/k\n  ProxyCommand nc %h %p\n")
	f.Add("Host a b\nHostName x\nHost c\n  HostName c\n  User u\n  Port 1\n  IdentityFile " + fuzzDir + "/c.pub\n")
	f.Add("Host n\n  # marotte-note: x\u202ey\n  HostName n\n  User u\n  Port 22\n  IdentityFile " + fuzzDir + "/k\n")
	f.Fuzz(func(t *testing.T, data string) {
		hosts, _ := parseManaged([]byte(data), fuzzDir)
		out, err := renderManaged(hosts)
		if errors.Is(err, errConfigTooLarge) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		again, skipped := parseManaged(out, fuzzDir)
		// A revision names the stored bytes, so only a re-render of marotte's own output must keep it.
		if len(skipped) > 0 || !slices.Equal(withoutRevisions(hosts), withoutRevisions(again)) {
			t.Fatalf("round trip changed hosts:\n%+v\n%+v\nskipped %v\nrendered:\n%s", hosts, again, skipped, out)
		}
		out2, err := renderManaged(again)
		if err != nil {
			t.Fatal(err)
		}
		if third, _ := parseManaged(out2, fuzzDir); !slices.Equal(again, third) {
			t.Fatalf("re-rendering marotte's own file changed a revision:\n%+v\n%+v", again, third)
		}
		for line := range strings.SplitSeq(string(out), "\n") {
			kw, _, ok := splitLine(line)
			switch {
			case !ok:
				t.Fatalf("rendered line %q has invalid quotes:\n%s", line, out)
			case slices.Contains([]string{"", "host", "hostname", "user", "port", "identityfile", "identitiesonly", "identityagent", "addkeystoagent", "proxyjump"}, kw):
			default:
				t.Fatalf("rendered keyword %q outside the managed grammar:\n%s", kw, out)
			}
		}
	})
}

// FuzzParseHandWritten_tokens: every listed alias is one unquoted Host word with no pattern character.
func FuzzParseHandWritten_tokens(f *testing.F) {
	f.Add("Host borgcube\n  HostName 192.168.1.77\n  User root\nHost *\nMatch all\n  HostName x\n")
	f.Add("Host a b* !c \"d e\" 'f\\'g' \"h\n  Port=22\n")
	f.Fuzz(func(t *testing.T, data string) {
		for _, h := range parseHandWritten([]byte(data)) {
			if h.Alias == "" || !plainHostToken(h.Alias) || strings.ContainsAny(h.Alias, "\r\n") {
				t.Fatalf("alias %q is not a plain token", h.Alias)
			}
			if h.HostName == "" {
				t.Fatalf("alias %q has no hostname", h.Alias)
			}
		}
	})
}

func withoutRevisions(hosts []Host) []Host {
	out := slices.Clone(hosts)
	for i := range out {
		out[i].Revision = ""
	}
	return out
}
