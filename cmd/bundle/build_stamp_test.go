package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/buildstamp"
)

// stageStampedApp lays out an app whose entry and lazily imported chunk both read the build
// stamp, and chdirs to it. t.Chdir is process-wide: no caller may be parallel.
func stageStampedApp(t *testing.T) string {
	t.Helper()
	dir := stageScripts(t, "self.onconnect = () => {};\n")
	writeApp(t, dir, "entry one")
	writeLazy(t, dir, "chunk one")
	return dir
}

func writeApp(t *testing.T, dir, word string) {
	t.Helper()
	writeSource(t, dir, "app.ts", "declare const __SSE_WORKER_URL__: string;\ndeclare const __BUILD_STAMP__: string;\n"+
		"console.log(__SSE_WORKER_URL__, __BUILD_STAMP__, '"+word+"');\n"+
		"void import('./lazy.ts').then((m) => console.log(m.lazy()));\n")
}

func writeLazy(t *testing.T, dir, word string) {
	t.Helper()
	writeSource(t, dir, "lazy.ts", "declare const __BUILD_STAMP__: string;\n"+
		"export const lazy = (): string => `"+word+" ${__BUILD_STAMP__}`;\n")
}

func writeSource(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, srcDir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// bundledStamp runs the script build and answers the stamp it wrote, read the way the server reads it.
func bundledStamp(t *testing.T, dir string) string {
	t.Helper()
	if err := cleanOutputs(); err != nil {
		t.Fatalf("cleanOutputs() = %v", err)
	}
	if _, err := bundleScripts(themeColors{}); err != nil {
		t.Fatalf("bundleScripts(themeColors{}) = %v", err)
	}
	stamp, err := buildstamp.Read(os.DirFS(filepath.Join(dir, outDir)))
	if err != nil {
		t.Fatalf("buildstamp.Read(static) = %v", err)
	}
	return stamp
}

// emittedScripts answers every script the app build wrote, keyed by its outDir-relative name.
func emittedScripts(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	root := filepath.Join(dir, outDir)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != jsExt || strings.Contains(path, "sse-worker-") {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		out[filepath.ToSlash(rel)] = string(body)
		return err
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return out
}

// The page compares its compiled stamp with the server's, so every script that reads the stamp
// must carry the one the server reads from build.json.
func TestBundleScripts_CompilesTheStampItWrites(t *testing.T) {
	dir := stageStampedApp(t)
	stamp := bundledStamp(t, dir)
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(stamp) {
		t.Fatalf("static/%s names %q, want 16 lowercase hex", buildstamp.Name, stamp)
	}
	scripts := emittedScripts(t, dir)
	if len(scripts) < 2 {
		t.Fatalf("app build emitted %v, want app.js and the lazy chunk", scripts)
	}
	for name, body := range scripts {
		if !strings.Contains(body, stamp) {
			t.Errorf("%s does not carry the written stamp %q: %s", name, stamp, body)
		}
		if strings.Contains(body, buildStampPlaceholder) {
			t.Errorf("%s still carries the placeholder %q", name, buildStampPlaceholder)
		}
	}
}

// app.js keeps its name across builds, so a precache-style stamp over names would miss a change
// to it; the build stamp covers every script's bytes.
func TestBundleScripts_StampMovesWithAnyScriptsBytes(t *testing.T) {
	dir := stageStampedApp(t)
	first := bundledStamp(t, dir)
	if again := bundledStamp(t, dir); again != first {
		t.Errorf("an unchanged source bundled to stamp %q, then %q", first, again)
	}
	writeApp(t, dir, "entry two")
	entry := bundledStamp(t, dir)
	if entry == first {
		t.Errorf("stamp %q survived a change to app.js alone", entry)
	}
	writeLazy(t, dir, "chunk two")
	chunk := bundledStamp(t, dir)
	if chunk == entry {
		t.Errorf("stamp %q survived a change to the lazy chunk alone", chunk)
	}
}

func TestCleanOutputs_SweepsTheBuildStamp(t *testing.T) {
	dir := stageOut(t, map[string]string{buildstamp.Name: `{"build":"0123456789abcdef"}`})
	if err := cleanOutputs(); err != nil {
		t.Fatalf("cleanOutputs() = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, outDir, buildstamp.Name)); !os.IsNotExist(err) {
		t.Errorf("static/%s still present, want it swept with the bundle it names", buildstamp.Name)
	}
}
