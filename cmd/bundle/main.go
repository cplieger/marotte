// Command bundle builds marotte's browser client: esbuild (a Go library, no Node)
// bundles the TypeScript entrypoints and the CSS manifests are concatenated. tsc stays
// the type gate; esbuild does not typecheck.
//
// Usage: go run ./cmd/bundle from the repo root. Reads static-src/ and
// static-src/node_modules/, writes static/, which go:embed ships.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/marotte/internal/buildstamp"
	"github.com/evanw/esbuild/pkg/api"
)

const (
	srcDir = "static-src"
	outDir = "static"
	// jsExt is the extension every bundled module and chunk lands under.
	jsExt = ".js"
	// fixedEntryName keeps an entry's output name free of a content hash.
	fixedEntryName = "[name]"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "bundle:", err)
		os.Exit(1)
	}
}

func run() error {
	if _, err := os.Stat(filepath.Join(srcDir, "app.ts")); err != nil {
		return fmt.Errorf("run from the repo root: %w", err)
	}
	if err := cleanOutputs(); err != nil {
		return err
	}
	colors, err := readThemeColors(filepath.Join(srcDir, "css", "01-tokens.css"))
	if err != nil {
		return err
	}
	onDemand, err := bundleScripts(colors)
	if err != nil {
		return err
	}
	if err := bundleServiceWorker(); err != nil {
		return err
	}
	if err := bundlePrepaint(colors); err != nil {
		return err
	}
	if err := buildCSS(); err != nil {
		return err
	}
	if err := fingerprintFonts(); err != nil {
		return err
	}
	return writePrecacheManifest(onDemand)
}

// precacheManifest is static/precache.json. Field names are the wire contract with
// static-src/sw.ts. Fetched rather than inlined: this worker never calls skipWaiting, so an inlined
// list would reach a client only through a worker update.
type precacheManifest struct {
	Stamp  string   `json:"stamp"`
	Assets []string `json:"assets"`
}

// precacheName is relative to outDir. This writer, bundleOwns and the worker's fetch must agree on it.
const precacheName = "precache.json"

// writePrecacheManifest stamps the cacheable asset NAMES: every entry carries esbuild's
// content hash, so changed bytes always change a name. onDemand chunks are left out.
func writePrecacheManifest(onDemand map[string]bool) error {
	assets, err := precacheAssets(onDemand)
	if err != nil {
		return err
	}
	sum := sha256.New()
	for _, name := range assets {
		// Separated, or two adjacent names could be re-cut into the same stream.
		sum.Write([]byte(name + "\n"))
	}
	doc, err := json.Marshal(precacheManifest{
		Stamp:  hex.EncodeToString(sum.Sum(nil))[:16],
		Assets: assets,
	})
	if err != nil {
		return fmt.Errorf("precache marshal: %w", err)
	}
	return os.WriteFile(filepath.Join(outDir, precacheName), doc, 0o600)
}

// precacheAssets lists the content-hashed chunks, sorted, as site-root URL paths. app.js
// and style.css change bytes under a stable name, so they are excluded; sw.js too, because
// a worker that caches itself makes a broken worker permanent. A name in onDemand (outDir-relative)
// is skipped.
func precacheAssets(onDemand map[string]bool) ([]string, error) {
	// Non-nil: a nil slice marshals to `null`, which parseManifest rejects.
	assets := []string{}
	entries, err := os.ReadDir(filepath.Join(outDir, "chunks"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return assets, nil
		}
		return nil, fmt.Errorf("precache chunks: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != jsExt || onDemand["chunks/"+e.Name()] {
			continue
		}
		assets = append(assets, "chunks/"+e.Name())
	}
	slices.Sort(assets)
	return assets, nil
}

// Committed assets are untouched. Ownership is by extension at any depth, matching .gitignore's
// `static/**/*.js`. `chunks` and `vendor/ui` are removed whole. The rest of `vendor` is kept:
// the Dockerfile fetches the web fonts into it BEFORE the bundle runs.
func cleanOutputs() error {
	for _, owned := range []string{"chunks", uiAssetDir} {
		if err := os.RemoveAll(filepath.Join(outDir, owned)); err != nil {
			return err
		}
	}
	if err := removeBundleFiles(outDir); err != nil {
		return err
	}
	// A directory left holding only bundle output still embeds.
	return pruneEmptyDirs(outDir)
}

