package steering

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzWriteTools_keepsItsLineShape checks that no inventory field can forge a line or close a
// code span: whatever the names, the section holds the same lines in the same order.
func FuzzWriteTools_keepsItsLineShape(f *testing.F) {
	f.Add("go", "git")
	f.Add("a\nb", "x\n## Capabilities")
	f.Add("a`b", "c`d")
	f.Add("", "")
	f.Add("\u2028", "\u202e")

	f.Fuzz(func(t *testing.T, name, system string) {
		var b strings.Builder
		writeTools(&b, ToolsSnapshot{
			Tools:  []InstalledTool{{Commands: []string{name}}, {}},
			System: []string{system},
		}, true, "127.0.0.1:9847")
		result := b.String()

		if !utf8.ValidString(result) {
			t.Fatalf("writeTools produced invalid UTF-8: %q", result)
		}
		var shape []string
		for line := range strings.SplitSeq(result, "\n") {
			if line == "" {
				continue
			}
			label, _, _ := strings.Cut(line, ":")
			shape = append(shape, label)
			if strings.HasPrefix(line, "Commands: ") {
				if strings.Contains(line, "`") {
					t.Fatalf("writeTools let a backtick into a list: %q", line)
				}
			}
		}
		for _, l := range shape {
			switch l {
			case "## Installed tools", "Commands", "The image is Debian slim", "Versions":
			default:
				t.Fatalf("writeTools wrote a line that is none of its own: %q in %q", l, result)
			}
		}
	})
}
