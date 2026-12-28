package logsafe

import (
	"strings"
	"testing"
)

const sentinel = "S3NT1NEL"

func TestCredentials_RedactsEveryShape(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "json_fragment_array", in: `"headers":{"x-api-key":["S3NT1NEL"]}`, want: `"headers":{"x-api-key":[REDACTED]}`},
		{name: "json_document_array", in: `{"headers":{"x-api-key":["S3NT1NEL","b"]},"n":1}`, want: `{"headers":{"x-api-key":"[REDACTED]"},"n":1}`},
		{name: "json_document_object", in: `{"auth":{"password":{"v":"S3NT1NEL"}}}`, want: `{"auth":{"password":"[REDACTED]"}}`},
		{name: "json_document_array_of_objects", in: `[{"token":"S3NT1NEL"},{"note":"keep"}]`, want: `[{"token":"[REDACTED]"},{"note":"keep"}]`},
		{name: "json_document_string_leaf", in: `{"msg":"Authorization: Bearer S3NT1NEL"}`, want: `{"msg":"Authorization: Bearer [REDACTED]"}`},
		{name: "json_document_null_kept", in: `{"token":null,"password":""}`, want: `{"token":null,"password":""}`},
		{
			name: "json_line_redacted_once_in_text", in: "Cookie: a=S3NT1NEL\n{\"msg\":\"Authorization: Bearer S3NT1NEL\"}\nnext",
			want: "Cookie: [REDACTED]\n{\"msg\":\"Authorization: Bearer [REDACTED]\"}\nnext",
		},
		{name: "json_line_in_text", in: "starting\n  {\"apiKey\": \"S3NT1NEL\"}\ndone", want: "starting\n  {\"apiKey\": \"[REDACTED]\"}\ndone"},
		{name: "form_feed_ends_a_query_value", in: "&token=S3NT1NEL\f\"", want: "&token=[REDACTED]\f\""},
		{name: "form_feed_in_a_query_value", in: "?token=S3NT1NEL\fS3NT1NEL&n=1", want: "?token=[REDACTED]&n=1"},
		{name: "vertical_tab_in_and_after_a_query_value", in: "?token=S3NT1NEL\vS3NT1NEL\v\"", want: "?token=[REDACTED]\v\""},
		{name: "vertical_tab_before_a_quoted_value", in: "&token=\v\"S3NT1NEL", want: "&token=\v\"[REDACTED]"},
		{name: "form_feed_before_a_quoted_value", in: "&token=\f\"S3NT1NEL", want: "&token=\f\"[REDACTED]"},
		{name: "no_break_space_before_a_quoted_value", in: "&token=\u00a0\"S3NT1NEL", want: "&token=\u00a0\"[REDACTED]"},
		{name: "unicode_blanks_around_the_separator", in: "apiKey\u2009:\u0085\u202f\"S3NT1NEL\"", want: "apiKey\u2009:\u0085\u202f\"[REDACTED]\""},
		{name: "single_quoted", in: `{'x-api-key': 'S3NT1NEL', 'n': 1}`, want: `{'x-api-key': '[REDACTED]', 'n': 1}`},
		{name: "camel_case_name", in: `{"apiKey":"S3NT1NEL"`, want: `{"apiKey":"[REDACTED]"`},
		{name: "whole_word_token", in: `"token":"S3NT1NEL"`, want: `"token":"[REDACTED]"`},
		{name: "whole_word_password", in: `"password":"S3NT1NEL"`, want: `"password":"[REDACTED]"`},
		{name: "escaped_json_in_text", in: `body={\"accessToken\":\"S3NT1NEL\"}`, want: `body={\"accessToken\":\"[REDACTED]\"}`},
		{name: "cookie_to_line_end", in: "Cookie: a=S3NT1NEL&b=S3NT1NEL\nnext", want: "Cookie: [REDACTED]\nnext"},
		{name: "url_userinfo_token_name", in: "https://token:S3NT1NEL@host/repo", want: "https://host/repo"},
		{name: "sort_key_readable", in: "sort_key: 42 and more", want: "sort_key: 42 and more"},
		{name: "token_count_readable", in: `{"token_count":3}`, want: `{"token_count":3}`},
		{name: "monkey_readable", in: "monkey: banana", want: "monkey: banana"},
		{name: "auth_scheme_kept", in: "Authorization: Bearer S3NT1NEL", want: "Authorization: Bearer [REDACTED]"},
		{name: "auth_bare_token_then_text", in: "Authorization: ghp_S3NT1NEL was rejected", want: "Authorization: [REDACTED]"},
		{name: "auth_scheme_token_then_text", in: "Authorization: Bearer S3NT1NEL was rejected", want: "Authorization: [REDACTED]"},
		{name: "auth_json_token_then_text", in: `{"authorization":"sk-S3NT1NEL trailing"}`, want: `{"authorization":"[REDACTED]"}`},
		{name: "json_number_out_of_range", in: `{"n":1e999999,"token":"S3NT1NEL"}`, want: `{"n":1e999999,"token":"[REDACTED]"}`},
		{name: "json_line_number_out_of_range", in: "x\n{\"n\":1e999999,\"token\":\"S3NT1NEL\"}", want: "x\n{\"n\":1e999999,\"token\":\"[REDACTED]\"}"},
		{name: "query_quoted_value", in: `?token="S3NT1NEL"&x=1`, want: `?token="[REDACTED]"&x=1`},
		{name: "query_escaped_quoted_value", in: `?token=\"S3NT1NEL\"&x=1`, want: `?token=\"[REDACTED]\"&x=1`},
		{name: "query_backslash_value", in: `?token=\S3NT1NEL&x=1`, want: `?token=[REDACTED]&x=1`},
		{name: "vendor_key", in: "x STRIPE_KEY=S3NT1NEL", want: "x STRIPE_KEY=[REDACTED]"},
		{name: "json_line_inside_open_secret", in: "secret=[\n{\"v\":\"S3NT1NEL\"}\n]\nnext", want: "secret=[REDACTED]\nnext"},
		{name: "json_line_after_closed_secret", in: "secret=[1]\n{\"token\":\"S3NT1NEL\"}", want: "secret=[REDACTED]\n{\"token\":\"[REDACTED]\"}"},
		{name: "json_lines_inside_nested_open_secret", in: "secret=[\n[1,\n{\"v\":\"S3NT1NEL\"}\n]]\n{\"token\":\"S3NT1NEL\"}", want: "secret=[REDACTED]\n{\"token\":\"[REDACTED]\"}"},
		{name: "secret_opened_after_one_closed_on_its_line", in: "secret=[1,\n2] token={\n{\"v\":\"S3NT1NEL\"}\n}\nnext", want: "secret=[REDACTED] token=[REDACTED]\nnext"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := Credentials(tt.in)
			if got != tt.want {
				t.Errorf("Credentials(%q)\n got: %q\nwant: %q", tt.in, got, tt.want)
			}
			if twice := Credentials(got); twice != got {
				t.Errorf("Credentials not idempotent on %q: second call = %q", got, twice)
			}
		})
	}
}

