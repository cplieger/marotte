package sshhosts

import (
	"net/http"
	"testing"
)

// The scan in the first tab read this host; another tab then pointed the alias at movedHost.
const (
	scannedHost = "192.168.1.77"
	movedHost   = "10.0.0.9"
)

// TestTrustRefusesMovedTarget checks the two-tab case: a scan read new host A, another tab pointed the alias at host
// B, already pinned with its own key, and the first tab confirms A's key. Trust answers target_moved naming B's
// pattern before any connection, and known_hosts stays byte for byte.
func TestTrustRefusesMovedTarget(t *testing.T) {
	t.Parallel()
	mux, _, dir, fake := newHTTPFixture(t)
	a, b := newHostKey(t, "ed25519"), newHostKey(t, "ed25519")
	pinned := movedHost + " " + b.line + "\n"
	writeFile(t, knownHostsPath(dir), pinned, 0o600)
	scriptSSH(fake, resolvedAs(movedHost, "22"), nil)
	scriptKeyscan(fake, movedHost, b)

	rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts/borgcube/trust",
		jsonBody(t, map[string]any{"host_pattern": scannedHost, "fingerprints": []string{a.fp}}))
	got := decodeAs[Refusal](t, rec)
	if rec.Code != http.StatusConflict || got.Code != ReasonTargetMoved || got.HostPattern != movedHost || got.Scan != nil {
		t.Errorf("trust = %d %s, want 409 target_moved naming %s with no scan", rec.Code, rec.Body.String(), movedHost)
	}
	if calls := fake.callsOf(binKeyscan); len(calls) != 0 {
		t.Errorf("keyscans = %q, want none before the target is compared", calls)
	}
	if calls := loginCalls(fake); len(calls) != 0 {
		t.Errorf("ssh connections = %q, want none", calls)
	}
	if got := readFile(t, knownHostsPath(dir)); got != pinned {
		t.Errorf("known_hosts = %q, want it unchanged", got)
	}
}

// TestCheckRefusesMovedTarget checks that a Check for the host a scan read answers target_moved with no login once
// the alias names another, already pinned host.
func TestCheckRefusesMovedTarget(t *testing.T) {
	t.Parallel()
	mux, _, dir, fake := newHTTPFixture(t)
	b := newHostKey(t, "ed25519")
	writeFile(t, knownHostsPath(dir), movedHost+" "+b.line+"\n", 0o600)
	scriptSSH(fake, resolvedAs(movedHost, "22"), nil)

	rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts/borgcube/check", jsonBody(t, map[string]string{"host_pattern": scannedHost}))
	got := decodeAs[Refusal](t, rec)
	if rec.Code != http.StatusConflict || got.Code != ReasonTargetMoved || got.HostPattern != movedHost {
		t.Errorf("check = %d %s, want 409 target_moved naming %s", rec.Code, rec.Body.String(), movedHost)
	}
	if calls := loginCalls(fake); len(calls) != 0 {
		t.Errorf("logins = %q, want none", calls)
	}
}

// TestTrustComparesKeysFirst checks that Trust compares the confirmed fingerprints before the host's state: a host
// now presenting another, already pinned key answers key_moved, never a state_moved the client could act on.
func TestTrustComparesKeysFirst(t *testing.T) {
	t.Parallel()
	mux, _, dir, fake := newHTTPFixture(t)
	a, b := newHostKey(t, "ed25519"), newHostKey(t, "ed25519")
	writeFile(t, knownHostsPath(dir), scannedHost+" "+b.line+"\n", 0o600)
	scriptSSH(fake, resolvedAs(scannedHost, "22"), nil)
	scriptKeyscan(fake, scannedHost, b)

	rec := serve(t, mux, http.MethodPost, "/api/ssh/hosts/borgcube/trust",
		jsonBody(t, map[string]any{"host_pattern": scannedHost, "fingerprints": []string{a.fp}}))
	if got := decodeAs[Refusal](t, rec); rec.Code != http.StatusConflict || got.Code != ReasonKeyMoved {
		t.Errorf("trust = %d %s, want 409 key_moved", rec.Code, rec.Body.String())
	}
}

// TestHostOpRequiresPattern checks that Trust and Check name the host they confirm: a body without host_pattern is
// a field error and runs no ssh.
func TestHostOpRequiresPattern(t *testing.T) {
	t.Parallel()
	k := newHostKey(t, "ed25519")
	cases := []struct{ name, path, body string }{
		{"trust", "/api/ssh/hosts/borgcube/trust", jsonBody(t, map[string][]string{"fingerprints": {k.fp}})},
		{"check", "/api/ssh/hosts/borgcube/check", "{}"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			mux, _, _, fake := newHTTPFixture(t)
			scriptSSH(fake, resolvedAs(scannedHost, "22"), func([]string) (Output, error) { return Output{}, nil })
			scriptKeyscan(fake, scannedHost, k)
			rec := serve(t, mux, http.MethodPost, c.path, c.body)
			if got := fieldNames(t, rec); got["host_pattern"] == "" {
				t.Errorf("%s = %d %s, want a host_pattern field error", c.name, rec.Code, rec.Body.String())
			}
			if calls := fake.callsOf(binSSH); len(calls) != 0 {
				t.Errorf("a refused request ran ssh: %q", calls)
			}
		})
	}
}
