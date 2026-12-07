package sshhosts

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const gatedHost = "10.0.0.5"

// newGatedFixture is the scan fixture with web1 saved as a managed host, so ~/.ssh/config starts with the Include.
func newGatedFixture(t *testing.T) (*http.ServeMux, string, *fakeRunner, hostKeyFixture) {
	t.Helper()
	mux, s, dir, fake := newHTTPFixture(t)
	plantKeyFiles(t, dir, "web1_ed25519")
	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	k := newHostKey(t, "ed25519")
	writeFile(t, knownHostsPath(dir), gatedHost+" "+k.line+"\n", 0o600)
	scriptSSH(fake, resolvedAs(gatedHost, "22", "user deploy"), func([]string) (Output, error) { return Output{}, nil })
	scriptKeyscan(fake, gatedHost, k)
	return mux, dir, fake, k
}

// gatedOps are Scan, Trust and Check of web1, each confirming what a scan of gatedHost read.
func gatedOps(t *testing.T, k hostKeyFixture) []struct{ name, path, body string } {
	t.Helper()
	return []struct{ name, path, body string }{
		{"scan", "/api/ssh/hosts/web1/scan", ""},
		{"trust", "/api/ssh/hosts/web1/trust", jsonBody(t, map[string]any{"host_pattern": gatedHost, "fingerprints": []string{k.fp}})},
		{"check", "/api/ssh/hosts/web1/check", jsonBody(t, map[string]string{"host_pattern": gatedHost})},
	}
}

// assertNoNetwork fails when the fake saw a keyscan or an ssh run other than ssh -G.
func assertNoNetwork(t *testing.T, fake *fakeRunner) {
	t.Helper()
	if calls := fake.callsOf(binKeyscan); len(calls) != 0 {
		t.Errorf("keyscans = %q, want none", calls)
	}
	if calls := loginCalls(fake); len(calls) != 0 {
		t.Errorf("ssh connections = %q, want none", calls)
	}
}

// TestGateRefusesSymlinkedConfig replaces ~/.ssh/config with a symlink to the same bytes: marotte cannot read it as
// a regular file, so Scan, Trust and Check of a managed host answer config_unreadable before ssh resolves anything.
func TestGateRefusesSymlinkedConfig(t *testing.T) {
	t.Parallel()
	mux, dir, fake, k := newGatedFixture(t)
	cfg, target := filepath.Join(dir, "config"), filepath.Join(dir, "config.target")
	if err := os.Rename(cfg, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, cfg); err != nil {
		t.Fatal(err)
	}
	for _, op := range gatedOps(t, k) {
		rec := serve(t, mux, http.MethodPost, op.path, op.body)
		if got := decodeAs[Refusal](t, rec); rec.Code != http.StatusConflict || got.Code != ReasonConfigUnreadable {
			t.Errorf("%s = %d %s, want 409 config_unreadable", op.name, rec.Code, rec.Body.String())
		}
	}
	assertNoNetwork(t, fake)
	if calls := fake.callsOf(binSSH); len(calls) != 0 {
		t.Errorf("ssh runs = %q, want none through a config marotte refused", calls)
	}
}

// TestGateRefusesMissingInclude removes the Include line from ~/.ssh/config: ssh no longer reads the managed host,
// so each operation answers config_mismatch naming the include before any connection.
func TestGateRefusesMissingInclude(t *testing.T) {
	t.Parallel()
	mux, dir, fake, k := newGatedFixture(t)
	writeFile(t, filepath.Join(dir, "config"), handConfig, 0o600)
	for _, op := range gatedOps(t, k) {
		rec := serve(t, mux, http.MethodPost, op.path, op.body)
		got := decodeAs[Refusal](t, rec)
		if rec.Code != http.StatusConflict || got.Code != ReasonConfigMismatch || len(got.Fields) != 1 || got.Fields[0].Field != "include" {
			t.Errorf("%s = %d %s, want 409 config_mismatch {include}", op.name, rec.Code, rec.Body.String())
		}
	}
	assertNoNetwork(t, fake)
}

// TestGateRefusesOverriddenMapping adds a config.d file ssh reads before marotte.conf that sets another user for
// web1: each operation answers config_mismatch naming the user and the file before any connection.
func TestGateRefusesOverriddenMapping(t *testing.T) {
	t.Parallel()
	mux, dir, fake, k := newGatedFixture(t)
	writeFile(t, filepath.Join(dir, "config.d", "00-a.conf"), "Host web1\n  User backup\n", 0o600)
	for _, op := range gatedOps(t, k) {
		rec := serve(t, mux, http.MethodPost, op.path, op.body)
		got := decodeAs[Refusal](t, rec)
		if rec.Code != http.StatusConflict || got.Code != ReasonConfigMismatch || len(got.Fields) == 0 ||
			got.Fields[0].Field != "user" || !strings.Contains(got.Fields[0].Error, "config.d/00-a.conf") {
			t.Errorf("%s = %d %s, want 409 config_mismatch {user from config.d/00-a.conf}", op.name, rec.Code, rec.Body.String())
		}
	}
	assertNoNetwork(t, fake)
}

// TestGateRefusesForeignKnownHosts makes ssh read another user list than ~/.ssh/known_hosts, for the destination or
// for its jump host: a pin Trust appends would never be read, so each operation answers config_mismatch naming
// userknownhostsfile before any connection.
func TestGateRefusesForeignKnownHosts(t *testing.T) {
	t.Parallel()
	for _, where := range []string{"destination", "jump host"} {
		t.Run(where, func(t *testing.T) {
			t.Parallel()
			mux, dir, fake, k := newGatedFixture(t)
			personal, foreign := "userknownhostsfile "+knownHostsPath(dir), "userknownhostsfile /var/empty/kh"
			fake.script[binSSH] = func(args []string) (Output, error) {
				if !slices.Contains(args, "-G") {
					return Output{}, nil
				}
				dest, hop := personal, foreign
				if where == "destination" {
					dest, hop = foreign, personal
				}
				if args[len(args)-1] == "gw" {
					return Output{Stdout: []byte(resolvedAs("192.168.1.1", "22", hop))}, nil
				}
				return Output{Stdout: []byte(resolvedAs(gatedHost, "22", "user deploy", "proxyjump gw", dest))}, nil
			}
			for _, op := range gatedOps(t, k) {
				rec := serve(t, mux, http.MethodPost, op.path, op.body)
				got := decodeAs[Refusal](t, rec)
				if rec.Code != http.StatusConflict || got.Code != ReasonConfigMismatch || len(got.Fields) != 1 ||
					got.Fields[0].Field != "userknownhostsfile" || !strings.Contains(got.Fields[0].Error, "/var/empty/kh") {
					t.Errorf("%s = %d %s, want 409 config_mismatch {userknownhostsfile}", op.name, rec.Code, rec.Body.String())
				}
			}
			assertNoNetwork(t, fake)
		})
	}
}
