package red

import "os"

type sink struct {
	w writer
}

func inLiteral(f *os.File) sink { return sink{w: f} }
