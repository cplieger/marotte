package red

import "os"

func openValue() func(string, int, os.FileMode) (*os.File, error) { return os.OpenFile }
