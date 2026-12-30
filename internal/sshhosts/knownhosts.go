package sshhosts

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/marotte/internal/httpreply"
	"golang.org/x/sys/unix"
)

// Refusals a host-key operation answers with, besides errUnknownAlias and *invalidError.
var (
	// errResolveFailed is ssh -G failing for an alias or resolving it to a host name marotte cannot pass on.
	errResolveFailed = errors.New("ssh could not resolve this alias")
	// errKeyMoved is a trust whose confirmed fingerprints are not the keys the host presents now.
	errKeyMoved = errors.New("the host presents other keys than the ones confirmed")
	// errStateMoved is a trust of a host whose keys are no longer new; stateMovedError carries the fresh scan.
	errStateMoved = errors.New("the host's keys are no longer new")
	// errTargetMoved is a Trust or Check whose alias resolves to another host than the scan read;
	// targetMovedError names it.
	errTargetMoved = errors.New("this alias now names another host than the one tested")
	// errNotPinned is a Check of a host ~/.ssh/known_hosts holds no non-revoked pin for.
	errNotPinned = errors.New("no confirmed host key for this host in ~/.ssh/known_hosts")
)

// forcedClient opens every config a marotte login reads. ssh keeps a setting's first value and a ProxyJump child
// receives only -F, so these bind every hop: strict checking on the real pins, a new connection, no agent and no
// known_hosts writes, and no trust from a KnownHostsCommand or an SSHFP record. A command-line -o reaches only the
// destination.
const forcedClient = "StrictHostKeyChecking yes\nUpdateHostKeys no\nCheckHostIP no\nKnownHostsCommand none\n" +
	"VerifyHostKeyDNS no\nControlMaster no\nControlPath none\nControlPersist no\nIdentityAgent none\n" +
	"AddKeysToAgent no\nForwardAgent no\nBatchMode yes\nConnectTimeout 5\n"

// stateMovedError is a trust refused because a fresh scan is not ScanNew; Scan is that scan.
type stateMovedError struct {
	Scan Scan
}

func (e *stateMovedError) Error() string { return errStateMoved.Error() + ": " + string(e.Scan.State) }

func (*stateMovedError) Unwrap() error { return errStateMoved }

// targetMovedError is a Trust or Check refused because the alias resolves to HostPattern, not the tested host.
type targetMovedError struct {
	HostPattern string
}

func (e *targetMovedError) Error() string { return errTargetMoved.Error() + ": " + e.HostPattern }

func (*targetMovedError) Unwrap() error { return errTargetMoved }

// resolveTested resolves alias and refuses with a *targetMovedError when it no longer names pattern, the host the
// confirming scan read, so nothing contacts a host the person did not test.
func (s *Service) resolveTested(ctx context.Context, alias, pattern string) (resolved, error) {
	r, err := s.resolveGated(ctx, alias)
	if err != nil {
		return resolved{}, err
	}
	if r.pattern != pattern {
		return resolved{}, &targetMovedError{HostPattern: r.pattern}
	}
	return r, nil
}

// patternFields refuses an empty host_pattern: Trust and Check name the host they confirm.
func patternFields(pattern string) []httpreply.FieldError {
	if pattern == "" {
		return []httpreply.FieldError{{Field: "host_pattern", Error: "name the host the test read"}}
	}
	return nil
}

const (
	knownHostsName = "known_hosts"
	resolveTimeout = 5 * time.Second
	keyscanTimeout = 10 * time.Second
	// loginTimeout covers ConnectTimeout=5 once per hop of a ProxyJump chain.
	loginTimeout   = 20 * time.Second
	maxFingerprint = 8
	maxCaptureSize = 64 << 10
	maxDetailBytes = 300
	detailTimedOut = "timed out"
)

// resolved is the part of ssh -G's answer for an alias that host-key checks use.
type resolved struct {
	alias    string
	hostname string
	jump     string
	pattern  string
	revoked  string
	// revocations is the RevokedHostKeys file as read, nil when ssh reads none.
	revocations *revocations
	// userKH and globalKH are the known-hosts databases ssh reads for the host.
	userKH   []string
	globalKH []string
	port     int
	proxied  bool
}

