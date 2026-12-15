package gemini

import (
	"testing"
)

func TestMediaURLAllowsUsercontentSubdomains(t *testing.T) {
	allowed := []string{
		"https://work.fife.usercontent.google.com/rd-gg-dl/abc=s0-d",
		"https://contribution.usercontent.google.com/download?c=xyz",
		"https://lh3.googleusercontent.com/gg-dl/abc=s0-d",
		"https://gemini.google.com/app",
	}
	for _, raw := range allowed {
		if _, ok := mediaURL(raw, nil); !ok {
			t.Fatalf("expected mediaURL to allow %q", raw)
		}
	}

	blocked := []string{
		"https://accounts.google.com/ServiceLogin",
		"https://evil.example.com/img.jpg",
		"http://work.fife.usercontent.google.com/rd-gg-dl/abc",
	}
	for _, raw := range blocked {
		if _, ok := mediaURL(raw, nil); ok {
			t.Fatalf("expected mediaURL to reject %q", raw)
		}
	}
}

func TestCookieHeaderForMediaHostStripsHostOnlyCookies(t *testing.T) {
	raw := "SID=s1; OSID=o1; __Secure-OSID=so1; __Secure-1PSID=p1; LSID=l1; __Host-1PLSID=hl1; ACCOUNT_CHOOSER=ac1; __Secure-1PSIDTS=ts1"

	gotGemini := cookieHeaderForMediaHost(raw, "gemini.google.com")
	if gotGemini != raw {
		t.Fatalf("gemini.google.com should keep full cookie header, got %q", gotGemini)
	}

	gotFife := cookieHeaderForMediaHost(raw, "work.fife.usercontent.google.com")
	wantFife := "SID=s1; __Secure-1PSID=p1; __Secure-1PSIDTS=ts1"
	if gotFife != wantFife {
		t.Fatalf("work.fife.usercontent.google.com cookie mismatch:\n got: %q\nwant: %q", gotFife, wantFife)
	}
}
