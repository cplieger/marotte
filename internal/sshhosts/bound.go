package sshhosts

import (
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// The Bound: an Include write is admitted only while the slots present plus its prospective copy stay under both.
const (
	boundCopies = 5
	boundBytes  = 1 << 20
	boundPage   = 256
)

// dirLister is the paged listing slotUsage reads; *os.File satisfies it.
type dirLister interface {
	ReadDir(n int) ([]os.DirEntry, error)
}

// slotUsage is the number and summed st_size of the regular slot files displaced/ holds.
type slotUsage struct {
	Count int
	Bytes int64
}

// admits reports whether an Include write whose copy is prospective bytes may start: reaching either limit refuses.
func (u slotUsage) admits(prospective int64) bool {
	return u.Count+1 < boundCopies && u.Bytes+prospective < boundBytes
}

// slotUsage counts every config.<txid>.<slot> entry that is a regular file, from a fresh listing read page by page
// to EOF; ls replaces that listing in tests. A slot gone before its open, or a name that is not a regular file,
// holds no bytes of config and is not counted; any other error refuses, since an undercount would let a write
// past the Bound.
func (p *privDir) slotUsage(ls dirLister) (slotUsage, error) {
	if ls == nil {
		// A dup would share displaced/'s directory offset; a fresh open lists from the start.
		fd, err := p.open(p.displaced, ".", unix.O_RDONLY|unix.O_DIRECTORY)
		if err != nil {
			return slotUsage{}, fmt.Errorf("list %s: %w", privDisplaced, err)
		}
		f := os.NewFile(uintptr(fd), privDisplaced)
		defer func() { _ = f.Close() }()
		ls = f
	}
	var u slotUsage
	for {
		entries, err := ls.ReadDir(boundPage)
		if aerr := p.addPage(&u, entries); aerr != nil {
			return slotUsage{}, aerr
		}
		if errors.Is(err, io.EOF) {
			return u, nil
		}
		if err != nil {
			return slotUsage{}, fmt.Errorf("list %s: %w", privDisplaced, err)
		}
		if len(entries) == 0 {
			return u, nil
		}
	}
}

// addPage counts the slots of one listing page into u.
func (p *privDir) addPage(u *slotUsage, entries []os.DirEntry) error {
	for _, e := range entries {
		if _, _, ok := parseNumbered(e.Name(), "config"); !ok {
			continue
		}
		size, counted, err := p.slotSize(e.Name())
		if err != nil {
			return err
		}
		if counted {
			u.Count++
			u.Bytes += size
		}
	}
	return nil
}

func (p *privDir) slotSize(name string) (size int64, counted bool, err error) {
	// O_NONBLOCK keeps a FIFO at the name from blocking the open.
	fd, err := p.open(p.displaced, name, unix.O_RDONLY|unix.O_NONBLOCK)
	switch {
	case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ELOOP):
		return 0, false, nil
	case err != nil:
		return 0, false, fmt.Errorf("open %s/%s: %w", privDisplaced, name, err)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, false, fmt.Errorf("stat %s/%s: %w", privDisplaced, name, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return 0, false, nil
	}
	return st.Size, true, nil
}
