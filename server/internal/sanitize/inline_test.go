package sanitize

import (
	"strings"
	"testing"
)

// Goldens for the inlining stage, from the behaviours the PHP side documents in
// Html5CssInliner.php and MailBodySanitizer.php:52-90, 200-232, 262-275.

func mustInline(t *testing.T, in string) string {
	t.Helper()
	out, err := BodyWithInline(in, Options{})
	if err != nil {
		t.Fatalf("inline %q: %v", in, err)
	}
	return out
}

func TestStyleRulesLandOnTheElement(t *testing.T) {
	out := mustInline(t, `<style>p { color: red; }</style><p>x</p>`)
	if !strings.Contains(out, "color: red") {
		t.Fatalf("declaration did not land: %q", out)
	}
	if strings.Contains(out, "<style") {
		t.Fatalf("<style> survived: %q", out)
	}
}

func TestClassSelectorMatchesAndClassIsThenStripped(t *testing.T) {
	out := mustInline(t, `<style>.promo { font-weight: bold }</style><p class="promo">x</p>`)
	if !strings.Contains(out, "font-weight: bold") {
		t.Fatalf("class rule did not apply: %q", out)
	}
	if strings.Contains(out, "class=") {
		t.Fatalf("class attribute survived sanitising: %q", out)
	}
}

func TestInlineStyleBeatsNormalStylesheetRule(t *testing.T) {
	out := mustInline(t, `<style>p { color: blue }</style><p style="color: red">x</p>`)
	if !strings.Contains(out, "color: red") || strings.Contains(out, "blue") {
		t.Fatalf("inline style should win: %q", out)
	}
}

func TestImportantStylesheetBeatsInline(t *testing.T) {
	out := mustInline(t, `<style>p { color: blue !important }</style><p style="color: red">x</p>`)
	if !strings.Contains(out, "color: blue") {
		t.Fatalf("!important rule should win: %q", out)
	}
}

func TestHigherSpecificityWins(t *testing.T) {
	out := mustInline(t, `<style>p { color: green } #x, .y { color: purple }</style><p class="y">x</p>`)
	if !strings.Contains(out, "color: purple") {
		t.Fatalf("higher specificity should win: %q", out)
	}
}

func TestCommentIsDroppedBeforeMatching(t *testing.T) {
	out := mustInline(t, `<style>p{color:red}</style><!-- [if mso]><p>outlook</p><![endif] --><p>x</p>`)
	if strings.Contains(out, "outlook") || strings.Contains(out, "<!") {
		t.Fatalf("comment survived: %q", out)
	}
}

func TestFormBecomesDiv(t *testing.T) {
	out := mustInline(t, `<style>div { padding: 4px }</style><form action="/x"><input name="q"></form>`)
	if strings.Contains(out, "<form") {
		t.Fatalf("form survived: %q", out)
	}
	if !strings.Contains(out, "padding: 4px") {
		t.Fatalf("div rule did not apply after the swap: %q", out)
	}
}

func TestMinifiedMediaQueryDoesNotBreakParsing(t *testing.T) {
	// @media(max-width:600px) is invalid CSS; the reference respells it. The block
	// has no element to land on and the <style> is removed, so the body must
	// simply survive with its inline rules applied.
	out := mustInline(t, `<style>@media(max-width:600px){p{color:blue}} p{margin:0}</style><p>x</p>`)
	if !strings.Contains(out, "margin: 0") {
		t.Fatalf("sibling rule lost when a media query is present: %q", out)
	}
}

func TestUnparseableStylesheetKeepsTheBody(t *testing.T) {
	out := mustInline(t, `<style>p { color: {{ broken</style><p>hello</p>`)
	if !strings.Contains(out, "hello") {
		t.Fatalf("body lost when the stylesheet was broken: %q", out)
	}
}

func TestApplyRulesIsDeterministic(t *testing.T) {
	in := `<style>p{color:red;margin:0;padding:1px}</style><p>x</p>`
	first := mustInline(t, in)
	for i := 0; i < 5; i++ {
		if got := mustInline(t, in); got != first {
			t.Fatalf("output changed between runs:\n%s\n%s", first, got)
		}
	}
}
