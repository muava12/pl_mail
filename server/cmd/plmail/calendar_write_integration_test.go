//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The calendar write surface, end to end: a JMAP client creates an event over
// /jmap/api/, reads it back, patches it, and destroys it, against real rows. The
// month route is read in the same file, because the point of the write path is
// what the view then draws.
//
// The unit tests in internal/jmap/calendar prove the vocabulary and the
// projection; internal/store proves the statements. These prove the wiring a
// browser and a phone actually reach.

// addCalendar gives the user a calendar of their own, and answers its id.
func addCalendar(t *testing.T, st *store.Store, userID int32, name, zone string, readOnly bool) int32 {
	t.Helper()
	var id int32
	err := st.DB().QueryRow(context.Background(), `
		INSERT INTO calendar (name, color, time_zone, role, is_visible, is_read_only,
		                      sort_order, created_at, updated_at, usr_id)
		VALUES ($1, '#2563eb', NULLIF($2, ''), 'custom', true, $3, 1, now(), now(), $4)
		RETURNING id`, name, zone, readOnly, userID).Scan(&id)
	if err != nil {
		t.Fatalf("insert calendar: %v", err)
	}
	return id
}

// setCall runs one CalendarEvent/set and answers its result object.
func setCall(t *testing.T, srv *httptest.Server, u scopeUser, args string) map[string]any {
	t.Helper()
	status, answer := callJMAPWithArgs(t, srv, u, "CalendarEvent/set",
		fmt.Sprintf(`{"accountId":%q,%s}`, fmt.Sprint(u.accountID), args))
	if status != http.StatusOK {
		t.Fatalf("CalendarEvent/set -> %d", status)
	}
	if _, refused := answer.value["type"]; refused {
		t.Fatalf("CalendarEvent/set answered an error: %v", answer.value)
	}
	return answer.value
}

// createdID reads the id a create answered for one creation id.
func createdID(t *testing.T, result map[string]any, creationID string) string {
	t.Helper()
	created, ok := result["created"].(map[string]any)
	if !ok {
		t.Fatalf("created = %v, want a map", result["created"])
	}
	entry, ok := created[creationID].(map[string]any)
	if !ok {
		t.Fatalf("created[%q] = %v, want the server-set properties", creationID, created[creationID])
	}
	id, _ := entry["id"].(string)
	if id == "" {
		t.Fatalf("created[%q] = %v, want an id", creationID, entry)
	}
	return id
}

// refusal reads one id's SetError from whichever answer carries it.
func refusal(t *testing.T, result map[string]any, id string) map[string]any {
	t.Helper()
	for _, key := range []string{"notCreated", "notUpdated", "notDestroyed"} {
		refusals, _ := result[key].(map[string]any)
		if entry, ok := refusals[id].(map[string]any); ok {
			return entry
		}
	}
	t.Fatalf("nothing was refused for %q; answer = %v", id, result)
	return nil
}