// presentedKey is one host key as read from the wire, with its decoded blob.
type presentedKey struct {
	typ  string
	blob []byte
}

// managedKeyUsable refuses a Check of a managed alias whose key pair is not usable, before any connection.
func (s *Service) managedKeyUsable(ctx context.Context, alias string) error {
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	st := s.load(ctx, root)
	if i, ok := findAlias(st.managed, alias); ok {
		return s.keyUsable(ctx, st.managed[i].Key)
	}
	return nil
}

// configPath is passed as -F so ssh reads only this Dir's config; that also skips /etc/ssh/ssh_config,
// which an agent's plain ssh <alias> reads too.
func (s *Service) configPath() string { return s.dir + "/" + configName }

// loginConfig is a memfd holding forcedClient then an Include of configPath; the caller closes it.
func (s *Service) loginConfig() (int, error) {
	return memfdCopy("marotte-login.conf", []byte(forcedClient+"Include "+encodeIdentity(s.configPath())+"\n"))
}

// runFailure maps a Runner error: a timeout of the run's own deadline is (true, nil), and a caller's cancel or a
// missing binary is returned as the failure.
func runFailure(parent context.Context, err error) (timedOut bool, failure error) {
	if parent.Err() != nil {
		return false, parent.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true, nil
	}
	return false, err
}

func (s *Service) resolve(ctx context.Context, alias string) (resolved, error) {
	rctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	out, err := s.runner.Run(rctx, &Cmd{Bin: binSSH, Args: []string{"-F", s.configPath(), "-G", "--", alias}})
	if err != nil {
		if timedOut, ferr := runFailure(ctx, err); !timedOut {
			return resolved{}, ferr
		}
		out = Output{Exit: -1}
	}
	if out.Exit != 0 {
		s.logger.Info("ssh: alias did not resolve", "alias", alias, "exit", out.Exit, "stderr", lastLine(out.Stderr))
		return resolved{}, fmt.Errorf("%w: ssh -G exited %d", errResolveFailed, out.Exit)
	}
	if out.Truncated {
		s.logger.Info("ssh: alias did not resolve", "alias", alias, "error", "ssh -G output reached its cap")
		return resolved{}, fmt.Errorf("%w: ssh -G output reached its cap", errResolveFailed)
	}
	r, err := parseResolved(out.Stdout)
	if err != nil {
		s.logger.Info("ssh: alias did not resolve", "alias", alias, "error", err)
		return resolved{}, fmt.Errorf("%w: %w", errResolveFailed, err)
	}
	r.alias = alias
	if directive := relativeSource(&r); directive != "" {
		return resolved{}, &unsupportedError{Alias: alias, Directive: directive, Reason: unsupportedRelativePath}
	}
	if r.revocations, err = readRevocations(ctx, &r); err != nil {
		return resolved{}, err
	}
	return r, nil
}

// relativeSource names the first trust-source directive of r with a relative member. ssh -G prints
// globalknownhostsfile unexpanded and ssh opens it literally, so a "~/" member there is relative too.
func relativeSource(r *resolved) string {
	lists := []struct {
		directive string
		members   []string
	}{
		{kwUserKH, r.userKH},
		{"globalknownhostsfile", r.globalKH},
	}
	if r.revoked != "" && r.revoked != sshNone {
		lists = append(lists, struct {
			directive string
			members   []string
		}{"revokedhostkeys", []string{r.revoked}})
	}
	for _, l := range lists {
		for _, m := range l.members {
			if m != sshNone && !filepath.IsAbs(m) {
				return l.directive
			}
		}
	}
	return ""
}

