package main

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateLongURL(t *testing.T) {
	setTestBase(t, "https://short.io")

	valid := []string{
		"https://example.com/a?b=1",
		"http://example.com",
		"HTTP://EXAMPLE.com",
		"  https://example.com/padded  ",
		"https://short.io.evil.com",                    // different host that merely starts with ours
		"https://notshort.io",                          // different host that merely ends with ours
		"https://example.com/?next=https://short.io/x", // our URL only appears as a query value
		"http://short.io/x",                            // different scheme and port, so a different origin
		"https://example.com:8443/path#frag",
	}
	for _, in := range valid {
		got, err := validateLongURL(in)
		if err != nil {
			t.Errorf("validateLongURL(%q) = error %v, want ok", in, err)
			continue
		}
		if !strings.HasPrefix(got, "http://") && !strings.HasPrefix(got, "https://") {
			t.Errorf("validateLongURL(%q) = %q, want a lowercase http(s) scheme", in, got)
		}
	}

	invalid := map[string]string{
		"javascript:alert(1)":          "javascript scheme",
		"ftp://example.com/file":       "ftp scheme",
		"file:///etc/passwd":           "file scheme",
		"data:text/html,<b>hi</b>":     "data scheme",
		"https://":                     "no host",
		"//example.com":                "no scheme",
		"example.com":                  "no scheme, bare host",
		"https://a@evil.com":           "credentials in URL",
		"https://user:pw@example.com":  "credentials in URL",
		"":                             "empty",
		"   ":                          "blank",
		"https://short.io/abc1234":     "self reference",
		"https://SHORT.io/abc1234":     "self reference, different case",
		"https://short.io./abc1234":    "self reference, trailing dot",
		"https://short.io:443/abc1234": "self reference, explicit port",
		"https://example.com/" + strings.Repeat("a", maxURLLength): "too long",
	}
	for in, why := range invalid {
		_, err := validateLongURL(in)
		if err == nil {
			t.Errorf("validateLongURL(%.40q) accepted (%s), want rejection", in, why)
			continue
		}
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("validateLongURL(%.40q) error %v does not wrap ErrInvalid", in, err)
		}
	}
}

func TestValidCode(t *testing.T) {
	good := []string{"abcdefg", "ABCDEFG", "0123456", "aB3dE6g"}
	for _, c := range good {
		if !validCode(c) {
			t.Errorf("validCode(%q) = false, want true", c)
		}
	}
	bad := []string{"", "abc", "abcdefgh", "abc-efg", "abc/efg", "wp-login.php", "abc def", "abcdéfg", "favicon.ico"}
	for _, c := range bad {
		if validCode(c) {
			t.Errorf("validCode(%q) = true, want false", c)
		}
	}
}

func TestGenerateRandomCode(t *testing.T) {
	seen := make(map[string]bool)
	for range 2000 {
		code := generateRandomCode(codeLength)
		if !validCode(code) {
			t.Fatalf("generated code %q fails validCode", code)
		}
		if seen[code] {
			t.Fatalf("duplicate code %q in 2000 draws; the generator is not random enough", code)
		}
		seen[code] = true
	}
}

func TestShortLink(t *testing.T) {
	setTestBase(t, "https://short.io")
	got, err := shortLink("abc1234")
	if err != nil || got != "https://short.io/abc1234" {
		t.Errorf("shortLink = %q, %v; want https://short.io/abc1234", got, err)
	}

	setTestBase(t, "http://localhost:8080/")
	got, _ = shortLink("abc1234")
	if got != "http://localhost:8080/abc1234" {
		t.Errorf("shortLink with trailing slash base = %q", got)
	}
}

func TestInitBaseURLRejectsBadValues(t *testing.T) {
	for _, bad := range []string{"", "short.io", "ftp://short.io", "http://"} {
		t.Setenv("BaseURL", bad)
		if err := initBaseURL(); err == nil {
			t.Errorf("initBaseURL accepted %q", bad)
		}
	}
}
