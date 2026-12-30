package sshhosts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/go/core/textsafe"
	"golang.org/x/sys/unix"
)

// errKeyUnusable is a Save or Check of a host whose key pair cannot be used as displayed.
var errKeyUnusable = errors.New("the host's SSH key cannot be used")

// keyUnusableError names the ref and its status behind errKeyUnusable.
type keyUnusableError struct {
	Ref    string
	Status KeyStatus
}

func (e *keyUnusableError) Error() string {
	return fmt.Sprintf("%v: %s is %s", errKeyUnusable, e.Ref, e.Status)
}

func (*keyUnusableError) Unwrap() error { return errKeyUnusable }

// Where a listed key lives.
const (
	keyLocationManaged = "managed"
	keyLocationLegacy  = "legacy"
)

// managedKeyRef is the ref of the managed pair name: its private half relative to the SSH directory.
func managedKeyRef(name string) string { return keysDirName + "/" + name + "/" + txKeyPrivate }

// splitKeyRef answers the directory relative to Dir ("" for Dir itself) and the two file names of ref, or false
// for a ref that is neither a managed nor a legacy key's.
func splitKeyRef(ref string) (dir, priv, pub string, ok bool) {
	if rest, managed := strings.CutPrefix(ref, keysDirName+"/"); managed {
		name, half, _ := strings.Cut(rest, "/")
		if half != txKeyPrivate || validKeyName(name) != nil {
			return "", "", "", false
		}
		return keysDirName + "/" + name, txKeyPrivate, txKeyPublic, true
	}
	if validKeyName(ref) != nil {
		return "", "", "", false
	}
	return "", ref, ref + ".pub", true
}

// validKeyRef refuses a ref marotte would never emit as an IdentityFile.
func validKeyRef(ref string) error {
	if _, _, _, ok := splitKeyRef(ref); !ok {
		if strings.HasPrefix(ref, keysDirName+"/") {
			return errors.New("is not a key under marotte-keys")
		}
		return validKeyName(ref)
	}
	return nil
}

// pairFiles is one key pair's halves as found: the public half read and parsed, the private half's stat.
type pairFiles struct {
	line      string
	typ       string
	blob      []byte
	priv, pub unix.Stat_t
	// pubValid is a regular .pub within 16 KiB whose first line passes the structure check.
	pubValid bool
	// privRegular is a regular private half.
	privRegular bool
}

