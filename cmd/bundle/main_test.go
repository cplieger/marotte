package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A part key is "wtui/<file>" or "app/<file>". t.Chdir is process-wide: no caller may be parallel.
func stageCSS(t *testing.T, wtuiManifest, appManifest string, parts map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	wtuiDir := filepath.Join(dir, srcDir, "node_modules", "@cplieger", "web-terminal-ui", "css")
	appDir := filepath.Join(dir, srcDir, "css")
	for _, d := range []string{wtuiDir, appDir, filepath.Join(dir, outDir)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(wtuiDir, "MANIFEST.touch"), wtuiManifest)
	write(filepath.Join(appDir, "MANIFEST"), appManifest)
	for key, body := range parts {
		owner, file, ok := strings.Cut(key, "/")
		if !ok {
			t.Fatalf("part key %q must be wtui/<file> or app/<file>", key)
		}
		root := appDir
		if owner == "wtui" {
			root = wtuiDir
		}
		write(filepath.Join(root, file), body)
	}
	t.Chdir(dir)
	return dir
}

// TestBuildCSS_RefusesAnEmptyBundle: no other gate sees a zero-byte static/style.css.
func TestBuildCSS_RefusesAnEmptyBundle(t *testing.T) {
	dir := stageCSS(t, "# the library manifest, all comments\n", "\n#  and the app one\n\n", nil)
	if err := buildCSS(); err == nil {
		t.Fatal("buildCSS() = nil, want a refusal when the manifests listed no parts")
	}
	if _, err := os.Stat(filepath.Join(dir, outDir, "style.css")); err == nil {
		t.Error("a zero-byte style.css was written, want nothing")
	}
}