// A create, a read, a patch and a destroy, each through the method a client calls.
func TestCalendarEventSetRoundTripOverHTTP(t *testing.T) {
	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t119-crud", true)
	calendar := addCalendar(t, st, alice.userID, "Work", "", false)
	srv := newScopeServer(t)

	// Create.
	create := setCall(t, srv, alice, fmt.Sprintf(`"create":{"c1":{
		"calendarIds":{"%d":true},
		"title":"Quartalsplanung",
		"description":"Zahlen mitbringen",
		"locations":{"1":{"@type":"Location","name":"Raum Elbe"}},
		"start":"2026-06-02T09:00:00",
		"duration":"PT2H",
		"alerts":{"display/-PT10M":{"@type":"Alert","action":"display",
			"trigger":{"@type":"OffsetTrigger","offset":"-PT10M"}}}
	}}`, calendar))
	id := createdID(t, create, "c1")
	mintedUID, _ := create["created"].(map[string]any)["c1"].(map[string]any)["uid"].(string)
	if mintedUID == "" {
		t.Fatalf("the create answered no uid: %v", create)
	}

	// Read it back as JSCalendar.
	read := func() map[string]any {
		t.Helper()
		status, answer := callJMAPWithArgs(t, srv, alice, "CalendarEvent/get",
			fmt.Sprintf(`{"accountId":%q,"ids":[%q]}`, fmt.Sprint(alice.accountID), id))
		if status != http.StatusOK {
			t.Fatalf("CalendarEvent/get -> %d", status)
		}
		list, _ := answer.value["list"].([]any)
		if len(list) != 1 {
			t.Fatalf("CalendarEvent/get list = %v, want the one event", answer.value["list"])
		}
		object, ok := list[0].(map[string]any)
		if !ok {
			t.Fatalf("CalendarEvent/get list[0] = %v", list[0])
		}
		return object
	}

	object := read()
	if object["title"] != "Quartalsplanung" || object["description"] != "Zahlen mitbringen" {
		t.Errorf("object = %+v, want the posted title and description", object)
	}
	if object["start"] != "2026-06-02T09:00:00" || object["duration"] != "PT2H" {
		t.Errorf("object start/duration = %v/%v, want the posted ones", object["start"], object["duration"])
	}
	if object["uid"] != mintedUID {
		t.Errorf("object uid = %v, want the one the create answered (%q)", object["uid"], mintedUID)
	}
	calendars, _ := object["calendarIds"].(map[string]any)
	if _, ok := calendars[fmt.Sprint(calendar)]; !ok {
		t.Errorf("object calendarIds = %v, want calendar %d", object["calendarIds"], calendar)
	}
	alerts, _ := object["alerts"].(map[string]any)
	if _, ok := alerts["display/-PT10M"]; !ok {
		t.Errorf("object alerts = %v, want the posted alarm", object["alerts"])
	}

	// Patch the title and the time. Everything the patch does not name is kept.
	update := setCall(t, srv, alice, fmt.Sprintf(`"update":{%q:{"title":"Quartalsplanung Q4",
		"start":"2026-06-02T11:00:00"}}`, id))
	if _, ok := update["updated"].(map[string]any)[id]; !ok {
		t.Fatalf("updated = %v, want the patched id", update["updated"])
	}
	object = read()
	if object["title"] != "Quartalsplanung Q4" || object["start"] != "2026-06-02T11:00:00" {
		t.Errorf("object after update = %+v, want the patched title and start", object)
	}
	if object["description"] != "Zahlen mitbringen" {
		t.Errorf("description = %v, want the stored one kept", object["description"])
	}
	if object["duration"] != "PT2H" {
		t.Errorf("duration = %v, want the stored length kept", object["duration"])
	}

	// Destroy, and then the same id is not found rather than answering an object.
	destroy := setCall(t, srv, alice, fmt.Sprintf(`"destroy":[%q]`, id))
	destroyed, _ := destroy["destroyed"].([]any)
	if len(destroyed) != 1 || destroyed[0] != id {
		t.Fatalf("destroyed = %v, want [%s]", destroy["destroyed"], id)
	}
	status, answer := callJMAPWithArgs(t, srv, alice, "CalendarEvent/get",
		fmt.Sprintf(`{"accountId":%q,"ids":[%q]}`, fmt.Sprint(alice.accountID), id))
	if status != http.StatusOK {
		t.Fatalf("CalendarEvent/get after destroy -> %d", status)
	}
	notFound, _ := answer.value["notFound"].([]any)
	if len(notFound) != 1 || notFound[0] != id {
		t.Fatalf("notFound = %v, want [%s]", answer.value["notFound"], id)
	}
	if list, _ := answer.value["list"].([]any); len(list) != 0 {
		t.Fatalf("the destroyed event still reads: %v", list)
	}
}

