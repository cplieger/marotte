package sshhosts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Names and limits of .marotte/displaced.
const (
	manifestName     = "manifest.json"
	manifestTempName = "manifest.json.new"
	// manifestMax bounds the manifest read; a row is under 300 bytes, so this holds thousands of slots.
	manifestMax = 1 << 20
	copyChunk   = 32 << 10

	originInclude  = "include"
	originRecovery = "recovery"

	detailManifestInvalid = "manifest_invalid"
)

// errManifestInvalid is a manifest marotte cannot trust: unreadable, not a regular file, or not rows it wrote.
// Every backup mutation stops while it holds.
var errManifestInvalid = errors.New("displaced manifest is invalid")

var digestRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// slotRow records the bytes a displaced slot held when marotte wrote the row; a slot is judged by them alone.
type slotRow struct {
	Created time.Time `json:"created"`
	Name    string    `json:"name"`
	TxID    string    `json:"txid"`
	SHA256  string    `json:"sha256"`
	Origin  string    `json:"origin"`
	Slot    int       `json:"slot"`
	Size    int64     `json:"size"`
}

type manifest struct {
	Rows []slotRow `json:"rows"`
}

func slotName(txid string, slot int) string { return "config." + txid + "." + strconv.Itoa(slot) }

func copyTempName(txid string, slot int) string { return "copy." + txid + "." + strconv.Itoa(slot) }

// parseNumbered splits <prefix>.<txid>.<slot> with a tx-name txid and a canonical decimal slot from 1.
func parseNumbered(name, prefix string) (txid string, slot int, ok bool) {
	rest, found := strings.CutPrefix(name, prefix+".")
	if !found {
		return "", 0, false
	}
	txid, num, found := strings.Cut(rest, ".")
	if !found || !txIDRE.MatchString(txid) {
		return "", 0, false
	}
	n, err := strconv.Atoi(num)
	if err != nil || n < 1 || strconv.Itoa(n) != num {
		return "", 0, false
	}
	return txid, n, true
}

