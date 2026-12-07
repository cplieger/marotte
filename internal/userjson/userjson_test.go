package userjson

import (
	"bytes"
	"errors"
	"testing"
)

func TestBody(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "a mark before an object", in: "\xEF\xBB\xBF{\"a\":1}", want: `{"a":1}`},
		{name: "a mark alone", in: "\xEF\xBB\xBF", want: ""},
		// Python's utf-8-sig decodes one mark; the second is content.
		{name: "two marks keep the second", in: "\xEF\xBB\xBF\xEF\xBB\xBF{}", want: "\xEF\xBB\xBF{}"},
		{name: "no mark", in: `{"a":1}`, want: `{"a":1}`},
		{name: "a mark after whitespace is content", in: " \xEF\xBB\xBF{}", want: " \xEF\xBB\xBF{}"},
		{name: "a partial mark is content", in: "\xEF\xBB{}", want: "\xEF\xBB{}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Body([]byte(tt.in))
			if err != nil || string(got) != tt.want {
				t.Errorf("Body(%q) = %q, %v; want %q, nil", tt.in, got, err, tt.want)
			}
		})
	}
}

func TestBody_NoMarkIsTheSameSlice(t *testing.T) {
	in := []byte(`{"a":1}`)
	if got, err := Body(in); err != nil || len(got) != len(in) || &got[0] != &in[0] {
		t.Errorf("Body copied or changed a slice with no mark: %q", got)
	}
}

func TestBody_NamesWideEncodings(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		family string
	}{
		{name: "UTF-16LE mark", in: "\xFF\xFE{\x00}\x00", family: "UTF-16"},
		{name: "UTF-16BE mark", in: "\xFE\xFF\x00{\x00}", family: "UTF-16"},
		{name: "UTF-32LE mark", in: "\xFF\xFE\x00\x00{\x00\x00\x00", family: "UTF-32"},
		{name: "UTF-32BE mark", in: "\x00\x00\xFE\xFF\x00\x00\x00{", family: "UTF-32"},
		{name: "unmarked UTF-16LE", in: "{\x00\"\x00a\x00\"\x00", family: "UTF-16"},
		{name: "unmarked UTF-16BE", in: "\x00{\x00\"\x00a\x00\"", family: "UTF-16"},
		{name: "unmarked UTF-32LE", in: "{\x00\x00\x00\"\x00\x00\x00", family: "UTF-32"},
		{name: "unmarked UTF-32BE", in: "\x00\x00\x00{\x00\x00\x00\"", family: "UTF-32"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Body([]byte(tt.in))
			var enc *EncodingError
			if !errors.As(err, &enc) {
				t.Fatalf("Body(%q) = %q, %v; want an *EncodingError", tt.in, got, err)
			}
			if enc.Family != tt.family {
				t.Errorf("Family = %q, want %q", enc.Family, tt.family)
			}
			if want := "it is saved as " + tt.family + "; re-save it as UTF-8"; err.Error() != want {
				t.Errorf("Error() = %q, want %q", err.Error(), want)
			}
		})
	}
}

func TestBody_UTF8AndBOMStayReadable(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain object", in: `{"a":1}`, want: `{"a":1}`},
		{name: "BOM before an object", in: "\xEF\xBB\xBF{\"a\":1}", want: `{"a":1}`},
		{name: "leading whitespace", in: "\n  {\"a\":1}", want: "\n  {\"a\":1}"},
		{name: "short object", in: "{}", want: "{}"},
		{name: "empty", in: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Body([]byte(tt.in))
			if err != nil || string(got) != tt.want {
				t.Errorf("Body(%q) = %q, %v; want %q, nil", tt.in, got, err, tt.want)
			}
		})
	}
}

func TestEmpty(t *testing.T) {
	tests := []struct {
		name string
		in   []byte
		want bool
	}{
		{name: "nothing", in: nil, want: true},
		{name: "RFC 8259 whitespace", in: []byte(" \t\n\r"), want: true},
		{name: "vertical tab is not JSON whitespace", in: []byte("\v"), want: false},
		{name: "form feed is not JSON whitespace", in: []byte("\f"), want: false},
		{name: "a document", in: []byte(" {} "), want: false},
		{name: "a mark is not whitespace", in: []byte("\xEF\xBB\xBF"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Empty(bytes.Clone(tt.in)); got != tt.want {
				t.Errorf("Empty(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}
