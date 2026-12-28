package translate

import "testing"

// Kept in step with hidden-chars.test.ts, whose markHidden shows the same on the page.
func TestMarkHidden(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"plain text":                       {"rm -rf ./a\n\techo é 日本", "rm -rf ./a\n\techo é 日本"},
		"a zero-width space":               {"rm -rf a\u200bb", "rm -rf a<U+200B>b"},
		"a direction override":             {"\u202etxt.a\u202c", "<U+202E>txt.a<U+202C>"},
		"a soft hyphen and a word joiner":  {"a\u00adb\u2060c\ufeff", "a<U+00AD>b<U+2060>c<U+FEFF>"},
		"a space that is none to a shell":  {"rm -rf /tmp/a\u00a0/", "rm -rf /tmp/a<U+00A0>/"},
		"tag letters":                      {"ok\U000e0061\U000e007f", "ok<U+E0061><U+E007F>"},
		"a filler":                         {"a\u3164b", "a<U+3164>b"},
		"an escape and a bare return":      {"\x1b[2Kx\ry", "<U+001B>[2Kx<U+000D>y"},
		"an emoji with its colour":         {"echo ⚠\ufe0f done", "echo ⚠\ufe0f done"},
		"a joined emoji":                   {"👩\u200d💻 ❤\ufe0f\u200d🔥", "👩\u200d💻 ❤\ufe0f\u200d🔥"},
		"a colour selector on a letter":    {"a\ufe0fb", "a<U+FE0F>b"},
		"a joiner between letters":         {"a\u200db", "a<U+200D>b"},
		"a blank that counts as a symbol":  {"a\u2800b", "a<U+2800>b"},
		"a selector on a shell's own sign":  {"rm -rf ~\ufe0f/old", "rm -rf ~<U+FE0F>/old"},
		"a joiner after a stray selector":  {"a\ufe0f\u200d🔥", "a<U+FE0F><U+200D>🔥"},
		"a Windows line end":               {"rm a\r\n", "rm a<U+000D>\n"},
		"a second selector after an emoji": {"⚠\ufe0f\ufe0f", "⚠\ufe0f<U+FE0F>"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := markHidden(tc.in); got != tc.want {
				t.Errorf("markHidden(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
