package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	cal "github.com/muava12/pl_mail/server/internal/calendar"
	"github.com/muava12/pl_mail/server/internal/store"
)

// CalendarEvent/set against a fake store: what the method reads off the wire,
// refuses, and hands down to be written. The rows themselves are proved against
// the frozen tables in internal/store and through the HTTP surface in cmd/plmail.

// fakeWriter records the writes the method asks for, so a test can assert the row
// and not just the answer.
type fakeWriter struct {
	calendars map[int32]store.CalendarRow
	events    map[int32]store.CalendarEventRow

	created  []store.CalendarEventWrite
	updated  []store.CalendarEventWrite
	updateID int32
	deleted  [][2]int32

	nextID int32
	err    error
}

func (f *fakeWriter) CalendarByID(_ context.Context, userID, calendarID int32) (store.CalendarRow, error) {
	row, ok := f.calendars[calendarID]
	if !ok {
		return store.CalendarRow{}, store.ErrCalendarNotFound
	}
	return row, nil
}

func (f *fakeWriter) CreateCalendarEvent(_ context.Context, in store.CalendarEventWrite) (int32, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.created = append(f.created, in)
	if f.nextID == 0 {
		return 42, nil
	}
	return f.nextID, nil
}

func (f *fakeWriter) UpdateCalendarEvent(_ context.Context, eventID int32, in store.CalendarEventWrite) error {
	if f.err != nil {
		return f.err
	}
	f.updateID = eventID
	f.updated = append(f.updated, in)
	return nil
}

func (f *fakeWriter) DeleteCalendarEvent(_ context.Context, userID, eventID int32) error {
	if f.err != nil {
		return f.err
	}
	f.deleted = append(f.deleted, [2]int32{userID, eventID})
	return nil
}

// newSetHandler is a handler over the fake reader and the fake writer, with one
// calendar that accepts writes.
func newSetHandler(t *testing.T) (*Handler, *fakeReader, *fakeWriter) {
	t.Helper()
	reader := &fakeReader{userID: 5, state: "0"}
	writer := &fakeWriter{
		calendars: map[int32]store.CalendarRow{
			3: {ID: 3, Name: "Work", Color: "#2563eb", TimeZone: "Europe/Berlin", Visible: true},
			4: {ID: 4, Name: "Mirror", Color: "#16a34a", ReadOnly: true},
		},
		events: map[int32]store.CalendarEventRow{},
	}
	return &Handler{Reader: reader, Writer: writer, AccountList: accountList()}, reader, writer
}

func accountList() []jmapserver.Account {
	return []jmapserver.Account{{ID: jmap.ID("7"), Name: "test@plmail.test"}}
}

// storedEvent is one event as the read path publishes it, so an update has a row
// to be a patch on.
func storedEvent(id, calendarID int32, uid string, js map[string]any) cal.Event {
	start := time.Date(2026, time.June, 9, 7, 0, 0, 0, time.UTC)
	return cal.Event{
		ID: id, CalendarID: calendarID, UID: uid,
		Title: "Quartalsplanung", StartsAt: start, EndsAt: start.Add(2 * time.Hour),
		TimeZone: "Europe/Berlin", Status: "confirmed", Privacy: "public",
		Recurring: js != nil && js["recurrenceRules"] != nil,
		JS:        js,
	}
}

// setAnswer is one CalendarEvent/set result, decoded.
type setAnswer struct {
	AccountID  string                    `json:"accountId"`
	OldState   string                    `json:"oldState"`
	NewState   string                    `json:"newState"`
	Created    map[string]map[string]any `json:"created"`
	NotCreated map[string]map[string]any `json:"notCreated"`
	Updated    map[string]any            `json:"updated"`
	NotUpdated map[string]map[string]any `json:"notUpdated"`
	Destroyed  []string                  `json:"destroyed"`
	NotDestroy map[string]map[string]any `json:"notDestroyed"`
}

func runSet(t *testing.T, h *Handler, args string) (*setAnswer, error) {
	t.Helper()
	result, err := h.Handle("CalendarEvent/set", json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal answer: %v", err)
	}
	var answer setAnswer
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("decode answer %s: %v", body, err)
	}
	return &answer, nil
}

