package red

import "os"

type Appender struct {
	f *os.File
}

type Dir struct {
	fd int
}
