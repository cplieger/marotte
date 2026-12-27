package preview

import (
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func TestExtractHint(t *testing.T) {
	type want struct {
		preset marotte.PreviewPreset
		width  int
		source marotte.PreviewHintSource
	}
	cases := []struct {
		name string
		in   string
		want *want
	}{
		{"phone", `<meta name="marotte-preview" content="phone">`, &want{preset: "phone", source: "meta"}},
		{"tablet any case", `<META NAME="Marotte-Preview" CONTENT=" TABLET ">`, &want{preset: "tablet", source: "meta"}},
		{"desktop", `<meta name="marotte-preview" content="desktop">`, &want{preset: "desktop", source: "meta"}},
		{"width", `<meta name="marotte-preview" content="1280">`, &want{width: 1280, source: "meta"}},
		{"clamped low", `<meta name="marotte-preview" content="100">`, &want{width: 200, source: "meta"}},
		{"clamped high", `<meta name="marotte-preview" content="9999">`, &want{width: 4096, source: "meta"}},
		{"garbage", `<meta name="marotte-preview" content="huge">`, nil},
		{"viewport width", `<meta name="viewport" content="initial-scale=1, width=1024">`, &want{width: 1024, source: "viewport"}},
		{"device-width", `<meta name="viewport" content="width=device-width">`, nil},
		{"absent", `<title>x</title>`, nil},
		{"marotte-preview wins", `<meta name="viewport" content="width=800"><meta name="marotte-preview" content="phone">`, &want{preset: "phone", source: "meta"}},
		{"after body ignored", `<body><meta name="marotte-preview" content="phone">`, nil},
	}
	for _, tc := range cases {
		t.Run(strings.ReplaceAll(tc.name, " ", "_"), func(t *testing.T) {
			got := extractHint([]byte(tc.in))
			switch {
			case tc.want == nil && got != nil:
				t.Errorf("extractHint(%q) = %+v, want nil", tc.in, *got)
			case tc.want != nil && got == nil:
				t.Errorf("extractHint(%q) = nil, want %+v", tc.in, *tc.want)
			case tc.want != nil && (got.Preset != tc.want.preset || int(got.Width) != tc.want.width || got.Source != tc.want.source):
				t.Errorf("extractHint(%q) = %+v, want %+v", tc.in, *got, *tc.want)
			}
		})
	}
}
