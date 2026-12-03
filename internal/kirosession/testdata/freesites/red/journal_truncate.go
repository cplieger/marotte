package red

import "os"

func cut(f *os.File) error {
	t := f.Truncate
	return t(0)
}
