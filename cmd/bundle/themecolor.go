package main

import (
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
	// lightThemeSelector opens the light block of 01-tokens.css; every declaration before it is dark.
	lightThemeSelector = `:root[data-theme="light"]`
)

var (
	// cssComment is stripped first: 01-tokens.css names the light selector in prose.
	cssComment    = regexp.MustCompile(`(?s)/\*.*?\*/`)
	bgPrimaryDecl = regexp.MustCompile(`--c-bg-primary:\s*([^;]+);`)
	oklchValue    = regexp.MustCompile(`^oklch\(([0-9.]+)%\s+([0-9.]+)\s+([0-9.]+)deg\)$`)
)

// defines is the esbuild Define entries for both colours.
func (c themeColors) defines() map[string]string {
	return map[string]string{
		themeColorDarkDefine:  strconv.Quote(c.Dark),
		themeColorLightDefine: strconv.Quote(c.Light),
	}
}

// readThemeColors reads the one --c-bg-primary declaration on each side of the light block in the
// tokens file at path. Any other count, or a value that is not `oklch(L% C Hdeg)`, is an error.
func readThemeColors(path string) (themeColors, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return themeColors{}, fmt.Errorf("theme colors: %w", err)
	}
	css := cssComment.ReplaceAllString(string(raw), "")
	split := strings.Index(css, lightThemeSelector)
	if split < 0 {
		return themeColors{}, fmt.Errorf("theme colors: %s has no %s block", path, lightThemeSelector)
	}
	var dark, light []string
	for _, m := range bgPrimaryDecl.FindAllStringSubmatchIndex(css, -1) {
		value := strings.TrimSpace(css[m[2]:m[3]])
		if m[0] < split {
			dark = append(dark, value)
		} else {
			light = append(light, value)
		}
	}
	if len(dark) != 1 || len(light) != 1 {
		return themeColors{}, fmt.Errorf("theme colors: %s has %d dark and %d light --c-bg-primary declarations, want 1 each",
			path, len(dark), len(light))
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