func TestSecretName(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"Authorization": true, "Proxy-Authorization": true, "Set-Cookie": true, "x-api-key": true, "X-Gitlab-Token": true,
		"KIRO_API_KEY": true, "apiKey": true, "APIKey": true, "accessToken": true, "client_secret": true,
		"passwd": true, "refresh_token": true, "private_key": true, "aws.credentials": true,
		"STRIPE_KEY": true, "OPENAI_KEY": true, "X-Functions-Key": true,
		"sort_key": false, "primary_key": false, "token_count": false, "key": false, "monkey": false, "": false,
	} {
		if got := SecretName(name); got != want {
			t.Errorf("SecretName(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestCredentials_JudgesANameAsItReads pins that a secret name spelled with default-ignorable or full-width runes is
// redacted as its plain spelling, and that the text around the value keeps its bytes.
func TestCredentials_JudgesANameAsItReads(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "zero_width_space_in_name", in: "pass\u200bword=S3NT1NEL", want: "pass\u200bword=[REDACTED]"},
		{name: "word_joiner_in_name", in: "pass\u2060word: S3NT1NEL", want: "pass\u2060word: [REDACTED]"},
		{name: "grapheme_joiner_in_name", in: "pass\u034fword=S3NT1NEL", want: "pass\u034fword=[REDACTED]"},
		{name: "mongolian_separator_in_name", in: "pass\u180eword=S3NT1NEL", want: "pass\u180eword=[REDACTED]"},
		{name: "variation_selector_supplement_in_name", in: "api\U000E0100_key=S3NT1NEL", want: "api\U000E0100_key=[REDACTED]"},
		{name: "ignorable_before_separator", in: "password\u200b=S3NT1NEL", want: "password\u200b=[REDACTED]"},
		{name: "full_width_colon", in: "password\uff1aS3NT1NEL", want: "password\uff1a[REDACTED]"},
		{name: "full_width_equals", in: "API_TOKEN\uff1d S3NT1NEL", want: "API_TOKEN\uff1d [REDACTED]"},
		{name: "full_width_name", in: "\uff50\uff41\uff53\uff53\uff57\uff4f\uff52\uff44=S3NT1NEL", want: "\uff50\uff41\uff53\uff53\uff57\uff4f\uff52\uff44=[REDACTED]"},
		{name: "ideographic_space_around_separator", in: "token\u3000\uff1a\u3000S3NT1NEL", want: "token\u3000\uff1a\u3000[REDACTED]"},
		{name: "full_width_authorization_keeps_scheme", in: "\uff21uthorization: Bearer S3NT1NEL", want: "\uff21uthorization: Bearer [REDACTED]"},
		{name: "json_key_full_width", in: `{"\uff50assword":"S3NT1NEL"}`, want: `{"\uff50assword":"[REDACTED]"}`},
		{name: "json_key_zero_width", in: "{\"pass\u200bword\":\"S3NT1NEL\"}", want: "{\"pass\u200bword\":\"[REDACTED]\"}"},
		{
			name: "full_width_quotes",
			in:   "\uff02\uff50\uff41\uff53\uff53\uff57\uff4f\uff52\uff44\uff02\uff1a\uff02S3NT1NEL\uff02",
			want: "\uff02\uff50\uff41\uff53\uff53\uff57\uff4f\uff52\uff44\uff02\uff1a[REDACTED]",
		},
		{name: "url_userinfo_behind_ignorable", in: "https:/\u200b/user:S3NT1NEL@host/r", want: "https:/\u200b/host/r"},
		{name: "full_width_sort_key_readable", in: "\uff53\uff4f\uff52\uff54\uff3f\uff4b\uff45\uff59\uff1d42", want: "\uff53\uff4f\uff52\uff54\uff3f\uff4b\uff45\uff59\uff1d42"},
		{name: "lone_ignorable_name_readable", in: "\u200b=keep", want: "\u200b=keep"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := Credentials(tt.in)
			if got != tt.want {
				t.Errorf("Credentials(%q)\n got: %q\nwant: %q", tt.in, got, tt.want)
			}
			if twice := Credentials(got); twice != got {
				t.Errorf("Credentials not idempotent on %q: second call = %q", got, twice)
			}
		})
	}
}

