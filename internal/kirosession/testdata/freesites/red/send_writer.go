package red

import "os"

func sent(f *os.File, ch chan<- writer) { ch <- f }
