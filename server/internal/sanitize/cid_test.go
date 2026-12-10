package sanitize

import (
	"reflect"
	"testing"
)

// Goldens for cid resolution, from the behaviours the reference documents in
// resolveCids (MailBodySanitizer.php:333-362) and its call site
// (MailBodySanitizer.php:125).

func TestResolveCID(t *testing.T) {
	logo := `<img src="cid:logo@plmail" alt="logo">`

	cases := []struct {
		name string
		in   string
		// parts is the attachment map handed to the lookup. A nil map means the
		// caller has no lookup at all; an empty map means it has one that never
		// finds a part.
		parts map[string]int64
		want  string
		// seen is what the lookup was asked for, in order. It proves the key
		// reaches the lookup lowercased (MailBodySanitizer.php:344, 358).
		seen []string
	}{
		{
			name:  "one reference the lookup finds",
			in:    logo,
			parts: map[string]int64{"logo@plmail": 42},
			want:  `<img src="/mail/attachment/42" alt="logo">`,
			seen:  []string{"logo@plmail"},
		},
		{
			name:  "one reference the lookup does not find",
			in:    logo,
			parts: map[string]int64{"other@plmail": 7},
			want:  logo,
			seen:  []string{"logo@plmail"},
		},
		{
			name:  "two references, only the second resolves",
			in:    `<img src="cid:a@x"><img src="cid:b@x">`,
			parts: map[string]int64{"b@x": 8},
			want:  `<img src="cid:a@x"><img src="/mail/attachment/8">`,
			seen:  []string{"a@x", "b@x"},
		},
		{
			name:  "both references resolve, ids stay distinct",
			in:    `<img src="cid:a@x" srcset="cid:b@x 2x">`,
			parts: map[string]int64{"a@x": 1, "b@x": 2},
			want:  `<img src="/mail/attachment/1" srcset="/mail/attachment/2 2x">`,
			seen:  []string{"a@x", "b@x"},
		},
		{
			// The key ends at the quote, the closing paren or `>` of the HTML it
			// sits in, so the surrounding attribute survives untouched and the
			// neighbouring `data-cid` (no `cid:` prefix) is never a candidate.
			name: "quotes, parens and a sibling data-cid attribute bound the key",
			in: `<img src="cid:logo@plmail" data-cid="logo@plmail">` +
				`<div style="background:url('cid:bg@x');border:1px url(cid:bg2@x)"></div>`,
			parts: map[string]int64{"logo@plmail": 5, "bg@x": 6, "bg2@x": 7},
			want: `<img src="/mail/attachment/5" data-cid="logo@plmail">` +
				`<div style="background:url('/mail/attachment/6');border:1px url(/mail/attachment/7)"></div>`,
			seen: []string{"logo@plmail", "bg@x", "bg2@x"},
		},
		{
			// `i` on the pattern covers the prefix too, and the lookup is asked
			// with the key lowercased: `Logo@PlMail` must find part 3.
			name:  "prefix and key are matched case-insensitively",
			in:    `<img src="CID:Logo@PlMail">`,
			parts: map[string]int64{"logo@plmail": 3},
			want:  `<img src="/mail/attachment/3">`,
			seen:  []string{"logo@plmail"},
		},
		{
			// An unmatched reference comes back as `'cid:' . $m[1]`, so the key
			// keeps its case and only the prefix is folded
			// (MailBodySanitizer.php:360).
			name:  "unmatched reference folds only the prefix",
			in:    `<img src="CID:Logo@PlMail">`,
			parts: map[string]int64{"other@plmail": 3},
			want:  `<img src="cid:Logo@PlMail">`,
			seen:  []string{"logo@plmail"},
		},
		{
			// No map at all: the reference returns the body unchanged
			// (MailBodySanitizer.php:353-355), prefix case included.
			name:  "no lookup leaves the body byte for byte",
			in:    `<img src="CID:Logo@PlMail"><img src="cid:x@y"><p>cid:</p>`,
			parts: nil,
			want:  `<img src="CID:Logo@PlMail"><img src="cid:x@y"><p>cid:</p>`,
		},
		{
			// The key class allows `<` and `/`, exactly as the reference's does, so a
			// bare `cid:` in text matches the closing tag behind it. It resolves to
			// nothing and is written back as `cid:` plus that key, which is why the
			// body comes out identical. A `cid:` followed by a space matches nothing.
			name:  "bare cid: swallows the tag behind it and comes back unchanged",
			in:    `<p>cid:</p><p>see cid: and nothing else</p>`,
			parts: map[string]int64{"logo@plmail": 42},
			want:  `<p>cid:</p><p>see cid: and nothing else</p>`,
			seen:  []string{"</p"},
		},
		{
			name:  "empty body",
			in:    "",
			parts: map[string]int64{"logo@plmail": 42},
			want:  "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var seen []string
			var lookup func(string) (int64, bool)

			if c.parts != nil {
				lookup = func(contentID string) (int64, bool) {
					seen = append(seen, contentID)
					id, ok := c.parts[contentID]

					return id, ok
				}
			}

			got := ResolveCID(c.in, lookup)

			if got != c.want {
				t.Fatalf("ResolveCID(%q)\n got: %q\nwant: %q", c.in, got, c.want)
			}
			if !reflect.DeepEqual(seen, c.seen) {
				t.Fatalf("lookup asked for %q, want %q", seen, c.seen)
			}
		})
	}
}
