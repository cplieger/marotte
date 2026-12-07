package red

import "os"

func appendLine(f *os.File, line []byte) error { _, err := f.Write(line); return err }
