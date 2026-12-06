package sshhosts

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const lookupHost = "192.168.1.77"

// scanKnown scans borgcube with known as its personal known_hosts and presented as the host's keys.
func scanKnown(t *testing.T, known string, presented ...hostKeyFixture) (Scan, error) {
	t.Helper()
	s, dir, fake := newScanService(t)
	writeFile(t, knownHostsPath(dir), known, 0o600)
	scriptSSH(fake, resolvedAs(lookupHost, "22"), nil)
	scriptKeyscan(fake, lookupHost, presented...)
	scan, err := s.scan(t.Context(), "borgcube")
	return scan, err
}

// TestLookupClassifiesByHeaderBoundary checks that real ssh-keygen -F's header, not the line's spelling, decides
// whether a record is a revocation.
func TestLookupClassifiesByHeaderBoundary(t *testing.T) {
	t.Parallel()
	a, b := newHostKey(t, "ed25519"), newHostKey(t, "ed25519")
	pin := lookupHost + " " + a.line + "\n"
	cases := []struct {
		name, known string
		want        ScanState
	}{
		{"indented revocation", "  @revoked * " + a.line + "\n", ScanRevoked},
		{"indented revocation after a pin", pin + "  @revoked * " + a.line + "\n", ScanRevoked},
		{"padded revocation", pin + "@revoked   " + lookupHost + "  " + a.line + "\n", ScanRevoked},
		// ssh and ssh-keygen both skip a marker followed by a tab.
		{"tab after the marker", pin + "@revoked\t* " + a.line + "\n", ScanPinned},
		{"cert authority is no pin", "@cert-authority * " + a.line + "\n", ScanNew},
		{"cert authority beside a pin", pin + "@cert-authority * " + b.line + "\n", ScanPinned},
		{"torn pin before a pin", lookupHost + " ssh-ed25519 AAAAC3NzaC1lZDI1NTE5\n" + pin, ScanPinned},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scan, err := scanKnown(t, tc.known, a)
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			if scan.State != tc.want {
				t.Errorf("state = %q, want %q", scan.State, tc.want)
			}
		})
	}
}

// TestLookupBeyondOldCapBoundary checks that a revocation after 2000 pins, past 64 KiB of ssh-keygen -F output,
// is still read.
func TestLookupBeyondOldCapBoundary(t *testing.T) {
	t.Parallel()
	a := newHostKey(t, "ed25519")
	known := strings.Repeat(lookupHost+" "+a.line+"\n", 2000) + "@revoked * " + a.line + "\n"
	scan, err := scanKnown(t, known, a)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if scan.State != ScanRevoked {
		t.Errorf("state = %q, want %q", scan.State, ScanRevoked)
	}
}

// TestLookupOverflowAdviceBoundary checks that an ssh-keygen -F answer past its cap refuses, naming the source,
// although the source itself is under the source cap.
func TestLookupOverflowAdviceBoundary(t *testing.T) {
	t.Parallel()
	a := newHostKey(t, "ed25519")
	known := strings.Repeat("* "+a.line+"\n", 12000) + "  @revoked * " + a.line + "\n"
	if len(known) >= maxSourceBytes {
		t.Fatalf("fixture is %d bytes, want it under the source cap", len(known))
	}
	s, dir, fake := newScanService(t)
	writeFile(t, knownHostsPath(dir), known, 0o600)
	scriptSSH(fake, resolvedAs(lookupHost, "22"), nil)
	scriptKeyscan(fake, lookupHost, a)
	for op, run := range map[string]func() error{
		"scan":  func() error { _, err := s.scan(t.Context(), "borgcube"); return err },
		"trust": func() error { _, err := s.trust(t.Context(), "borgcube", checkHost, []string{a.fp}); return err },
	} {
		li, ok := errors.AsType[*lookupIncompleteError](run())
		if !ok || li.Source != knownHostsPath(dir) || li.Reason != sourceLookupTooLarge {
			t.Errorf("%s = %v, want lookup_incomplete {%s, %s}", op, li, knownHostsPath(dir), sourceLookupTooLarge)
		}
	}
	if got := readFile(t, knownHostsPath(dir)); got != known {
		t.Error("known_hosts changed")
	}
}

