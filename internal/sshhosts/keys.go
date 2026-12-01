package sshhosts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/httpreply"
)

// Refusals a key mutation answers with, besides *invalidError.
var (
	ErrKeyExists  = errors.New("an SSH key with this name already exists")
	errUnknownKey = errors.New("no SSH key has this name")
	errKeyInUse   = errors.New("SSH hosts use this key")
)

const (
	maxPublicKeyBytes  = 16 << 10
	maxPrivateKeyBytes = 16 << 10
	keygenTimeout      = 10 * time.Second
	errPrivateKeyShape = "not an unencrypted OpenSSH or PEM private key; remove its passphrase first"
	fieldPrivateKey    = "private_key"
)

// fingerprint is ssh-keygen -l's SHA256 form of a public key blob.
func fingerprint(blob []byte) string {
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// parsePublicKey reads a "type base64 [comment]" line. The blob must open with the same type string in the
// RFC 4253 §6.6 wire form, so a file holding anything else is never taken for a public key.
func parsePublicKey(line string) (typ string, blob []byte, ok bool) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", nil, false
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil || len(blob) < 4 {
		return "", nil, false
	}
	n, rest := binary.BigEndian.Uint32(blob), blob[4:]
	if len(rest) < int(n) || string(rest[:n]) != fields[0] {
		return "", nil, false
	}
	return fields[0], blob, true
}

// readKey describes the pair at name: a regular private file beside a regular, well-formed name.pub.
func readKey(ctx context.Context, root *os.Root, name string) (Key, bool) {
	if fi, err := root.Lstat(name); err != nil || !fi.Mode().IsRegular() {
		return Key{}, false
	}
	f, _, err := filesafe.OpenRegularInRootNoFollow(root, name+".pub")
	if err != nil {
		return Key{}, false
	}
	defer f.Close()
	data, err := filesafe.ReadBoundedFile(ctx, f, maxPublicKeyBytes)
	if err != nil {
		return Key{}, false
	}
	line, _, _ := bytes.Cut(data, []byte("\n"))
	typ, blob, ok := parsePublicKey(string(line))
	if !ok {
		return Key{}, false
	}
	return Key{
		Name: filepath.Base(name), Type: typ, Fingerprint: fingerprint(blob),
		PublicKey: textsafe.SanitizeSingleLine(strings.TrimSpace(string(line))), UsedBy: []string{},
	}, true
}

// usedBy lists the aliases whose IdentityFile is the key name, in either spelling marotte or a person writes.
func usedBy(hosts []Host, dir, name string) []string {
	out := []string{}
	for i := range hosts {
		if f := hosts[i].IdentityFile; f == dir+"/"+name || f == "~/.ssh/"+name {
			out = append(out, hosts[i].Alias)
		}
	}
	return out
}

