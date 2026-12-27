package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBlocklistReason(t *testing.T) {
	setBlocklist(t, "evil.test", "xn--bcher-kva.example")

	blocked := map[string]string{
		"evil.test":             "listed domain",
		"EVIL.test":             "listed domain", // case-insensitive
		"evil.test.":            "listed domain", // trailing dot
		"login.evil.test":       "listed domain", // subdomain of a listed domain
		"a.b.c.evil.test":       "listed domain",
		"bücher.example":        "listed domain", // Unicode form of a punycode entry
		"xn--bcher-kva.example": "listed domain",
		"203.0.113.9":           "raw IP address",
		"::1":                   "raw IP address",
		"2001:db8::1":           "raw IP address",
		"":                      "invalid host",
	}
	for host, want := range blocked {
		if got := blocklistReason(host); got != want {
			t.Errorf("blocklistReason(%q) = %q, want %q", host, got, want)
		}
	}

	allowed := []string{
		"example.com",
		"notevil.test",  // shares a suffix but not a label boundary
		"evil.test.org", // listed name appears only as a prefix
		"evil-test.com",
		"test",
		"sub.example.com",
	}
	for _, host := range allowed {
		if got := blocklistReason(host); got != "" {
			t.Errorf("blocklistReason(%q) = %q, want allowed", host, got)
		}
	}
}

func TestIsBlockedDestination(t *testing.T) {
	setBlocklist(t, "evil.test")

	cases := map[string]bool{
		"https://evil.test/path":        true,
		"http://x.evil.test":            true,
		"https://example.com/evil.test": false,
		"https://example.com":           false,
		"http://[::1":                   true, // unparsable: fail safe
	}
	for in, want := range cases {
		if got := isBlockedDestination(in); got != want {
			t.Errorf("isBlockedDestination(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestLoadBlocklist(t *testing.T) {
	file := filepath.Join(t.TempDir(), "blocklist.txt")
	content := `# comment line

Plain.Example
0.0.0.0 hosts.example        # hosts-file format with inline comment
127.0.0.1	tabs.example
   spaced.example
# trailing.example is commented out
`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	setBlocklist(t) // restores the previous list afterwards
	if err := loadBlocklist(file); err != nil {
		t.Fatal(err)
	}

	set := *blockedHosts.Load()
	for _, want := range []string{"plain.example", "hosts.example", "tabs.example", "spaced.example"} {
		if _, ok := set[want]; !ok {
			t.Errorf("blocklist is missing %q (have %v)", want, set)
		}
	}
	if len(set) != 4 {
		t.Errorf("blocklist has %d entries, want 4: %v", len(set), set)
	}
}

func TestLoadBlocklistKeepsOldListOnError(t *testing.T) {
	setBlocklist(t, "keep.test")
	if err := loadBlocklist(filepath.Join(t.TempDir(), "missing.txt")); err == nil {
		t.Fatal("loadBlocklist of a missing file returned nil")
	}
	if blocklistReason("keep.test") == "" {
		t.Error("a failed reload discarded the previous blocklist")
	}
}

// fakeGoogle serves canned Safe Browsing responses and records what it received.
type fakeGoogle struct {
	*httptest.Server
	hits       int
	status     int
	body       string
	lastKey    string
	lastURL    string
	keyInQuery bool
}

func newFakeGoogle(t *testing.T, status int, body string) *fakeGoogle {
	t.Helper()
	f := &fakeGoogle{status: status, body: body}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits++
		f.lastKey = r.Header.Get("X-Goog-Api-Key")
		f.lastURL = r.URL.Query().Get("urls")
		f.keyInQuery = r.URL.Query().Has("key")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.status)
		_, _ = w.Write([]byte(f.body))
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeGoogle) client() *sbClient {
	return &sbClient{apiKey: "secret-key", http: f.Client(), endpoint: f.URL}
}

func TestSafeBrowsingLookupThreat(t *testing.T) {
	f := newFakeGoogle(t, 200, `{"threats":[{"url":"https://bad.test/x","threatTypes":["MALWARE","SOCIAL_ENGINEERING"]},{"url":"https://bad.test/","threatTypes":["MALWARE"]}],"cacheDuration":"300s"}`)

	threats, cache, err := f.client().lookup(context.Background(), "https://bad.test/x?a=b&c=d")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(threats, ",") != "MALWARE,SOCIAL_ENGINEERING" {
		t.Errorf("threats = %v, want deduplicated [MALWARE SOCIAL_ENGINEERING]", threats)
	}
	if cache.Seconds() != 300 {
		t.Errorf("cache = %v, want 300s", cache)
	}
	if f.lastURL != "https://bad.test/x?a=b&c=d" {
		t.Errorf("server received url %q, want it intact (query characters escaped)", f.lastURL)
	}
	if f.lastKey != "secret-key" || f.keyInQuery {
		t.Errorf("API key must travel in the X-Goog-Api-Key header only (header=%q, inQuery=%v)", f.lastKey, f.keyInQuery)
	}
}

func TestSafeBrowsingLookupClean(t *testing.T) {
	f := newFakeGoogle(t, 200, `{}`)
	threats, _, err := f.client().lookup(context.Background(), "https://ok.test")
	if err != nil || len(threats) != 0 {
		t.Errorf("clean URL: threats=%v err=%v, want none", threats, err)
	}
}

func TestSafeBrowsingLookupErrorsDoNotLeakTheURL(t *testing.T) {
	f := newFakeGoogle(t, 500, `oops`)
	_, _, err := f.client().lookup(context.Background(), "https://private.test/?token=hunter2")
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("HTTP 500 gave err=%v, want an error mentioning 500", err)
	}

	// Connection refused: the error text must not contain the checked URL or the key.
	dead := &sbClient{apiKey: "secret-key", http: &http.Client{}, endpoint: "http://127.0.0.1:1"}
	_, _, err = dead.lookup(context.Background(), "https://private.test/?token=hunter2")
	if err == nil {
		t.Fatal("expected a connection error")
	}
	if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "secret-key") {
		t.Errorf("error leaks sensitive data: %v", err)
	}
}

func TestCheckURLSafetyUsesBlocklistWithoutSafeBrowsing(t *testing.T) {
	setBlocklist(t, "evil.test")
	old := safeBrowsing
	safeBrowsing = nil
	t.Cleanup(func() { safeBrowsing = old })

	if err := checkURLSafety(context.Background(), "https://sub.evil.test/x"); err == nil || !strings.Contains(err.Error(), ErrBlockedURL.Error()) {
		t.Errorf("blocklisted URL: err=%v, want ErrBlockedURL", err)
	}
	if err := checkURLSafety(context.Background(), "http://203.0.113.5/login"); err == nil {
		t.Error("raw IP URL was allowed")
	}
	if err := checkURLSafety(context.Background(), "https://example.com"); err != nil {
		t.Errorf("clean URL rejected: %v", err)
	}
}
