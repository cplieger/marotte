package red

import "golang.org/x/sys/unix"

func openat2(dir int, how *unix.OpenHow) (int, error) { return unix.Openat2(dir, "x", how) }
