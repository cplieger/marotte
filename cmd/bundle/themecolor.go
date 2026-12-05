package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// themeColors is each theme's --c-bg-primary as sRGB hex, the form every theme-color reader parses.
type themeColors struct{ Dark, Light string }

const (
	// themeColorDarkDefine and themeColorLightDefine are the identifiers static-src/globals.d.ts declares.
	themeColorDarkDefine  = "__THEME_COLOR_DARK__"
	themeColorLightDefine = "__THEME_COLOR_LIGHT__"
	// darkThemeSelector and lightThemeSelector are the two rules of 01-tokens.css that declare
	// --c-bg-primary: the dark theme is :root's default, the light one overrides it.
	darkThemeSelector  = ":root"
	lightThemeSelector = `:root[data-theme="light"]`
	bgPrimaryProperty  = "--c-bg-primary"
)

var (
	// cssComment is stripped first: 01-tokens.css prose holds braces, semicolons and selector names.
	cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	oklchValue = regexp.MustCompile(`^oklch\(([0-9.]+)%\s+([0-9.]+)\s+([0-9.]+)deg\)$`)
)

// defines is the esbuild Define entries for both colours.
func (c themeColors) defines() map[string]string {
	return map[string]string{
		themeColorDarkDefine:  strconv.Quote(c.Dark),
		themeColorLightDefine: strconv.Quote(c.Light),
	}
}

// readThemeColors reads the one --c-bg-primary declared directly in `:root` (dark) and in
// `:root[data-theme="light"]` in the tokens file at path. A declaration anywhere else, another
// count, or a value that is not `oklch(L% C Hdeg)` is an error.
func readThemeColors(path string) (themeColors, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return themeColors{}, fmt.Errorf("theme colors: %w", err)
	}
	decls, err := bgPrimaryDecls(cssComment.ReplaceAllString(string(raw), ""))
	if err != nil {
		return themeColors{}, fmt.Errorf("theme colors: %s: %w", path, err)
	}
	dark, light := decls[darkThemeSelector], decls[lightThemeSelector]
	if len(dark) != 1 || len(light) != 1 {
		return themeColors{}, fmt.Errorf("theme colors: %s has %d dark and %d light %s declarations, want 1 each",
			path, len(dark), len(light), bgPrimaryProperty)
	}
	var colors themeColors
	if colors.Dark, err = oklchHex(dark[0]); err != nil {
		return themeColors{}, err
	}
	if colors.Light, err = oklchHex(light[0]); err != nil {
		return themeColors{}, err
	}
	return colors, nil
}

// bgPrimaryDecls maps each theme selector to the --c-bg-primary values declared directly in it. One
// under another selector or inside a conditional group (@media, @supports) is an error: CSS would
// apply it on some pages while the bundle kept the unconditional value. Strings are not scanned, so
// a brace inside one fails as unbalanced rather than misplacing a declaration.
func bgPrimaryDecls(css string) (map[string][]string, error) {
	decls := map[string][]string{}
	var blocks []string
	start := 0
	for i, c := range css {
		switch c {
		case '{':
			blocks = append(blocks, strings.TrimSpace(css[start:i]))
		case ';', '}':
			if err := addBgPrimaryDecl(decls, blocks, css[start:i]); err != nil {
				return nil, err
			}
			if c == '}' {
				if len(blocks) == 0 {
					return nil, errors.New("unbalanced braces")
				}
				blocks = blocks[:len(blocks)-1]
			}
		default:
			continue
		}
		start = i + 1
	}
	if len(blocks) != 0 {
		return nil, errors.New("unbalanced braces")
	}
	return decls, nil
}

// addBgPrimaryDecl records decl under its rule's selector when it declares --c-bg-primary.
func addBgPrimaryDecl(decls map[string][]string, blocks []string, decl string) error {
	name, value, ok := strings.Cut(decl, ":")
	if !ok || strings.TrimSpace(name) != bgPrimaryProperty {
		return nil
	}
	if len(blocks) == 0 {
		return fmt.Errorf("%s outside a rule", bgPrimaryProperty)
	}
	selector := blocks[len(blocks)-1]
	for _, outer := range blocks[:len(blocks)-1] {
		if !strings.HasPrefix(outer, "@layer") {
			return fmt.Errorf("%s in %q inside %q", bgPrimaryProperty, selector, outer)
		}
	}
	if selector != darkThemeSelector && selector != lightThemeSelector {
		return fmt.Errorf("%s in %q, want %s or %s", bgPrimaryProperty, selector, darkThemeSelector, lightThemeSelector)
	}
	decls[selector] = append(decls[selector], strings.TrimSpace(value))
	return nil
}

// oklchHex converts `oklch(L% C Hdeg)` to #rrggbb with the CSS Color 4 conversion
// (https://www.w3.org/TR/css-color-4/#color-conversion-code, Ottosson's OKLab matrices),
// clamping each channel to the sRGB gamut.
func oklchHex(value string) (string, error) {
	m := oklchValue.FindStringSubmatch(value)
	if m == nil {
		return "", fmt.Errorf("theme colors: %q is not oklch(L%% C Hdeg)", value)
	}
	var n [3]float64
	for i := range n {
		f, err := strconv.ParseFloat(m[i+1], 64)
		if err != nil {
			return "", fmt.Errorf("theme colors: %q: %w", value, err)
		}
		n[i] = f
	}
	lightness, chroma, hue := n[0]/100, n[1], n[2]*math.Pi/180
	a, b := chroma*math.Cos(hue), chroma*math.Sin(hue)

	l := cube(lightness + 0.3963377774*a + 0.2158037573*b)
	mm := cube(lightness - 0.1055613458*a - 0.0638541728*b)
	s := cube(lightness - 0.0894841775*a - 1.2914855480*b)
	linear := [3]float64{
		4.0767416621*l - 3.3077115913*mm + 0.2309699292*s,
		-1.2684380046*l + 2.6097574011*mm - 0.3413193965*s,
		-0.0041960863*l - 0.7034186147*mm + 1.7076147010*s,
	}
	var hex strings.Builder
	hex.WriteByte('#')
	for _, c := range linear {
		fmt.Fprintf(&hex, "%02x", int(math.Round(255*srgbGamma(min(max(c, 0), 1)))))
	}
	return hex.String(), nil
}

func cube(x float64) float64 { return x * x * x }

func srgbGamma(c float64) float64 {
	if c <= 0.0031308 {
		return 12.92 * c
	}
	return 1.055*math.Pow(c, 1/2.4) - 0.055
}