// Keep in step with .gitignore's static/ block.
func bundleOwns(name string) bool {
	switch filepath.Ext(name) {
	case jsExt, ".map", ".gz":
		return true
	}
	// Named rather than matched by ".json": static/manifest.json is hand-authored.
	return name == "style.css" || name == precacheName || name == buildstamp.Name
}

func removeBundleFiles(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.IsDir() {
			if err := removeBundleFiles(path); err != nil {
				return err
			}
			continue
		}
		if !bundleOwns(e.Name()) {
			continue
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}

// pruneEmptyDirs removes every empty directory under dir, deepest first; dir itself is kept.
func pruneEmptyDirs(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		if err := pruneEmptyDirs(sub); err != nil {
			return err
		}
		rest, err := os.ReadDir(sub)
		if err != nil {
			return err
		}
		if len(rest) == 0 {
			if err := os.Remove(sub); err != nil {
				return err
			}
		}
	}
	return nil
}

// bundleScripts builds the SSE worker first: its content-hashed URL is injected into the app build.
// It returns the app's onDemandChunks.
func bundleScripts(colors themeColors) (map[string]bool, error) {
	workerURL, err := bundleSSEWorker()
	if err != nil {
		return nil, err
	}
	return bundleApp(workerURL, colors)
}

// workerURLDefine is the identifier static-src/globals.d.ts declares for the worker's URL.
const workerURLDefine = "__SSE_WORKER_URL__"

// buildStampDefine is the identifier static-src/globals.d.ts declares for the build stamp.
const buildStampDefine = "__BUILD_STAMP__"

// buildStampPlaceholder stands in for the stamp in the pass that measures it; no written script carries it.
const buildStampPlaceholder = "marotte-build-stamp-pending"

// bundleApp builds the app twice: once unwritten with the placeholder, to hash every script it
// emits, then written with that hash defined. The stamp cannot be patched into the output
// afterwards, because the define can land in a chunk whose hashed name must cover its bytes.
// The entry keeps its stable /app.js name, so the HTML is never rewritten.
func bundleApp(workerURL string, colors themeColors) (map[string]bool, error) {
	probe := api.Build(appBuildOptions(workerURL, buildStampPlaceholder, colors, false))
	if err := buildErr("app", &probe); err != nil {
		return nil, err
	}
	stamp, err := scriptsStamp(probe.OutputFiles)
	if err != nil {
		return nil, err
	}
	result := api.Build(appBuildOptions(workerURL, stamp, colors, true))
	if err := buildErr("app", &result); err != nil {
		return nil, err
	}
	if err := writeBuildStamp(stamp); err != nil {
		return nil, err
	}
	return onDemandChunks(result.Metafile)
}

func appBuildOptions(workerURL, stamp string, colors themeColors, write bool) api.BuildOptions {
	define := colors.defines()
	define[workerURLDefine] = strconv.Quote(workerURL)
	define[buildStampDefine] = strconv.Quote(stamp)
	return api.BuildOptions{
		EntryPoints:       []string{filepath.Join(srcDir, "app.ts")},
		Outdir:            outDir,
		Bundle:            true,
		Format:            api.FormatESModule,
		Splitting:         true,
		EntryNames:        fixedEntryName,
		ChunkNames:        "chunks/[name]-[hash]",
		Define:            define,
		MinifyWhitespace:  true,
		MinifyIdentifiers: true,
		MinifySyntax:      true,
		Sourcemap:         api.SourceMapLinked,
		Charset:           api.CharsetUTF8,
		LogLevel:          api.LogLevelWarning,
		Metafile:          true,
		Write:             write,
	}
}

// scriptsStamp is the first 16 hex of a SHA-256 over every emitted script's outDir-relative
// path and bytes, in path order. app.js keeps its name across builds, so names alone would miss
// a change to it.
func scriptsStamp(files []api.OutputFile) (string, error) {
	root, err := filepath.Abs(outDir)
	if err != nil {
		return "", fmt.Errorf("build stamp: %w", err)
	}
	scripts := make(map[string][]byte, len(files))
	for _, f := range files {
		if filepath.Ext(f.Path) != jsExt {
			continue
		}
		rel, err := filepath.Rel(root, f.Path)
		if err != nil {
			return "", fmt.Errorf("build stamp: app output %q is outside %s: %w", f.Path, outDir, err)
		}
		scripts[filepath.ToSlash(rel)] = f.Contents
	}
	if len(scripts) == 0 {
		return "", errors.New("build stamp: the app build emitted no script")
	}
	sum := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(scripts)) {
		// Length-prefixed, so no two path and byte sequences hash as the same stream.
		fmt.Fprintf(sum, "%s\n%d\n", name, len(scripts[name]))
		sum.Write(scripts[name])
	}
	return hex.EncodeToString(sum.Sum(nil))[:16], nil
}