func TestSecretName_ReadsANameAsItReads(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"pass\u200bword": true, "\uff50\uff41\uff53\uff53\uff57\uff4f\uff52\uff44": true, "API\uff3fKEY": true,
		"access\u00adToken": true,
		"\uff53\uff4f\uff52\uff54\uff3f\uff4b\uff45\uff59": false, "\u200b": false,
	} {
		if got := SecretName(name); got != want {
			t.Errorf("SecretName(%q) = %v, want %v", name, got, want)
		}
	}
}

// fuzzShapes are the shapes a secret reaches a log in; each holds one %s for the name and one for the value.
var fuzzShapes = []string{
	"%s: %s", "%s=%s", "%s = %s", `"%s":"%s"`, `"%s": ["%s"]`, `'%s': '%s'`, `\"%s\":\"%s\"`,
	`{"%s":{"v":["%s"]}}`, `[{"%s":"%s"}]`, "?%s=%s&x=1", `"%s":["a","%s"]`,
	"%s: %s trailing", `{"n":1e999999,"%s":"%s"}`, `?%s="%s"&x=1`, `?%s=\"%s\"&x=1`,
	"%s\uff1a%s", "%s\uff1d %s", "%s\u200b=%s",
}

var fuzzNames = []string{
	"Authorization", "Cookie", "x-api-key", "apiKey", "token", "password", "client_secret", "KIRO_API_KEY", "STRIPE_KEY",
	"pass\u200bword", "\uff54\uff4f\uff4b\uff45\uff4e", "api\u034f_key",
}

// FuzzCredentials_PlantedSecretNeverSurvives plants the sentinel as a secret-named value in every shape, nested in
// random JSON wrappers between arbitrary text, and asserts it never survives.
func FuzzCredentials_PlantedSecretNeverSurvives(f *testing.F) {
	for shape := range fuzzShapes {
		for name := range fuzzNames {
			f.Add(uint8(shape), uint8(name), uint8(0), "", "")
		}
	}
	f.Add(uint8(4), uint8(2), uint8(3), "fatal: ", "")
	f.Add(uint8(0), uint8(1), uint8(1), "line\n", "\nnext")
	f.Add(uint8(0), uint8(0), uint8(0), "", " was rejected")
	f.Fuzz(func(t *testing.T, shape, name, nesting uint8, prefix, suffix string) {
		if strings.Contains(prefix+suffix, sentinel) {
			return
		}
		n := fuzzNames[int(name)%len(fuzzNames)]
		body := strings.Replace(strings.Replace(fuzzShapes[int(shape)%len(fuzzShapes)], "%s", n, 1), "%s", sentinel, 1)
		for i := range int(nesting % 5) {
			if i%2 == 0 {
				body = `{"wrap":` + body + `}`
			} else {
				body = "[" + body + "]"
			}
		}
		in := prefix + " " + body + suffix
		got := Credentials(in)
		if strings.Contains(got, sentinel) {
			t.Errorf("Credentials(%q) = %q: the planted secret survived", in, got)
		}
		if twice := Credentials(got); twice != got {
			t.Errorf("Credentials not idempotent: f(%q) = %q, f(f(x)) = %q", in, got, twice)
		}
	})
}
