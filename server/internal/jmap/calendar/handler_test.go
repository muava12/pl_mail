package calendar

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	cal "github.com/muava12/pl_mail/server/internal/calendar"
)

// fakeReader answers the handler without a database, so a test can assert what
// the handler passes down: the window it parsed, and the ids it asked for.
type fakeReader struct {
	userID      int32
	state       string
	events      []cal.Event
	lastQuery   cal.Query
	queryCalls  int
	getIDs      []int32
	instanceLog int
}

func (f *fakeReader) UserOfAccount(_ context.Context, accountID int32) (int32, error) {
	if f.userID == 0 {
		return accountID, nil
	}
	return f.userID, nil
}

func (f *fakeReader) State(_ context.Context, _ int32) (string, error) { return f.state, nil }

func (f *fakeReader) Ids(_ context.Context, q cal.Query) ([]int32, error) {
	f.lastQuery = q
	f.queryCalls++
	out := make([]int32, 0, len(f.events))
	for _, e := range f.events {
		out = append(out, e.ID)
	}
	return out, nil
}

func (f *fakeReader) Get(_ context.Context, _ int32, ids []int32) ([]cal.Event, error) {
	f.getIDs = ids
	byID := make(map[int32]cal.Event, len(f.events))
	for _, e := range f.events {
		byID[e.ID] = e
	}
	out := make([]cal.Event, 0, len(ids))
	for _, id := range ids {
		if e, ok := byID[id]; ok {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeReader) Instances(_ context.Context, q cal.Query) ([]cal.Instance, error) {
	f.instanceLog++
	out := make([]cal.Instance, 0, len(f.events))
	for _, e := range f.events {
		occ := cal.Expand(e, q.Window.From, q.Window.To)
		for _, item := range occ {
			out = append(out, cal.Instance{Event: e, Occurrence: item})
		}
	}
	return out, nil
}

func newHandler(reader Reader) *Handler {
	return &Handler{
		Reader:      reader,
		AccountList: []jmapserver.Account{{ID: jmap.ID("7"), Name: "test@plmail.test"}},
	}
}

func fixtureEvent(id int32, start time.Time) cal.Event {
	return cal.Event{
		ID: id, CalendarID: 1, UID: "e" + string(rune('a'+id)), StartsAt: start,
		EndsAt: start.Add(time.Hour), Status: "confirmed", Privacy: "public",
		JS: map[string]any{},
	}
}

// A calendar query is a window. Without both bounds the handler refuses instead of
// reading an unbounded history, and it refuses before touching the database.
func TestQueryRequiresAWindow(t *testing.T) {
	reader := &fakeReader{state: "0"}
	h := newHandler(reader)

	cases := []string{
		`{"accountId":"7","filter":{}}`,
		`{"accountId":"7","filter":{"before":"2026-04-01T00:00:00Z"}}`,
		`{"accountId":"7","filter":{"after":"2026-03-01T00:00:00Z"}}`,
		`{"accountId":"7","filter":{"after":"2026-04-01T00:00:00Z","before":"2026-03-01T00:00:00Z"}}`,
		`{"accountId":"7","filter":{"after":"march","before":"2026-04-01T00:00:00Z"}}`,
	}
	for _, args := range cases {
		_, err := h.Handle("CalendarEvent/query", json.RawMessage(args))
		if err == nil {
			t.Errorf("%s was answered; a windowless query must be refused", args)
			continue
		}
		if methodErr, ok := err.(*MethodError); !ok || methodErr.Type != CodeInvalidArguments {
			t.Errorf("%s: error = %v, want invalidArguments", args, err)
		}
	}
	if reader.queryCalls != 0 {
		t.Errorf("%d reads reached the database for a refused query", reader.queryCalls)
	}
}

// The window the client sends is the window the read uses, to the second.
func TestQueryPassesTheWindowDown(t *testing.T) {
	reader := &fakeReader{state: "0", events: []cal.Event{
		fixtureEvent(1, time.Date(2026, time.March, 4, 9, 0, 0, 0, time.UTC)),
	}}
	h := newHandler(reader)

	body, err := h.Handle("CalendarEvent/query", json.RawMessage(
		`{"accountId":"7","filter":{"after":"2026-03-01T00:00:00Z","before":"2026-04-01T00:00:00Z","title":"stand"}}`))
	if err != nil {
		t.Fatalf("CalendarEvent/query: %v", err)
	}

	want := cal.Window{
		From: time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC),
	}
	if !reader.lastQuery.Window.From.Equal(want.From) || !reader.lastQuery.Window.To.Equal(want.To) {
		t.Errorf("window passed down = %v, want %v", reader.lastQuery.Window, want)
	}
	if reader.lastQuery.Title != "stand" {
		t.Errorf("title filter = %q, want \"stand\"", reader.lastQuery.Title)
	}

	response := body.(map[string]any)
	ids := response["ids"].([]string)
	if len(ids) != 1 || ids[0] != "1" {
		t.Errorf("ids = %v, want [1]", ids)
	}
	if response["queryState"] != "0" {
		t.Errorf("queryState = %v, want 0", response["queryState"])
	}
}

// inCalendar is an id set, in either of the two shapes JMAP allows.
func TestQueryReadsInCalendarAsIdSet(t *testing.T) {
	reader := &fakeReader{state: "0"}
	h := newHandler(reader)

	if _, err := h.Handle("CalendarEvent/query", json.RawMessage(
		`{"accountId":"7","filter":{"after":"2026-03-01T00:00:00Z","before":"2026-04-01T00:00:00Z","inCalendar":{"3":true,"4":true}}}`)); err != nil {
		t.Fatalf("object id set: %v", err)
	}
	if len(reader.lastQuery.CalendarIDs) != 2 {
		t.Errorf("calendar ids = %v, want two", reader.lastQuery.CalendarIDs)
	}

	if _, err := h.Handle("CalendarEvent/query", json.RawMessage(
		`{"accountId":"7","filter":{"after":"2026-03-01T00:00:00Z","before":"2026-04-01T00:00:00Z","inCalendar":["5"]}}`)); err != nil {
		t.Fatalf("array id set: %v", err)
	}
	if len(reader.lastQuery.CalendarIDs) != 1 || reader.lastQuery.CalendarIDs[0] != 5 {
		t.Errorf("calendar ids = %v, want [5]", reader.lastQuery.CalendarIDs)
	}
}

func TestQuerySlicesPositionAndLimit(t *testing.T) {
	reader := &fakeReader{state: "0", events: []cal.Event{
		fixtureEvent(1, time.Date(2026, time.March, 2, 9, 0, 0, 0, time.UTC)),
		fixtureEvent(2, time.Date(2026, time.March, 9, 9, 0, 0, 0, time.UTC)),
		fixtureEvent(3, time.Date(2026, time.March, 16, 9, 0, 0, 0, time.UTC)),
	}}
	h := newHandler(reader)

	body, err := h.Handle("CalendarEvent/query", json.RawMessage(
		`{"accountId":"7","filter":{"after":"2026-03-01T00:00:00Z","before":"2026-04-01T00:00:00Z"},"position":1,"limit":1}`))
	if err != nil {
		t.Fatalf("CalendarEvent/query: %v", err)
	}
	response := body.(map[string]any)
	ids := response["ids"].([]string)
	if len(ids) != 1 || ids[0] != "2" {
		t.Errorf("ids = %v, want [2]", ids)
	}
	if response["position"] != 1 {
		t.Errorf("position = %v, want 1", response["position"])
	}
	if response["total"] != 3 {
		t.Errorf("total = %v, want 3", response["total"])
	}
}

// Without expandRecurrences the event comes back with its rule, which is what a
// client needs to show the series; with it and a window, one object per instance.
func TestGetExpandsOnlyInsideAWindow(t *testing.T) {
	start := time.Date(2026, time.March, 2, 9, 0, 0, 0, time.UTC)
	rule := cal.RecurrenceRule{Frequency: "weekly", Count: 3}
	e := fixtureEvent(1, start)
	e.Recurring = true
	e.Rules = []cal.RecurrenceRule{rule}

	reader := &fakeReader{state: "0", events: []cal.Event{e}}
	h := newHandler(reader)

	body, err := h.Handle("CalendarEvent/get", json.RawMessage(`{"accountId":"7","ids":["1"]}`))
	if err != nil {
		t.Fatalf("CalendarEvent/get: %v", err)
	}
	list := body.(map[string]any)["list"].([]map[string]any)
	if len(list) != 1 {
		t.Fatalf("%d objects, want 1", len(list))
	}
	if _, ok := list[0]["recurrenceRules"]; !ok {
		t.Errorf("the series object lost its rule: %v", list[0])
	}

	body, err = h.Handle("CalendarEvent/get", json.RawMessage(
		`{"accountId":"7","ids":["1"],"expandRecurrences":true,"after":"2026-03-01T00:00:00Z","before":"2026-04-01T00:00:00Z"}`))
	if err != nil {
		t.Fatalf("expanded get: %v", err)
	}
	list = body.(map[string]any)["list"].([]map[string]any)
	if len(list) != 3 {
		t.Fatalf("%d instances, want 3: %v", len(list), list)
	}
	for _, obj := range list {
		if obj["recurrenceId"] == nil || obj["recurrenceId"] == "" {
			t.Errorf("an instance has no recurrenceId: %v", obj)
		}
		if _, ok := obj["recurrenceRules"]; ok {
			t.Errorf("an expanded instance repeats the rule: %v", obj)
		}
	}
}

// Expanding without a window is refused: there is no bounded answer to "all
// instances of this rule".
func TestGetExpandNeedsAWindow(t *testing.T) {
	reader := &fakeReader{state: "0", events: []cal.Event{fixtureEvent(1, time.Date(2026, time.March, 2, 9, 0, 0, 0, time.UTC))}}
	h := newHandler(reader)

	_, err := h.Handle("CalendarEvent/get", json.RawMessage(`{"accountId":"7","ids":["1"],"expandRecurrences":true}`))
	if err == nil {
		t.Fatal("an expandRecurrences get without after/before was answered")
	}
	if methodErr, ok := err.(*MethodError); !ok || methodErr.Type != CodeInvalidArguments {
		t.Errorf("error = %v, want invalidArguments", err)
	}
}

func TestGetRejectsUnknownAccountAndEmptyIDs(t *testing.T) {
	h := newHandler(&fakeReader{state: "0"})

	_, err := h.Handle("CalendarEvent/get", json.RawMessage(`{"accountId":"99","ids":["1"]}`))
	if methodErr, ok := err.(*MethodError); !ok || methodErr.Type != CodeAccountNotFound {
		t.Errorf("unknown account: error = %v, want accountNotFound", err)
	}

	_, err = h.Handle("CalendarEvent/get", json.RawMessage(`{"accountId":"7","ids":[]}`))
	if methodErr, ok := err.(*MethodError); !ok || methodErr.Type != CodeInvalidArguments {
		t.Errorf("empty ids: error = %v, want invalidArguments", err)
	}

	_, err = h.Handle("CalendarEvent/get", json.RawMessage(`{"ids":["1"]}`))
	if methodErr, ok := err.(*MethodError); !ok || methodErr.Type != CodeInvalidArguments {
		t.Errorf("missing accountId: error = %v, want invalidArguments", err)
	}
}

// A properties list narrows the object; id always comes back.
func TestGetHonoursProperties(t *testing.T) {
	reader := &fakeReader{state: "0", events: []cal.Event{fixtureEvent(1, time.Date(2026, time.March, 2, 9, 0, 0, 0, time.UTC))}}
	h := newHandler(reader)

	body, err := h.Handle("CalendarEvent/get", json.RawMessage(`{"accountId":"7","ids":["1"],"properties":["title"]}`))
	if err != nil {
		t.Fatalf("CalendarEvent/get: %v", err)
	}
	list := body.(map[string]any)["list"].([]map[string]any)
	if len(list) != 1 {
		t.Fatalf("%d objects, want 1", len(list))
	}
	if _, ok := list[0]["id"]; !ok {
		t.Errorf("id was dropped by the property filter")
	}
	if _, ok := list[0]["start"]; ok {
		t.Errorf("start was returned although it was not asked for")
	}
}
