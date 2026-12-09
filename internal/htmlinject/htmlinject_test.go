package htmlinject

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestOffset(t *testing.T) {
	cases := []struct{ name, in, before string }{
		{"after head with attrs", `<!doctype html><html><head lang="x"><title>t</title>`, `<!doctype html><html><head lang="x">`},
		{"head after a leading comment", `<!-- c --><head><meta>`, `<!-- c --><head>`},
		{"uppercase head", `<!DOCTYPE html><HEAD><title>`, `<!DOCTYPE html><HEAD>`},
		{"html with no head", `<!doctype html><html lang="en"><body>x`, `<!doctype html><html lang="en">`},
		{"doctype only", `<!doctype html><p>x`, `<!doctype html>`},
		{"nothing", `<p>hello`, ``},
		{"head in a comment is not a head", `<!doctype html><!-- <head> --><p>x`, `<!doctype html>`},
		{"head in a script string is not a head", `<!doctype html><script>"<head>"</script><head>`, `<!doctype html>`},
		{"head in an attribute is not a head", `<!doctype html><div title="<head>"><head>`, `<!doctype html>`},
		{"body before head", `<!doctype html><html><body><head>`, `<!doctype html><html>`},
		{"BOM before doctype", "\ufeff<!doctype html><head>", "\ufeff<!doctype html><head>"},
		{"late doctype after a long comment", "<!--" + strings.Repeat("x", 70<<10) + "--><!doctype html><p>", "<!--" + strings.Repeat("x", 70<<10) + "--><!doctype html>"},
		{"head past 64 KiB", "<!doctype html><!--" + strings.Repeat("y", 70<<10) + "--><head>", "<!doctype html><!--" + strings.Repeat("y", 70<<10) + "--><head>"},
		{"text before a doctype", "junk<!doctype html><p>", "junk<!doctype html>"},
	}
	for _, tc := range cases {
		t.Run(strings.ReplaceAll(tc.name, " ", "_"), func(t *testing.T) {
			if got := Offset([]byte(tc.in)); got != len(tc.before) {
				t.Errorf("Offset(%.40q) = %d, want %d", tc.in, got, len(tc.before))
			}
		})
	}
}

func TestInsert(t *testing.T) {
	in := `<!doctype html><head><title>t</title></head><body><script>1</script></body>`
	got := string(Insert([]byte(in), "<script>x</script>"))
	want := `<!doctype html><head><script>x</script><title>t</title></head><body><script>1</script></body>`
	if got != want {
		t.Errorf("Insert = %q, want %q", got, want)
	}
}

func FuzzInsert(f *testing.F) {
	for _, s := range []string{"", "<!doctype html><head>", "<p>x<!doctype html>", "<!--x--><html><head>", "\ufeff<HEAD>"} {
		f.Add(s)
	}
	const script = "<script>s</script>"
	f.Fuzz(func(t *testing.T, in string) {
		off := Offset([]byte(in))
		out := Insert([]byte(in), script)
		if string(out[:off]) != in[:off] || string(out[off:off+len(script)]) != script || string(out[off+len(script):]) != in[off:] {
			t.Fatalf("Insert(%q) changed the document", in)
		}
		z := html.NewTokenizer(strings.NewReader(in))
		pos := 0
		for tt := z.Next(); tt != html.ErrorToken; tt = z.Next() {
			pos += len(z.Raw())
			if tt == html.DoctypeToken && pos > off {
				t.Fatalf("Insert(%q) put the script at %d, before a doctype ending at %d", in, off, pos)
			}
		}
	})
}