// TestLookupFraming checks every ssh-keygen -F answer outside its header-and-line grammar refuses, and the three
// header forms OpenSSH 10.0 prints classify.
func TestLookupFraming(t *testing.T) {
	t.Parallel()
	a := newHostKey(t, "ed25519")
	hdr := "# Host " + lookupHost + " found: line 1 "
	pinLine := lookupHost + " " + a.line + "\n"
	ok := func(stdout string) Output { return Output{Stdout: []byte(stdout)} }
	accepted := []struct {
		name string
		out  Output
		want ScanState
	}{
		{"plain", ok(hdr + "\n" + pinLine), ScanPinned},
		{"revoked", ok(hdr + "REVOKED\n@revoked * " + a.line + "\n"), ScanRevoked},
		{"cert authority", ok(hdr + "CA\n@cert-authority * " + a.line + "\n"), ScanNew},
		{"no match", Output{Exit: 1}, ScanNew},
	}
	refused := []struct {
		name   string
		out    Output
		reason string
	}{
		{"header without the trailing space", ok("# Host " + lookupHost + " found: line 1\n" + pinLine), sourceUnreadable},
		{"leading zero", ok("# Host " + lookupHost + " found: line 01 \n" + pinLine), sourceUnreadable},
		{"unknown suffix", ok(hdr + "MAYBE\n" + pinLine), sourceUnreadable},
		{"another token", ok("# Host other.host found: line 1 \n" + pinLine), sourceUnreadable},
		{"CA header over a plain line", ok(hdr + "CA\n" + pinLine), sourceUnreadable},
		{"plain header over a revocation", ok(hdr + "\n@revoked * " + a.line + "\n"), sourceUnreadable},
		{"REVOKED header over a plain line", ok(hdr + "REVOKED\n" + pinLine), sourceUnreadable},
		{"line without a header", ok(pinLine), sourceUnreadable},
		{"dangling header", ok(hdr + "\n" + pinLine + hdr + "\n"), sourceUnreadable},
		{"no final newline", ok(hdr + "\n" + strings.TrimSuffix(pinLine, "\n")), sourceUnreadable},
		{"exit 0 with nothing", Output{}, sourceUnreadable},
		{"exit 0 with stderr", Output{Stdout: []byte(hdr + "\n" + pinLine), Stderr: []byte("warning\n")}, sourceUnreadable},
		{"exit 1 with a pair", Output{Exit: 1, Stdout: []byte(hdr + "\n" + pinLine)}, sourceUnreadable},
		{"exit 255 with partial stdout", Output{Exit: 255, Stdout: []byte(hdr + "\n")}, sourceUnreadable},
		{"truncated", Output{Stdout: []byte(hdr + "\n" + pinLine), Truncated: true}, sourceLookupTooLarge},
	}
	run := func(t *testing.T, out Output) (scan Scan, dir string, fake *fakeRunner, err error) {
		t.Helper()
		var s *Service
		s, dir, fake = newScanService(t)
		writeFile(t, knownHostsPath(dir), "unused.host "+a.line+"\n", 0o600)
		scriptSSH(fake, resolvedAs(lookupHost, "22"), nil)
		scriptKeyscan(fake, lookupHost, a)
		fake.script[binKeygen] = func(args []string) (Output, error) {
			if args[0] != "-F" {
				t.Errorf("unexpected ssh-keygen call %q", args)
				return Output{Exit: 255}, nil
			}
			return out, nil
		}
		scan, err = s.scan(t.Context(), "borgcube")
		return scan, dir, fake, err
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scan, _, _, err := run(t, tc.out)
			if err != nil || scan.State != tc.want {
				t.Errorf("scan = %q, %v, want %q", scan.State, err, tc.want)
			}
		})
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, dir, fake, err := run(t, tc.out)
			li, ok := errors.AsType[*lookupIncompleteError](err)
			if !ok || li.Source != knownHostsPath(dir) || li.Reason != tc.reason {
				t.Errorf("scan = %v, want lookup_incomplete {%s, %s}", err, knownHostsPath(dir), tc.reason)
			}
			if n := len(fake.callsOf(binKeyscan)); n != 0 {
				t.Errorf("%d keyscan calls, want none", n)
			}
		})
	}
}

// TestTruncatedAnswerRefused checks that a capped ssh -G or ssh-keyscan answer is not read as complete.
func TestTruncatedAnswerRefused(t *testing.T) {
	t.Parallel()
	a := newHostKey(t, "ed25519")
	t.Run("resolve", func(t *testing.T) {
		t.Parallel()
		s, _, fake := newScanService(t)
		fake.script[binSSH] = func([]string) (Output, error) {
			return Output{Stdout: []byte(resolvedAs(lookupHost, "22")), Truncated: true}, nil
		}
		if _, err := s.scan(t.Context(), "borgcube"); !errors.Is(err, errResolveFailed) {
			t.Errorf("scan = %v, want resolve_failed", err)
		}
		if n := len(fake.callsOf(binKeyscan)); n != 0 {
			t.Errorf("%d keyscan calls, want none", n)
		}
	})
	t.Run("keyscan", func(t *testing.T) {
		t.Parallel()
		s, _, fake := newScanService(t)
		scriptSSH(fake, resolvedAs(lookupHost, "22"), nil)
		fake.script[binKeyscan] = func([]string) (Output, error) {
			return Output{Stdout: []byte(lookupHost + " " + a.line + "\n"), Truncated: true}, nil
		}
		scan, err := s.scan(t.Context(), "borgcube")
		if err != nil || scan.State != ScanUnreachable || len(scan.Keys) != 0 {
			t.Errorf("scan = %+v, %v, want unreachable with no keys", scan, err)
		}
		if want := "ssh's answer for borgcube was longer than marotte reads"; scan.Detail != want {
			t.Errorf("detail = %q, want %q", scan.Detail, want)
		}
		if !slices.ContainsFunc(fake.callsOf(binKeyscan), func(args []string) bool { return len(args) > 0 }) {
			t.Error("no keyscan call")
		}
	})
}
