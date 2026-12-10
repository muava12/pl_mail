// Preview tests assert what a list row shows, which is the only thing a reader of
// this package can observe. The cases come from the reference's reasons for
// existing (src/Service/Mail/MessageSnippet.php:15-36): the text part lies, and a
// reply previews the quote.
package mailparse

import (
	"strings"
	"testing"
)

func TestPreviewMakesOneLine(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{
			name: "plain text keeps its words",
			text: "The alcove is 182cm from the skirt.\n\nCan you check?\n",
			want: "The alcove is 182cm from the skirt. Can you check?",
		},
		{
			name: "a quote line is dropped with everything after it",
			text: "Passt!\n\nAm 02.10.2026 schrieb Paul:\n> Shall we move the shelf?\n> It is too high.\n",
			want: "Passt! Am 02.10.2026 schrieb Paul:",
		},
		{
			name: "a body that is all quote is kept whole",
			text: "> only a quote\n> and another line\n",
			want: "> only a quote > and another line",
		},
		{
			name: "runs of whitespace collapse, tabs and newlines too",
			text: "Hallo\t\tPaul,\n\n  wie   geht es dir?  \n",
			want: "Hallo Paul, wie geht es dir?",
		},
		{
			name: "encoded markup is left as the sender wrote it",
			text: `<p style="margin:0 0 16px 0;"> Hallo, ich möchte…`,
			want: `<p style="margin:0 0 16px 0;"> Hallo, ich möchte…`,
		},
		{
			name: "empty body has no preview",
			text: "",
			want: "",
		},
		{
			name: "whitespace only has no preview",
			text: " \n\t \r\n ",
			want: "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Preview(c.text, PreviewLength); got != c.want {
				t.Fatalf("Preview = %q, want %q", got, c.want)
			}
		})
	}
}

func TestPreviewCutsAtAWordAndCountsCharacters(t *testing.T) {
	// Two characters per rune on purpose: a byte cut would split "ü".
	text := strings.Repeat("Bücher ", 50)
	got := Preview(text, PreviewLength)

	if n := len([]rune(got)); n > PreviewLength {
		t.Fatalf("preview is %d characters, want at most %d", n, PreviewLength)
	}
	if strings.HasSuffix(got, "Büch") {
		t.Fatalf("preview cut a word: %q", got)
	}
	if !strings.HasPrefix(got, "Bücher Bücher") {
		t.Fatalf("preview does not start at the text: %q", got)
	}
}

func TestPreviewKeepsOneLongToken(t *testing.T) {
	// A URL with no space in it cannot be cut at a word boundary, and an empty
	// preview would be worse than a short one.
	got := Preview(strings.Repeat("a", 300), PreviewLength)
	if len(got) != PreviewLength {
		t.Fatalf("preview is %d characters, want %d", len(got), PreviewLength)
	}
}

func TestTextFromHTML(t *testing.T) {
	html := `<html><head><style>p{color:red}</style></head>` +
		`<body><p>Room 214, two nights.</p><div>Breakfast &amp; late checkout</div>` +
		`<script>alert(1)</script></body></html>`

	got := TextFromHTML(html)
	if strings.Contains(got, "color") || strings.Contains(got, "alert") {
		t.Fatalf("style or script text survived: %q", got)
	}
	if strings.Contains(got, "nights.Breakfast") {
		t.Fatalf("block boundary lost: %q", got)
	}
	// Entities are decoded, so the preview reads as the reader would see it.
	joined := strings.Join(strings.Fields(got), " ")
	if !strings.Contains(joined, "Breakfast & late checkout") {
		t.Fatalf("entity not decoded: %q", got)
	}
	if strings.TrimSpace(TextFromHTML("")) != "" {
		t.Fatal("empty html produced text")
	}
}

func TestParseSetsPreviewFromText(t *testing.T) {
	p, err := Parse([]byte(plainMessage))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !strings.HasPrefix(p.Preview, "The alcove is 182cm") {
		t.Fatalf("preview = %q", p.Preview)
	}
	if p.PreviewKey != PreviewRulesKey {
		t.Fatalf("preview key = %d, want %d", p.PreviewKey, PreviewRulesKey)
	}
}

func TestParseSetsPreviewFromHTMLWhenTextIsEmpty(t *testing.T) {
	raw := "From: hotel@example.test\nSubject: Booking\nMessage-Id: <h1@example.test>\n" +
		"MIME-Version: 1.0\nContent-Type: text/html; charset=utf-8\n\n" +
		"<p>Room 214, two nights.</p><p>Breakfast included.</p>\n"

	p, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if p.Text != "" {
		t.Fatalf("text = %q, want empty", p.Text)
	}
	want := "Room 214, two nights. Breakfast included."
	if p.Preview != want {
		t.Fatalf("preview = %q, want %q", p.Preview, want)
	}
}

func TestParseLeavesPreviewEmptyWithoutABody(t *testing.T) {
	raw := "From: nobody@example.test\nSubject: no body\nMessage-Id: <n1@example.test>\n\n"
	p, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if p.Preview != "" || p.PreviewKey != 0 {
		t.Fatalf("preview = %q key = %d, want empty and unset", p.Preview, p.PreviewKey)
	}
}
