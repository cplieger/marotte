package kirosearch

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Hides drops a file from both answers, so a protected file's name and lines never reach the agent.
func TestSearcher_HidesDropsAFileFromEveryAnswer(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"keys/gateway.json": "hit", "a.go": "hit"})
	hides := func(abs string) bool { return strings.HasPrefix(abs, filepath.Join(root, "keys")+"/") }
	text := fakeRG(t, `printf '%s\n' '`+matchLine("./keys/gateway.json", "hit", 1)+`' '`+matchLine("./a.go", "hit", 1)+`'`)
	files := fakeRG(t, `printf '%s\n' './keys/gateway.json' './a.go'`)

	got := Searcher{Bin: text, Hides: hides}.Text(t.Context(), []string{root}, TextQuery{Pattern: "hit"})
	if len(got) != 1 || !strings.HasSuffix(got[0].FilePath, "a.go") {
		t.Errorf("Text = %+v, want a.go only", got)
	}
	names := Searcher{Bin: files, Hides: hides}.Files(t.Context(), []string{root}, FilesQuery{Pattern: "**", MaxResults: 11})
	if slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "gateway") }) {
		t.Errorf("Files = %q, want the key left out", names)
	}
}
