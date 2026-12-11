package store

import (
	"context"
	"fmt"
)

// InboxTab is one category strip tab. The reference keeps them per user in
// inbox_category and the strip order is the row order (InboxTabs service), so a
// tab is a row, not a hardcoded list.
type InboxTab struct {
	ID   int32
	Name string
}

// InboxTabs lists the tabs of the account's user, in stored order.
func (s *Store) InboxTabs(ctx context.Context, accountID int32) ([]InboxTab, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.name
		FROM inbox_category c
		JOIN account a ON a.usr_id = c.usr_id
		WHERE a.id = $1
		ORDER BY c.id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list inbox tabs: %w", err)
	}
	defer rows.Close()

	var out []InboxTab
	for rows.Next() {
		var t InboxTab
		if err := rows.Scan(&t.ID, &t.Name); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