// An event this server cannot store is refused by property, and nothing is
// written.
func TestCalendarEventSetRefusesAnInvalidEvent(t *testing.T) {
	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t119-refuse", true)
	calendar := addCalendar(t, st, alice.userID, "Work", "", false)
	srv := newScopeServer(t)

	result := setCall(t, srv, alice, fmt.Sprintf(`"create":{"c1":{
		"calendarIds":{"%d":true},
		"title":"   ",
		"start":"2026-06-02T09:00:00"
	}}`, calendar))

	refused := refusal(t, result, "c1")
	if refused["type"] != "invalidProperties" {
		t.Fatalf("refusal = %v, want invalidProperties", refused)
	}
	properties, _ := refused["properties"].([]any)
	if len(properties) != 1 || properties[0] != "title" {
		t.Fatalf("properties = %v, want [title]", refused["properties"])
	}

	// Nothing reached the table: a month query over the window finds no event.
	status, answer := callJMAPWithArgs(t, srv, alice, "CalendarEvent/query", fmt.Sprintf(
		`{"accountId":%q,"filter":{"after":"2026-06-01T00:00:00Z","before":"2026-07-01T00:00:00Z"}}`,
		fmt.Sprint(alice.accountID)))
	if status != http.StatusOK {
		t.Fatalf("CalendarEvent/query -> %d", status)
	}
	if ids, _ := answer.value["ids"].([]any); len(ids) != 0 {
		t.Fatalf("ids = %v, want none after a refused create", ids)
	}

	// The same sentence for a duration this server would have to guess at.
	result = setCall(t, srv, alice, fmt.Sprintf(`"create":{"c1":{
		"calendarIds":{"%d":true},
		"title":"Kickoff",
		"start":"2026-06-02T09:00:00",
		"duration":"2 hours"
	}}`, calendar))
	if properties, _ := refusal(t, result, "c1")["properties"].([]any); len(properties) != 1 || properties[0] != "duration" {
		t.Fatalf("properties = %v, want [duration]", refusal(t, result, "c1")["properties"])
	}
}

// A repeating event is drawn as its occurrences in the window a month asks for,
// and the month route answers them without the browser deriving anything: the
// expansion is the read path's, and this proves the write path feeds it.
func TestRecurringEventFillsTheMonthWindow(t *testing.T) {
	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t119-recur", true)
	calendar := addCalendar(t, st, alice.userID, "Work", "UTC", false)
	srv := newScopeServer(t)

	// 2 March 2026 is a Monday; the rule repeats it every week until April.
	create := setCall(t, srv, alice, fmt.Sprintf(`"create":{"c1":{
		"calendarIds":{"%d":true},
		"title":"Standup",
		"start":"2026-03-02T09:00:00",
		"duration":"PT30M",
		"timeZone":"UTC",
		"recurrenceRules":[{"@type":"RecurrenceRule","frequency":"weekly",
			"until":"2026-03-31T09:00:00"}]
	}}`, calendar))
	id := createdID(t, create, "c1")

	// CalendarEvent/get with a window expands the rule, and every instance names
	// the occurrence it is.
	status, answer := callJMAPWithArgs(t, srv, alice, "CalendarEvent/get", fmt.Sprintf(
		`{"accountId":%q,"ids":[%q],"expandRecurrences":true,
		  "after":"2026-03-01T00:00:00Z","before":"2026-04-01T00:00:00Z"}`,
		fmt.Sprint(alice.accountID), id))
	if status != http.StatusOK {
		t.Fatalf("CalendarEvent/get -> %d", status)
	}
	list, _ := answer.value["list"].([]any)
	want := []string{
		"2026-03-02T09:00:00", "2026-03-09T09:00:00", "2026-03-16T09:00:00",
		"2026-03-23T09:00:00", "2026-03-30T09:00:00",
	}
	if len(list) != len(want) {
		t.Fatalf("%d instances in March, want %d: %v", len(list), len(want), list)
	}
	for i, raw := range list {
		object, _ := raw.(map[string]any)
		if object["recurrenceId"] != want[i] || object["start"] != want[i] {
			t.Errorf("instance %d = %v/%v, want both %s", i, object["start"], object["recurrenceId"], want[i])
		}
		// The expanded instance answers for itself: repeating the rule would invite
		// the month view to expand it a second time.
		if _, repeated := object["recurrenceRules"]; repeated {
			t.Errorf("instance %d carries recurrenceRules: %v", i, object["recurrenceRules"])
		}
	}

	// And the route the browser actually calls draws the same five, in the same
	// month, from one read.
	key, _, err := auth.KeyFromEnv()
	if err != nil {
		t.Fatalf("KeyFromEnv: %v", err)
	}
	sessions := auth.NewSessions(key)
	sealed, err := sessions.Seal(sessions.New(alice.userID, alice.email, alice.passwordHash))
	if err != nil {
		t.Fatalf("seal session: %v", err)
	}
	request, err := http.NewRequest(http.MethodGet, srv.URL+"/api/calendar/events?month=2026-03&tz=UTC", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: sealed})
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET /api/calendar/events: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/calendar/events -> %d", response.StatusCode)
	}
	var month struct {
		Occurrences []struct {
			EventID      string `json:"eventId"`
			Title        string `json:"title"`
			Start        string `json:"start"`
			StartDate    string `json:"startDate"`
			RecurrenceID string `json:"recurrenceId"`
		} `json:"occurrences"`
	}
	if err := json.NewDecoder(response.Body).Decode(&month); err != nil {
		t.Fatalf("decode month: %v", err)
	}
	if len(month.Occurrences) != len(want) {
		t.Fatalf("the month drew %d occurrences, want %d: %+v", len(month.Occurrences), len(want), month.Occurrences)
	}
	for i, occurrence := range month.Occurrences {
		if occurrence.EventID != id {
			t.Errorf("occurrence %d names event %q, want %q", i, occurrence.EventID, id)
		}
		if occurrence.StartDate != want[i][:10] {
			t.Errorf("occurrence %d is drawn on %q, want %q", i, occurrence.StartDate, want[i][:10])
		}
	}
}