// parseResolved reads ssh -G's "keyword value" lines. The pattern is the name ssh records the host under in
// known_hosts: HostKeyAlias as is, else the host name, bracketed with its port when that is not 22.
func parseResolved(stdout []byte) (resolved, error) {
	values := map[string]string{}
	for line := range strings.SplitSeq(string(stdout), "\n") {
		kw, v, _ := strings.Cut(strings.TrimRight(line, "\r"), " ")
		if _, dup := values[kw]; !dup {
			values[kw] = v
		}
	}
	hostname, err := parseHostName(values[kwHostName])
	if err != nil {
		return resolved{}, fmt.Errorf("hostname: %w", err)
	}
	port, err := strconv.Atoi(values["port"])
	if err != nil || validPort(port) != nil {
		return resolved{}, errors.New("port: not a port from 1 to 65535")
	}
	r := resolved{
		hostname: hostname, port: port, jump: values["proxyjump"], pattern: hostname,
		userKH: strings.Fields(values[kwUserKH]), globalKH: strings.Fields(values["globalknownhostsfile"]),
		revoked: values["revokedhostkeys"],
	}
	if pc := values["proxycommand"]; r.jump != "" || (pc != "" && pc != sshNone) {
		r.proxied = true
	}
	switch alias := values["hostkeyalias"]; {
	case alias != "":
		if !plainTokenRE.MatchString(alias) {
			return resolved{}, errors.New("hostkeyalias: not one plain name")
		}
		r.pattern = alias
	case port != 22:
		r.pattern = "[" + hostname + "]:" + strconv.Itoa(port)
	}
	return r, nil
}

// parseHostKeyLines reads the key of each "host type base64" line, skipping comments, markers and duplicates.
func parseHostKeyLines(data []byte) []presentedKey {
	var keys []presentedKey
	for line := range strings.SplitSeq(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || strings.HasPrefix(f[0], "#") || strings.HasPrefix(f[0], "@") {
			continue
		}
		typ, blob, ok := parsePublicKey(f[1] + " " + f[2])
		if !ok || slices.ContainsFunc(keys, func(k presentedKey) bool { return bytes.Equal(k.blob, blob) }) {
			continue
		}
		keys = append(keys, presentedKey{typ: typ, blob: blob})
	}
	return keys
}

// presented reads the keys the host behind r offers. A host behind a proxy cannot be reached by ssh-keyscan, so
// its key is captured by a login that authenticates with nothing and records the key in a throwaway file.
func (s *Service) presented(ctx context.Context, alias string, r *resolved) ([]presentedKey, string, error) {
	if r.proxied {
		return s.capture(ctx, alias, r)
	}
	kctx, cancel := context.WithTimeout(ctx, keyscanTimeout)
	defer cancel()
	args := []string{"-T", "5", "-p", strconv.Itoa(r.port), "-t", "ed25519,ecdsa,rsa", "--", r.hostname}
	out, err := s.runner.Run(kctx, &Cmd{Bin: binKeyscan, Args: args})
	if err != nil {
		if timedOut, ferr := runFailure(ctx, err); !timedOut {
			return nil, "", ferr
		}
		return nil, detailTimedOut, nil
	}
	if out.Truncated {
		return nil, "ssh's answer for " + alias + " was longer than marotte reads", nil
	}
	return parseHostKeyLines(out.Stdout), lastLine(out.Stderr), nil
}

func (s *Service) capture(ctx context.Context, alias string, r *resolved) ([]presentedKey, string, error) {
	tmp, err := os.MkdirTemp("", "marotte-ssh-scan-")
	if err != nil {
		return nil, "", err
	}
	defer func() {
		if rmErr := os.RemoveAll(tmp); rmErr != nil {
			s.logger.Warn("ssh: scan directory left behind", "path", tmp, "error", rmErr)
		}
	}()
	kh := filepath.Join(tmp, "kh")
	conf, err := s.loginConfig()
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = unix.Close(conf) }()
	cctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	out, err := s.runner.Run(cctx, &Cmd{Bin: binSSH, Args: []string{
		"-F", procFdPath(conf), "-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=" + kh, "-o", "GlobalKnownHostsFile=/dev/null", "-o", "HashKnownHosts=no",
		"-o", "PubkeyAuthentication=no", "-o", "PasswordAuthentication=no",
		"-o", "KbdInteractiveAuthentication=no", "-o", "GSSAPIAuthentication=no", "-o", "HostbasedAuthentication=no",
		"--", alias, "true",
	}})
	detail := lastLine(out.Stderr)
	if err != nil {
		if timedOut, ferr := runFailure(ctx, err); !timedOut {
			return nil, "", ferr
		}
		detail = detailTimedOut
	}
	data, rerr := filesafe.ReadBounded(ctx, kh, maxCaptureSize)
	if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		return nil, "", rerr
	}
	keys := parseHostKeyLines(data)
	if len(keys) == 0 && r.jump != "" {
		// The jump hop checks its key against the real known_hosts, so an unpinned jump host blocks the capture.
		detail = "no host key read through " + r.jump + "; test that host first, its key must be pinned: " + detail
	}
	return keys, detail, nil
}

