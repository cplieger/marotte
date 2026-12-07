package helper

import "os"

// Remove is a first-party function no guarded file may call unreviewed.
func Remove(path string) error { return os.Remove(path) }