// TestBuildCSS_ConcatenatesInManifestOrder pins library parts before app parts.
func TestBuildCSS_ConcatenatesInManifestOrder(t *testing.T) {
	dir := stageCSS(t, "base.css\n", "# a comment, then a part\napp.css\n", map[string]string{
		"wtui/base.css": "/*base*/\n",
		"app/app.css":   "/*app*/\n",
	})
	if err := buildCSS(); err != nil {
		t.Fatalf("buildCSS() = %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, outDir, "style.css"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "/*base*/\n/*app*/\n" {
		t.Errorf("style.css = %q, want the library part before the app part", got)
	}
}

// TestBuildCSS_ReportsAMissingPart: a manifest naming an absent stylesheet is a hard failure.
func TestBuildCSS_ReportsAMissingPart(t *testing.T) {
	stageCSS(t, "base.css\n", "gone.css\n", map[string]string{"wtui/base.css": "/*base*/\n"})
	err := buildCSS()
	if err == nil || !strings.Contains(err.Error(), "css part") {
		t.Errorf("buildCSS() = %v, want a css part error", err)
	}
}

// stageOut lays out a static/ tree and chdirs to its parent. t.Chdir is process-wide: no caller may be parallel.
func stageOut(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, outDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	return dir
}

// stageUI writes a @cplieger/ui package under the staged tree stageCSS made the working directory.
func stageUI(t *testing.T, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(uiDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

var uiPackage = map[string]string{
	"css/system.css": `@font-face{src:url("../fonts/next.woff2") format("woff2")}` + "\n" +
		`.a{--i:url("../icons/svg/copy.svg")}.b{--i:url("../icons/svg/copy.svg")}`,
	"fonts/next.woff2":       "wOF2-next",
	"fonts/LICENSE-next":     "OFL",
	"icons/svg/copy.svg":     "<svg>copy</svg>",
	"icons/svg/unused.svg":   "<svg/>",
	"icons/LICENSE-lucide":   "ISC",
	"LICENSE":                "Apache-2.0",
	"NOTICE":                 "notice",
	"THIRD_PARTY_NOTICES.md": "notices",
}

const uiManifest = "../node_modules/@cplieger/ui/css/system.css\napp.css\n"

// TestBuildCSS_ServesTheUIStylesheetsAssets pins that every file the ui sheet names is served
// under a content stamp the bundle points at, with the notices beside it, and nothing else.
func TestBuildCSS_ServesTheUIStylesheetsAssets(t *testing.T) {
	appPart := `.c{background:url("../not-ui.svg")}`
	dir := stageCSS(t, "", uiManifest, map[string]string{"app/app.css": appPart})
	stageUI(t, uiPackage)
	if err := buildCSS(); err != nil {
		t.Fatalf("buildCSS() = %v", err)
	}
	css := readBundle(t, dir)
	served := regexp.MustCompile(`url\("/vendor/ui/([^"]+)"\)`).FindAllStringSubmatch(css, -1)
	if len(served) != 3 {
		t.Fatalf("bundle = %s, want the font and both icon URLs pointed at /vendor/ui/", css)
	}
	for _, m := range served {
		stamped := m[1]
		upstream := regexp.MustCompile(`\.[0-9a-f]{8}(\.[^./]+)$`).ReplaceAllString(stamped, "$1")
		if upstream == stamped {
			t.Errorf("%s carries no content stamp", stamped)
			continue
		}
		got, err := os.ReadFile(filepath.Join(dir, outDir, "vendor", "ui", filepath.FromSlash(stamped)))
		if err != nil {
			t.Errorf("served %s is missing: %v", stamped, err)
			continue
		}
		if string(got) != uiPackage[upstream] {
			t.Errorf("%s = %q, want the bytes of %s", stamped, got, upstream)
		}
	}
	if !strings.Contains(css, appPart) {
		t.Errorf("bundle = %s, want a relative URL outside the ui sheet left as written", css)
	}
	for _, notice := range []string{"LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md", "fonts/LICENSE-next", "icons/LICENSE-lucide"} {
		if _, err := os.Stat(filepath.Join(dir, outDir, "vendor", "ui", filepath.FromSlash(notice))); err != nil {
			t.Errorf("notice %s not served beside the assets: %v", notice, err)
		}
	}
	matches, err := filepath.Glob(filepath.Join(dir, outDir, "vendor", "ui", "icons", "svg", "unused*"))
	if err != nil || len(matches) != 0 {
		t.Errorf("served %v (err %v), want an icon the sheet does not name left out", matches, err)
	}
}

// TestBuildCSS_RefusesAUIAssetOutsideThePackage: a sheet URL reaches a filesystem path.
func TestBuildCSS_RefusesAUIAssetOutsideThePackage(t *testing.T) {
	stageCSS(t, "", uiManifest, map[string]string{"app/app.css": ""})
	ui := maps.Clone(uiPackage)
	ui["css/system.css"] = `.a{--i:url("../../../../go.mod")}`
	stageUI(t, ui)
	if err := buildCSS(); err == nil || !strings.Contains(err.Error(), "leaves the package") {
		t.Errorf("buildCSS() = %v, want a refusal of the climbing URL", err)
	}
}

// TestBuildCSS_RefusesAServedFolderWithNoLicence: the fonts' OFL must travel with every copy.
func TestBuildCSS_RefusesAServedFolderWithNoLicence(t *testing.T) {
	stageCSS(t, "", uiManifest, map[string]string{"app/app.css": ""})
	ui := maps.Clone(uiPackage)
	delete(ui, "fonts/LICENSE-next")
	stageUI(t, ui)
	if err := buildCSS(); err == nil || !strings.Contains(err.Error(), "fonts/ is served with no LICENSE") {
		t.Errorf("buildCSS() = %v, want a refusal naming the unlicensed folder", err)
	}
}

// TestCleanOutputs_SweepsANestedModuleTree pins that output is owned by extension at any depth, so a new module tree is swept.
func TestCleanOutputs_SweepsANestedModuleTree(t *testing.T) {
	dir := stageOut(t, map[string]string{
		"exec-view/status.js":   "stale\n",
		"exec-view/model.js":    "stale\n",
		"deeper/nested/tree.js": "stale\n",
		"app.js":                "bundle\n",
		"index.html":            "<!doctype html>\n",
		"favicon.svg":           "<svg/>\n",
	})
	if err := cleanOutputs(); err != nil {
		t.Fatalf("cleanOutputs() = %v", err)
	}
	for _, gone := range []string{"exec-view/status.js", "exec-view/model.js", "deeper/nested/tree.js", "app.js"} {
		if _, err := os.Stat(filepath.Join(dir, outDir, filepath.FromSlash(gone))); !os.IsNotExist(err) {
			t.Errorf("static/%s still present, want it swept", gone)
		}
	}
	for _, gone := range []string{"exec-view", "deeper"} {
		if _, err := os.Stat(filepath.Join(dir, outDir, gone)); !os.IsNotExist(err) {
			t.Errorf("static/%s/ still present, want the empty shell pruned", gone)
		}
	}
	for _, kept := range []string{"index.html", "favicon.svg"} {
		if _, err := os.Stat(filepath.Join(dir, outDir, kept)); err != nil {
			t.Errorf("static/%s was removed, want the committed asset untouched: %v", kept, err)
		}
	}
}

// TestCleanOutputs_KeepsTheFetchedFontTree: static/vendor/ is filled before the bundle runs and must survive the sweep.
func TestCleanOutputs_KeepsTheFetchedFontTree(t *testing.T) {
	dir := stageOut(t, map[string]string{
		"vendor/fonts/WebTerminalGlyphs.woff2":       "wOF2",
		"vendor/fonts/MonaspaceNeonNF-LICENSE":       "OFL",
		"vendor/fonts/MonaspaceNeonNF-Regular.woff2": "wOF2",
		"chunks/chunk-abc.js":                        "stale\n",
		"vendor/ui/icons/svg/copy.0123abcd.svg":      "<svg/>",
	})
	if err := cleanOutputs(); err != nil {
		t.Fatalf("cleanOutputs() = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, outDir, "vendor", "ui")); !os.IsNotExist(err) {
		t.Error("static/vendor/ui/ still present, want the bundler's ui copies swept")
	}
	for _, kept := range []string{"WebTerminalGlyphs.woff2", "MonaspaceNeonNF-LICENSE", "MonaspaceNeonNF-Regular.woff2"} {
		if _, err := os.Stat(filepath.Join(dir, outDir, "vendor", "fonts", kept)); err != nil {
			t.Errorf("static/vendor/fonts/%s = %v, want the fetched font kept", kept, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, outDir, "chunks")); !os.IsNotExist(err) {
		t.Error("static/chunks/ still present, want the bundler's own output swept")
	}
}

// TestCleanOutputs_KeepsADirectoryHoldingACommittedAsset: the prune only takes a shell the sweep emptied.
func TestCleanOutputs_KeepsADirectoryHoldingACommittedAsset(t *testing.T) {
	dir := stageOut(t, map[string]string{
		"icons/logo.svg": "<svg/>\n",
		"icons/logo.js":  "stale\n",
	})
	if err := cleanOutputs(); err != nil {
		t.Fatalf("cleanOutputs() = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, outDir, "icons", "logo.svg")); err != nil {
		t.Errorf("static/icons/logo.svg = %v, want it kept", err)
	}
	if _, err := os.Stat(filepath.Join(dir, outDir, "icons", "logo.js")); !os.IsNotExist(err) {
		t.Error("static/icons/logo.js still present, want it swept")
	}
}

// stampOf stages a tree, writes the manifest and decodes it. t.Chdir is process-wide: no caller may be parallel.
func stampOf(t *testing.T, files map[string]string) precacheManifest {
	t.Helper()
	dir := stageOut(t, files)
	if err := writePrecacheManifest(nil); err != nil {
		t.Fatalf("writePrecacheManifest(nil) = %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, outDir, precacheName))
	if err != nil {
		t.Fatalf("read %s: %v", precacheName, err)
	}
	var got precacheManifest
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal %s: %v", precacheName, err)
	}
	return got
}

// TestWritePrecacheManifest_ListsOnlyTheHashedChunks: app.js, style.css, sw.js and index.html stay out.
func TestWritePrecacheManifest_ListsOnlyTheHashedChunks(t *testing.T) {
	got := stampOf(t, map[string]string{
		"app.js":                        "entry\n",
		"app.js.map":                    "map\n",
		"style.css":                     "css\n",
		"sw.js":                         "worker\n",
		"chunks/editor-AAAA1111.js":     "chunk\n",
		"chunks/editor-AAAA1111.js.map": "map\n",
		"chunks/history-BBBB2222.js":    "chunk\n",
		"index.html":                    "<!doctype html>\n",
		"manifest.json":                 "{}\n",
	})
	want := []string{"chunks/editor-AAAA1111.js", "chunks/history-BBBB2222.js"}
	if !slices.Equal(got.Assets, want) {
		t.Errorf("assets = %v, want %v", got.Assets, want)
	}
	if got.Stamp == "" {
		t.Error("stamp is empty, want a stamp over the names")
	}
}

// TestWritePrecacheManifest_StampTracksTheChunkSet: when sw.js is byte-identical the stamp
// is the only signal that the build moved.
func TestWritePrecacheManifest_StampTracksTheChunkSet(t *testing.T) {
	before := stampOf(t, map[string]string{
		"app.js":                    "entry\n",
		"chunks/editor-AAAA1111.js": "chunk\n",
	})
	renamed := stampOf(t, map[string]string{
		"app.js":                    "entry\n",
		"chunks/editor-CCCC3333.js": "chunk\n",
	})
	if before.Stamp == renamed.Stamp {
		t.Errorf("stamp %q survived a chunk rename", renamed.Stamp)
	}
	added := stampOf(t, map[string]string{
		"app.js":                     "entry\n",
		"chunks/editor-AAAA1111.js":  "chunk\n",
		"chunks/history-BBBB2222.js": "chunk\n",
	})
	if before.Stamp == added.Stamp {
		t.Errorf("stamp %q survived a second chunk arriving", added.Stamp)
	}
}

// TestWritePrecacheManifest_StampIgnoresAStableName: an app.js-only change must not move the stamp.
func TestWritePrecacheManifest_StampIgnoresAStableName(t *testing.T) {
	before := stampOf(t, map[string]string{
		"app.js":                    "entry v1\n",
		"chunks/editor-AAAA1111.js": "chunk\n",
	})
	after := stampOf(t, map[string]string{
		"app.js":                    "entry v2\n",
		"chunks/editor-AAAA1111.js": "chunk\n",
	})
	if before.Stamp != after.Stamp {
		t.Errorf("stamp moved from %q to %q for a name the cache never holds", before.Stamp, after.Stamp)
	}
}

// TestWritePrecacheManifest_NoChunksDirectory: no chunks yields an empty list, not JSON null.
func TestWritePrecacheManifest_NoChunksDirectory(t *testing.T) {
	dir := stageOut(t, map[string]string{
		"app.js":    "entry\n",
		"style.css": "css\n",
	})
	if err := writePrecacheManifest(nil); err != nil {
		t.Fatalf("writePrecacheManifest(nil) = %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, outDir, precacheName))
	if err != nil {
		t.Fatalf("read %s: %v", precacheName, err)
	}
	if !strings.Contains(string(body), `"assets":[]`) {
		t.Errorf("manifest = %s, want an empty assets list", body)
	}
}

// TestWritePrecacheManifest_LeavesOutOnDemandChunks: a chunk the page fetches only for a diagram is
// not fetched for every device at each deploy.
func TestWritePrecacheManifest_LeavesOutOnDemandChunks(t *testing.T) {
	dir := stageOut(t, map[string]string{
		"chunks/editor-AAAA1111.js": "chunk\n",
		"chunks/lazy-BBBB2222.js":   "pele\n",
	})
	if err := writePrecacheManifest(map[string]bool{"chunks/lazy-BBBB2222.js": true}); err != nil {
		t.Fatalf("writePrecacheManifest() = %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, outDir, precacheName))
	if err != nil {
		t.Fatalf("read %s: %v", precacheName, err)
	}
	var got precacheManifest
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal %s: %v", precacheName, err)
	}
	if want := []string{"chunks/editor-AAAA1111.js"}; !slices.Equal(got.Assets, want) {
		t.Errorf("assets = %v, want %v", got.Assets, want)
	}
}

// TestOnDemandChunks_OnlyAPurelyOnDemandChunk: a chunk mixing app code with pele stays precached.
func TestOnDemandChunks_OnlyAPurelyOnDemandChunk(t *testing.T) {
	meta := `{"outputs":{
		"static/chunks/lazy-AAAA1111.js":{"inputs":{"static-src/node_modules/pele/dist/esm/lazy.js":{}}},
		"static/chunks/lazy-AAAA1111.js.map":{"inputs":{}},
		"static/chunks/mixed-BBBB2222.js":{"inputs":{"static-src/node_modules/pele/dist/esm/core.js":{},"static-src/editor.ts":{}}},
		"static/chunks/peleish-CCCC3333.js":{"inputs":{"static-src/node_modules/pele-extra/index.js":{}}},
		"static/app.js":{"inputs":{"static-src/app.ts":{}}}
	}}`
	got, err := onDemandChunks(meta)
	if err != nil {
		t.Fatalf("onDemandChunks() = %v", err)
	}
	if want := map[string]bool{"chunks/lazy-AAAA1111.js": true}; !maps.Equal(got, want) {
		t.Errorf("onDemandChunks() = %v, want %v", got, want)
	}
	if _, err := onDemandChunks("{"); err == nil {
		t.Error("onDemandChunks(truncated metafile) = nil error, want one")
	}
}

// TestBundleScripts_ReportsTheChunkADynamicPeleImportEmits: the real esbuild metafile names the
// split-out pele chunk, and only it.
func TestBundleScripts_ReportsTheChunkADynamicPeleImportEmits(t *testing.T) {
	dir := stageScripts(t, "self.onconnect = () => {};\n")
	pele := filepath.Join(dir, srcDir, "node_modules", "pele")
	if err := os.MkdirAll(pele, 0o750); err != nil {
		t.Fatal(err)
	}
	pkg := `{"name":"pele","type":"module","exports":{"./lazy":"./lazy.js"}}`
	for name, body := range map[string]string{
		"package.json": pkg,
		"lazy.js":      "export const draw = () => 'svg';\n",
	} {
		if err := os.WriteFile(filepath.Join(pele, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app := "declare const __SSE_WORKER_URL__: string;\nconsole.log(__SSE_WORKER_URL__);\n" +
		"void import('pele/lazy').then((m) => console.log(m.draw()));\n"
	if err := os.WriteFile(filepath.Join(dir, srcDir, "app.ts"), []byte(app), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := bundleScripts(themeColors{})
	if err != nil {
		t.Fatalf("bundleScripts(themeColors{}) = %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("on-demand chunks = %v, want exactly the pele chunk", got)
	}
	for name := range got {
		body, err := os.ReadFile(filepath.Join(dir, outDir, filepath.FromSlash(name)))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if !strings.Contains(string(body), "svg") {
			t.Errorf("%s = %s, want the pele module's code", name, body)
		}
	}
}

// TestCleanOutputs_SweepsThePrecacheManifest: precache.json is build output; manifest.json beside it is not.
func TestCleanOutputs_SweepsThePrecacheManifest(t *testing.T) {
	dir := stageOut(t, map[string]string{
		precacheName:    `{"stamp":"stale","assets":[]}`,
		"manifest.json": `{"name":"marotte"}`,
	})
	if err := cleanOutputs(); err != nil {
		t.Fatalf("cleanOutputs() = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, outDir, precacheName)); !os.IsNotExist(err) {
		t.Errorf("static/%s still present, want it swept", precacheName)
	}
	if _, err := os.Stat(filepath.Join(dir, outDir, "manifest.json")); err != nil {
		t.Errorf("static/manifest.json was removed, want the committed asset untouched: %v", err)
	}
}

// stageScripts lays out the two script entries bundleScripts builds and chdirs to their
// parent. t.Chdir is process-wide: no caller may be parallel.
func stageScripts(t *testing.T, workerBody string) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, srcDir)
	for _, d := range []string{src, filepath.Join(dir, outDir)} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	app := "declare const __SSE_WORKER_URL__: string;\nconsole.log(__SSE_WORKER_URL__);\n"
	if err := os.WriteFile(filepath.Join(src, "app.ts"), []byte(app), 0o600); err != nil {
		t.Fatal(err)
	}
	writeWorker(t, dir, workerBody)
	t.Chdir(dir)
	return dir
}

func writeWorker(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, srcDir, "sse-worker.ts"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func workerChunks(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, outDir, "chunks"))
	if err != nil {
		t.Fatalf("read chunks: %v", err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "sse-worker-") && filepath.Ext(e.Name()) == ".js" {
			out = append(out, e.Name())
		}
	}
	return out
}

// TestBundleScripts_InjectsTheHashedWorkerURL: exactly one hashed worker under /chunks/,
// named by app.js; a source change moves the name and removes the old one.
func TestBundleScripts_InjectsTheHashedWorkerURL(t *testing.T) {
	dir := stageScripts(t, "self.onconnect = () => { console.log('one'); };\n")
	build := func() {
		if err := cleanOutputs(); err != nil {
			t.Fatalf("cleanOutputs() = %v", err)
		}
		if _, err := bundleScripts(themeColors{}); err != nil {
			t.Fatalf("bundleScripts(themeColors{}) = %v", err)
		}
	}
	build()
	first := workerChunks(t, dir)
	if len(first) != 1 {
		t.Fatalf("worker chunks after build = %q, want exactly one", first)
	}
	if !strings.HasPrefix(first[0], "sse-worker-") || first[0] == "sse-worker-.js" {
		t.Errorf("worker chunk = %q, want sse-worker-<hash>.js", first[0])
	}
	app, err := os.ReadFile(filepath.Join(dir, outDir, "app.js"))
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	want := `"/chunks/` + first[0] + `"`
	if !strings.Contains(string(app), want) {
		t.Errorf("app.js does not carry %s; body = %s", want, app)
	}

	writeWorker(t, dir, "self.onconnect = () => { console.log('two'); };\n")
	build()
	second := workerChunks(t, dir)
	if len(second) != 1 {
		t.Fatalf("worker chunks after rebuild = %q, want exactly one", second)
	}
	if second[0] == first[0] {
		t.Errorf("worker chunk after a source change = %q, want a different hash than %q", second[0], first[0])
	}
	app, err = os.ReadFile(filepath.Join(dir, outDir, "app.js"))
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	if !strings.Contains(string(app), `"/chunks/`+second[0]+`"`) {
		t.Errorf("app.js after rebuild does not carry the new worker name %q", second[0])
	}
}

// TestBundlePrepaint_EmitsAClassicScript: /prepaint.js must be one self-contained IIFE at a fixed name.
func TestBundlePrepaint_EmitsAClassicScript(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, srcDir)
	for _, d := range []string{src, filepath.Join(dir, outDir)} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"prepaint.ts": "import { marker } from \"./dep.js\";\ndocument.title = marker();\n",
		"dep.ts":      "export function marker(): string {\n  return \"prepaint-marker-7f3a\";\n}\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)

	if err := bundlePrepaint(themeColors{}); err != nil {
		t.Fatalf("bundlePrepaint(themeColors{}) = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, outDir, "chunks", "prepaint.js")); !os.IsNotExist(err) {
		t.Errorf("static/chunks/prepaint.js exists (err %v), want the fixed top-level name only", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, outDir, "prepaint.js"))
	if err != nil {
		t.Fatalf("read static/prepaint.js: %v", err)
	}
	code := string(body)
	iife := regexp.MustCompile(`^("use strict";)?\(\(\)=>\{[\s\S]*\}\)\(\);\n(//# sourceMappingURL=prepaint\.js\.map\n)?$`)
	if !iife.MatchString(code) {
		t.Errorf("static/prepaint.js is not one IIFE plus an optional sourcemap line:\n%s", code)
	}
	if regexp.MustCompile(`\bimport\s*[{("]|\bexport\s*[{*]|\brequire\(`).MatchString(code) {
		t.Errorf("static/prepaint.js still references a module instead of inlining it:\n%s", code)
	}
	if !strings.Contains(code, "prepaint-marker-7f3a") {
		t.Errorf("static/prepaint.js does not inline its dependency's marker:\n%s", code)
	}
}

// TestEmittedEntry_RefusesAnAmbiguousMetafile: two entry scripts, or none, are refused.
func TestEmittedEntry_RefusesAnAmbiguousMetafile(t *testing.T) {
	cases := map[string]string{
		"none": `{"outputs":{"static/chunks/x.js.map":{}}}`,
		"two": `{"outputs":{"static/chunks/a-1.js":{"entryPoint":"static-src/a.ts"},` +
			`"static/chunks/b-2.js":{"entryPoint":"static-src/b.ts"}}}`,
	}
	for name, meta := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := emittedEntry(meta); err == nil {
				t.Errorf("emittedEntry(%s) = %q, nil; want a refusal", name, got)
			}
		})
	}
	got, err := emittedEntry(`{"outputs":{"static/chunks/sse-worker-AB.js":{"entryPoint":"static-src/sse-worker.ts"},` +
		`"static/chunks/sse-worker-AB.js.map":{}}}`)
	if err != nil || got != "/chunks/sse-worker-AB.js" {
		t.Errorf("emittedEntry(one) = %q, %v; want /chunks/sse-worker-AB.js, nil", got, err)
	}
}

// fontBundleCSS is the shape css/00-fonts.css produces, mixed quoting included.
const fontBundleCSS = `@font-face{font-family:"Monaspace Neon NF";src:url("/vendor/fonts/MonaspaceNeonNF-Regular.woff2") format("woff2")}
@font-face{font-family:"Web Terminal Glyphs";src:url('/vendor/fonts/WebTerminalGlyphs.woff2');font-weight:400}
@font-face{font-family:"Web Terminal Glyphs";src:url('/vendor/fonts/WebTerminalGlyphs.woff2');font-weight:700}
`

func readBundle(t *testing.T, dir string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, outDir, "style.css"))
	if err != nil {
		t.Fatalf("Setup: read bundle: %v", err)
	}
	return string(body)
}

// TestFingerprintFonts_StampsEachFaceOnceAndRewritesTheBundle pins that a face named
// twice is renamed once, the licence file keeps its name, and no upstream spelling survives.
func TestFingerprintFonts_StampsEachFaceOnceAndRewritesTheBundle(t *testing.T) {
	dir := stageOut(t, map[string]string{
		"style.css": fontBundleCSS,
		"vendor/fonts/MonaspaceNeonNF-Regular.woff2": "wOF2-text",
		"vendor/fonts/WebTerminalGlyphs.woff2":       "wOF2-overlay",
		"vendor/fonts/MonaspaceNeonNF-LICENSE":       "OFL",
	})
	if err := fingerprintFonts(); err != nil {
		t.Fatalf("fingerprintFonts() = %v", err)
	}
	css := readBundle(t, dir)
	for _, upstream := range []string{"MonaspaceNeonNF-Regular.woff2", "WebTerminalGlyphs.woff2"} {
		if strings.Contains(css, fontURLPrefix+upstream) {
			t.Errorf("the bundle still names %s un-stamped, which would 404", upstream)
		}
	}
	fonts := filepath.Join(dir, outDir, "vendor", "fonts")
	entries, err := os.ReadDir(fonts)
	if err != nil {
		t.Fatalf("Setup: read fonts dir: %v", err)
	}
	var stamped, plain []string
	for _, e := range entries {
		if stampedFontName.MatchString(e.Name()) {
			stamped = append(stamped, e.Name())
			continue
		}
		plain = append(plain, e.Name())
	}
	if len(stamped) != 2 {
		t.Errorf("stamped %v, want the two faces renamed once each", stamped)
	}
	if !slices.Equal(plain, []string{"MonaspaceNeonNF-LICENSE"}) {
		t.Errorf("un-stamped %v, want only the licence text", plain)
	}
	for _, name := range stamped {
		if !strings.Contains(css, fontURLPrefix+name) {
			t.Errorf("the bundle does not name the stamped %s", name)
		}
	}
}

// TestFingerprintFonts_IsANoOpOnASecondRun pins that a repeat re-hashes the stamped face rather than reporting it missing.
func TestFingerprintFonts_IsANoOpOnASecondRun(t *testing.T) {
	dir := stageOut(t, map[string]string{
		"style.css":                                  fontBundleCSS,
		"vendor/fonts/WebTerminalGlyphs.woff2":       "wOF2-overlay",
		"vendor/fonts/MonaspaceNeonNF-Regular.woff2": "wOF2-text",
	})
	if err := fingerprintFonts(); err != nil {
		t.Fatalf("first fingerprintFonts() = %v", err)
	}
	first := readBundle(t, dir)
	if err := os.WriteFile(filepath.Join(dir, outDir, "style.css"), []byte(fontBundleCSS), 0o600); err != nil {
		t.Fatalf("Setup: rewrite bundle: %v", err)
	}
	if err := fingerprintFonts(); err != nil {
		t.Fatalf("second fingerprintFonts() = %v", err)
	}
	if second := readBundle(t, dir); second != first {
		t.Errorf("second pass produced a different bundle:\n%s\nwant:\n%s", second, first)
	}
}

// TestFingerprintFonts_SkipsAnUnfetchedTreeAndRefusesAHalfFetchedOne pins the asymmetry.
func TestFingerprintFonts_SkipsAnUnfetchedTreeAndRefusesAHalfFetchedOne(t *testing.T) {
	t.Run("no font tree", func(t *testing.T) {
		dir := stageOut(t, map[string]string{"style.css": fontBundleCSS})
		if err := fingerprintFonts(); err != nil {
			t.Fatalf("fingerprintFonts() = %v, want the unfetched tree skipped", err)
		}
		if css := readBundle(t, dir); css != fontBundleCSS {
			t.Errorf("the bundle was rewritten:\n%s\nwant it untouched", css)
		}
	})
	t.Run("a named face is missing", func(t *testing.T) {
		stageOut(t, map[string]string{
			"style.css":                            fontBundleCSS,
			"vendor/fonts/WebTerminalGlyphs.woff2": "wOF2-overlay",
		})
		// The message is asserted: hashFile also refuses an absent path, so an outcome-only check passes without this refusal.
		err := fingerprintFonts()
		if err == nil || !strings.Contains(err.Error(), "MonaspaceNeonNF-Regular.woff2, which the font tree does not hold") {
			t.Errorf("fingerprintFonts() = %v, want a refusal naming the absent face", err)
		}
	})
	t.Run("the bundle names no font", func(t *testing.T) {
		stageOut(t, map[string]string{"style.css": "body{color:red}\n"})
		if err := fingerprintFonts(); err == nil {
			t.Error("fingerprintFonts() = nil, want a refusal: a bundle naming no face is a broken CSS assembly")
		}
	})
	// 00-fonts.css names the path in prose; a scan matching it fails the build.
	t.Run("a prose mention is not a face", func(t *testing.T) {
		stageOut(t, map[string]string{
			"style.css": "/* Paths match what the Dockerfile writes into static/vendor/fonts/ and what\n" +
				"   the server serves; the overlay replaced /vendor/fonts/Iosevka.woff2 here. */\n" + fontBundleCSS,
			"vendor/fonts/WebTerminalGlyphs.woff2":       "wOF2-overlay",
			"vendor/fonts/MonaspaceNeonNF-Regular.woff2": "wOF2-text",
		})
		if err := fingerprintFonts(); err != nil {
			t.Errorf("fingerprintFonts() = %v, want the prose mentions ignored", err)
		}
	})
	// An unquoted url() may contain whitespace, so the name is bounded on both sides.
	t.Run("an unquoted url with whitespace", func(t *testing.T) {
		dir := stageOut(t, map[string]string{
			"style.css":                            "@font-face{src:url( /vendor/fonts/WebTerminalGlyphs.woff2 ) format(\"woff2\")}",
			"vendor/fonts/WebTerminalGlyphs.woff2": "wOF2-overlay",
		})
		if err := fingerprintFonts(); err != nil {
			t.Fatalf("fingerprintFonts() = %v", err)
		}
		css := readBundle(t, dir)
		if want := regexp.MustCompile(`url\( /vendor/fonts/WebTerminalGlyphs\.[0-9a-f]{8}\.woff2 \) format`); !want.MatchString(css) {
			t.Errorf("bundle = %s, want the face stamped with the surrounding whitespace intact", css)
		}
	})
	t.Run("a url names a path", func(t *testing.T) {
		stageOut(t, map[string]string{
			"style.css":                            `@font-face{src:url("/vendor/fonts/../../etc/passwd")}`,
			"vendor/fonts/WebTerminalGlyphs.woff2": "wOF2-overlay",
		})
		err := fingerprintFonts()
		if err == nil || !strings.Contains(err.Error(), "names a path") {
			t.Errorf("fingerprintFonts() = %v, want the path-shaped url refused", err)
		}
	})
}
