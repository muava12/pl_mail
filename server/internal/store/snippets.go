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

// Snippets returns the rows for the given ids, highlighting the words of query.
// ShortWord=0 is required: without it Postgres drops short words and a subject
// like "Quarterly" loses its mark while the body keeps it.
func (s *Store) Snippets(ctx context.Context, accountID int32, ids []int32, query string) ([]Snippet, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id,
		       ts_headline('english', COALESCE(subject, ''),
		           websearch_to_tsquery('english', $2),
		           'StartSel=' || E'\x02' || ',StopSel=' || E'\x03' || ',ShortWord=0,MaxWords=12,MinWords=3'),
		       left(COALESCE(NULLIF(body_text, ''), NULLIF(body_text, ''), ''), 200)
		FROM message
		WHERE account_id = $1 AND id = ANY($3)
		ORDER BY id`, accountID, query, ids)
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