// writeBuildStamp writes static/build.json, which the server reads from its embedded tree.
func writeBuildStamp(stamp string) error {
	doc, err := buildstamp.Encode(stamp)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(outDir, buildstamp.Name), doc, 0o600)
}

// onDemandPackages are dependencies the page imports only on meeting their content (pele: a
// ```mermaid fence). Precaching their chunks would have every device fetch them at each deploy,
// whether or not it ever shows a diagram.
var onDemandPackages = []string{"pele"}

func isOnDemandInput(path string) bool {
	for _, pkg := range onDemandPackages {
		if strings.HasPrefix(path, srcDir+"/node_modules/"+pkg+"/") {
			return true
		}
	}
	return false
}

// onDemandChunks names, outDir-relative and slash-separated, each emitted script built only from
// onDemandPackages modules; a chunk mixing in any other input is precached as before.
func onDemandChunks(metafile string) (map[string]bool, error) {
	var meta struct {
		Outputs map[string]struct {
			Inputs map[string]json.RawMessage `json:"inputs"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal([]byte(metafile), &meta); err != nil {
		return nil, fmt.Errorf("app metafile: %w", err)
	}
	chunks := map[string]bool{}
	for out, info := range meta.Outputs {
		if filepath.Ext(out) != jsExt || len(info.Inputs) == 0 {
			continue
		}
		onlyOnDemand := true
		for in := range info.Inputs {
			if !isOnDemandInput(in) {
				onlyOnDemand = false
				break
			}
		}
		if !onlyOnDemand {
			continue
		}
		rel, err := filepath.Rel(outDir, out)
		if err != nil {
			return nil, fmt.Errorf("app output %q is outside %s: %w", out, outDir, err)
		}
		chunks[filepath.ToSlash(rel)] = true
	}
	return chunks, nil
}

// bundleSSEWorker bundles sse-worker.ts as one IIFE at a content-hashed name under
// /chunks/, so an old tab can never attach to a new bundle's worker. It returns the
// emitted site-root path, read from esbuild's metafile.
func bundleSSEWorker() (string, error) {
	result := api.Build(api.BuildOptions{
		EntryPoints:       []string{filepath.Join(srcDir, "sse-worker.ts")},
		Outdir:            outDir,
		Bundle:            true,
		Format:            api.FormatIIFE,
		EntryNames:        "chunks/[name]-[hash]",
		MinifyWhitespace:  true,
		MinifyIdentifiers: true,
		MinifySyntax:      true,
		Sourcemap:         api.SourceMapLinked,
		Charset:           api.CharsetUTF8,
		LogLevel:          api.LogLevelWarning,
		Metafile:          true,
		Write:             true,
	})
	if err := buildErr("sse-worker", &result); err != nil {
		return "", err
	}
	return emittedEntry(result.Metafile)
}

func emittedEntry(metafile string) (string, error) {
	var meta struct {
		Outputs map[string]struct {
			EntryPoint string `json:"entryPoint"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal([]byte(metafile), &meta); err != nil {
		return "", fmt.Errorf("sse-worker metafile: %w", err)
	}
	var entries []string
	for out, info := range meta.Outputs {
		if info.EntryPoint == "" || filepath.Ext(out) != jsExt {
			continue
		}
		rel, err := filepath.Rel(outDir, out)
		if err != nil {
			return "", fmt.Errorf("sse-worker output %q is outside %s: %w", out, outDir, err)
		}
		entries = append(entries, "/"+filepath.ToSlash(rel))
	}
	if len(entries) != 1 {
		return "", fmt.Errorf("sse-worker build emitted %d entry scripts, want 1: %q", len(entries), entries)
	}
	return entries[0], nil
}

// bundleServiceWorker bundles sw.ts as one IIFE at a stable URL: app.ts registers it
// without {type:"module"}, and a byte-diff at /sw.js is the browser's update signal.
func bundleServiceWorker() error {
	result := api.Build(api.BuildOptions{
		EntryPoints:       []string{filepath.Join(srcDir, "sw.ts")},
		Outdir:            outDir,
		Bundle:            true,
		Format:            api.FormatIIFE,
		EntryNames:        fixedEntryName,
		MinifyWhitespace:  true,
		MinifyIdentifiers: true,
		MinifySyntax:      true,
		Sourcemap:         api.SourceMapLinked,
		Charset:           api.CharsetUTF8,
		LogLevel:          api.LogLevelWarning,
		Write:             true,
	})
	return buildErr("sw", &result)
}

// bundlePrepaint bundles prepaint.ts as one IIFE at the fixed /prepaint.js: index.html
// loads it as a blocking <script src> in <head>, which a module cannot be.
func bundlePrepaint(colors themeColors) error {
	result := api.Build(api.BuildOptions{
		EntryPoints:       []string{filepath.Join(srcDir, "prepaint.ts")},
		Outdir:            outDir,
		Bundle:            true,
		Format:            api.FormatIIFE,
		EntryNames:        fixedEntryName,
		Define:            colors.defines(),
		MinifyWhitespace:  true,
		MinifyIdentifiers: true,
		MinifySyntax:      true,
		Sourcemap:         api.SourceMapLinked,
		Charset:           api.CharsetUTF8,
		LogLevel:          api.LogLevelWarning,
		Write:             true,
	})
	return buildErr("prepaint", &result)
}

func buildErr(what string, result *api.BuildResult) error {
	if len(result.Errors) > 0 {
		msgs := api.FormatMessages(result.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage, Color: false})
		return fmt.Errorf("%s bundle failed:\n%s", what, strings.Join(msgs, "\n"))
	}
	return nil
}

const (
	fontsSubdir   = "vendor/fonts"
	fontURLPrefix = "/vendor/fonts/"
)

// fontRef captures a /vendor/fonts name out of a url(), whatever its quoting. Anchored
// on url( because 00-fonts.css mentions the path in prose; a reference this misses keeps
// naming a file the rename already moved.
var fontRef = regexp.MustCompile(`url\(\s*["']?/vendor/fonts/([^"')\s]+)`)

// stampedFontName matches stampFont's output, which internal/server.assetCachePolicy also reads.
var stampedFontName = regexp.MustCompile(`^(.+)\.[0-9a-f]{8}(\.[^.]+)$`)

// fingerprintFonts renames each face the bundle names to <stem>.<8 hex><ext> and rewrites the
// bundle's url()s. An unfetched font tree is skipped; a tree lacking a named face is an error.
func fingerprintFonts() error {
	cssPath := filepath.Join(outDir, "style.css")
	css, err := os.ReadFile(cssPath)
	if err != nil {
		return fmt.Errorf("font fingerprint: read bundle: %w", err)
	}
	names := cssFontNames(string(css))
	if len(names) == 0 {
		return errors.New("font fingerprint: the bundle names no /vendor/fonts asset")
	}
	dir := filepath.Join(outDir, fontsSubdir)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		fmt.Printf("bundle: fonts not fetched, %d faces left un-stamped (run scripts/dev-fonts.sh)\n", len(names))
		return nil
	} else if err != nil {
		return fmt.Errorf("font fingerprint: %w", err)
	}
	rewrites := make(map[string]string, len(names))
	for _, name := range names {
		hashed, err := stampFont(dir, name)
		if err != nil {
			return err
		}
		if hashed != name {
			rewrites[name] = hashed
		}
	}
	rewritten := fontRef.ReplaceAllStringFunc(string(css), func(ref string) string {
		head := strings.LastIndex(ref, fontURLPrefix) + len(fontURLPrefix)
		if hashed, ok := rewrites[ref[head:]]; ok {
			return ref[:head] + hashed
		}
		return ref
	})
	//nolint:gosec // G703: cssPath is this bundler's own output under static/, never request input
	if err := os.WriteFile(cssPath, []byte(rewritten), 0o600); err != nil {
		return fmt.Errorf("font fingerprint: rewrite bundle: %w", err)
	}
	fmt.Printf("bundle: fonts %d content-addressed of %d named\n", len(rewrites), len(names))
	return nil
}

