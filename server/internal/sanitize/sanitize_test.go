package sanitize

import (
	"strings"
	"testing"
)

// These goldens come from the behaviours the PHP tests assert
// (tests/Service/Mail/{UnknownElements,Forms,TableInsideLink,RelativeUrls,
// EscapingStyles}InMailTest.php), re-read in the reference source for this slice.

func mustBody(t *testing.T, in string, opts Options) string {
	t.Helper()
	out, err := Body(in, opts)
	if err != nil {
		t.Fatalf("sanitize %q: %v", in, err)
	}
	return out
}

func TestEmptyInputStaysEmpty(t *testing.T) {
	for _, in := range []string{"", "   ", "\n\t"} {
		if out := mustBody(t, in, Options{}); out != "" {
			t.Fatalf("input %q gave %q, want empty", in, out)
		}
	}
}

func TestUnknownElementIsUnwrappedNotDropped(t *testing.T) {
	// The Nayax case: a <message> wrapper held the whole letter. Dropping it would
	// render a blank body.
	out := mustBody(t, `<message><p>Hello</p></message>`, Options{})
	if !strings.Contains(out, "<p>Hello</p>") {
		t.Fatalf("unknown wrapper lost its content: %q", out)
	}
	if strings.Contains(out, "<message") {
		t.Fatalf("unknown wrapper kept its tag: %q", out)
	}
}

func TestFormIsUnwrappedSoCardsStillRender(t *testing.T) {
	out := mustBody(t, `<form action="/x"><div>product card</div></form>`, Options{})
	if strings.Contains(out, "<form") {
		t.Fatalf("form tag kept: %q", out)
	}
	if !strings.Contains(out, "product card") {
		t.Fatalf("form content lost: %q", out)
	}
}

func TestDroppedElementsTakeTheirContent(t *testing.T) {
	out := mustBody(t, `<script>alert(1)</script><style>p{color:red}</style><p>ok</p>`, Options{})
	if strings.Contains(out, "alert(1)") || strings.Contains(out, "color:red") {
		t.Fatalf("dropped element content leaked: %q", out)
	}
	if !strings.Contains(out, "<p>ok</p>") {
		t.Fatalf("kept element lost: %q", out)
	}

	// template is allowed by the standard but dropped by name in the reference.
	if out := mustBody(t, `<template><p>t</p></template>`, Options{}); strings.Contains(out, "<p>") {
		t.Fatalf("template content kept: %q", out)
	}
}

func TestImgAttributesAreOverridden(t *testing.T) {
	out := mustBody(t, `<img src="https://x.example/a.png" onerror="alert(1)" class="c" width="10" data-x="1">`, Options{})
	if !strings.Contains(out, `src="https://x.example/a.png"`) {
		t.Fatalf("src dropped: %q", out)
	}
	if !strings.Contains(out, `width="10"`) {
		t.Fatalf("width dropped: %q", out)
	}
	for _, forbidden := range []string{"onerror", "class=", "data-x"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("%s survived on img: %q", forbidden, out)
		}
	}
}

func TestAnchorForcesTargetAndRel(t *testing.T) {
	out := mustBody(t, `<a href="https://example.test" target="_self" rel="me">x</a>`, Options{})
	for _, want := range []string{`target="_blank"`, `rel="noopener noreferrer"`, `href="https://example.test"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s in %q", want, out)
		}
	}
	if strings.Contains(out, "_self") || strings.Contains(out, `rel="me"`) {
		t.Fatalf("anchor attributes not overwritten: %q", out)
	}
}

func TestRelativeURLs(t *testing.T) {
	for _, tc := range []struct {
		href string
		kept bool
	}{
		{"/mail/attachment/12", true},
		{"#section", true},
		{"", true},
		{"https://example.test/x", true},
		{"mailto:a@b.test", true},
		{"/etc/passwd", false},
		{"javascript:alert(1)", false},
		{"data:text/html,x", false},
	} {
		out := mustBody(t, `<a href="`+tc.href+`">x</a>`, Options{})
		has := strings.Contains(out, `href="`)
		if tc.href == "" {
			has = strings.Contains(out, "href")
		}
		if has != tc.kept {
			t.Fatalf("href %q kept=%v, want %v (out: %q)", tc.href, has, tc.kept, out)
		}
	}
}

func TestEscapingStylesAreRemoved(t *testing.T) {
	out := mustBody(t, `<div style="position: fixed; color: red; z-index: 99">x</div>`, Options{})
	if strings.Contains(out, "position") {
		t.Fatalf("position survived: %q", out)
	}
	if !strings.Contains(out, "color: red") {
		t.Fatalf("colour lost: %q", out)
	}
	if !strings.Contains(out, "z-index: 99") {
		t.Fatalf("z-index dropped outside composing: %q", out)
	}

	// The draft variant drops z-index, because the editor must not escape its pane.
	if out := mustBody(t, `<div style="z-index: 99">x</div>`, Options{Composing: true}); strings.Contains(out, "z-index") {
		t.Fatalf("z-index survived composing: %q", out)
	}
}

func TestStyleURLsBecomeNone(t *testing.T) {
	out := mustBody(t, `<div style="background: url(javascript:alert(1))">x</div>`, Options{})
	if strings.Contains(out, "javascript") {
		t.Fatalf("script URL survived: %q", out)
	}
	if !strings.Contains(out, "none") {
		t.Fatalf("url() not replaced with none: %q", out)
	}

	if out := mustBody(t, `<div style="background: url(https://x.example/a.png)">x</div>`, Options{}); !strings.Contains(out, "https://x.example/a.png") {
		t.Fatalf("allowed URL dropped: %q", out)
	}
}

func TestDataURIInStyleKeepsItsSemicolons(t *testing.T) {
	out := mustBody(t, `<div style="background-image: url(data:image/gif;base64,R0lGOD)">x</div>`, Options{})
	if !strings.Contains(out, "data:image/gif;base64,R0lGOD") {
		t.Fatalf("data URI mangled by declaration splitting: %q", out)
	}
}

func TestClassAndIDAreNeverAllowed(t *testing.T) {
	out := mustBody(t, `<p class="app-sidebar" id="sidebar">x</p>`, Options{})
	if strings.Contains(out, "class=") || strings.Contains(out, "id=") {
		t.Fatalf("class or id survived: %q", out)
	}
}

func TestEmptyStyleAttributeStays(t *testing.T) {
	out := mustBody(t, `<div style="position: fixed">x</div>`, Options{})
	if !strings.Contains(out, `style=""`) {
		t.Fatalf("empty style attribute should stay, got %q", out)
	}
}

func TestPresentationalAttributesOnAnyElement(t *testing.T) {
	out := mustBody(t, `<table bgcolor="#ffffff" align="center"><tr><td valign="top">c</td></tr></table>`, Options{})
	for _, want := range []string{`bgcolor="#ffffff"`, `align="center"`, `valign="top"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s in %q", want, out)
		}
	}
}

func TestUnsafeAttributeOnAllowedElement(t *testing.T) {
	out := mustBody(t, `<div onclick="alert(1)" onmouseover="x()">x</div>`, Options{})
	if strings.Contains(out, "onclick") || strings.Contains(out, "onmouseover") {
		t.Fatalf("event handler survived: %q", out)
	}
}