// The browser's own routes, with the cookie a page holds: the editor creates,
// patches and deletes through them, and the month the page drew changes.
func TestBrowserCalendarRoutesWriteThroughTheMethod(t *testing.T) {
	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t119-browser", true)
	calendar := addCalendar(t, st, alice.userID, "Work", "UTC", false)
	srv := newScopeServer(t)

	key, _, err := auth.KeyFromEnv()
	if err != nil {
		t.Fatalf("KeyFromEnv: %v", err)
	}
	sessions := auth.NewSessions(key)
	sealed, err := sessions.Seal(sessions.New(alice.userID, alice.email, alice.passwordHash))
	if err != nil {
		t.Fatalf("seal session: %v", err)
	}

	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		request, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: sealed})
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer response.Body.Close()
		answer := map[string]any{}
		_ = json.NewDecoder(response.Body).Decode(&answer)
		return response.StatusCode, answer
	}

	status, created := call(http.MethodPost, "/api/calendar/events", fmt.Sprintf(`{
		"calendarIds":{"%d":true},"title":"Planning","start":"2026-06-02T09:00:00",
		"duration":"PT1H","timeZone":"UTC"}`, calendar))
	if status != http.StatusCreated {
		t.Fatalf("POST /api/calendar/events -> %d %v", status, created)
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("created = %v, want an id", created)
	}

	// The month the page reads draws it.
	if status, month := call(http.MethodGet, "/api/calendar/events?month=2026-06&tz=UTC", ""); status != http.StatusOK {
		t.Fatalf("GET month -> %d", status)
	} else if occurrences, _ := month["occurrences"].([]any); len(occurrences) != 1 {
		t.Fatalf("month drew %d occurrences, want the new one: %v", len(occurrences), month["occurrences"])
	}

	// The editor loads one event as the method publishes it.
	status, loaded := call(http.MethodGet, "/api/calendar/events/"+id, "")
	if status != http.StatusOK || loaded["title"] != "Planning" {
		t.Fatalf("GET one -> %d %v", status, loaded)
	}

	// A patch lands, and the month draws the new title.
	if status, updated := call(http.MethodPut, "/api/calendar/events/"+id, `{"title":"Planning Q4"}`); status != http.StatusOK {
		t.Fatalf("PUT -> %d %v", status, updated)
	}
	if status, loaded := call(http.MethodGet, "/api/calendar/events/"+id, ""); status != http.StatusOK || loaded["title"] != "Planning Q4" {
		t.Fatalf("after PUT: %d %v", status, loaded)
	}

	// And deleting it takes it out of the month.
	if status, destroyed := call(http.MethodDelete, "/api/calendar/events/"+id, ""); status != http.StatusOK || destroyed["destroyed"] != id {
		t.Fatalf("DELETE -> %d %v", status, destroyed)
	}
	if status, month := call(http.MethodGet, "/api/calendar/events?month=2026-06&tz=UTC", ""); status != http.StatusOK {
		t.Fatalf("GET month after delete -> %d", status)
	} else if occurrences, _ := month["occurrences"].([]any); len(occurrences) != 0 {
		t.Fatalf("the month still draws %v", occurrences)
	}
}