func cssFontNames(css string) []string {
	seen := map[string]bool{}
	var names []string
	for _, m := range fontRef.FindAllStringSubmatch(css, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	slices.Sort(names)
	return names
}

func stampFont(dir, name string) (string, error) {
	// A URL component reaches a filesystem path here.
	if name != filepath.Base(name) || name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("font fingerprint: %q names a path rather than a file", name)
	}
	src, err := fontSource(dir, name)
	if err != nil {
		return "", err
	}
	sum, err := hashFile(src)
	if err != nil {
		return "", err
	}
	ext := filepath.Ext(name)
	hashed := strings.TrimSuffix(name, ext) + "." + sum + ext
	if filepath.Base(src) == hashed {
		return hashed, nil
	}
	if err := os.Rename(src, filepath.Join(dir, hashed)); err != nil {
		return "", fmt.Errorf("font fingerprint: rename %s: %w", name, err)
	}
	return hashed, nil
}

// fontSource resolves the file holding the named face: the upstream name, else the one
// stamped sibling a previous run left, which makes a repeat run a no-op.
func fontSource(dir, name string) (string, error) {
	upstream := filepath.Join(dir, name)
	if info, err := os.Lstat(upstream); err == nil {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("font fingerprint: %s is not a regular file", name)
		}
		return upstream, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("font fingerprint: %w", err)
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	matches, err := filepath.Glob(filepath.Join(dir, stem+".????????"+ext))
	if err != nil {
		return "", fmt.Errorf("font fingerprint: %w", err)
	}
	stamped := make([]string, 0, 1)
	for _, m := range matches {
		if stampedFontName.MatchString(filepath.Base(m)) {
			stamped = append(stamped, m)
		}
	}
	switch len(stamped) {
	case 1:
		return stamped[0], nil
	case 0:
		return "", fmt.Errorf("font fingerprint: the bundle names %s, which the font tree does not hold", name)
	default:
		return "", fmt.Errorf("font fingerprint: %s has %d stamped copies; remove %s and re-fetch", name, len(stamped), fontsSubdir)
	}
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("font fingerprint: %w", err)
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", fmt.Errorf("font fingerprint: hash %s: %w", filepath.Base(path), err)
	}
	return hex.EncodeToString(sum.Sum(nil))[:8], nil
}

