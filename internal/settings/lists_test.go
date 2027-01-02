package settings

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/sqlitestore"
)

// Each refused entry is one that KAS's `Bvt` skips, and each other one it takes. Its trim is JavaScript's, which takes
// U+FEFF and leaves U+0085, unlike Go's.
func TestIgnoreFiles_TakesWhatKASDoesNotSkip(t *testing.T) {
	for entry, refused := range map[string]bool{
		"": true, ".": true, ".gitignore ": true, " .gitignore": true, "\ufeffgitignore": true, "sub/.gitignore": true, `sub\.gitignore`: true,
		"..gitignore": true, "ignore..list": true, "*.ignore": true, "?ignore": true, "[a.ignore": true, "a].ignore": true, "{a.ignore": true, "a}.ignore": true,
		".gitignore": false, AgentIgnoreFloor: false, ".env.ignore": false, "my_ignore-list": false, "\u0085gitignore": false, "\u200bgitignore": false,
	} {
		raw, _ := json.Marshal([]string{".dockerignore", entry})
		err := checkIgnoreFiles(KeyAgentIgnoreFiles, raw)
		if (err != nil) != refused || refused && !strings.HasPrefix(err.Error(), "agent_ignore_files entry 2: ") {
			t.Errorf("%q: %v, want refused %v", entry, err, refused)
		}
		if sent := slices.Contains(AgentIgnoreList([]string{entry}), entry); sent == refused {
			t.Errorf("%q: sent %v, want the opposite of refused", entry, sent)
		}
	}
	if err := checkIgnoreFiles(KeyAgentIgnoreFiles, []byte(`[".a", ".b", ".a"]`)); err == nil || err.Error() != "agent_ignore_files entry 3: it repeats entry 1" {
		t.Errorf("an entry twice: %v", err)
	}
	if got, want := AgentIgnoreList([]string{".gitignore", AgentIgnoreFloor, ".gitignore"}), []string{AgentIgnoreFloor, ".gitignore"}; !slices.Equal(got, want) {
		t.Errorf("AgentIgnoreList = %q, want %q", got, want)
	}
}

