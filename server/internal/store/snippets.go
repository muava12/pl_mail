package store

import (
	"context"
	"fmt"
)

// Snippet is one search hit as a list row shows it: the subject and a window of
// the body, with the matched words wrapped in the reference's sentinels.
//
// The sentinels are \x02 and \x03, not HTML tags: the reference marks matches
// with them and the client turns them into markup, so stored text can never be
// confused with a highlight (SearchHighlighter.php:60-82).
type Snippet struct {
	ID      int32
	Subject string
	Preview string
}

const (
	highlightStart = "\x02"
	highlightEnd   = "\x03"
)

// headlineOptions asks ts_headline for the reference's sentinels and keeps short
// words: without ShortWord=0 Postgres drops words under three characters, so a
// subject like "Quarterly" can lose its mark while the body keeps it.
var headlineOptions = "StartSel=" + highlightStart + ",StopSel=" + highlightEnd + ",ShortWord=0,MaxWords=12,MinWords=3"

// Snippets returns the rows for the given ids, highlighting the words of query
// in both the subject and the body window.
//
// Both fields go through ts_headline over the same search_vector the query ran
// on, which is what the reference does (MessageJmapRepository.php:151-157).
// Highlighting only the subject left the preview plain, so a message that
// matched inside its body came back as a row with nothing marked in it. The
// body headlined is body_html_text first: an HTML-only message has an empty
// body_text and the search matched the text of its HTML part.
func (s *Store) Snippets(ctx context.Context, accountID int32, ids []int32, query string) ([]Snippet, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id,
		       ts_headline('english', COALESCE(subject, ''),
		           websearch_to_tsquery('english', $2), $4),
		       ts_headline('english',
		           COALESCE(NULLIF(body_html_text, ''), NULLIF(body_text, ''), ''),
		           websearch_to_tsquery('english', $2), $4)
		FROM message
		WHERE account_id = $1 AND id = ANY($3)
		ORDER BY id`, accountID, query, ids, headlineOptions)
	if err != nil {
		return nil, fmt.Errorf("snippets: %w", err)
	}
	defer rows.Close()

	var out []Snippet
	for rows.Next() {
		var sn Snippet
		if err := rows.Scan(&sn.ID, &sn.Subject, &sn.Preview); err != nil {
			return nil, err
		}
		out = append(out, sn)
	}
	return out, rows.Err()
}
