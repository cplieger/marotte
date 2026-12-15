package botfile

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowedImports are the only non-standard packages this one may import: marotte's types, rules and wire
// integers, the strict decoder's duplicate-name check and the command body bound.
var allowedImports = map[string]bool{
	"github.com/cplieger/marotte/internal/rule":    true,
	"github.com/cplieger/marotte/internal/marotte": true,
	"github.com/cplieger/marotte/internal/wirenum": true,
	"github.com/cplieger/go/jsonx":                 true,
	"github.com/cplieger/go/httpserver/v3":         true,
}

// TestPackageIsLibraryClean asserts every file in this directory, tests included, imports only the standard library
// and allowedImports, so the chat store, the routes and the commands can all import it without a cycle.
func TestPackageIsLibraryClean(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no Go files found; the check is reading nothing")
	}
	fset := token.NewFileSet()
	for _, file := range files {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		f, err := parser.ParseFile(fset, file, src, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s: unquote import %s: %v", file, imp.Path.Value, err)
			}
			if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") && !allowedImports[path] {
				t.Errorf("%s imports %q; this package may import only the standard library and %v", file, path, allowedImports)
			}
		}
	}
}