// hostLines are ssh-keygen -F's answers for one token over every known-hosts database ssh reads for the host.
// Only lines from <Dir>/known_hosts are personal: Trust appends there, and a pin elsewhere was never confirmed here.
type hostLines struct {
	personal, other, revoked []presentedKey
}

// lookupSources reads the token's lines from <Dir>/known_hosts and every other member of r's known-hosts lists,
// each database read once and looked up from a memfd copy. An absent database is empty, as ssh treats it; one that
// exists but cannot be read whole is a *lookupIncompleteError, since ssh would skip it silently. A personal file the
// global list also reaches is refused: a pin Trust appended there would count as global, so it would never read
// pinned and every Trust would append again.
func (s *Service) lookupSources(ctx context.Context, r *resolved) (hostLines, error) {
	var hl hostLines
	personal := s.dir + "/" + knownHostsName
	shared := &unsupportedError{Alias: r.alias, Directive: "globalknownhostsfile", Reason: unsupportedPersonalShared}
	if slices.Contains(r.globalKH, personal) {
		return hl, shared
	}
	// Trust appends only to a plain file, so the personal file is read without following a link.
	pdata, pfi, err := absentIsEmpty(readTarget(ctx, personal, personal))
	if err != nil {
		return hl, err
	}
	others, err := otherDatabases(ctx, r, personal)
	if err != nil {
		return hl, err
	}
	for _, db := range others {
		if db.global && pfi != nil && os.SameFile(db.fi, pfi) {
			return hl, shared
		}
	}
	for _, db := range others {
		if pfi != nil && os.SameFile(db.fi, pfi) {
			continue
		}
		pins, revoked, lerr := s.lookup(ctx, db.path, r.pattern, db.data)
		if lerr != nil {
			return hl, lerr
		}
		hl.other = append(hl.other, pins...)
		hl.revoked = append(hl.revoked, revoked...)
	}
	if pfi == nil {
		return hl, nil
	}
	pins, revoked, err := s.lookup(ctx, personal, r.pattern, pdata)
	if err != nil {
		return hl, err
	}
	hl.personal = pins
	hl.revoked = append(hl.revoked, revoked...)
	return hl, nil
}

// database is one existing known-hosts file as read, and whether the global list names it.
type database struct {
	fi     fs.FileInfo
	path   string
	data   []byte
	global bool
}

// otherDatabases are the existing members of r's lists other than the path personal. A member that is the personal
// file under another name is returned too, so the caller can tell a second user path from a global one.
func otherDatabases(ctx context.Context, r *resolved, personal string) ([]database, error) {
	var dbs []database
	for i, path := range slices.Concat(r.userKH, r.globalKH) {
		if path == personal || path == sshNone {
			continue
		}
		d, fi, err := absentIsEmpty(readSource(ctx, path))
		if err != nil {
			return nil, err
		}
		if fi != nil {
			dbs = append(dbs, database{data: d, fi: fi, path: path, global: i >= len(r.userKH)})
		}
	}
	return dbs, nil
}

// absentIsEmpty is a source read with an absent file answering a nil FileInfo and no error, as ssh skips it.
func absentIsEmpty(data []byte, fi fs.FileInfo, err error) ([]byte, fs.FileInfo, error) {
	if li, ok := errors.AsType[*lookupIncompleteError](err); ok && li.Reason == sourceAbsent {
		return nil, nil, nil
	}
	return data, fi, err
}

