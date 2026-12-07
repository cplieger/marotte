package sshhosts

import (
	"errors"

	"golang.org/x/sys/unix"
)

// fsx is the file seam every write under the SSH directory goes through. Each call names its entry relative to a
// directory descriptor, so no write resolves the ~/.ssh name.
type fsx interface {
	Mkdirat(dirfd int, name string, mode uint32) error
	Openat(dirfd int, name string, flags int, mode uint32) (int, error)
	Write(fd int, data []byte) (int, error)
	Fchmod(fd int, mode uint32) error
	Fsync(fd int) error
	Renameat2(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error
	Unlinkat(dirfd int, name string, flags int) error
	Close(fd int) error
}

// osFS is fsx on the kernel.
type osFS struct{}

func (osFS) Mkdirat(dirfd int, name string, mode uint32) error {
	return unix.Mkdirat(dirfd, name, mode)
}

func (osFS) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	return unix.Openat(dirfd, name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
}

func (osFS) Write(fd int, data []byte) (int, error) {
	n := 0
	for n < len(data) {
		w, err := unix.Write(fd, data[n:])
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return n, err
		}
		n += w
	}
	return n, nil
}

func (osFS) Fchmod(fd int, mode uint32) error { return unix.Fchmod(fd, mode) }

func (osFS) Fsync(fd int) error { return unix.Fsync(fd) }

func (osFS) Renameat2(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
	return unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
}

func (osFS) Unlinkat(dirfd int, name string, flags int) error {
	return unix.Unlinkat(dirfd, name, flags)
}

func (osFS) Close(fd int) error { return unix.Close(fd) }

var _ fsx = osFS{}