func (a *setAnswer) refused(t *testing.T, id string) map[string]any {
	t.Helper()
	if err, ok := a.NotCreated[id]; ok {
		return err
	}
	if err, ok := a.NotUpdated[id]; ok {
		return err
	}
	if err, ok := a.NotDestroy[id]; ok {
		return err
	}
	t.Fatalf("nothing was refused for %q; answer = %+v", id, a)
	return nil
}

// A create is stored the way the reference stores one: an instant in the column,
// the zone beside it, and the canonical JSCalendar object (CalendarEventWriter
// sets UTC in the column and writes `start` as a LocalDateTime in the zone).
func TestCreateStoresTheReferenceProjection(t *testing.T) {
	h, _, writer := newSetHandler(t)

	answer, err := runSet(t, h, `{
		"accountId":"7",
		"create":{"c1":{
			"@type":"Event",
			"calendarIds":{"3":true},
			"title":"Quartalsplanung",
			"description":"Zahlen mitbringen",
			"locations":{"1":{"@type":"Location","name":"Raum Elbe"}},
			"start":"2026-06-02T09:00:00",
			"duration":"PT2H",
			"timeZone":"Europe/Berlin",
			"status":"confirmed",
			"alerts":{"display/-PT10M":{"@type":"Alert","action":"display",
				"trigger":{"@type":"OffsetTrigger","offset":"-PT10M"}}}
		}}
	}`)
	if err != nil {
		t.Fatalf("CalendarEvent/set: %v", err)
	}

	if len(writer.created) != 1 {
		t.Fatalf("%d rows written, want 1: %+v", len(writer.created), answer)
	}
	row := writer.created[0]
	// 09:00 Berlin in June is 07:00 UTC, and the zone travels beside it.
	if !row.StartsAt.Equal(time.Date(2026, time.June, 2, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("starts_at = %s, want the 07:00 UTC instant", row.StartsAt)
	}
	if !row.EndsAt.Equal(time.Date(2026, time.June, 2, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("ends_at = %s, want two hours later", row.EndsAt)
	}
	if row.TimeZone != "Europe/Berlin" || row.AllDay {
		t.Errorf("row = %+v, want a timed event in Europe/Berlin", row)
	}
	if row.Title != "Quartalsplanung" || row.Location != "Raum Elbe" || row.Status != "confirmed" {
		t.Errorf("row = %+v, want the posted title, place and status", row)
	}
	if row.CalendarID != 3 || row.UserID != 5 || row.Privacy != "public" {
		t.Errorf("row = %+v, want calendar 3 for user 5, privacy public", row)
	}
	if row.UID == "" || !strings.HasSuffix(row.UID, "@plmail") {
		t.Errorf("uid = %q, want a minted uid", row.UID)
	}

	var object map[string]any
	if err := json.Unmarshal(row.JSCalendar, &object); err != nil {
		t.Fatalf("stored object %s: %v", row.JSCalendar, err)
	}
	// The stored object is the one the reference builds from the columns.
	want := map[string]any{
		"@type":    "Event",
		"uid":      row.UID,
		"title":    "Quartalsplanung",
		"start":    "2026-06-02T09:00:00",
		"duration": "PT2H",
		"status":   "confirmed",
		"privacy":  "public",
		"timeZone": "Europe/Berlin",
	}
	for key, value := range want {
		if object[key] != value {
			t.Errorf("stored %s = %v, want %v", key, object[key], value)
		}
	}
	if object["description"] != "Zahlen mitbringen" {
		t.Errorf("stored description = %v", object["description"])
	}
	locations, ok := object["locations"].(map[string]any)
	if !ok || len(locations) != 1 {
		t.Fatalf("stored locations = %v, want one entry", object["locations"])
	}
	one, _ := locations["1"].(map[string]any)
	if one["name"] != "Raum Elbe" {
		t.Errorf("stored location name = %v", one)
	}
	alerts, ok := object["alerts"].(map[string]any)
	if !ok || len(alerts) != 1 {
		t.Fatalf("stored alerts = %v, want the posted one", object["alerts"])
	}
	if _, ok := alerts["display/-PT10M"]; !ok {
		t.Errorf("stored alerts = %v, want the key the posted alert carries", alerts)
	}

	// The server-set properties come back, and the uid it minted is among them.
	if len(answer.Created) != 1 {
		t.Fatalf("created = %+v, want one entry", answer.Created)
	}
	created := answer.Created["c1"]
	if created["id"] != "42" {
		t.Errorf("created id = %v, want 42", created["id"])
	}
	if created["uid"] != row.UID {
		t.Errorf("created uid = %v, want the stored uid %q", created["uid"], row.UID)
	}
	calendars, _ := created["calendarIds"].(map[string]any)
	if _, ok := calendars["3"]; !ok {
		t.Errorf("created calendarIds = %v, want calendar 3", created["calendarIds"])
	}
}

// An all-day event is floating: local midnight, no zone at all, and a date where
// a timed event carries a local date and time (CalendarController:410-418).
func TestCreateAllDayIsFloatingMidnight(t *testing.T) {
	h, _, writer := newSetHandler(t)

	if _, err := runSet(t, h, `{
		"accountId":"7",
		"create":{"c1":{
			"calendarIds":{"3":true},
			"title":"Feiertag",
			"start":"2026-06-02",
			"duration":"P1D",
			"showWithoutTime":true
		}}
	}`); err != nil {
		t.Fatalf("CalendarEvent/set: %v", err)
	}
	if len(writer.created) != 1 {
		t.Fatalf("%d rows written, want 1", len(writer.created))
	}
	row := writer.created[0]
	if !row.AllDay || row.TimeZone != "" {
		t.Errorf("row = %+v, want an all-day event with no zone", row)
	}
	if !row.StartsAt.Equal(time.Date(2026, time.June, 2, 0, 0, 0, 0, time.UTC)) ||
		!row.EndsAt.Equal(time.Date(2026, time.June, 3, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("row = %+v, want midnight to midnight", row)
	}

	var object map[string]any
	_ = json.Unmarshal(row.JSCalendar, &object)
	if object["start"] != "2026-06-02" || object["showWithoutTime"] != true {
		t.Errorf("stored start = %v, showWithoutTime = %v", object["start"], object["showWithoutTime"])
	}
	if _, ok := object["timeZone"]; ok {
		t.Errorf("stored timeZone = %v, want none on a floating event", object["timeZone"])
	}
}

// Everything a client cannot store is refused by name, with the arguments a
// client reads (RFC 8621 §5.3), and nothing reaches the database.
func TestCreateRefusesWhatItCannotStore(t *testing.T) {
	cases := []struct {
		name     string
		create   string
		property string
	}{
		{"no title", `{"calendarIds":{"3":true},"start":"2026-06-02T09:00:00"}`, "title"},
		{"blank title", `{"calendarIds":{"3":true},"title":"  ","start":"2026-06-02T09:00:00"}`, "title"},
		{"no calendar", `{"title":"x","start":"2026-06-02T09:00:00"}`, "calendarIds"},
		{"two calendars", `{"calendarIds":{"3":true,"4":true},"title":"x","start":"2026-06-02T09:00:00"}`, "calendarIds"},
		{"no start", `{"calendarIds":{"3":true},"title":"x"}`, "start"},
		{"a start with a Z", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00Z"}`, "start"},
		{"a date that does not exist", `{"calendarIds":{"3":true},"title":"x","start":"2026-02-30T09:00:00"}`, "start"},
		{"a duration that is not one", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00","duration":"2 hours"}`, "duration"},
		{"an unknown zone", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00","timeZone":"Mars/Base"}`, "timeZone"},
		{"an unknown status", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00","status":"maybe"}`, "status"},
		{"two locations", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00",
			"locations":{"1":{"name":"a"},"2":{"name":"b"}}}`, "locations"},
		{"a location property that is lost", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00",
			"locations":{"1":{"name":"a","coordinates":"1,2"}}}`, "locations"},
		{"two recurrence rules", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00",
			"recurrenceRules":[{"frequency":"daily"},{"frequency":"weekly"}]}`, "recurrenceRules"},
		{"a rule with no frequency", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00",
			"recurrenceRules":[{"interval":2}]}`, "recurrenceRules"},
		{"an alert nothing would fire", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00",
			"alerts":{"a1":{"action":"display","trigger":{"offset":"soon"}}}}`, "alerts"},
		{"an alert action nothing performs", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00",
			"alerts":{"a1":{"action":"audio","trigger":{"offset":"-PT5M"}}}}`, "alerts"},
		{"a property with no column", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00",
			"participants":{"a@b.test":{"name":"A"}}}`, "participants"},
		{"an override this server cannot key", `{"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00",
			"recurrenceOverrides":{"2026-06-09T09:00:00":{"title":"moved"}}}`, "recurrenceOverrides"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, _, writer := newSetHandler(t)
			answer, err := runSet(t, h, `{"accountId":"7","create":{"c1":`+c.create+`}}`)
			if err != nil {
				t.Fatalf("CalendarEvent/set: %v", err)
			}
			refusal := answer.refused(t, "c1")
			if refusal["type"] != "invalidProperties" {
				t.Fatalf("refusal = %+v, want invalidProperties", refusal)
			}
			if !strings.Contains(refusal["description"].(string), c.property) {
				t.Errorf("description %q does not name %q", refusal["description"], c.property)
			}
			named, _ := refusal["properties"].([]any)
			if len(named) == 0 || named[0] != c.property {
				t.Errorf("properties = %v, want [%q]", refusal["properties"], c.property)
			}
			if len(writer.created) != 0 {
				t.Errorf("%d rows written for a refused create", len(writer.created))
			}
		})
	}
}

// A client echoes back what this server published: those properties are not its
// opinion about anything, and are taken off before the vocabulary is checked
// (IetfCalendarShape::write, SERVER_SET and UNSTORED_DEFAULTS).
func TestCreateIgnoresWhatTheServerPublished(t *testing.T) {
	h, _, writer := newSetHandler(t)

	if _, err := runSet(t, h, `{
		"accountId":"7",
		"create":{"c1":{
			"@type":"Event",
			"id":"99","uid":"kept@plmail.test","created":"2026-01-01T00:00:00Z",
			"updated":"2026-01-01T00:00:00Z","sequence":3,"recurrenceId":"2026-06-02T09:00:00",
			"calendarIds":{"3":true},"title":"Kickoff","start":"2026-06-02T09:00:00",
			"timeZone":"Europe/Berlin","privacy":"public","freeBusyStatus":"busy",
			"priority":0,"useDefaultAlerts":false,"isRecurring":false,
			"plmail.org:isRecurring":false,"baseEventId":null,"kind":"meeting",
			"source":"manual","participants":null,"keywords":null,"links":null,
			"recurrenceOverrides":{},"status":"confirmed"
		}}
	}`); err != nil {
		t.Fatalf("CalendarEvent/set: %v", err)
	}
	if len(writer.created) != 1 {
		t.Fatalf("%d rows written, want 1", len(writer.created))
	}
	if writer.created[0].UID != "kept@plmail.test" {
		t.Errorf("uid = %q, want the client's own uid kept verbatim", writer.created[0].UID)
	}
	// `sequence` is server-set: it is stripped like every other property only this
	// server decides (IetfCalendarShape::SERVER_SET), so a new event starts at 0.
	if writer.created[0].Sequence != 0 {
		t.Errorf("sequence = %d, want 0: a create starts a new revision", writer.created[0].Sequence)
	}
}

// An update writes only what the patch names: everything else is re-supplied from
// what is stored, so a description the client never mentioned survives.
func TestUpdateWritesOnlyWhatThePatchNames(t *testing.T) {
	h, reader, writer := newSetHandler(t)
	reader.events = []cal.Event{storedEvent(9, 3, "series@plmail.test", map[string]any{
		"description": "Zahlen mitbringen",
		"keywords":    map[string]any{"invoices": true},
		"alerts": map[string]any{"display/-PT5M": map[string]any{
			"@type": "Alert", "action": "display",
			"trigger": map[string]any{"@type": "OffsetTrigger", "offset": "-PT5M"},
		}},
		"recurrenceRules": []any{map[string]any{"@type": "RecurrenceRule", "frequency": "weekly"}},
	})}

	answer, err := runSet(t, h, `{"accountId":"7","update":{"9":{"title":"Quartalsplanung Q4"}}}`)
	if err != nil {
		t.Fatalf("CalendarEvent/set: %v", err)
	}
	if _, refused := answer.NotUpdated["9"]; refused {
		t.Fatalf("update refused: %+v", answer.NotUpdated["9"])
	}
	if len(writer.updated) != 1 || writer.updateID != 9 {
		t.Fatalf("writes = %+v for id %d, want one write to 9", writer.updated, writer.updateID)
	}
	row := writer.updated[0]
	if row.Title != "Quartalsplanung Q4" {
		t.Errorf("title = %q, want the patch's", row.Title)
	}
	// The times and the zone it did not name are the stored ones.
	if !row.StartsAt.Equal(time.Date(2026, time.June, 9, 7, 0, 0, 0, time.UTC)) || row.TimeZone != "Europe/Berlin" {
		t.Errorf("times = %s %s, want the stored ones", row.StartsAt, row.TimeZone)
	}
	var object map[string]any
	if err := json.Unmarshal(row.JSCalendar, &object); err != nil {
		t.Fatalf("stored object: %v", err)
	}
	if object["description"] != "Zahlen mitbringen" {
		t.Errorf("description = %v, want the stored one kept", object["description"])
	}
	if _, ok := object["keywords"]; !ok {
		t.Error("keywords were dropped by a patch that named only the title")
	}
	if alerts, ok := object["alerts"].(map[string]any); !ok || len(alerts) != 1 {
		t.Errorf("alerts = %v, want the stored one kept", object["alerts"])
	}
	if rules, ok := object["recurrenceRules"].([]any); !ok || len(rules) != 1 {
		t.Errorf("recurrenceRules = %v, want the stored rule kept", object["recurrenceRules"])
	}
}

// The uid is the event's identity: a patch that renames it is refused
// (JmapEventWriter::update).
func TestUpdateRefusesAUIDChange(t *testing.T) {
	h, reader, _ := newSetHandler(t)
	reader.events = []cal.Event{storedEvent(9, 3, "series@plmail.test", nil)}

	answer, err := runSet(t, h, `{"accountId":"7","update":{"9":{"uid":"other@plmail.test"}}}`)
	if err != nil {
		t.Fatalf("CalendarEvent/set: %v", err)
	}
	refusal := answer.refused(t, "9")
	if refusal["type"] != "invalidProperties" {
		t.Fatalf("refusal = %+v, want invalidProperties", refusal)
	}
}

// An id that names nothing is notFound, and a read-only calendar refuses a write
// by name rather than accepting one a later pull would revert
// (JmapEventWriter::assertWritable).
func TestSetRefusesIDsAndCalendarsItCannotWrite(t *testing.T) {
	h, _, _ := newSetHandler(t)

	answer, err := runSet(t, h, `{"accountId":"7","update":{"99":{"title":"x"}},"destroy":["98"]}`)
	if err != nil {
		t.Fatalf("CalendarEvent/set: %v", err)
	}
	if answer.refused(t, "99")["type"] != "notFound" {
		t.Errorf("update of a missing event = %+v, want notFound", answer.NotUpdated["99"])
	}
	if answer.refused(t, "98")["type"] != "notFound" {
		t.Errorf("destroy of a missing event = %+v, want notFound", answer.NotDestroy["98"])
	}

	answer, err = runSet(t, h, `{"accountId":"7","create":{"c1":{
		"calendarIds":{"4":true},"title":"x","start":"2026-06-02T09:00:00"}}}`)
	if err != nil {
		t.Fatalf("CalendarEvent/set: %v", err)
	}
	if answer.refused(t, "c1")["type"] != "forbidden" {
		t.Errorf("create on a read-only calendar = %+v, want forbidden", answer.NotCreated["c1"])
	}

	answer, err = runSet(t, h, `{"accountId":"7","create":{"c1":{
		"calendarIds":{"77":true},"title":"x","start":"2026-06-02T09:00:00"}}}`)
	if err != nil {
		t.Fatalf("CalendarEvent/set: %v", err)
	}
	if answer.refused(t, "c1")["type"] != "notFound" {
		t.Errorf("create on a missing calendar = %+v, want notFound", answer.NotCreated["c1"])
	}
}

// A destroy answers the ids it took, in the order it was given them.
func TestDestroyAnswersTheIDs(t *testing.T) {
	h, reader, writer := newSetHandler(t)
	reader.events = []cal.Event{storedEvent(9, 3, "a@plmail.test", nil), storedEvent(10, 3, "b@plmail.test", nil)}

	answer, err := runSet(t, h, `{"accountId":"7","destroy":["10","9"]}`)
	if err != nil {
		t.Fatalf("CalendarEvent/set: %v", err)
	}
	if len(answer.Destroyed) != 2 || answer.Destroyed[0] != "10" || answer.Destroyed[1] != "9" {
		t.Fatalf("destroyed = %v, want [10 9]", answer.Destroyed)
	}
	if len(writer.deleted) != 2 || writer.deleted[0] != [2]int32{5, 10} {
		t.Fatalf("deletes = %+v, want both ids removed for user 5", writer.deleted)
	}
}

// ifInState is a promise the change log can keep: a client that read one state and
// writes expecting it to still hold is told stateMismatch (CalendarEventSetMethod:71-79).
func TestSetHonoursIfInState(t *testing.T) {
	h, reader, writer := newSetHandler(t)
	reader.state = "5"

	_, err := runSet(t, h, `{"accountId":"7","ifInState":"4","destroy":["1"]}`)
	if err == nil {
		t.Fatal("a stale ifInState was accepted")
	}
	var methodErr *MethodError
	if !errors.As(err, &methodErr) || methodErr.Type != "stateMismatch" {
		t.Fatalf("error = %v, want stateMismatch", err)
	}
	if len(writer.deleted) != 0 {
		t.Errorf("a refused call reached the database: %+v", writer.deleted)
	}

	answer, err := runSet(t, h, `{"accountId":"7","ifInState":"5","create":{"c1":{
		"calendarIds":{"3":true},"title":"x","start":"2026-06-02T09:00:00"}}}`)
	if err != nil {
		t.Fatalf("a current ifInState was refused: %v", err)
	}
	if answer.OldState != "5" || answer.NewState != "5" {
		t.Errorf("oldState/newState = %q/%q, want 5/5", answer.OldState, answer.NewState)
	}
}

// The answer carries the ids this server set, which is what a client cannot know
// before it writes.
func TestSetAnswersTheAccountAndStates(t *testing.T) {
	h, reader, _ := newSetHandler(t)
	reader.state = "3"

	answer, err := runSet(t, h, `{"accountId":"7"}`)
	if err != nil {
		t.Fatalf("an empty CalendarEvent/set: %v", err)
	}
	if answer.AccountID != "7" || answer.OldState != "3" || answer.NewState != "3" {
		t.Errorf("answer = %+v, want account 7 at state 3", answer)
	}
	if answer.Created == nil || answer.NotCreated == nil || answer.NotUpdated == nil || answer.NotDestroy == nil {
		t.Errorf("answer = %+v, want the empty maps a client iterates", answer)
	}
}

// One event through the whole method: the create that makes it, the patch that
// follows, and the delete that ends it. Each answer names the id the request
// named, which is what a client has to hold on to between the three calls.
func TestSetRoundTripCreatePatchDestroy(t *testing.T) {
	h, reader, writer := newSetHandler(t)

	created, err := runSet(t, h, `{"accountId":"7","create":{"c1":{
		"@type":"Event","calendarIds":{"3":true},"title":"Kickoff",
		"start":"2026-06-09T09:00:00","duration":"PT30M","timeZone":"Europe/Berlin"
	}}}`)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(writer.created) != 1 {
		t.Fatalf("%d rows written, want 1", len(writer.created))
	}
	id, ok := created.Created["c1"]["id"].(string)
	if !ok || id == "" {
		t.Fatalf("created = %+v, want an id the client can patch", created.Created)
	}

	// The row the create wrote, as the read path would publish it.
	reader.events = []cal.Event{storedEvent(9, 3, writer.created[0].UID, nil)}

	patched, err := runSet(t, h, `{"accountId":"7","update":{"9":{"title":"Kickoff Q3","duration":"PT1H"}}}`)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if refusal, refused := patched.NotUpdated["9"]; refused {
		t.Fatalf("update refused: %+v", refusal)
	}
	if len(writer.updated) != 1 || writer.updated[0].Title != "Kickoff Q3" {
		t.Fatalf("writes = %+v, want the patch's title", writer.updated)
	}
	if length := writer.updated[0].EndsAt.Sub(writer.updated[0].StartsAt); length != time.Hour {
		t.Errorf("duration = %s, want the patch's hour", length)
	}
	// What the patch did not name still comes from the row.
	if writer.updated[0].StartsAt.Unix() != writer.created[0].StartsAt.Unix() {
		t.Errorf("start = %s, want the stored one", writer.updated[0].StartsAt)
	}

	destroyed, err := runSet(t, h, `{"accountId":"7","destroy":["9"]}`)
	if err != nil {
		t.Fatalf("destroy: %v", err)
	}
	if len(destroyed.Destroyed) != 1 || destroyed.Destroyed[0] != "9" {
		t.Fatalf("destroyed = %v, want [9]", destroyed.Destroyed)
	}
	if len(writer.deleted) != 1 || writer.deleted[0] != [2]int32{5, 9} {
		t.Errorf("deletes = %+v, want 9 removed for user 5", writer.deleted)
	}
}
