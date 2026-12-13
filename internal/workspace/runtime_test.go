package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/kasnode"
)

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// runtimeEntry lays out a runtime entry as kiro-cli 3.10.0 unpacks it, in KIRO_RUNTIME_DIR or the data dir alike.
func runtimeEntry(t *testing.T, root, name string, complete bool) string {
	t.Helper()
	dir := filepath.Join(root, name)
	touch(t, filepath.Join(dir, "node"))
	touch(t, filepath.Join(dir, kasnode.ServerRel))
	if complete {
		touch(t, filepath.Join(dir, ".complete"))
	}
	touch(t, dir+".lock")
	return dir
}

// dataRuntime is the runtime root in kiro-cli's data dir under home.
func dataRuntime(home string) string {
	return filepath.Join(home, ".local", "share", "kiro-cli", "runtime")
}

func entryRuntime(dir string) KASRuntime {
	return KASRuntime{Node: filepath.Join(dir, "node"), Server: filepath.Join(dir, kasnode.ServerRel)}
}

func TestKASLookup_FindMirrorsKiroCLI(t *testing.T) {
	const entry = "2.37.0-692ec22533745f1e"
	tests := []struct {
		name    string
		version string
		setup   func(t *testing.T, rt, home string) (KASLookup, KASRuntime)
	}{
		{"absolute_runtime_dir_with_a_complete_entry", "2.37.0", func(t *testing.T, rt, home string) (KASLookup, KASRuntime) {
			dir := runtimeEntry(t, rt, entry, true)
			runtimeEntry(t, dataRuntime(home), entry, true)
			return KASLookup{RuntimeDir: rt, Home: home}, entryRuntime(dir)
		}},
		{"entry_without_complete_is_ignored", "2.37.0", func(t *testing.T, rt, home string) (KASLookup, KASRuntime) {
			runtimeEntry(t, rt, entry, false)
			data := runtimeEntry(t, dataRuntime(home), entry, true)
			return KASLookup{RuntimeDir: rt, Home: home}, entryRuntime(data)
		}},
		{"data_dir_entry_without_complete_is_ignored", "2.37.0", func(t *testing.T, _, home string) (KASLookup, KASRuntime) {
			runtimeEntry(t, dataRuntime(home), entry, false)
			return KASLookup{Home: home}, KASRuntime{}
		}},
		{"relative_runtime_dir_falls_to_the_data_dir", "2.37.0", func(t *testing.T, rt, home string) (KASLookup, KASRuntime) {
			runtimeEntry(t, rt, entry, true)
			data := runtimeEntry(t, dataRuntime(home), entry, true)
			rel, err := filepath.Rel(filepath.Dir(rt), rt)
			if err != nil {
				t.Fatal(err)
			}
			return KASLookup{RuntimeDir: rel, Home: home}, entryRuntime(data)
		}},
		{"another_versions_entry_is_not_chosen", "2.37.0", func(t *testing.T, rt, home string) (KASLookup, KASRuntime) {
			runtimeEntry(t, rt, "2.37.1-0123456789abcdef", true)
			runtimeEntry(t, dataRuntime(home), "2.36.0-0123456789abcdef", true)
			return KASLookup{RuntimeDir: rt, Home: home}, KASRuntime{}
		}},
		{"empty_version_takes_the_sole_complete_entry", "", func(t *testing.T, rt, home string) (KASLookup, KASRuntime) {
			dir := runtimeEntry(t, rt, entry, true)
			runtimeEntry(t, rt, "2.38.0-0123456789abcdef", false)
			return KASLookup{RuntimeDir: rt, Home: home}, entryRuntime(dir)
		}},
		{"empty_version_takes_none_of_two", "", func(t *testing.T, rt, home string) (KASLookup, KASRuntime) {
			runtimeEntry(t, rt, entry, true)
			runtimeEntry(t, rt, "2.38.0-0123456789abcdef", true)
			return KASLookup{RuntimeDir: rt, Home: home}, KASRuntime{}
		}},
		{"node_override_wins", "2.37.0", func(t *testing.T, rt, home string) (KASLookup, KASRuntime) {
			dir := runtimeEntry(t, rt, entry, true)
			return KASLookup{NodeOverride: "/opt/node", RuntimeDir: rt, Home: home},
				KASRuntime{Node: "/opt/node", Server: filepath.Join(dir, kasnode.ServerRel)}
		}},
		{"unwritable_root_fallback_finds_the_data_dir", "2.37.0", func(t *testing.T, rt, home string) (KASLookup, KASRuntime) {
			data := runtimeEntry(t, dataRuntime(home), entry, true)
			runtimeEntry(t, dataRuntime(home), "2.32.0-aaaaaaaaaaaaaaaa", true)
			return KASLookup{RuntimeDir: filepath.Join(rt, "missing"), Home: home}, entryRuntime(data)
		}},
		{"xdg_data_home_beats_home", "2.37.0", func(t *testing.T, rt, home string) (KASLookup, KASRuntime) {
			runtimeEntry(t, dataRuntime(home), entry, true)
			xdg := filepath.Join(rt, "xdg")
			dir := runtimeEntry(t, filepath.Join(xdg, "kiro-cli", "runtime"), entry, true)
			return KASLookup{DataHome: xdg, Home: home}, entryRuntime(dir)
		}},
		{"a_3_9_data_dir_layout_is_not_read", "2.37.0", func(t *testing.T, _, home string) (KASLookup, KASRuntime) {
			data := filepath.Join(home, ".local", "share", "kiro-cli")
			touch(t, filepath.Join(data, "node"))
			touch(t, filepath.Join(data, "kas", "2.37.0-ddda7332", "node_modules", "@kiro", "agent", "dist", "server", "acp-server.js"))
			return KASLookup{Home: home}, KASRuntime{}
		}},
		{"nothing_set", "2.37.0", func(t *testing.T, _, _ string) (KASLookup, KASRuntime) {
			return KASLookup{}, KASRuntime{}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l, want := tc.setup(t, t.TempDir(), t.TempDir())
			if got := l.Find(tc.version); got != want {
				t.Errorf("Find(%q) = %+v, want %+v", tc.version, got, want)
			}
		})
	}
}

// kiro-cli unpacks into the first root it can use, so the entries are the first root's that holds one of version.
func TestKASLookup_EntriesListsTheFirstRootsCompleteEntries(t *testing.T) {
	rt, home := t.TempDir(), t.TempDir()
	older := runtimeEntry(t, rt, "2.37.0-692ec22533745f1e", true)
	newer := runtimeEntry(t, rt, "2.38.0-0123456789abcdef", true)
	runtimeEntry(t, rt, "2.39.0-0123456789abcdef", false)
	touch(t, filepath.Join(rt, "scratch", ".complete"))
	runtimeEntry(t, dataRuntime(home), "2.38.0-fedcba9876543210", true)
	data := runtimeEntry(t, dataRuntime(home), "2.40.0-fedcba9876543210", true)
	l := KASLookup{RuntimeDir: rt, Home: home}

	for _, tc := range []struct {
		name, version string
		want          []KASRuntime
	}{
		{"any version, by name", "", []KASRuntime{entryRuntime(older), entryRuntime(newer)}},
		{"one version", "2.38.0", []KASRuntime{entryRuntime(newer)}},
		{"a version only the data dir holds", "2.40.0", []KASRuntime{entryRuntime(data)}},
		{"a version no root holds", "2.39.0", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := l.entries(tc.version); !slices.Equal(got, tc.want) {
				t.Errorf("entries(%q) = %+v, want %+v", tc.version, got, tc.want)
			}
		})
	}
}