// openPairDir opens rel below Dir for reading, never through a symlink; "" is Dir itself.
func (s *Service) openPairDir(rel string) (int, error) {
	if rel == "" {
		// A fresh open description: a dup would share Dir's directory offset with every other reader.
		return unix.Openat(int(s.d.f.Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	}
	fd := int(s.d.f.Fd())
	owned := false
	for part := range strings.SplitSeq(rel, "/") {
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if owned {
			_ = unix.Close(fd)
		}
		if err != nil {
			return -1, err
		}
		fd, owned = next, true
	}
	return fd, nil
}

// readPair stats both halves in dirfd and reads the public one.
func readPair(ctx context.Context, dirfd int, priv, pub string) pairFiles {
	var p pairFiles
	if unix.Fstatat(dirfd, priv, &p.priv, unix.AT_SYMLINK_NOFOLLOW) == nil {
		p.privRegular = p.priv.Mode&unix.S_IFMT == unix.S_IFREG
	}
	fd, err := unix.Openat(dirfd, pub, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return p
	}
	f := os.NewFile(uintptr(fd), pub)
	defer func() { _ = f.Close() }()
	if unix.Fstat(fd, &p.pub) != nil || p.pub.Mode&unix.S_IFMT != unix.S_IFREG || p.pub.Size > maxPublicKeyBytes {
		return p
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPublicKeyBytes+1))
	if err != nil || len(data) > maxPublicKeyBytes || ctx.Err() != nil {
		return p
	}
	line, _, _ := bytes.Cut(data, []byte("\n"))
	typ, blob, ok := parsePublicKey(string(line))
	if !ok {
		return p
	}
	p.line, p.typ, p.blob, p.pubValid = textsafe.SanitizeSingleLine(strings.TrimSpace(string(line))), typ, blob, true
	return p
}

// statusCacheKey identifies both halves' contents: a rewrite of either changes its inode, size or mtime.
type statusCacheKey struct {
	privDev, privIno, pubDev, pubIno uint64
	privSize, pubSize                int64
	privMtime, pubMtime              unix.Timespec
}

func cacheKeyOf(p *pairFiles) statusCacheKey {
	return statusCacheKey{
		privDev: p.priv.Dev, privIno: p.priv.Ino, pubDev: p.pub.Dev, pubIno: p.pub.Ino,
		privSize: p.priv.Size, pubSize: p.pub.Size, privMtime: p.priv.Mtim, pubMtime: p.pub.Mtim,
	}
}

// pairStatus is the status of a pair whose public half is valid: missing without a regular private half,
// otherwise what ssh-keygen derives from a copy of the private half, cached per the halves' identity.
func (s *Service) pairStatus(ctx context.Context, dirfd int, priv string, p *pairFiles) KeyStatus {
	if !p.privRegular {
		return KeyMissing
	}
	ck := cacheKeyOf(p)
	s.keyCacheMu.Lock()
	st, hit := s.keyCache[ck]
	s.keyCacheMu.Unlock()
	if hit {
		return st
	}
	st, cache := s.deriveStatus(ctx, dirfd, priv, p.blob)
	if cache {
		s.keyCacheMu.Lock()
		s.keyCache[ck] = st
		s.keyCacheMu.Unlock()
	}
	return st
}

// deriveStatus runs ssh-keygen -y on a memfd copy of the private half: a copy has no adjacent name, so
// ssh-keygen cannot read the .pub in its place. cache is false when the answer came from a failed run rather
// than from the key's bytes.
func (s *Service) deriveStatus(ctx context.Context, dirfd int, priv string, blob []byte) (KeyStatus, bool) {
	data, err := readPrivate(dirfd, priv)
	defer clear(data)
	if errors.Is(err, errPrivateTooLarge) {
		return KeyUnreadable, true
	}
	if err != nil {
		return KeyMissing, false
	}
	mfd, err := memfdCopy("marotte-id", data)
	if err != nil {
		s.logger.Error("ssh: key copy failed", "error", err)
		return KeyUnreadable, false
	}
	defer func() { _ = unix.Close(mfd) }()
	ctx, cancel := context.WithTimeout(ctx, keygenTimeout)
	defer cancel()
	out, err := s.runner.Run(ctx, &Cmd{Bin: binKeygen, Args: []string{"-y", "-P", "", "-f", procFdPath(mfd)}})
	if err != nil {
		return KeyUnreadable, false
	}
	line, _, _ := bytes.Cut(out.Stdout, []byte("\n"))
	_, derived, ok := parsePublicKey(string(line))
	switch {
	case out.Exit != 0 || !ok:
		return KeyUnreadable, true
	case !bytes.Equal(derived, blob):
		return KeyMismatched, true
	}
	return KeyUsable, true
}

var errPrivateTooLarge = errors.New("private key larger than 16 KiB")

// readPrivate reads a regular private half of at most maxPrivateKeyBytes through dirfd.
func readPrivate(dirfd int, name string) ([]byte, error) {
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if serr := unix.Fstat(fd, &st); serr != nil {
		return nil, serr
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPrivateKeyBytes+1))
	if err != nil {
		return data, err
	}
	if len(data) > maxPrivateKeyBytes {
		return data, errPrivateTooLarge
	}
	return data, nil
}

// memfdCopy is a 0600 memfd named name holding data. It has no name on any filesystem.
func memfdCopy(name string, data []byte) (int, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC)
	if err != nil {
		return -1, fmt.Errorf("memfd_create: %w", err)
	}
	if err := unix.Fchmod(fd, 0o600); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	if err := writeAll(fd, data); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// writeAll writes data to fd, looping on short writes and EINTR.