// folders is a workspace, a config directory and one directory beside them, each canonical (t.TempDir may sit under a
// symlinked /tmp).
func folders(t *testing.T, more ...string) (dirs AgentDirs, base, extra string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range append([]string{"workspace", "config", "data"}, more...) {
		if err := os.MkdirAll(filepath.Join(base, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return AgentDirs{Workspace: filepath.Join(base, "workspace"), Config: filepath.Join(base, "config")}, base, filepath.Join(base, "data")
}

func TestAssess_RefusesWhatIsNoFolderOfItsOwn(t *testing.T) {
	dirs, base, extra := folders(t, "reports ")
	file := filepath.Join(extra, "file.txt")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"link-to-data": extra, "link-to-config": dirs.Config, "data/config-link": dirs.Config} {
		if err := os.Symlink(target, filepath.Join(base, link)); err != nil {
			t.Fatal(err)
		}
	}
	for entry, reason := range map[string]string{
		extra:                                   "",
		filepath.Join(base, "reports "):         "",
		"":                                      "cannot be empty",
		" ":                                     "absolute path",
		"data":                                  "absolute path",
		extra + "/":                             "write it without",
		dirs.Workspace + "/../data":             "write it without",
		"/":                                     "filesystem root",
		base:                                    "contains marotte's config directory",
		dirs.Config:                             "inside marotte's config directory",
		filepath.Join(dirs.Config, "home", "x"): "inside marotte's config directory",
		filepath.Join(base, "link-to-config"):   "symbolic link",
		filepath.Join(extra, "config-link"):     "symbolic link",
		dirs.Workspace:                          "the workspace",
		filepath.Join(dirs.Workspace, "repo"):   "the workspace",
		filepath.Join(base, "missing"):          "no such directory",
		file:                                    "not a directory",
		filepath.Join(base, "link-to-data"):     "add the folder it points to instead",
	} {
		granted, _, refused := dirs.Assess([]string{entry})
		if (reason == "") != slices.Equal(granted, []string{entry}) || !strings.Contains(refused[entry], reason) {
			t.Errorf("%q: granted %v, refused %q; want %q", entry, granted, refused[entry], reason)
		}
	}
}

// Granted roots never overlap, so the first that holds a path is the only one.
func TestAssess_GrantsEachFolderOnceInOrder(t *testing.T) {
	dirs, base, extra := folders(t, "second", "data/project")
	second, project := filepath.Join(base, "second"), filepath.Join(extra, "project")
	granted, places, refused := dirs.Assess([]string{second, dirs.Config, extra, second, project})
	if !slices.Equal(granted, []string{second, extra}) || !slices.Equal(places, []int{1, 3}) {
		t.Errorf("granted %v at %v", granted, places)
	}
	if len(refused) != 2 || !strings.Contains(refused[project], "it lies inside entry 3") {
		t.Errorf("refused = %v", refused)
	}
	if _, _, refused := dirs.Assess([]string{project, extra}); !strings.Contains(refused[extra], "it contains entry 1") {
		t.Errorf("refused = %v", refused)
	}
	if granted, _, _ := dirs.Assess([]string{filepath.Join(extra, "gone"), extra}); !slices.Equal(granted, []string{extra}) {
		t.Errorf("granted = %v: an entry that is refused takes no place", granted)
	}
	if _, _, refused := dirs.Assess(nil); refused == nil {
		t.Error("refused = nil, which is null in the answer")
	}
}

func TestPatch_AdditionalDirectories(t *testing.T) {
	dirs, base, extra := folders(t, "second", "data/project")
	gone, second, project := filepath.Join(base, "gone"), filepath.Join(base, "second"), filepath.Join(extra, "project")
	for name, tc := range map[string]struct {
		stored, next []string
		want         string
	}{
		"a folder":                               {next: []string{extra}},
		"none":                                   {stored: []string{extra}},
		"twice":                                  {next: []string{extra, extra}, want: "additional_directories entry 2: it repeats entry 1"},
		"one that is refused":                    {next: []string{extra, dirs.Config}, want: "additional_directories entry 2: it is or lies inside marotte's config directory, which holds its secrets"},
		"inside a granted one":                   {stored: []string{extra}, next: []string{extra, project}, want: "additional_directories entry 2: it lies inside entry 1, which is already granted"},
		"around a granted one":                   {stored: []string{project}, next: []string{project, extra}, want: "additional_directories entry 2: it contains entry 1, which is already granted"},
		"what was refused before stays":          {stored: []string{extra, gone}, next: []string{gone, second}},
		"what was refused before goes":           {stored: []string{extra, gone}, next: []string{extra}},
		"a new one that is refused beside such":  {stored: []string{gone}, next: []string{gone, filepath.Join(base, "missing")}, want: "additional_directories entry 2: no such directory"},
		"around one that the save itself grants": {stored: []string{extra, project}, next: []string{project, extra}, want: "additional_directories entry 2: it contains entry 1, which is already granted"},
	} {
		t.Run(name, func(t *testing.T) {
			s := Open(t.Context(), newFile(t), dirs, Past{})
			s.now.Load().AdditionalDirectories = tc.stored
			raw, _ := json.Marshal(append([]string{}, tc.next...))
			_, err := s.Patch(t.Context(), ByPage, map[string]json.RawMessage{KeyAdditionalDirectories: raw})
			if tc.want == "" && (err != nil || !slices.Equal(s.Now().AdditionalDirectories, append([]string{}, tc.next...))) {
				t.Errorf("Patch = %v, stored %v", err, s.Now().AdditionalDirectories)
			}
			if tc.want != "" && (err == nil || !strings.HasPrefix(err.Error(), tc.want)) {
				t.Errorf("Patch = %v, want %q", err, tc.want)
			}
			if err != nil && strings.Contains(err.Error(), base) {
				t.Errorf("Patch = %v names the path", err)
			}
		})
	}
}

// saveless fails a save.
type saveless struct {
	openFile
	t *testing.T
}

func (f saveless) Save(context.Context, func(context.Context, *sqlitestore.Tx) error) error {
	f.t.Error("the folders were looked at inside a save")
	return nil
}

func TestPatch_LooksAtTheFoldersBeforeTheSave(t *testing.T) {
	f := newFile(t)
	s := Open(t.Context(), f, AgentDirs{}, Past{})
	s.file = saveless{f, t}
	if _, err := s.Patch(t.Context(), ByPage, patchOf(t, `{"additional_directories": ["/no/such/folder"]}`)); err == nil {
		t.Error("Patch = nil for a folder that is not there")
	}
}
