package marotte

import (
	"strings"
	"testing"
)

// The cap counts UTF-16 code units, KAS's JS string length: an astral rune is two.
func TestCompactInstructionsValid(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		want bool
	}{
		{name: "4000 BMP runes", text: strings.Repeat("é", MaxCompactInstructionUnits), want: true},
		{name: "4001 BMP runes", text: strings.Repeat("é", MaxCompactInstructionUnits+1), want: false},
		{name: "2000 astral runes", text: strings.Repeat("😀", MaxCompactInstructionUnits/2), want: true},
		{name: "2001 astral runes", text: strings.Repeat("😀", MaxCompactInstructionUnits/2+1), want: false},
		{name: "empty", text: "", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CompactInstructionsValid(tc.text); got != tc.want {
				t.Errorf("CompactInstructionsValid(%d bytes) = %v, want %v", len(tc.text), got, tc.want)
			}
		})
	}
}
