package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const tokensPath = "../../static-src/css/01-tokens.css"

// The expected hex values are the CSS Color 4 OKLCH to sRGB conversion of the two declarations
// (https://www.w3.org/TR/css-color-4/#color-conversion-code), rounded per channel.
func TestThemeColors_FromTokens(t *testing.T) {
	got, err := readThemeColors(tokensPath)
	if err != nil {
		t.Fatalf("readThemeColors(%s) = %v", tokensPath, err)
	}
	want := themeColors{Dark: "#0a0a14", Light: "#f9fafd"}
	if got != want {
		t.Errorf("readThemeColors(%s) = %+v, want %+v", tokensPath, got, want)
	}
}

func TestThemeColors_Rejects(t *testing.T) {
	const light = ":root[data-theme=\"light\"] {\n"
	cases := map[string]string{
		"no light block":       ":root {\n  --c-bg-primary: oklch(15% 0.022 283.9deg);\n}\n",
		"no dark declaration":  ":root {\n}\n" + light + "  --c-bg-primary: oklch(98.5% 0.005 283.9deg);\n}\n",
		"a non-oklch value":    ":root {\n  --c-bg-primary: #0a0a14;\n}\n" + light + "  --c-bg-primary: oklch(98.5% 0.005 283.9deg);\n}\n",
		"a third declaration":  ":root {\n  --c-bg-primary: oklch(15% 0.022 283.9deg);\n}\n" + light + "  --c-bg-primary: oklch(98.5% 0.005 283.9deg);\n  --c-bg-primary: oklch(90% 0.005 283.9deg);\n}\n",
		"an unparseable value": ":root {\n  --c-bg-primary: oklch(15% 0.0.22 283.9deg);\n}\n" + light + "  --c-bg-primary: oklch(98.5% 0.005 283.9deg);\n}\n",
		"a suffixed name":      ":root {\n  --c-bg-primary: oklch(15% 0.022 283.9deg);\n}\n" + light + "  --unused--c-bg-primary: oklch(98.5% 0.005 283.9deg);\n}\n",
		"another selector":     ":root {\n  --c-bg-primary: oklch(15% 0.022 283.9deg);\n}\n" + light + "}\n.panel {\n  --c-bg-primary: oklch(98.5% 0.005 283.9deg);\n}\n",
		"a nested rule":        ":root {\n  --c-bg-primary: oklch(15% 0.022 283.9deg);\n}\n" + light + "  --c-bg-primary: oklch(98.5% 0.005 283.9deg);\n}\n@media (width <= 48rem) {\n  :root {\n    --c-bg-primary: oklch(20% 0.022 283.9deg);\n  }\n}\n",
		"a stray brace":        ":root {\n  --c-bg-primary: oklch(15% 0.022 283.9deg);\n}\n}\n" + light + "  --c-bg-primary: oklch(98.5% 0.005 283.9deg);\n}\n",
		"an unclosed block":    ":root {\n  --c-bg-primary: oklch(15% 0.022 283.9deg);\n}\n" + light + "  --c-bg-primary: oklch(98.5% 0.005 283.9deg);\n",
	}
	for name, css := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tokens.css")
			if err := os.WriteFile(path, []byte(css), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, err := readThemeColors(path); err == nil {
				t.Errorf("readThemeColors = %+v, nil; want an error", got)
			}
		})
	}
}

// index.html and manifest.json are hand-authored and never rewritten by the bundler, so their dark
// fallback is a copy of the dark token that this test keeps in step.
func TestThemeColors_StaticCopiesMatchToken(t *testing.T) {
	colors, err := readThemeColors(tokensPath)
	if err != nil {
		t.Fatalf("readThemeColors(%s) = %v", tokensPath, err)
	}

	html, err := os.ReadFile("../../static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	metas := regexp.MustCompile(`<meta name="theme-color"[^>]*>`).FindAllString(string(html), -1)
	if len(metas) != 1 {
		t.Fatalf("index.html has %d theme-color metas, want 1: %q", len(metas), metas)
	}
	if !strings.Contains(metas[0], `content="`+colors.Dark+`"`) {
		t.Errorf("index.html theme-color meta %s, want content %q (the dark --c-bg-primary)", metas[0], colors.Dark)
	}

	raw, err := os.ReadFile("../../static/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		ThemeColor      string `json:"theme_color"`
		BackgroundColor string `json:"background_color"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.ThemeColor != colors.Dark || manifest.BackgroundColor != colors.Dark {
		t.Errorf("manifest.json theme_color %q, background_color %q; want both %q (the dark --c-bg-primary)",
			manifest.ThemeColor, manifest.BackgroundColor, colors.Dark)
	}
}

func TestBundleScripts_InjectsTheThemeColorsIntoTheApp(t *testing.T) {
	dir := stageScripts(t, "self.onconnect = () => {};\n")
	writeSource(t, dir, "app.ts", "declare const __THEME_COLOR_DARK__: string;\n"+
		"declare const __THEME_COLOR_LIGHT__: string;\n"+
		"document.title = __THEME_COLOR_DARK__ + __THEME_COLOR_LIGHT__;\n")

	if _, err := bundleScripts(themeColors{Dark: "#123456", Light: "#abcdef"}); err != nil {
		t.Fatalf("bundleScripts() = %v", err)
	}
	code, err := os.ReadFile(filepath.Join(dir, outDir, "app.js"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"#123456", "#abcdef"} {
		if !strings.Contains(string(code), want) {
			t.Errorf("static/app.js lacks %s:\n%s", want, code)
		}
	}
	if strings.Contains(string(code), "__THEME_COLOR_") {
		t.Errorf("static/app.js still names a theme-color define:\n%s", code)
	}
}

func TestBundlePrepaint_InjectsTheThemeColors(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{filepath.Join(dir, srcDir), filepath.Join(dir, outDir)} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	body := "declare const __THEME_COLOR_DARK__: string;\ndeclare const __THEME_COLOR_LIGHT__: string;\n" +
		"document.title = __THEME_COLOR_DARK__ + __THEME_COLOR_LIGHT__;\n"
	if err := os.WriteFile(filepath.Join(dir, srcDir, "prepaint.ts"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	if err := bundlePrepaint(themeColors{Dark: "#123456", Light: "#abcdef"}); err != nil {
		t.Fatalf("bundlePrepaint() = %v", err)
	}
	code, err := os.ReadFile(filepath.Join(dir, outDir, "prepaint.js"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"#123456", "#abcdef"} {
		if !strings.Contains(string(code), want) {
			t.Errorf("static/prepaint.js lacks %s:\n%s", want, code)
		}
	}
	if strings.Contains(string(code), "__THEME_COLOR_") {
		t.Errorf("static/prepaint.js still names a theme-color define:\n%s", code)
	}
}
