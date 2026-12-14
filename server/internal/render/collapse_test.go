package render

import (
	"strings"
	"testing"
)

const gmailStyle = `<p>Terima kasih, saya ambil yang 182cm.</p>` +
	`<div>On 2 Oct 2026, Priya Raman &lt;priya@example.test&gt; wrote:</div>` +
	`<blockquote><p>Alcove is 182cm from skirt.</p></blockquote>`

func TestCollapseWrapsTheReplyHistory(t *testing.T) {
	out := Collapse(gmailStyle)
	for _, want := range []string{"data-plmail-quote-toggle", "data-plmail-quote", "hidden", "Show quoted text", "···"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
	if !strings.Contains(out, "Terima kasih") {
		t.Fatalf("the sender's new text was lost: %q", out)
	}
}

func TestCollapseIsIdempotent(t *testing.T) {
	once := Collapse(gmailStyle)
	twice := Collapse(once)
	if once != twice {
		t.Fatalf("second collapse changed the body:\n%s\n%s", once, twice)
	}
}

func TestNoNewTextMeansNoCollapse(t *testing.T) {
	// A bare quote with nothing above it: false positives hide the sender's text.
	bare := `<blockquote><p>Only a quotation.</p></blockquote>`
	if out := Collapse(bare); out != bare {
		t.Fatalf("bare blockquote was collapsed: %q", out)
	}
}

func TestBareBlockquoteAfterTextIsNotACollapse(t *testing.T) {
	// A sender's own quotation, not a reply: no attribution, no divider.
	own := `<p>Here is the rule:</p><blockquote><p>Never deploy on Friday.</p></blockquote>`
	if out := Collapse(own); out != own {
		t.Fatalf("the sender's own quotation was collapsed: %q", out)
	}
}

func TestAttributionWithoutQuoteBodyIsProse(t *testing.T) {
	prose := `<p>New text.</p><div>On 2 Oct 2026, someone wrote: nothing quotable follows.</div>`
	if out := Collapse(prose); out != prose {
		t.Fatalf("an attribution with no quote body was collapsed: %q", out)
	}
}

func TestOutlookHeaderBlockCollapses(t *testing.T) {
	outlook := `<p>Sure, see below.</p>` +
		`<div><b>From:</b> Priya<br><b>Sent:</b> Friday, 2 October 2026 10:46<br>` +
		`<b>To:</b> me@plmail.test<br><b>Subject:</b> Bookshelf</div>` +
		`<div>Alcove is 182cm.</div>`
	out := Collapse(outlook)
	if !strings.Contains(out, "data-plmail-quote-toggle") {
		t.Fatalf("outlook header block not collapsed: %q", out)
	}
}

func TestForwardedDividerCollapses(t *testing.T) {
	fwd := `<p>FYI.</p><div>---------- Forwarded message ---------</div><div>original</div>`
	if out := Collapse(fwd); !strings.Contains(out, "data-plmail-quote-toggle") {
		t.Fatalf("forwarded divider not collapsed: %q", out)
	}
}

func TestWithoutQuoteCutsTheSamePlace(t *testing.T) {
	cut := WithoutQuote(gmailStyle)
	if strings.Contains(cut, "Alcove is 182cm") {
		t.Fatalf("quoted text survived: %q", cut)
	}
	if !strings.Contains(cut, "Terima kasih") {
		t.Fatalf("new text was cut too: %q", cut)
	}
}

func TestWithoutQuoteKeepsACommentFreeForward(t *testing.T) {
	fwd := `<div>---------- Forwarded message ---------</div><div>original</div>`
	if out := WithoutQuote(fwd); out != fwd {
		t.Fatalf("a forward with no new text was cut: %q", out)
	}
}

func TestPlainTextIsUntouched(t *testing.T) {
	plain := `> quoted line` + "\n" + `my answer`
	if out := Collapse(plain); out != plain {
		t.Fatalf("plain text was rewritten: %q", out)
	}
}

// Split is what the reader draws: the new text on the page, the history behind
// its toggle. The two must add up to the body the reader would otherwise get,
// or opening a message would lose text.
func TestSplitAnswersNewTextAndHistory(t *testing.T) {
	newText, history := Split(gmailStyle)
	if !strings.Contains(newText, "Terima kasih") {
		t.Fatalf("new text missing from %q", newText)
	}
	if strings.Contains(newText, "Alcove is 182cm") {
		t.Fatalf("the history stayed in the new text: %q", newText)
	}
	if !strings.Contains(history, "Alcove is 182cm") {
		t.Fatalf("the history is not in the folded half: %q", history)
	}
	if strings.Contains(history, "Terima kasih") {
		t.Fatalf("the new text was folded into the history: %q", history)
	}
}

// A body with no reply history is all new text: no toggle to offer, and nothing
// to fold away.
func TestSplitWithoutHistoryIsAllNewText(t *testing.T) {
	body := `<p>Nothing to fold here.</p>`
	newText, history := Split(body)
	if newText != body {
		t.Fatalf("new text = %q, want the body unchanged", newText)
	}
	if history != "" {
		t.Fatalf("history = %q, want none", history)
	}
}