// listKeys is every key pair in root, sorted by name.
func (s *Service) listKeys(ctx context.Context, root *os.Root, hosts []Host) ([]Key, error) {
	keys := []Key{}
	if root == nil {
		return keys, nil
	}
	d, err := root.Open(".")
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", s.dir, err)
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", s.dir, err)
	}
	slices.Sort(names)
	for _, n := range names {
		name, ok := strings.CutSuffix(n, ".pub")
		if !ok || validKeyName(name) != nil {
			continue
		}
		if k, ok := readKey(ctx, root, name); ok {
			k.UsedBy = usedBy(hosts, s.dir, name)
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func keyFields(name string, private []byte, importing bool) []httpreply.FieldError {
	var fields []httpreply.FieldError
	if err := validKeyName(name); err != nil {
		fields = append(fields, httpreply.FieldError{Field: "name", Error: err.Error()})
	}
	switch {
	case !importing:
	case len(private) == 0:
		fields = append(fields, httpreply.FieldError{Field: fieldPrivateKey, Error: "paste a private key"})
	case len(private) > maxPrivateKeyBytes:
		fields = append(fields, httpreply.FieldError{Field: fieldPrivateKey, Error: "use at most 16 KiB"})
	}
	return fields
}

// GenerateKey creates an unencrypted ed25519 pair named name, the private half 0600 and the public 0644. It
// answers *invalidError, ErrKeyExists or errSSHUnavailable, and never overwrites a file.
func (s *Service) GenerateKey(ctx context.Context, name string) (Key, error) {
	s.mu.Lock()
	k, err := s.generateLocked(ctx, name)
	s.mu.Unlock()
	if err == nil {
		s.logger.Info("ssh: key generated", "name", name)
		s.onChange(ctx)
	}
	return k, err
}

func (s *Service) generateLocked(ctx context.Context, name string) (Key, error) {
	if fields := keyFields(name, nil, false); len(fields) > 0 {
		return Key{}, &invalidError{Fields: fields}
	}
	root, tmp, err := s.prepareKey(name, ".gen-")
	if err != nil {
		return Key{}, err
	}
	defer root.Close()
	defer s.removeTemp(root, tmp)
	ctx, cancel := context.WithTimeout(ctx, keygenTimeout)
	defer cancel()
	out, err := s.runner.Run(ctx, binKeygen, []string{"-q", "-t", "ed25519", "-N", "", "-C", name, "-f", s.dir + "/" + tmp + "/k"})
	if err != nil {
		return Key{}, fmt.Errorf("ssh-keygen: %w", err)
	}
	if out.Exit != 0 {
		s.logger.Warn("ssh: ssh-keygen failed", "exit", out.Exit, "stderr", lastLine(out.Stderr))
		return Key{}, fmt.Errorf("ssh-keygen exited %d", out.Exit)
	}
	return s.installPair(ctx, root, tmp, name)
}

// importKey stores private as the key pair name after ssh-keygen derives its public half. private is never
// logged or returned. It answers *invalidError, ErrKeyExists or errSSHUnavailable.
func (s *Service) importKey(ctx context.Context, name string, private []byte) (Key, error) {
	s.mu.Lock()
	k, err := s.importLocked(ctx, name, private)
	s.mu.Unlock()
	if err == nil {
		s.logger.Info("ssh: key imported", "name", name)
		s.onChange(ctx)
	}
	return k, err
}

func (s *Service) importLocked(ctx context.Context, name string, private []byte) (Key, error) {
	if fields := keyFields(name, private, true); len(fields) > 0 {
		return Key{}, &invalidError{Fields: fields}
	}
	root, tmp, err := s.prepareKey(name, ".import-")
	if err != nil {
		return Key{}, err
	}
	defer root.Close()
	defer s.removeTemp(root, tmp)
	// ssh-keygen reads a key whose last line lacks its newline as malformed.
	buf := append(make([]byte, 0, len(private)+1), private...)
	if buf[len(buf)-1] != '\n' {
		buf = append(buf, '\n')
	}
	if werr := writeNew(root, tmp+"/k", buf, 0o600); werr != nil {
		return Key{}, werr
	}
	ctx, cancel := context.WithTimeout(ctx, keygenTimeout)
	defer cancel()
	out, err := s.runner.Run(ctx, binKeygen, []string{"-y", "-P", "", "-f", s.dir + "/" + tmp + "/k"})
	if err != nil {
		return Key{}, fmt.Errorf("ssh-keygen: %w", err)
	}
	line, _, _ := bytes.Cut(out.Stdout, []byte("\n"))
	if _, _, ok := parsePublicKey(string(line)); out.Exit != 0 || !ok {
		return Key{}, &invalidError{Fields: []httpreply.FieldError{{Field: fieldPrivateKey, Error: errPrivateKeyShape}}}
	}
	if err := writeNew(root, tmp+"/k.pub", append(bytes.TrimSpace(line), '\n'), 0o644); err != nil {
		return Key{}, err
	}
	return s.installPair(ctx, root, tmp, name)
}

// prepareKey opens the SSH directory and a fresh temp directory in it, refusing a name either half of which
// exists. The caller closes the root and removes the temp directory.
func (s *Service) prepareKey(name, prefix string) (root *os.Root, tmp string, err error) {
	root, err = s.openRoot(true)
	if err != nil {
		return nil, "", err
	}
	for _, n := range []string{name, name + ".pub"} {
		if _, lerr := root.Lstat(n); lerr == nil {
			root.Close()
			return nil, "", ErrKeyExists
		} else if !errors.Is(lerr, fs.ErrNotExist) {
			root.Close()
			return nil, "", lerr
		}
	}
	abs, err := os.MkdirTemp(s.dir, prefix)
	if err != nil {
		root.Close()
		return nil, "", err
	}
	return root, filepath.Base(abs), nil
}

// removeTemp removes a prepareKey directory, which can hold a private key.
func (s *Service) removeTemp(root *os.Root, tmp string) {
	if err := root.RemoveAll(tmp); err != nil {
		s.logger.Error("ssh: temp key directory left behind", "path", tmp, "error", err)
	}
}

func writeNew(root *os.Root, name string, data []byte, perm os.FileMode) error {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// installPair hard-links tmp/k and tmp/k.pub to name and name.pub. A link never replaces an existing file, so a
// name taken since prepareKey answers ErrKeyExists with nothing changed.
func (s *Service) installPair(ctx context.Context, root *os.Root, tmp, name string) (Key, error) {
	k, ok := readKey(ctx, root, tmp+"/k")
	if !ok {
		return Key{}, errors.New("ssh-keygen wrote no usable public key")
	}
	if err := root.Chmod(tmp+"/k", 0o600); err != nil {
		return Key{}, err
	}
	if err := root.Chmod(tmp+"/k.pub", 0o644); err != nil {
		return Key{}, err
	}
	if err := s.link(root, tmp+"/k", name); err != nil {
		return Key{}, err
	}
	if err := s.link(root, tmp+"/k.pub", name+".pub"); err != nil {
		if rmErr := root.Remove(name); rmErr != nil {
			s.logger.Error("ssh: key rollback failed", "path", name, "error", rmErr)
		}
		return Key{}, err
	}
	k.Name = name
	return k, nil
}

func (s *Service) link(root *os.Root, from, to string) error {
	err := root.Link(from, to)
	if errors.Is(err, fs.ErrExist) {
		return ErrKeyExists
	}
	if err != nil {
		s.logger.Error("ssh: key write failed", "path", to, "error", err)
		return fmt.Errorf("write %s: %w", to, err)
	}
	return nil
}

// deleteKey removes the pair name. It answers errUnknownKey, an *inUseError wrapping errKeyInUse, or
// errConfigUnreadable when a config file it must check for users cannot be read.
func (s *Service) deleteKey(ctx context.Context, name string) error {
	s.mu.Lock()
	err := s.deleteKeyLocked(ctx, name)
	s.mu.Unlock()
	if err == nil {
		s.logger.Info("ssh: key deleted", "name", name)
		s.onChange(ctx)
	}
	return err
}

func (s *Service) deleteKeyLocked(ctx context.Context, name string) error {
	if validKeyName(name) != nil {
		return errUnknownKey
	}
	root, err := s.openRoot(false)
	if err != nil {
		return err
	}
	if root == nil {
		return errUnknownKey
	}
	defer root.Close()
	if _, ok := readKey(ctx, root, name); !ok {
		return errUnknownKey
	}
	st := s.load(ctx, root)
	if err := st.unreadable(); err != nil {
		return err
	}
	if users := usedBy(slices.Concat(st.managed, st.hand), s.dir, name); len(users) > 0 {
		return &inUseError{Err: errKeyInUse, UsedBy: users}
	}
	// The private half goes first, so a failure part way leaves at most a public key behind.
	for _, n := range []string{name, name + ".pub"} {
		if err := root.Remove(n); err != nil {
			s.logger.Error("ssh: key delete failed", "path", n, "error", err)
			return fmt.Errorf("remove %s: %w", n, err)
		}
	}
	return nil
}

// lastLine is the last non-empty line of a process's stderr, made safe for one log or UI line.
func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return textsafe.SanitizeSingleLineBounded(lines[len(lines)-1], 300)
}
