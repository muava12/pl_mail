package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The calendar family's writes: one event created, patched and destroyed, against
// the same frozen schema the reads use (#119).
//
// Two facts decide what a row written here looks like:
//
//   - starts_at and ends_at are the INSTANT, in UTC, and time_zone is the zone it
//     belongs to. That is what the reference stores (CalendarEvent.php:41-45 says
//     it and CalendarEventWriter.php:111-112 does it), so every other reader of
//     this database — the PHP app, the CalDAV pusher, the .ics exporter — reads a
//     row written here the way it reads one it wrote itself. An all-day event is
//     the exception the reference already makes: it is floating, so its columns
//     hold local midnight and time_zone is NULL.
//   - calendar_event.jscalendar is the canonical object, and the typed columns
//     beside it are its projection. A write sets both, from one set of values, so
//     the two cannot disagree.
//
// Every write appends one calendar_change_log row, because that table IS the JMAP
// query state here (CalendarState reads it) and the /changes answer would
// otherwise be a number that never moves. A destroy removes the row; the port
// mirrors nothing upwards yet, so there is no copy for a tombstone to protect.

// The refusals these writes answer with. Each one is a state the client can see,
// so the handler turns it into a JMAP SetError rather than a serverFail.
var (
	// ErrCalendarNotFound means the id names no calendar of this user.
	ErrCalendarNotFound = errors.New("no such calendar for this user")
	// ErrCalendarReadOnly means the calendar mirrors somewhere that does not
	// accept writes back, so an edit here would be undone by the next pull.
	ErrCalendarReadOnly = errors.New("this calendar does not accept writes")
	// ErrEventNotFound means the id names no event of this user.
	ErrEventNotFound = errors.New("no such event for this user")
	// ErrEventUID means the calendar already holds an event with this uid; the
	// frozen schema makes (calendar_id, uid_hash) unique.
	ErrEventUID = errors.New("this calendar already holds an event with that uid")
)

// The three words a change log row carries, the reference's own
// (CalendarChangeKind.php:17-19).
const (
	CalendarChangeCreated   = "created"
	CalendarChangeUpdated   = "updated"
	CalendarChangeDestroyed = "destroyed"
)

// CalendarEventWrite is one event as it is to be stored: the projection and the
// object, already decided. Building it — reading the wire, refusing what cannot be
// stored, deriving the columns — is internal/jmap/calendar's, so this type carries
// values and no opinion about them.
type CalendarEventWrite struct {
	UserID     int32
	CalendarID int32
	UID        string
	Sequence   int

	// StartsAt and EndsAt are the instants, in UTC. TimeZone is the zone they are
	// local to, and empty means floating: local midnight that is the same wall
	// clock everywhere, which is what an all-day event is.
	StartsAt time.Time
	EndsAt   time.Time
	TimeZone string
	AllDay   bool

	Title    string
	Location string
	Status   string
	Privacy  string

	Recurring  bool
	RecurUntil *time.Time

	// JSCalendar is the canonical object, already encoded.
	JSCalendar []byte
}