func writeAll(fd int, data []byte) error {
	for rest := data; len(rest) > 0; {
		n, err := unix.Write(fd, rest)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		rest = rest[n:]
	}
	return nil
}

// procFdPath names this process's descriptor fd to a child, which inherits no descriptor of marotte's.
func procFdPath(fd int) string {
	return "/proc/" + strconv.Itoa(os.Getpid()) + "/fd/" + strconv.Itoa(fd)
}

// keyStatus is the status of ref as a stored block names it, and whether the pair is listed.
func (s *Service) keyStatus(ctx context.Context, ref string) (KeyStatus, bool) {
	rel, priv, pub, ok := splitKeyRef(ref)
	if !ok {
		return KeyMissing, false
	}
	dirfd, err := s.openPairDir(rel)
	if err != nil {
		return KeyMissing, false
	}
	defer func() { _ = unix.Close(dirfd) }()
	p := readPair(ctx, dirfd, priv, pub)
	if !p.pubValid {
		return KeyMissing, false
	}
	return s.pairStatus(ctx, dirfd, priv, &p), p.privRegular
}

// defaultIdentities are the files ssh tries for a host with no IdentityFile (ssh_config(5)).
var defaultIdentities = []string{"id_rsa", "id_ecdsa", "id_ecdsa_sk", "id_ed25519", "id_ed25519_sk"}

// usedBy lists the aliases whose IdentityFile is ref in either spelling marotte or a person writes, or that use
// ssh's default identities and ref is one of them.
func usedBy(hosts []Host, dir, ref string) []string {
	out := []string{}
	for i := range hosts {
		f := hosts[i].IdentityFile
		if f == dir+"/"+ref || f == "~/.ssh/"+ref || (f == "" && slices.Contains(defaultIdentities, ref)) {
			out = append(out, hosts[i].Alias)
		}
	}
	return out
}

// listKeys is every managed pair under marotte-keys/ then every legacy flat pair in the SSH directory, each sorted
// by name. A pair is listed when its public half is valid and its private half is a regular file.
func (s *Service) listKeys(ctx context.Context, hosts []Host) ([]Key, error) {
	keys := []Key{}
	managed, err := s.dirNames(keysDirName)
	if err != nil {
		return nil, err
	}
	for _, name := range managed {
		if validKeyName(name) == nil {
			keys = s.appendKey(ctx, keys, hosts, keysDirName+"/"+name, managedKeyRef(name), name, keyLocationManaged, txKeyPrivate, txKeyPublic)
		}
	}
	flat, err := s.dirNames("")
	if err != nil {
		return nil, err
	}
	for _, n := range flat {
		if name, ok := strings.CutSuffix(n, ".pub"); ok && validKeyName(name) == nil {
			keys = s.appendKey(ctx, keys, hosts, "", name, name, keyLocationLegacy, name, n)
		}
	}
	return keys, nil
}

func (s *Service) appendKey(ctx context.Context, keys []Key, hosts []Host, rel, ref, name, location, priv, pub string) []Key {
	dirfd, err := s.openPairDir(rel)
	if err != nil {
		return keys
	}
	defer func() { _ = unix.Close(dirfd) }()
	p := readPair(ctx, dirfd, priv, pub)
	if !p.pubValid || !p.privRegular {
		return keys
	}
	return append(keys, Key{
		Name: name, Ref: ref, Location: location, Type: p.typ, Fingerprint: fingerprint(p.blob), PublicKey: p.line,
		UsedBy: usedBy(hosts, s.dir, ref), Status: s.pairStatus(ctx, dirfd, priv, &p),
	})
}

// dirNames is the sorted entries of rel below Dir; an absent marotte-keys/ has none.
func (s *Service) dirNames(rel string) ([]string, error) {
	fd, err := s.openPairDir(rel)
	if errors.Is(err, unix.ENOENT) && rel != "" {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", rel, err)
	}
	f := os.NewFile(uintptr(fd), rel)
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", rel, err)
	}
	slices.Sort(names)
	return names, nil
}
