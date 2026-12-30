package sshhosts

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/marotte/internal/httpreply"
	"golang.org/x/sys/unix"
)

// Refusals a key mutation answers with, besides *invalidError.
var (
	ErrKeyExists             = errors.New("an SSH key with this name already exists")
	errKeyStorageUnsupported = errors.New("~/.ssh's storage cannot publish a key in one step; generate or import keys in the shell instead")
	errKeyWriteFailed        = errors.New("the key could not be saved; nothing was published")
	errKeyWriteUncertain     = errors.New("marotte could not confirm the key was saved; reload Settings to see whether it is listed")
)

const (
	maxPublicKeyBytes      = 16 << 10
	maxPrivateKeyBytes     = 16 << 10
	keygenTimeout          = 10 * time.Second
	errPrivateKeyShape     = "not an unencrypted OpenSSH or PEM private key; remove its passphrase first"
	errPrivateKeyNotString = "must be a string"
	fieldPrivateKey        = "private_key"
)

// fingerprint is ssh-keygen -l's SHA256 form of a public key blob.
func fingerprint(blob []byte) string {
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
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

// GenerateKey creates an unencrypted ed25519 pair as marotte-keys/<name>/, the private half 0600 and the public
// 0644. It answers *invalidError, a *keyPublishError or errSSHUnavailable, and never overwrites a file.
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
	if err := s.keyNameFree(name); err != nil {
		return Key{}, err
	}
	return s.publish(ctx, name, generateStage(s.runner, name))
}

// publish runs the key transaction; prepare already derived the public half from the private one, so the
// published pair is usable.
func (s *Service) publish(ctx context.Context, name string, stage keyStage) (Key, error) {
	k, err := s.priv.publishKey(ctx, s.d, s.fs, s.runner, name, stage)
	if err != nil {
		return Key{}, err
	}
	k.Ref, k.Location, k.Status = managedKeyRef(k.Name), keyLocationManaged, KeyUsable
	return k, nil
}

// importKey stores private as the key pair name after ssh-keygen derives its public half. private is never
// logged or returned. It answers *invalidError, ErrKeyExists, a *keyPublishError or errSSHUnavailable.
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
	if err := s.keyNameFree(name); err != nil {
		return Key{}, err
	}
	return s.publish(ctx, name, importStage(s.fs, s.runner, name, private))
}

// keyNameFree refuses before any ssh-keygen run a name the storage cannot publish, or one already held by
// marotte-keys/<name> of any kind or by a flat <name>. The publish rename still refuses a name taken since.
func (s *Service) keyNameFree(name string) error {
	if s.keysUnsupported {
		return &keyPublishError{Code: ReasonKeyStorageUnsupported, Err: errKeyStorageUnsupported}
	}
	dirfd := int(s.d.f.Fd())
	var st unix.Stat_t
	for _, n := range []string{keysDirName + "/" + name, name} {
		switch err := unix.Fstatat(dirfd, n, &st, unix.AT_SYMLINK_NOFOLLOW); {
		case err == nil:
			return &keyPublishError{Code: ReasonKeyExists, Err: ErrKeyExists}
		case !errors.Is(err, unix.ENOENT):
			return fmt.Errorf("stat %s: %w", n, err)
		}
	}
	return nil
}

// lastLine is the last non-empty line of a process's stderr, made safe for one log or UI line.
func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return textsafe.SanitizeSingleLineBounded(lines[len(lines)-1], 300)
}