// loadManifest reads displaced/manifest.json; an absent file is no rows, and anything else that is not a bounded
// regular file of valid rows is errManifestInvalid.
func (p *privDir) loadManifest() (manifest, error) {
	fd, err := p.open(p.displaced, manifestName, unix.O_RDONLY)
	if errors.Is(err, unix.ENOENT) {
		return manifest{}, nil
	}
	if err != nil {
		return manifest{}, fmt.Errorf("%w: open: %w", errManifestInvalid, err)
	}
	f := os.NewFile(uintptr(fd), manifestName)
	defer func() { _ = f.Close() }()
	if fi, serr := f.Stat(); serr != nil || !fi.Mode().IsRegular() {
		return manifest{}, fmt.Errorf("%w: not a regular file", errManifestInvalid)
	}
	data, err := io.ReadAll(io.LimitReader(f, manifestMax+1))
	if err != nil || len(data) > manifestMax {
		return manifest{}, fmt.Errorf("%w: unreadable or over %d bytes", errManifestInvalid, manifestMax)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var m manifest
	if err := dec.Decode(&m); err != nil {
		return manifest{}, fmt.Errorf("%w: %w", errManifestInvalid, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return manifest{}, fmt.Errorf("%w: data after the rows", errManifestInvalid)
	}
	if err := validateRows(m.Rows); err != nil {
		return manifest{}, err
	}
	return m, nil
}

func validateRows(rows []slotRow) error {
	seen := make(map[string]bool, len(rows))
	for i := range rows {
		r := &rows[i]
		switch {
		case !txIDRE.MatchString(r.TxID), r.Slot < 1, r.Name != slotName(r.TxID, r.Slot):
			return fmt.Errorf("%w: row %d names %q", errManifestInvalid, i, r.Name)
		case seen[r.Name]:
			return fmt.Errorf("%w: two rows name %s", errManifestInvalid, r.Name)
		case !digestRE.MatchString(r.SHA256), r.Size < 0, r.Origin != originInclude && r.Origin != originRecovery:
			return fmt.Errorf("%w: row %s", errManifestInvalid, r.Name)
		}
		seen[r.Name] = true
	}
	return nil
}

// streamFile reads fd from offset 0 to EOF, or to limit bytes when limit is not negative, in copyChunk reads,
// hashing each chunk and handing it to w when w is not nil. A negative limit is no cap: a displaced config is an
// editor's save of any size.
func streamFile(fd int, limit int64, w func([]byte) error) (digest string, n int64, err error) {
	h := sha256.New()
	buf := make([]byte, copyChunk)
	for limit < 0 || n < limit {
		r, rerr := preadChunk(fd, buf, n, limit)
		if rerr != nil {
			return "", n, rerr
		}
		if r == 0 {
			break
		}
		h.Write(buf[:r])
		if w != nil {
			if werr := w(buf[:r]); werr != nil {
				return "", n, werr
			}
		}
		n += int64(r)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// preadChunk reads one buffer at off, or what is left under limit when limit is not negative, retrying EINTR.
func preadChunk(fd int, buf []byte, off, limit int64) (int, error) {
	if limit >= 0 && limit-off < int64(len(buf)) {
		buf = buf[:limit-off]
	}
	for {
		r, err := unix.Pread(fd, buf, off)
		if !errors.Is(err, unix.EINTR) {
			return r, err
		}
	}
}

// dropOwnTemp unlinks displaced/name only while it still holds the inode this call created: a failed rename may
// still have happened, and then the name is no longer marotte's temp.
func (p *privDir) dropOwnTemp(fs fsx, name string, ino uint64) {
	var st unix.Stat_t
	dfd := int(p.displaced.Fd())
	if unix.Fstatat(dfd, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Ino == ino {
		_ = fs.Unlinkat(dfd, name, 0)
	}
}

// createTemp creates displaced/name O_EXCL 0600 and reports its inode for dropOwnTemp.
func (p *privDir) createTemp(fs fsx, name string) (fd int, ino uint64, err error) {
	fd, err = fs.Openat(int(p.displaced.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return -1, 0, fmt.Errorf("create %s: %w", name, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = fs.Close(fd)
		_ = fs.Unlinkat(int(p.displaced.Fd()), name, 0)
		return -1, 0, err
	}
	return fd, st.Ino, nil
}

// copySlot publishes a byte copy of src as slot of txid: a temp written and synced, renamed without replacing,
// then displaced/ synced. A returned row with a Name is a published slot, even beside an error from the final sync.
func (p *privDir) copySlot(fs fsx, src *os.File, txid string, slot int) (slotRow, error) {
	tmp, final := copyTempName(txid, slot), slotName(txid, slot)
	fd, ino, err := p.createTemp(fs, tmp)
	if err != nil {
		return slotRow{}, err
	}
	digest, n, err := streamFile(int(src.Fd()), -1, func(b []byte) error {
		_, werr := fs.Write(fd, b)
		return werr
	})
	if err == nil {
		err = fs.Fsync(fd)
	}
	if cerr := fs.Close(fd); err == nil {
		err = cerr
	}
	dfd := int(p.displaced.Fd())
	if err != nil {
		_ = fs.Unlinkat(dfd, tmp, 0)
		return slotRow{}, fmt.Errorf("copy into %s: %w", tmp, err)
	}
	if err := fs.Renameat2(dfd, tmp, dfd, final, unix.RENAME_NOREPLACE); err != nil {
		p.dropOwnTemp(fs, tmp, ino)
		return slotRow{}, fmt.Errorf("publish %s: %w", final, err)
	}
	row := newRow(txid, slot, digest, n, originInclude)
	if err := fs.Fsync(dfd); err != nil {
		return row, fmt.Errorf("sync %s: %w", privDisplaced, err)
	}
	return row, nil
}

func newRow(txid string, slot int, digest string, size int64, origin string) slotRow {
	return slotRow{
		Name: slotName(txid, slot), TxID: txid, Slot: slot, SHA256: digest, Size: size, Origin: origin,
		Created: time.Now().UTC().Truncate(time.Second),
	}
}

// moveSlot renames tx/<name> into the next free slot of txid. The file's own data is synced first, so a slot name
// never survives a power loss holding bytes that were only in the page cache; a failed sync leaves it in tx/. A
// returned row with a Name is a published slot, even beside an error from the directory syncs.
func (p *privDir) moveSlot(fs fsx, tx *os.File, name, txid string, rows []slotRow, origin string) (slotRow, error) {
	fd, err := p.open(tx, name, unix.O_RDONLY)
	if err != nil {
		return slotRow{}, fmt.Errorf("open %s: %w", name, err)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return slotRow{}, fmt.Errorf("%s is not a regular file", name)
	}
	if err = fs.Fsync(fd); err != nil {
		return slotRow{}, fmt.Errorf("sync %s: %w", name, err)
	}
	digest, n, err := streamFile(fd, -1, nil)
	if err != nil {
		return slotRow{}, fmt.Errorf("read %s: %w", name, err)
	}
	names, err := readNames(p.displaced)
	if err != nil {
		return slotRow{}, err
	}
	slot := nextSlot(names, rows, txid)
	dfd := int(p.displaced.Fd())
	if err := fs.Renameat2(int(tx.Fd()), name, dfd, slotName(txid, slot), unix.RENAME_NOREPLACE); err != nil {
		return slotRow{}, fmt.Errorf("move %s into %s: %w", name, privDisplaced, err)
	}
	row := newRow(txid, slot, digest, n, origin)
	if err := fs.Fsync(dfd); err != nil {
		return row, fmt.Errorf("sync %s: %w", privDisplaced, err)
	}
	if err := fs.Fsync(int(tx.Fd())); err != nil {
		return row, fmt.Errorf("sync tx: %w", err)
	}
	return row, nil
}

// nextSlot is one past the highest slot of txid that displaced/ holds or a row names, so no slot name is reused,
// not even one the person deleted whose row stays until the next start.
func nextSlot(names []string, rows []slotRow, txid string) int {
	last := 0
	for _, n := range names {
		if id, slot, ok := parseNumbered(n, "config"); ok && id == txid && slot > last {
			last = slot
		}
	}
	for i := range rows {
		if rows[i].TxID == txid && rows[i].Slot > last {
			last = rows[i].Slot
		}
	}
	return last + 1
}

// record writes rows whole to manifest.json through its temp, renamed over the old file, then syncs displaced/. A
// failure before the rename leaves the old manifest and removes the temp this call created, so a retry needs no
// restart; a temp it did not create refuses.
func (p *privDir) record(fs fsx, rows []slotRow) error {
	data, err := json.Marshal(manifest{Rows: rows})
	if err != nil {
		return err
	}
	fd, ino, err := p.createTemp(fs, manifestTempName)
	if err != nil {
		return err
	}
	_, err = fs.Write(fd, data)
	if err == nil {
		err = fs.Fsync(fd)
	}
	if cerr := fs.Close(fd); err == nil {
		err = cerr
	}
	dfd := int(p.displaced.Fd())
	if err != nil {
		_ = fs.Unlinkat(dfd, manifestTempName, 0)
		return fmt.Errorf("write %s: %w", manifestTempName, err)
	}
	if err := fs.Renameat2(dfd, manifestTempName, dfd, manifestName, 0); err != nil {
		p.dropOwnTemp(fs, manifestTempName, ino)
		return fmt.Errorf("publish %s: %w", manifestName, err)
	}
	if err := fs.Fsync(dfd); err != nil {
		return fmt.Errorf("sync %s: %w", privDisplaced, err)
	}
	return nil
}

// baseline hashes a rowless slot for its recovery row, reading only the size fstat observed; a slot that grows,
// shrinks or ends early while it is read gets no row this start.
func (p *privDir) baseline(name string) (slotRow, bool) {
	txid, slot, _ := parseNumbered(name, "config")
	fd, err := p.open(p.displaced, name, unix.O_RDONLY)
	if err != nil {
		return slotRow{}, false
	}
	defer func() { _ = unix.Close(fd) }()
	var before, after unix.Stat_t
	if unix.Fstat(fd, &before) != nil || before.Mode&unix.S_IFMT != unix.S_IFREG {
		return slotRow{}, false
	}
	digest, n, err := streamFile(fd, before.Size, nil)
	if err != nil || n != before.Size || unix.Fstat(fd, &after) != nil || after.Size != before.Size {
		return slotRow{}, false
	}
	return newRow(txid, slot, digest, n, originRecovery), true
}