// CalendarByID reads one calendar of this user, which is what a write is scoped
// and checked against. Another user's id is not found rather than forbidden: only
// one of the two tells a stranger the calendar exists.
func (s *Store) CalendarByID(ctx context.Context, userID, id int32) (CalendarRow, error) {
	var c CalendarRow
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, color, COALESCE(time_zone, ''), is_visible, is_read_only, sort_order
		FROM calendar
		WHERE id = $1 AND usr_id = $2`, id, userID).Scan(
		&c.ID, &c.Name, &c.Color, &c.TimeZone, &c.Visible, &c.ReadOnly, &c.SortOrder)
	if errors.Is(err, pgx.ErrNoRows) {
		return CalendarRow{}, ErrCalendarNotFound
	}
	if err != nil {
		return CalendarRow{}, fmt.Errorf("calendar: read calendar %d: %w", id, err)
	}
	return c, nil
}

// CreateCalendarEvent inserts one event and answers its id.
func (s *Store) CreateCalendarEvent(ctx context.Context, in CalendarEventWrite) (int32, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("calendar: create: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var id int32
	err = tx.QueryRow(ctx, `
		INSERT INTO calendar_event
		    (uid, sequence, starts_at, ends_at, time_zone, is_all_day, title, location,
		     status, privacy, is_recurring, recurrence_until, jscalendar,
		     created_at, updated_at, calendar_id, usr_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb,
		        now(), now(), $14, $15)
		RETURNING id`,
		in.UID, in.Sequence, in.StartsAt, in.EndsAt, nullableZone(in.TimeZone), in.AllDay,
		in.Title, nullableText(in.Location), in.Status, in.Privacy, in.Recurring,
		in.RecurUntil, string(in.JSCalendar), in.CalendarID, in.UserID).Scan(&id)
	if err != nil {
		return 0, calendarWriteError("create", err)
	}

	if err := appendCalendarChange(ctx, tx, in.UserID, in.CalendarID, id, in.UID, CalendarChangeCreated); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("calendar: create: commit: %w", err)
	}
	return id, nil
}

// UpdateCalendarEvent rewrites one event from a whole set of values, and answers
// no such event when the id is not this user's.
func (s *Store) UpdateCalendarEvent(ctx context.Context, eventID int32, in CalendarEventWrite) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("calendar: update: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var found int32
	err = tx.QueryRow(ctx, `
		UPDATE calendar_event
		SET uid = $1, sequence = $2, starts_at = $3, ends_at = $4, time_zone = $5,
		    is_all_day = $6, title = $7, location = $8, status = $9, privacy = $10,
		    is_recurring = $11, recurrence_until = $12, jscalendar = $13::jsonb,
		    updated_at = now(), calendar_id = $14
		WHERE id = $15 AND usr_id = $16
		RETURNING id`,
		in.UID, in.Sequence, in.StartsAt, in.EndsAt, nullableZone(in.TimeZone), in.AllDay,
		in.Title, nullableText(in.Location), in.Status, in.Privacy, in.Recurring,
		in.RecurUntil, string(in.JSCalendar), in.CalendarID, eventID, in.UserID).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrEventNotFound
	}
	if err != nil {
		return calendarWriteError("update", err)
	}

	if err := appendCalendarChange(ctx, tx, in.UserID, in.CalendarID, found, in.UID, CalendarChangeUpdated); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("calendar: update: commit: %w", err)
	}
	return nil
}

// DeleteCalendarEvent removes one event of this user, and its stored exceptions
// with it.
func (s *Store) DeleteCalendarEvent(ctx context.Context, userID, eventID int32) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("calendar: destroy: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var calendarID int32
	var uid string
	err = tx.QueryRow(ctx, `
		DELETE FROM calendar_event
		WHERE id = $1 AND usr_id = $2
		RETURNING calendar_id, uid`, eventID, userID).Scan(&calendarID, &uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrEventNotFound
	}
	if err != nil {
		return fmt.Errorf("calendar: destroy: %w", err)
	}

	if err := appendCalendarChange(ctx, tx, userID, calendarID, eventID, uid, CalendarChangeDestroyed); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("calendar: destroy: commit: %w", err)
	}
	return nil
}

// appendCalendarChange records one write in the log the JMAP state is read from.
// The event id is kept on a destroy so a client that asks what happened still
// learns which event it was.
func appendCalendarChange(ctx context.Context, tx pgx.Tx, userID, calendarID, eventID int32, uid, kind string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO calendar_change_log (user_id, calendar_id, event_id, event_uid, change_kind,
		                                 created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, now(), now())`, userID, calendarID, eventID, uid, kind)
	if err != nil {
		return fmt.Errorf("calendar: change log: %w", err)
	}
	return nil
}

// calendarWriteError turns a driver failure into the refusal a client can act on.
// A duplicate uid is one: the frozen schema makes it unique per calendar, and a
// client that sends the same uid twice is told which property to change.
func calendarWriteError(op string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrEventUID
	}
	return fmt.Errorf("calendar: %s: %w", op, err)
}

// nullableZone writes NULL for a floating event, which is what an empty zone
// means: no zone was recorded, so the wall clock is the same everywhere.
func nullableZone(zone string) *string {
	if zone == "" {
		return nil
	}
	return &zone
}

// nullableText writes NULL for a text column the reference leaves empty rather
// than storing "".
func nullableText(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// EncodeJSCalendar is the one encoding a stored object goes through, so a caller
// cannot hand the column a value jsonb will refuse halfway through a write.
func EncodeJSCalendar(object map[string]any) ([]byte, error) {
	encoded, err := json.Marshal(object)
	if err != nil {
		return nil, fmt.Errorf("calendar: encode object: %w", err)
	}
	return encoded, nil
}

// EnsureDefaultCalendar gives a user the one calendar an event can be put on when
// nothing names another, and answers the calendars they have.
//
// It exists because the month view's editor has nowhere to write without it: an
// account that has never had a calendar made is a calendar grid with no calendar,
// and the route that would create an event has no id to send. The reference
// provisions the same row for the same reason — one personal default per user,
// idempotent, called from every place that finds one missing
// (CalendarProvisioner::defaultFor).
//
// The name and the colour are seed data: written once, in English, and from then on
// the user's to rename. The zone is NULL, which the reference does too and for the
// same reason: a copy of "the zone the user had that day" is a zone that stops
// following them.
func (s *Store) EnsureDefaultCalendar(ctx context.Context, userID int32) ([]CalendarRow, error) {
	calendars, err := s.Calendars(ctx, userID)
	if err != nil || len(calendars) > 0 {
		return calendars, err
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO calendar (name, color, time_zone, role, is_visible, is_default, is_read_only,
		                      sort_order, created_at, updated_at, usr_id)
		VALUES ('Personal', '#2563eb', NULL, 'default', true, true, false, 0, now(), now(), $1)`,
		userID)
	if err != nil {
		// A race with another request that made one a moment ago is not a failure:
		// the read below answers the row either of them made.
		if calendars, readErr := s.Calendars(ctx, userID); readErr == nil && len(calendars) > 0 {
			return calendars, nil
		}
		return nil, fmt.Errorf("calendar: provision a default calendar: %w", err)
	}
	return s.Calendars(ctx, userID)
}
