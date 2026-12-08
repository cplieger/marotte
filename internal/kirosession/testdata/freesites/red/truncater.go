package red

import "os"

type truncater interface {
	Truncate(size int64) error
}

func asTruncater(f *os.File) error {
	var t truncater
	t = f
	return t.Truncate(0)
}
