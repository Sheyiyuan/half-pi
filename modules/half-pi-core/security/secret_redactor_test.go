package security

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
)

func TestValidateSecretName(t *testing.T) {
	valid := []string{"ab", "github_token", "deploy-ssh-key-1", "a" + strings.Repeat("b", 63)}
	for _, name := range valid {
		if err := ValidateSecretName(name); err != nil {
			t.Errorf("ValidateSecretName(%q) unexpected error: %v", name, err)
		}
	}
	invalid := []string{"", "a", "A_token", "1token", "_token", "-token", "has.dot", "has space", "a" + strings.Repeat("b", 64)}
	for _, name := range invalid {
		if err := ValidateSecretName(name); err == nil {
			t.Errorf("ValidateSecretName(%q) expected error, got nil", name)
		}
	}
}

func TestValidateSecretHandle(t *testing.T) {
	name, err := ValidateSecretHandle("vault:github_token")
	if err != nil || name != "github_token" {
		t.Fatalf("ValidateSecretHandle valid = (%q, %v), want (github_token, nil)", name, err)
	}
	for _, bad := range []string{"", "github_token", "vault:", "vault:A", "secret:github_token"} {
		if _, err := ValidateSecretHandle(bad); err == nil {
			t.Errorf("ValidateSecretHandle(%q) expected error, got nil", bad)
		}
	}
}

func TestValidateSecretEnvName(t *testing.T) {
	valid := []string{"GH_TOKEN", "SSH_KEY_PATH", "_PRIVATE_1", "a"}
	for _, env := range valid {
		if err := ValidateSecretEnvName(env); err != nil {
			t.Errorf("ValidateSecretEnvName(%q) unexpected error: %v", env, err)
		}
	}
	invalid := []string{
		"", "1BAD", "FOO-BAR", "FOO BAR",
		"PATH", "path",
		"LD_PRELOAD", "ld_preload", "LD_LIBRARY_PATH", "LD_AUDIT", "LD_DEBUG",
		"DYLD_INSERT_LIBRARIES", "dyld_library_path",
		"NODE_OPTIONS", "PYTHONPATH", "PYTHONSTARTUP", "PERL5OPT", "RUBYOPT",
		"BASH_ENV", "ENV", "IFS", "GCONV_PATH", "HOSTALIASES", "LOCALDOMAIN",
		"HALF_PI_VAULT_KEY", "half_pi_hand_application_key", "HAND_TOKEN",
	}
	for _, env := range invalid {
		if err := ValidateSecretEnvName(env); err == nil {
			t.Errorf("ValidateSecretEnvName(%q) expected error, got nil", env)
		}
	}
}

func TestSecretRedactorVariants(t *testing.T) {
	rawVal := "ghp_Secret+Value/With=Chars!\n"
	trimmedVal := strings.TrimSpace(rawVal)
	redactor := NewSecretRedactor([]RedactionSecret{
		{Name: "short", Value: []byte("12345")}, // < 6 bytes: ignored
		{Name: "gh_tok", Value: []byte(rawVal)},
	})

	cases := []struct {
		name  string
		input string
	}{
		{"raw", "before " + rawVal + " after"},
		{"trimmed", "token=" + trimmedVal + " ok"},
		{"std_b64", "b64=" + base64.StdEncoding.EncodeToString([]byte(trimmedVal))},
		{"raw_b64", "rawb64=" + base64.RawStdEncoding.EncodeToString([]byte(trimmedVal))},
		{"url_b64", "urlb64=" + base64.URLEncoding.EncodeToString([]byte(trimmedVal))},
		{"raw_url_b64", "rawurlb64=" + base64.RawURLEncoding.EncodeToString([]byte(trimmedVal))},
		{"query_escape", "q=" + url.QueryEscape(trimmedVal)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := redactor.RedactString(tc.input)
			if !strings.Contains(got, "***REDACTED:gh_tok***") {
				t.Fatalf("expected redaction placeholder in %q", got)
			}
			if strings.Contains(got, trimmedVal) {
				t.Fatalf("raw secret leaked in %q", got)
			}
		})
	}

	// Short secret (< 6 bytes) must not be redacted.
	if got := redactor.RedactString("12345"); got != "12345" {
		t.Fatalf("short secret was unexpectedly redacted: %q", got)
	}
}

func TestSecretRedactorLongestFirst(t *testing.T) {
	redactor := NewSecretRedactor([]RedactionSecret{
		{Name: "short_sec", Value: []byte("abcdef")},
		{Name: "long_sec", Value: []byte("abcdefghijkl")},
	})
	got := redactor.RedactString("val=abcdefghijkl!")
	if got != "val=***REDACTED:long_sec***!" {
		t.Fatalf("got %q, want longest secret replacement", got)
	}
}

func TestStreamRedactorChunkBoundaries(t *testing.T) {
	secret := "s3cr3t_t0k3n_987654"
	b64 := base64.StdEncoding.EncodeToString([]byte(secret))
	redactor := NewSecretRedactor([]RedactionSecret{
		{Name: "api_key", Value: []byte(secret)},
	})

	full := "前缀-中文-" + secret + "-中间-" + b64 + "-后缀"
	for _, chunkSize := range []int{1, 2, 3, 5, 7, 13, 64} {
		stream := redactor.NewStream()
		var out strings.Builder
		for i := 0; i < len(full); i += chunkSize {
			end := min(i+chunkSize, len(full))
			part := stream.Write(full[i:end])
			if strings.Contains(part, secret) || strings.Contains(part, b64) {
				t.Fatalf("chunkSize=%d leaked secret in intermediate chunk %q", chunkSize, part)
			}
			out.WriteString(part)
		}
		out.WriteString(stream.Flush())
		got := out.String()
		want := "前缀-中文-***REDACTED:api_key***-中间-***REDACTED:api_key***-后缀"
		if got != want {
			t.Fatalf("chunkSize=%d got %q, want %q", chunkSize, got, want)
		}
	}
}

func TestStreamRedactorRetainsOnlyPossibleSecretPrefix(t *testing.T) {
	redactor := NewSecretRedactor([]RedactionSecret{
		{Name: "short", Value: []byte("abc123")},
		{Name: "long", Value: []byte("abc123xyz")},
	})
	stream := redactor.NewStream()
	if got := stream.Write("前缀 abc123"); got != "前缀 " {
		t.Fatalf("nonsecret prefix was buffered or possible match leaked: %q", got)
	}
	if got := stream.Write("xyz"); got != "***REDACTED:long***" {
		t.Fatalf("complete split secret was not masked immediately: %q", got)
	}
	if tail := stream.Flush(); tail != "" {
		t.Fatalf("unexpected tail: %q", tail)
	}
}

func TestZeroBytes(t *testing.T) {
	buf := []byte("super-secret-bytes")
	ZeroBytes(buf)
	for i, b := range buf {
		if b != 0 {
			t.Fatalf("byte %d not zeroed: %v", i, b)
		}
	}
}
