package buildstamp

import (
	"testing"
	"testing/fstest"
)

func TestRead_AnswersTheStampEncodeWrote(t *testing.T) {
	data, err := Encode("0123456789abcdef")
	if err != nil {
		t.Fatalf("Encode = %v", err)
	}
	got, err := Read(fstest.MapFS{Name: {Data: data}})
	if err != nil || got != "0123456789abcdef" {
		t.Errorf("Read = %q, %v; want the encoded stamp", got, err)
	}
}

func TestRead_AnswersEmptyForATreeWithNoBundle(t *testing.T) {
	got, err := Read(fstest.MapFS{"index.html": {Data: []byte("x")}})
	if err != nil || got != "" {
		t.Errorf("Read = %q, %v; want \"\", nil: a cold clone embeds no bundle", got, err)
	}
}

func TestRead_RefusesAMalformedFile(t *testing.T) {
	for name, body := range map[string]string{
		"not json":      `build`,
		"no build":      `{}`,
		"short":         `{"build":"0123"}`,
		"upper hex":     `{"build":"0123456789ABCDEF"}`,
		"not a string":  `{"build":12}`,
		"trailing text": `{"build":"0123456789abcdef0"}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Read(fstest.MapFS{Name: {Data: []byte(body)}})
			if err == nil {
				t.Errorf("Read(%s) = %q, nil; want an error", body, got)
			}
		})
	}
}

func TestEncode_RefusesAStampThatIsNotSixteenHex(t *testing.T) {
	for _, stamp := range []string{"", "0123456789abcde", "0123456789abcdeg", "0123456789ABCDEF"} {
		if _, err := Encode(stamp); err == nil {
			t.Errorf("Encode(%q) = nil error, want a refusal", stamp)
		}
	}
}
