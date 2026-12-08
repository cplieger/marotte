package filebrowse

import (
	"os"
	"path/filepath"
	"syscall"
)

// BlocksPath reports whether abs, a clean absolute path, is a protected path or lies under one, by its own spelling
// and the one it resolves to now (a missing path through its nearest existing ancestor). s is a Now snapshot.
func (s Sensitive) BlocksPath(abs string) bool {
	if s.blocksSpelling(abs) {
		return true
	}
	resolved, err := resolveRealPath(abs)
	return err == nil && resolved != abs && s.blocksSpelling(resolved)
}

// blocksSpelling also matches a protected directory itself, which Blocks leaves to its contents.
func (s Sensitive) blocksSpelling(p string) bool {
	return s.Blocks(p) || s.Blocks(p+"/")
}

// RefusesInRoot is BlocksPath for name under root, open at rootDir, plus the object walk from the nearest directory
// root opens at name, so a bind-mount alias of a protected directory is refused too. A walk that fails refuses.
func (s Sensitive) RefusesInRoot(root *os.Root, rootDir, name string) bool {
	if s.BlocksPath(filepath.Join(rootDir, name)) {
		return true
	}
	for dir := filepath.Clean(name); ; dir = filepath.Dir(dir) {
		d, err := root.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK, 0)
		if err == nil {
			protected, walkErr := s.underProtectedObject(d)
			_ = d.Close()
			return walkErr != nil || protected
		}
		if dir == "." {
			return false
		}
	}
}

// EntryFilter returns the test a listing of dir applies to each entry name: true hides it. dir resolves once.
func (s Sensitive) EntryFilter(dir string) func(name string) bool {
	resolved, err := resolveRealPath(dir)
	if err != nil {
		resolved = dir
	}
	return func(name string) bool {
		return s.blocksSpelling(filepath.Join(dir, name)) || s.blocksSpelling(filepath.Join(resolved, name))
	}
}
