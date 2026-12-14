package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cplieger/go/kirocli"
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

// runtimeEntry lays out a runtime entry as kiro-cli 3.10.0 unpacks it, in any runtime root alike.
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

// kiroBinary lays out a kiro-cli binary at prefix/bin/kiro-cli and returns its path.
func kiroBinary(t *testing.T, prefix string) string {
	t.Helper()
	bin := filepath.Join(prefix, "bin", "kiro-cli")
	touch(t, bin)
	return bin
}

func TestKASLookup_FindMirrorsKiroCLI(t *testing.T) {
	const entry = "2.37.0-692ec22533745f1e"
	tests := []struct {
		name    string
		version string
		binary  func(prefix string) string // nil means prefix/bin/kiro-cli
		setup   func(t *testing.T, rt, home, prefix string) (KASLookup, KASRuntime)
	}{
		{"absolute_runtime_dir_with_a_complete_entry", "2.37.0", nil, func(t *testing.T, rt, home, _ string) (KASLookup, KASRuntime) {
			dir := runtimeEntry(t, rt, entry, true)
			runtimeEntry(t, dataRuntime(home), entry, true)
			return KASLookup{Env: kirocli.Env{RuntimeDir: rt, Home: home}}, entryRuntime(dir)
		}},
		{"only_the_picked_root_is_read", "2.37.0", nil, func(t *testing.T, rt, home, _ string) (KASLookup, KASRuntime) {
			runtimeEntry(t, rt, entry, false)
			runtimeEntry(t, dataRuntime(home), entry, true)
			return KASLookup{Env: kirocli.Env{RuntimeDir: rt, Home: home}}, KASRuntime{}
		}},
		{"data_dir_entry_without_complete_is_ignored", "2.37.0", nil, func(t *testing.T, _, home, _ string) (KASLookup, KASRuntime) {
			runtimeEntry(t, dataRuntime(home), entry, false)
			return KASLookup{Env: kirocli.Env{Home: home}}, KASRuntime{}
		}},
		{"relative_runtime_dir_falls_to_the_data_dir", "2.37.0", nil, func(t *testing.T, rt, home, _ string) (KASLookup, KASRuntime) {
			runtimeEntry(t, rt, entry, true)
			data := runtimeEntry(t, dataRuntime(home), entry, true)
			rel, err := filepath.Rel(filepath.Dir(rt), rt)
			if err != nil {
				t.Fatal(err)
			}
			return KASLookup{Env: kirocli.Env{RuntimeDir: rel, Home: home}}, entryRuntime(data)
		}},
		{"lib_beside_the_binary_beats_the_data_dir", "2.37.0", nil, func(t *testing.T, _, home, prefix string) (KASLookup, KASRuntime) {
			runtimeEntry(t, dataRuntime(home), entry, true)
			dir := runtimeEntry(t, filepath.Join(prefix, "lib", "kiro-cli"), entry, true)
			return KASLookup{Env: kirocli.Env{Home: home}}, entryRuntime(dir)
		}},
		{"another_versions_entry_is_not_chosen", "2.37.0", nil, func(t *testing.T, rt, home, _ string) (KASLookup, KASRuntime) {
			runtimeEntry(t, rt, "2.37.1-0123456789abcdef", true)
			runtimeEntry(t, dataRuntime(home), "2.36.0-0123456789abcdef", true)
			return KASLookup{Env: kirocli.Env{RuntimeDir: rt, Home: home}}, KASRuntime{}
		}},
		{"empty_version_takes_the_sole_complete_entry", "", nil, func(t *testing.T, rt, home, _ string) (KASLookup, KASRuntime) {
			dir := runtimeEntry(t, rt, entry, true)
			runtimeEntry(t, rt, "2.38.0-0123456789abcdef", false)
			return KASLookup{Env: kirocli.Env{RuntimeDir: rt, Home: home}}, entryRuntime(dir)
		}},
		{"empty_version_takes_none_of_two", "", nil, func(t *testing.T, rt, home, _ string) (KASLookup, KASRuntime) {
			runtimeEntry(t, rt, entry, true)
			runtimeEntry(t, rt, "2.38.0-0123456789abcdef", true)
			return KASLookup{Env: kirocli.Env{RuntimeDir: rt, Home: home}}, KASRuntime{}
		}},
		{"node_override_wins", "2.37.0", nil, func(t *testing.T, rt, home, _ string) (KASLookup, KASRuntime) {
			dir := runtimeEntry(t, rt, entry, true)
			return KASLookup{NodeOverride: "/opt/node", Env: kirocli.Env{RuntimeDir: rt, Home: home}},
				KASRuntime{Node: "/opt/node", Server: filepath.Join(dir, kasnode.ServerRel)}
		}},
		{"xdg_data_home_beats_home", "2.37.0", nil, func(t *testing.T, rt, home, _ string) (KASLookup, KASRuntime) {
			runtimeEntry(t, dataRuntime(home), entry, true)
			xdg := filepath.Join(rt, "xdg")
			dir := runtimeEntry(t, filepath.Join(xdg, "kiro-cli", "runtime"), entry, true)
			return KASLookup{Env: kirocli.Env{DataHome: xdg, Home: home}}, entryRuntime(dir)
		}},
		{"a_3_9_data_dir_layout_is_not_read", "2.37.0", nil, func(t *testing.T, _, home, _ string) (KASLookup, KASRuntime) {
			data := filepath.Join(home, ".local", "share", "kiro-cli")
			touch(t, filepath.Join(data, "node"))
			touch(t, filepath.Join(data, "kas", "2.37.0-ddda7332", "node_modules", "@kiro", "agent", "dist", "server", "acp-server.js"))
			return KASLookup{Env: kirocli.Env{Home: home}}, KASRuntime{}
		}},
		{"a_relative_binary_finds_nothing", "2.37.0", func(string) string { return "kiro-cli" }, func(t *testing.T, rt, home, _ string) (KASLookup, KASRuntime) {
			runtimeEntry(t, rt, entry, true)
			return KASLookup{Env: kirocli.Env{RuntimeDir: rt, Home: home}}, KASRuntime{}
		}},
		{"nothing_set", "2.37.0", nil, func(t *testing.T, _, _, _ string) (KASLookup, KASRuntime) {
			return KASLookup{}, KASRuntime{}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prefix := t.TempDir()
			bin := kiroBinary(t, prefix)
			if tc.binary != nil {
				bin = tc.binary(prefix)
			}
			l, want := tc.setup(t, t.TempDir(), t.TempDir(), prefix)
			if got := l.Find(bin, tc.version); got != want {
				t.Errorf("Find(%q, %q) = %+v, want %+v", bin, tc.version, got, want)
			}
		})
	}
}

func TestRuntimeEntries_ListsTheRootsCompleteEntriesByName(t *testing.T) {
	rt := t.TempDir()
	older := runtimeEntry(t, rt, "2.37.0-692ec22533745f1e", true)
	newer := runtimeEntry(t, rt, "2.38.0-0123456789abcdef", true)
	runtimeEntry(t, rt, "2.39.0-0123456789abcdef", false)
	touch(t, filepath.Join(rt, "scratch", ".complete"))

	for _, tc := range []struct {
		name, version string
		want          []KASRuntime
	}{
		{"any version, by name", "", []KASRuntime{entryRuntime(older), entryRuntime(newer)}},
		{"one version", "2.38.0", []KASRuntime{entryRuntime(newer)}},
		{"a version with no complete entry", "2.39.0", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := runtimeEntries(rt, tc.version); !slices.Equal(got, tc.want) {
				t.Errorf("runtimeEntries(%q) = %+v, want %+v", tc.version, got, tc.want)
			}
		})
	}
}