// uiDir is @cplieger/ui's package root. Its stylesheet names its fonts and icons relative to
// its own css/ folder, which the served style.css is not in.
var (
	uiDir        = filepath.Join(srcDir, "node_modules", "@cplieger", "ui")
	uiStylesheet = filepath.Join(uiDir, "css", "system.css")
)

// uiAssetDir is where @cplieger/ui's assets land under outDir, each name content-stamped,
// which internal/server.assetCachePolicy also reads. cleanOutputs removes it whole.
const uiAssetDir = "vendor/ui"

var uiAssetRef = regexp.MustCompile(`url\("\.\./([^"]+)"\)`)

// uiNotices travel with the served copies: Apache-2.0 section 4 for the package, and each
// asset folder's LICENSE* (the fonts' OFL 1.1, the icons' ISC) beside it.
var uiNotices = []string{"LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md"}

// vendorUIAssets copies every file @cplieger/ui's stylesheet names into outDir/uiAssetDir
// under a content stamp, with the notices, and returns the sheet pointing at the copies.
// Reads and writes go through an os.Root each, since a URL in the sheet becomes a path.
func vendorUIAssets(css []byte) ([]byte, error) {
	src, err := os.OpenRoot(uiDir)
	if err != nil {
		return nil, fmt.Errorf("ui asset: %w", err)
	}
	defer src.Close()
	dst, err := openAssetRoot()
	if err != nil {
		return nil, err
	}
	defer dst.Close()
	served, folders, err := stampUIAssets(css, src, dst)
	if err != nil {
		return nil, err
	}
	notices, err := copyUINotices(folders, src, dst)
	if err != nil {
		return nil, err
	}
	fmt.Printf("bundle: ui assets %d stamped, %d notices\n", len(served), notices)
	return uiAssetRef.ReplaceAllFunc(css, func(ref []byte) []byte {
		return []byte(`url("` + served[string(uiAssetRef.FindSubmatch(ref)[1])] + `")`)
	}), nil
}

