package sshhosts

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/cplieger/go/core/filesafe"
	"golang.org/x/sys/unix"
)

// errLookupIncomplete is a trust source ssh reads that marotte cannot read whole; lookupIncompleteError names it.
var errLookupIncomplete = errors.New("marotte cannot read a host-key source ssh uses")

// The lookup_incomplete reasons.
const (
	sourceAbsent     = "absent"
	sourceUnreadable = "unreadable"
	sourceNotRegular = "not_regular"
	sourceTooLarge   = "too_large"
	sourceMalformed  = "malformed"
	// sourceLookupTooLarge is ssh-keygen -F's answer for one host past maxLookupBytes, from a source under its cap.
	sourceLookupTooLarge = "lookup_too_large"
)

// maxSourceBytes caps one known-hosts or revocation source.
const maxSourceBytes = 1 << 20

// maxLookupBytes caps ssh-keygen -F's answer: each matched line comes back with a header of about 40 bytes, so a
// source near maxSourceBytes can answer more than it holds.
const maxLookupBytes = 1 << 20

// krlMagic is the 8-byte header of a binary KRL (OpenSSH PROTOCOL.krl); ssh reads any other file as a text list.
var krlMagic = []byte("SSHKRL\n\x00")

// lookupIncompleteError is a source ssh would read whose content marotte cannot know, with Reason one of the
// source* values.
type lookupIncompleteError struct {
	Source string
	Reason string
}

func (e *lookupIncompleteError) Error() string {
	return fmt.Sprintf("%s: %s is %s", errLookupIncomplete, e.Source, strings.ReplaceAll(e.Reason, "_", " "))
}

func (*lookupIncompleteError) Unwrap() error { return errLookupIncomplete }

// revocations is the RevokedHostKeys file as read once: a KRL's bytes, or the keys of a text list.
type revocations struct {
	path string
	krl  []byte
	keys []presentedKey
}

// readSource reads path whole with the descriptor's FileInfo, mapping each way ssh's read can fail to a
// lookup_incomplete reason. ssh's fopen follows a link, so a symlinked source is resolved once.
func readSource(ctx context.Context, path string) ([]byte, fs.FileInfo, error) {
	open, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, nil, sourceError(path, err)
	}
	return readTarget(ctx, path, open)
}

// readTarget reads open, opened without following a link, and names path in its refusal.
func readTarget(ctx context.Context, path, open string) ([]byte, fs.FileInfo, error) {
	f, fi, err := filesafe.OpenRegularNoFollow(open)
	if err != nil {
		return nil, nil, sourceError(path, err)
	}
	defer f.Close()
	data, err := filesafe.ReadBoundedFile(ctx, f, maxSourceBytes)
	if err != nil {
		return nil, nil, sourceError(path, err)
	}
	return data, fi, nil
}

func sourceError(path string, err error) *lookupIncompleteError {
	reason := sourceUnreadable
	switch {
	case errors.Is(err, fs.ErrNotExist):
		reason = sourceAbsent
	case errors.Is(err, filesafe.ErrNotRegular), errors.Is(err, filesafe.ErrSymlinkTarget):
		reason = sourceNotRegular
	case errors.Is(err, filesafe.ErrFileTooLarge):
		reason = sourceTooLarge
	}
	return &lookupIncompleteError{Source: path, Reason: reason}
}

// readRevocations reads r's RevokedHostKeys, nil when ssh reads none. Native ssh fails host authentication on a
// configured file it cannot read or parse, so each of those is a refusal here too.
func readRevocations(ctx context.Context, r *resolved) (*revocations, error) {
	if r.revoked == "" || r.revoked == sshNone {
		return nil, nil
	}
	data, _, err := readSource(ctx, r.revoked)
	if err != nil {
		return nil, err
	}
	rev := &revocations{path: r.revoked}
	switch {
	case bytes.HasPrefix(data, krlMagic):
		rev.krl = data
		return rev, nil
	case bytes.HasPrefix(data, krlMagic[:6]):
		return nil, &lookupIncompleteError{Source: r.revoked, Reason: sourceMalformed}
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		typ, blob, ok := parsePublicKey(line)
		if !ok {
			return nil, &lookupIncompleteError{Source: r.revoked, Reason: sourceMalformed}
		}
		rev.keys = append(rev.keys, presentedKey{typ: typ, blob: blob})
	}
	return rev, nil
}

// revokes reports whether rev lists any of keys: a text list by type and blob, a KRL by ssh-keygen -Q on memfd
// copies, since only ssh-keygen reads every KRL section.
func (s *Service) revokes(ctx context.Context, rev *revocations, keys []presentedKey) (bool, error) {
	if rev == nil {
		return false, nil
	}
	for _, k := range keys {
		if rev.krl == nil {
			if containsKey(rev.keys, k) {
				return true, nil
			}
			continue
		}
		revoked, err := s.krlRevokes(ctx, rev, k)
		if err != nil || revoked {
			return revoked, err
		}
	}
	return false, nil
}

func containsKey(list []presentedKey, k presentedKey) bool {
	for _, l := range list {
		if l.typ == k.typ && bytes.Equal(l.blob, k.blob) {
			return true
		}
	}
	return false
}

// krlRevokes is ssh-keygen -Q's verdict on k: exit 0 with "ok" is clean, exit 1 with "REVOKED" revoked, and any
// other answer a KRL ssh-keygen cannot read.
func (s *Service) krlRevokes(ctx context.Context, rev *revocations, k presentedKey) (bool, error) {
	krl, err := memfdCopy("marotte-krl", rev.krl)
	if err != nil {
		return false, err
	}
	defer func() { _ = unix.Close(krl) }()
	pub, err := memfdCopy("marotte-key", []byte(k.typ+" "+base64.StdEncoding.EncodeToString(k.blob)+"\n"))
	if err != nil {
		return false, err
	}
	defer func() { _ = unix.Close(pub) }()
	kctx, cancel := context.WithTimeout(ctx, keygenTimeout)
	defer cancel()
	out, err := s.runner.Run(kctx, &Cmd{Bin: binKeygen, Args: []string{"-Q", "-f", procFdPath(krl), procFdPath(pub)}})
	if err != nil {
		return false, fmt.Errorf("ssh-keygen -Q: %w", err)
	}
	switch verdict := string(bytes.TrimSpace(out.Stdout)); {
	case out.Exit == 0 && strings.HasSuffix(verdict, ": ok"):
		return false, nil
	case out.Exit == 1 && strings.HasSuffix(verdict, ": REVOKED"):
		return true, nil
	}
	return false, &lookupIncompleteError{Source: rev.path, Reason: sourceMalformed}
}