// lookup is ssh-keygen -F's answer for pattern in a memfd copy of the database data read from source, hashed
// lines included. Any answer outside parseLookup's grammar is a *lookupIncompleteError naming source.
func (s *Service) lookup(ctx context.Context, source, pattern string, data []byte) (pinned, revoked []presentedKey, err error) {
	fd, err := memfdCopy("marotte-kh", data)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = unix.Close(fd) }()
	kctx, cancel := context.WithTimeout(ctx, keygenTimeout)
	defer cancel()
	out, err := s.runner.Run(kctx, &Cmd{Bin: binKeygen, Args: []string{"-F", pattern, "-f", procFdPath(fd)}, OutputCap: maxLookupBytes})
	if err != nil {
		return nil, nil, fmt.Errorf("ssh-keygen -F: %w", err)
	}
	if out.Truncated {
		return nil, nil, &lookupIncompleteError{Source: source, Reason: sourceLookupTooLarge}
	}
	pinned, revoked, ok := parseLookup(pattern, out)
	if !ok {
		s.logger.Info("ssh: unexpected ssh-keygen -F answer", "source", source, "exit", out.Exit, "stderr", lastLine(out.Stderr))
		return nil, nil, &lookupIncompleteError{Source: source, Reason: sourceUnreadable}
	}
	return pinned, revoked, nil
}

// parseLookup reads ssh-keygen -F's answer as alternating "# Host <pattern> found: line <n> <suffix>" headers and
// matched lines. The header, not the line's spelling, classifies a record: OpenSSH 10.0 accepts whitespace around
// a marker, so "  @revoked" is a revocation, while ssh-keygen prints a line as found. A REVOKED or CA record must
// carry its marker and a plain one none; a CA record is neither a pin nor a revocation. A line whose key does not
// parse is dropped, as ssh skips it. Exit 1 with no output is no match; anything else is not ok.
func parseLookup(pattern string, out Output) (pinned, revoked []presentedKey, ok bool) {
	lines, ok := lookupLines(out)
	if !ok {
		return nil, nil, false
	}
	prefix := "# Host " + pattern + " found: line "
	for i := 0; i < len(lines); i += 2 {
		rest, isHeader := strings.CutPrefix(lines[i], prefix)
		num, suffix, spaced := strings.Cut(rest, " ")
		if !isHeader || !spaced || !lineNumber(num) {
			return nil, nil, false
		}
		marker, key := lookupRecord(lines[i+1])
		switch {
		case suffix == "" && marker == "":
			pinned = append(pinned, key...)
		case suffix == "REVOKED" && marker == "@revoked":
			revoked = append(revoked, key...)
		case suffix == "CA" && marker == "@cert-authority":
		default:
			return nil, nil, false
		}
	}
	return pinned, revoked, true
}

// lookupLines are the header and record lines of a successful answer, an even count; exit 1 with no output is
// no match.
func lookupLines(out Output) ([]string, bool) {
	if len(out.Stderr) != 0 {
		return nil, false
	}
	if out.Exit == 1 {
		return nil, len(out.Stdout) == 0
	}
	body, found := bytes.CutSuffix(out.Stdout, []byte("\n"))
	if out.Exit != 0 || !found {
		return nil, false
	}
	lines := strings.Split(string(body), "\n")
	return lines, len(lines)%2 == 0
}

// lookupRecord is a matched line's marker, empty when it has none, and its key when the key parses.
func lookupRecord(line string) (marker string, key []presentedKey) {
	f := strings.Fields(line)
	if len(f) > 0 && strings.HasPrefix(f[0], "@") {
		marker, f = f[0], f[1:]
	}
	if len(f) >= 3 {
		if typ, blob, parsed := parsePublicKey(f[1] + " " + f[2]); parsed {
			key = []presentedKey{{typ: typ, blob: blob}}
		}
	}
	return marker, key
}