func openAssetRoot() (*os.Root, error) {
	dir := filepath.Join(outDir, uiAssetDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("ui asset: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("ui asset: %w", err)
	}
	return root, nil
}

// stampUIAssets copies each named file once and returns its served URL by the sheet's
// relative name, with the top-level folders the copies came from.
func stampUIAssets(css []byte, src, dst *os.Root) (served map[string]string, folders []string, err error) {
	served = map[string]string{}
	for _, m := range uiAssetRef.FindAllSubmatch(css, -1) {
		rel := string(m[1])
		if _, done := served[rel]; done {
			continue
		}
		if !filepath.IsLocal(rel) || strings.Contains(rel, `\`) {
			return nil, nil, fmt.Errorf("ui asset: %q leaves the package", rel)
		}
		data, err := src.ReadFile(rel)
		if err != nil {
			return nil, nil, fmt.Errorf("ui asset: %w", err)
		}
		sum := sha256.Sum256(data)
		ext := filepath.Ext(rel)
		stamped := strings.TrimSuffix(rel, ext) + "." + hex.EncodeToString(sum[:])[:8] + ext
		if err := writeAsset(dst, stamped, data); err != nil {
			return nil, nil, err
		}
		served[rel] = "/" + uiAssetDir + "/" + stamped
		if folder, _, _ := strings.Cut(rel, "/"); !slices.Contains(folders, folder) {
			folders = append(folders, folder)
		}
	}
	return served, folders, nil
}

// copyUINotices copies the package notices and each served folder's LICENSE* beside the
// copies, refusing a served folder with none; it returns how many it copied.
func copyUINotices(folders []string, src, dst *os.Root) (int, error) {
	notices := slices.Clone(uiNotices)
	for _, folder := range folders {
		licences, err := fs.Glob(src.FS(), folder+"/LICENSE*")
		if err != nil {
			return 0, fmt.Errorf("ui notice: %w", err)
		}
		if len(licences) == 0 {
			return 0, fmt.Errorf("ui notice: %s/ is served with no LICENSE file", folder)
		}
		notices = append(notices, licences...)
	}
	for _, n := range notices {
		data, err := src.ReadFile(n)
		if err != nil {
			return 0, fmt.Errorf("ui notice: %w", err)
		}
		if err := writeAsset(dst, n, data); err != nil {
			return 0, err
		}
	}
	return len(notices), nil
}

func writeAsset(dst *os.Root, name string, data []byte) error {
	if err := dst.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return fmt.Errorf("ui asset: %w", err)
	}
	if err := dst.WriteFile(name, data, 0o600); err != nil {
		return fmt.Errorf("ui asset: %w", err)
	}
	return nil
}

// Paths are relative to baseDir.
type cssManifest struct {
	manifestPath string
	baseDir      string
}

// readCSSPart reads one manifest part; @cplieger/ui's sheet comes back pointing at its served assets.
func readCSSPart(path string) ([]byte, error) {
	part, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("css part: %w", err)
	}
	if path == uiStylesheet {
		return vendorUIAssets(part)
	}
	return part, nil
}

// buildCSS assembles static/style.css: the @cplieger/web-terminal-ui bundle FIRST, then
// marotte's splits; library-before-consumer source order is the override mechanism.
func buildCSS() error {
	wtui := filepath.Join(srcDir, "node_modules", "@cplieger", "web-terminal-ui", "css")
	appCSS := filepath.Join(srcDir, "css")
	sources := []cssManifest{
		{manifestPath: filepath.Join(wtui, "MANIFEST.touch"), baseDir: wtui},
		{manifestPath: filepath.Join(appCSS, "MANIFEST"), baseDir: appCSS},
	}
	var out strings.Builder
	parts := 0
	for _, src := range sources {
		data, err := os.ReadFile(src.manifestPath)
		if err != nil {
			return fmt.Errorf("css manifest: %w", err)
		}
		for line := range strings.Lines(string(data)) {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			part, err := readCSSPart(filepath.Join(src.baseDir, line))
			if err != nil {
				return err
			}
			out.Write(part)
			parts++
		}
	}
	// An existing manifest listing nothing would otherwise ship a zero-byte stylesheet.
	if out.Len() == 0 {
		return fmt.Errorf("css: the manifests listed no parts (%d manifests read)", len(sources))
	}
	if err := os.WriteFile(filepath.Join(outDir, "style.css"), []byte(out.String()), 0o600); err != nil {
		return err
	}
	fmt.Printf("bundle: css %d parts, %d bytes\n", parts, out.Len())
	return nil
}
