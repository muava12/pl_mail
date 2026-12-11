package sanitize

import (
	"testing"
	"time"
)

// A truncated style block used to make the CSS parser spin forever: a real
// newsletter stalled a whole mailbox import at 90% CPU (issue #42).
func TestBodyWithInlineSurvivesUnbalancedStylesheet(t *testing.T) {
	html := `<html><head><style>body{color:red; p{font-size:12px}</style></head>` +
		`<body><p>hello</p></body></html>`

	done := make(chan error, 1)
	go func() {
		_, err := BodyWithInline(html, Options{})
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("BodyWithInline: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("BodyWithInline did not return within 5s on an unbalanced stylesheet")
	}
}

// A <style> element is raw text, so a generator can leave HTML entities in its
// own CSS. Those used to make the tokenizer spin (issue #42).
func TestBodyWithInlineSurvivesEscapedStylesheet(t *testing.T) {
	html := "<html><head><style>&#x9;body { margin: 0; font-family: 'Space Grotesk', sans-serif; }</style></head>" +
		"<body><p>hello</p></body></html>"

	done := make(chan error, 1)
	go func() {
		_, err := BodyWithInline(html, Options{})
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("BodyWithInline: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("BodyWithInline did not return within 5s on an entity-escaped stylesheet")
	}
}

func TestBalanced(t *testing.T) {
	for _, c := range []struct {
		css  string
		want bool
	}{
		{"body{color:red}", true},
		{"body{color:red", false},
		{"body{color:red}}", false},
		{`p{content:"}"}`, true},
		{"/* { */ p{color:red}", true},
		{"", true},
	} {
		if got := balanced(c.css); got != c.want {
			t.Errorf("balanced(%q) = %v, want %v", c.css, got, c.want)
		}
	}
}
