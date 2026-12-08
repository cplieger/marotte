package red

import "os"

type writer interface {
	Write(b []byte) (int, error)
}

func asWriter(f *os.File) writer {
	var w writer = f
	return w
}