// lineNumber reports whether n is a decimal line number as ssh-keygen prints it: no sign, no leading zero.
func lineNumber(n string) bool {
	if n == "" || n[0] == '0' {
		return false
	}
	for _, c := range n {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// compare is the state of the presented keys by ssh's own rule over every database it reads: a revoked key, or a
// presented type that has lines but none matching it, is a changed host. With no such conflict, a key is pinned
// only when a personal line matches it; a match found only in another database still needs confirming here.
func compare(keys []presentedKey, hl hostLines) ScanState {
	all := slices.Concat(hl.personal, hl.other)
	matched, mismatched, personal := false, false, false
	for _, k := range keys {
		if slices.ContainsFunc(hl.revoked, func(r presentedKey) bool { return bytes.Equal(r.blob, k.blob) }) {
			return ScanRevoked
		}
		sameType, match := false, false
		for _, p := range all {
			if p.typ == k.typ {
				sameType = true
				match = match || bytes.Equal(p.blob, k.blob)
			}
		}
		matched = matched || match
		mismatched = mismatched || (sameType && !match)
		personal = personal || slices.ContainsFunc(hl.personal, func(p presentedKey) bool { return bytes.Equal(p.blob, k.blob) })
	}
	switch {
	case len(all) == 0:
		return ScanNew
	case !matched || mismatched:
		return ScanChanged
	case personal:
		return ScanPinned
	}
	return ScanNew
}

// scanResolved scans the host behind r, returning the keys it presented for Trust to append.
func (s *Service) scanResolved(ctx context.Context, alias string, r *resolved) (Scan, []presentedKey, error) {
	// A source marotte cannot read refuses before any connection.
	hl, err := s.lookupSources(ctx, r)
	if err != nil {
		return Scan{}, nil, err
	}
	keys, detail, err := s.presented(ctx, alias, r)
	if err != nil {
		return Scan{}, nil, err
	}
	scan := Scan{HostPattern: r.pattern, Keys: make([]HostKey, 0, len(keys))}
	for _, k := range keys {
		scan.Keys = append(scan.Keys, HostKey{Type: k.typ, Fingerprint: fingerprint(k.blob)})
	}
	if len(keys) == 0 {
		scan.State, scan.Detail = ScanUnreachable, textsafe.SanitizeSingleLineBounded(detail, maxDetailBytes)
		return scan, nil, nil
	}
	scan.State = compare(keys, hl)
	revoked, err := s.revokes(ctx, r.revocations, keys)
	if err != nil {
		return Scan{}, nil, err
	}
	if revoked {
		scan.State = ScanRevoked
	}
	return scan, keys, nil
}

// scan reads the host keys alias presents and compares them with known_hosts. A host that answers with no key is
// ScanUnreachable with a nil error. A pinned answer, on which the client connects, first syncs known_hosts. It
// answers a gate refusal (requireAlias, resolveGated), errResolveFailed, errSSHUnavailable or a sync error.
func (s *Service) scan(ctx context.Context, alias string) (Scan, error) {
	if err := s.requireAlias(ctx, alias); err != nil {
		return Scan{}, err
	}
	r, err := s.resolveGated(ctx, alias)
	if err != nil {
		return Scan{}, err
	}
	scan, _, err := s.scanResolved(ctx, alias, &r)
	if err != nil || scan.State != ScanPinned {
		return scan, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.syncKnownHosts(); err != nil {
		return Scan{}, err
	}
	return scan, nil
}

func fingerprintFields(fps []string) []httpreply.FieldError {
	if len(fps) == 0 || len(fps) > maxFingerprint {
		return []httpreply.FieldError{{Field: "fingerprints", Error: "confirm 1 to 8 fingerprints"}}
	}
	for _, fp := range fps {
		if err := validFingerprint(fp); err != nil {
			return []httpreply.FieldError{{Field: "fingerprints", Error: err.Error()}}
		}
	}
	return nil
}

// trust appends the keys alias presents to known_hosts once alias still resolves to pattern, the host the scan read,
// the host presents exactly fps, the keys the person confirmed, and a fresh scan finds them new. No existing line
// changes. It answers *invalidError, errUnknownAlias, errResolveFailed, errSSHUnavailable, a *targetMovedError,
// errKeyMoved, a *stateMovedError or a gate refusal (requireAlias, resolveGated).
func (s *Service) trust(ctx context.Context, alias, pattern string, fps []string) (Scan, error) {
	if fields := slices.Concat(patternFields(pattern), fingerprintFields(fps)); fields != nil {
		return Scan{}, &invalidError{Fields: fields}
	}
	if err := s.requireAlias(ctx, alias); err != nil {
		return Scan{}, err
	}
	r, err := s.resolveTested(ctx, alias, pattern)
	if err != nil {
		return Scan{}, err
	}
	scan, keys, err := s.scanResolved(ctx, alias, &r)
	if err != nil {
		return Scan{}, err
	}
	// The keys are compared first, so a state_moved answer always carries the keys the person confirmed.
	got := make([]string, 0, len(scan.Keys))
	for _, k := range scan.Keys {
		got = append(got, k.Fingerprint)
	}
	want := slices.Clone(fps)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, slices.Compact(want)) {
		return Scan{}, errKeyMoved
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if scan.State != ScanNew {
		return Scan{}, s.stateMoved(scan)
	}
	// The scan ran unlocked; another trust or ssh itself may have pinned the host since.
	hl, err := s.lookupSources(ctx, &r)
	if err != nil {
		return Scan{}, err
	}
	if state := compare(keys, hl); state != ScanNew {
		scan.State = state
		return Scan{}, s.stateMoved(scan)
	}
	if err := s.appendKnownHosts(r.pattern, keys); err != nil {
		return Scan{}, err
	}
	s.logger.Info("ssh: host key pinned", "alias", alias, "host", r.pattern)
	scan.State = ScanPinned
	return scan, nil
}

// stateMoved is the refusal for scan; a pinned one first syncs known_hosts, since the pin may be the visible but
// unsynced append of a Trust that stopped before its sync.
func (s *Service) stateMoved(scan Scan) error {
	if scan.State == ScanPinned {
		if err := s.syncKnownHosts(); err != nil {
			return err
		}
	}
	return &stateMovedError{Scan: scan}
}

// syncKnownHosts makes known_hosts and its name durable; the caller holds s.mu. It cannot confirm the append of a
// Trust whose own fsync failed: Linux reports a write-back error once and marks the pages clean.
func (s *Service) syncKnownHosts() error {
	dirfd := int(s.d.f.Fd())
	fd, err := s.fs.Openat(dirfd, knownHostsName, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err == nil {
		err = errors.Join(s.fs.Fsync(fd), s.fs.Close(fd))
	}
	if err == nil {
		err = s.fs.Fsync(dirfd)
	}
	if err != nil {
		s.logger.Error("ssh: known_hosts sync failed", "path", knownHostsName, "error", err)
		return fmt.Errorf("sync %s: %w", knownHostsName, err)
	}
	return nil
}

// appendKnownHosts adds one line per key at the end of known_hosts, creating it 0600, and syncs the file (and the
// directory when it created the name) before answering, so a pinned answer survives a power loss. It never follows
// a symlink and never truncates, so every existing line, hashed or not, stays byte for byte.
func (s *Service) appendKnownHosts(pattern string, keys []presentedKey) error {
	dirfd := int(s.d.f.Fd())
	created := false
	fd, err := s.fs.Openat(dirfd, knownHostsName, unix.O_RDWR|unix.O_APPEND|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOENT) {
		created = true
		fd, err = s.fs.Openat(dirfd, knownHostsName, unix.O_RDWR|unix.O_APPEND|unix.O_CREAT|unix.O_EXCL|unix.O_NONBLOCK, 0o600)
	}
	if err != nil {
		s.logger.Error("ssh: known_hosts open failed", "path", knownHostsName, "error", err)
		return fmt.Errorf("open %s: %w", knownHostsName, err)
	}
	err = s.writeKnownHosts(fd, pattern, keys)
	if err == nil {
		err = s.fs.Fsync(fd)
	}
	err = errors.Join(err, s.fs.Close(fd))
	if err == nil && created {
		err = s.fs.Fsync(dirfd)
	}
	if err != nil {
		s.logger.Error("ssh: known_hosts append failed", "path", knownHostsName, "error", err)
		return fmt.Errorf("append %s: %w", knownHostsName, err)
	}
	return nil
}

// writeKnownHosts writes the records on fd, after a newline when the file's last byte ends no line.
func (s *Service) writeKnownHosts(fd int, pattern string, keys []presentedKey) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return fmt.Errorf("%s is not a regular file", knownHostsName)
	}
	var b bytes.Buffer
	if st.Size > 0 {
		last := make([]byte, 1)
		if _, err := unix.Pread(fd, last, st.Size-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			b.WriteByte('\n')
		}
	}
	for _, k := range keys {
		fmt.Fprintf(&b, "%s %s %s\n", pattern, k.typ, base64.StdEncoding.EncodeToString(k.blob))
	}
	_, err := s.fs.Write(fd, b.Bytes())
	return err
}

// checkMarkers maps ssh's stderr to a CheckCode, first match wins: a changed or revoked key's warning also ends
// "Host key verification failed".
var checkMarkers = []struct {
	code    CheckCode
	markers []string
}{
	{CheckHostKeyChanged, []string{"REMOTE HOST IDENTIFICATION HAS CHANGED", "REVOKED HOST KEY"}},
	{CheckHostKeyUnknown, []string{"Host key verification failed", "host key is known"}},
	{CheckAuthRefused, []string{"Permission denied", "No more authentication methods"}},
	{CheckUnreachable, []string{
		"timed out", "Connection refused", "No route to host", "Could not resolve hostname", "Network is unreachable",
	}},
}

func classify(stderr string) CheckCode {
	for _, c := range checkMarkers {
		for _, m := range c.markers {
			if strings.Contains(stderr, m) {
				return c.code
			}
		}
	}
	return CheckFailed
}

// check runs "true" on alias in batch mode with ~/.ssh/known_hosts the only source of positive trust: the global
// list's place holds only the revocations every database ssh reads gives for the host. A refused or failed login
// is a CheckResult with a nil error. It answers *invalidError, errUnknownAlias, errConfigUnreadable,
// errSSHUnavailable, a *targetMovedError when alias no longer resolves to pattern, errNotPinned when the personal
// file holds no non-revoked pin, a *lookupIncompleteError or a gate refusal (requireAlias, resolveGated).
func (s *Service) check(ctx context.Context, alias, pattern string) (CheckResult, error) {
	if fields := patternFields(pattern); fields != nil {
		return CheckResult{}, &invalidError{Fields: fields}
	}
	if err := s.requireAlias(ctx, alias); err != nil {
		return CheckResult{}, err
	}
	if err := s.managedKeyUsable(ctx, alias); err != nil {
		return CheckResult{}, err
	}
	r, err := s.resolveTested(ctx, alias, pattern)
	if err != nil {
		return CheckResult{}, err
	}
	hl, err := s.lookupSources(ctx, &r)
	if err != nil {
		return CheckResult{}, err
	}
	if !personallyPinned(hl) {
		return CheckResult{}, errNotPinned
	}
	fd, err := memfdCopy("marotte-revoked", revokedLines(hl.revoked))
	if err != nil {
		return CheckResult{}, err
	}
	defer func() { _ = unix.Close(fd) }()
	conf, err := s.loginConfig()
	if err != nil {
		return CheckResult{}, err
	}
	defer func() { _ = unix.Close(conf) }()
	cctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	out, err := s.runner.Run(cctx, &Cmd{Bin: binSSH, Args: []string{
		"-F", procFdPath(conf), "-o", "UserKnownHostsFile=" + s.dir + "/" + knownHostsName,
		"-o", "GlobalKnownHostsFile=" + procFdPath(fd), "--", alias, "true",
	}})
	if err != nil {
		if timedOut, ferr := runFailure(ctx, err); !timedOut {
			return CheckResult{}, ferr
		}
		return CheckResult{Code: CheckUnreachable, Detail: detailTimedOut}, nil
	}
	if out.Exit == 0 {
		return CheckResult{Code: CheckOK}, nil
	}
	return CheckResult{Code: classify(string(out.Stderr)), Detail: lastLine(out.Stderr)}, nil
}

// personallyPinned reports whether a personal pin for the host is one no database revokes.
func personallyPinned(hl hostLines) bool {
	return slices.ContainsFunc(hl.personal, func(p presentedKey) bool {
		return !slices.ContainsFunc(hl.revoked, func(r presentedKey) bool { return bytes.Equal(r.blob, p.blob) })
	})
}

// revokedLines are keys as "@revoked * type base64" known_hosts lines, each matching every host.
func revokedLines(keys []presentedKey) []byte {
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "@revoked * %s %s\n", k.typ, base64.StdEncoding.EncodeToString(k.blob))
	}
	return []byte(b.String())
}
