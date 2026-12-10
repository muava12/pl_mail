package render

import (
	"strings"
	"testing"
)

func rewrite(t *testing.T, body string, trusted ...string) string {
	t.Helper()
	trust := map[string]bool{}
	for _, host := range trusted {
		trust[host] = true
	}
	return Blocker{Trusted: trust}.Rewrite(body)
}

func TestUntrustedImageIsBlockedWithItsURLParked(t *testing.T) {
	out := rewrite(t, `<p><img src="http://cdn.tracker.example/a.png" width="10"></p>`)
	for _, want := range []string{PlaceholderGIF, `data-plmail-src="https://cdn.tracker.example/a.png"`, `data-plmail-blocked="1"`, `alt="cdn.tracker.example"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
}

func TestTrustedImageIsKeptAndUpgradedToHTTPS(t *testing.T) {
	out := rewrite(t, `<img src="http://images.example/a.png">`, "images.example")
	if strings.Contains(out, PlaceholderGIF) {
		t.Fatalf("trusted image was blocked: %q", out)
	}
	if !strings.Contains(out, `src="https://images.example/a.png"`) {
		t.Fatalf("http was not upgraded: %q", out)
	}
}

func TestSubdomainTrustsByLastLabel(t *testing.T) {
	out := rewrite(t, `<img src="https://mail.images.example/a.png">`, ".example")
	if strings.Contains(out, PlaceholderGIF) {
		t.Fatalf("last-label trust did not apply: %q", out)
	}
}

func TestOwnAttachmentRouteIsNeverBlocked(t *testing.T) {
	out := rewrite(t, `<img src="/mail/attachment/12">`)
	if strings.Contains(out, PlaceholderGIF) {
		t.Fatalf("local attachment blocked: %q", out)
	}
}

func TestSrcsetIsParkedWholeWhenAnyCandidateIsUntrusted(t *testing.T) {
	out := rewrite(t, `<img src="https://ok.example/a.png" srcset="https://ok.example/a.png 1x, https://bad.example/b.png 2x">`, "ok.example")
	if strings.Contains(out, ` srcset="`) {
		t.Fatalf("srcset survived: %q", out)
	}
	if !strings.Contains(out, "data-plmail-srcset") || !strings.Contains(out, "bad.example") {
		t.Fatalf("srcset not parked: %q", out)
	}
}

func TestStyleURLIsBlocked(t *testing.T) {
	out := rewrite(t, `<div style="background: url(https://bad.example/a.png)">x</div>`)
	if strings.Contains(out, "bad.example/a.png") {
		t.Fatalf("style URL survived: %q", out)
	}
	if !strings.Contains(out, "none") {
		t.Fatalf("style URL not replaced: %q", out)
	}
}

func TestDataURIAndLocalStyleURLSurvive(t *testing.T) {
	out := rewrite(t, `<div style="background: url(data:image/gif;base64,R0lGOD)">x</div>`)
	if !strings.Contains(out, "data:image/gif;base64,R0lGOD") {
		t.Fatalf("data URI dropped: %q", out)
	}
}

func TestNilTrustBlocksEverything(t *testing.T) {
	out := Blocker{}.Rewrite(`<img src="https://anywhere.example/a.png">`)
	if !strings.Contains(out, PlaceholderGIF) {
		t.Fatalf("nil trust did not block: %q", out)
	}
}
