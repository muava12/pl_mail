package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/store"
)

// fakeSidebar is the account list and the one write behind it, without a
// database: it records what the routes asked for and what they wrote, so a route
// that draws another person's account or stores a toggle it refused shows up here.
type fakeSidebar struct {
	accounts []store.AccountSettings
	expanded []int32
	listErr  error
	readErr  error
	writeErr error

	allErr   error
	writes   []write
	readIDs  []int32
	listUser []int32
}

type write struct {
	userID, accountID int32
	expanded          bool
}

func (f *fakeSidebar) SettingsAccounts(_ context.Context, userID int32) ([]store.AccountSettings, error) {
	f.listUser = append(f.listUser, userID)
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.accounts, nil
}

func (f *fakeSidebar) SettingsAccount(_ context.Context, _, id int32) (store.AccountSettings, error) {
	f.readIDs = append(f.readIDs, id)
	if f.readErr != nil {
		return store.AccountSettings{}, f.readErr
	}
	for _, account := range f.accounts {
		if account.ID == id {
			return account, nil
		}
	}
	return store.AccountSettings{}, store.ErrNoSuchAccount
}

func (f *fakeSidebar) ExpandedSidebarAccounts(_ context.Context, _ int32) ([]int32, error) {
	if f.allErr != nil {
		return nil, f.allErr
	}
	return f.expanded, nil
}

func (f *fakeSidebar) SetSidebarAccountExpanded(_ context.Context, userID, accountID int32, expanded bool) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	f.writes = append(f.writes, write{userID: userID, accountID: accountID, expanded: expanded})
	return nil
}

// sidebarUser is the person both routes act for.
func sidebarUser() auth.User { return auth.User{ID: 7, Email: "owner@plmail.test"} }

// twoAccounts is the fixture: a primary account and a second one that is switched
// off and expanded.
func twoAccounts() *fakeSidebar {
	return &fakeSidebar{
		accounts: []store.AccountSettings{
			{ID: 1, Label: "Main", Email: "owner@plmail.test", IsPrimary: true, ColorIndex: 0,
				Flags: store.AccountFlags{Receive: true}},
			{ID: 2, Label: "", Nickname: "Work", Email: "owner@work.test", ColorIndex: 3,
				Flags: store.AccountFlags{}},
		},
		expanded: []int32{2},
	}
}

// serveSidebar runs one request against one route and answers the recorder.
func serveSidebar(t *testing.T, route http.HandlerFunc, method, body string) (*httptest.ResponseRecorder, []map[string]any) {
	t.Helper()
	request := httptest.NewRequest(method, "/api/mail/sidebar/accounts", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	route(recorder, request)

	var answer struct {
		Accounts []map[string]any `json:"accounts"`
	}
	if strings.HasPrefix(recorder.Body.String(), `{"accounts"`) {
		if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
			t.Fatalf("answer is not the list: %v (%s)", err, recorder.Body.String())
		}
	}
	return recorder, answer.Accounts
}

// The list is every account this person owns, with the fields the row draws: the
// label beside the address, the identity colour, the receive switch and whether
// the account is open. The person comes from the session, never from the request.
func TestSidebarAccountsListDrawsEveryAccountOfThePerson(t *testing.T) {
	fake := twoAccounts()
	recorder, accounts := serveSidebar(t, handleSidebarAccounts(fake, sidebarUser()), http.MethodGet, "")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d: %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.listUser) != 1 || fake.listUser[0] != 7 {
		t.Fatalf("the list was read for %v, not the session's person", fake.listUser)
	}
	if len(accounts) != 2 {
		t.Fatalf("%d accounts drawn, want 2", len(accounts))
	}

	first := accounts[0]
	if first["id"].(float64) != 1 || first["label"] != "Main" || first["address"] != "owner@plmail.test" {
		t.Fatalf("first row is %v", first)
	}
	if first["primary"] != true || first["mailEnabled"] != true || first["expanded"] != false {
		t.Fatalf("the primary account's flags are %v", first)
	}

	second := accounts[1]
	if second["expanded"] != true {
		t.Fatalf("the stored expanded account is drawn closed: %v", second)
	}
	if second["mailEnabled"] != false {
		t.Fatalf("an account with its receive switch off is drawn as on: %v", second)
	}
	if second["colorIndex"].(float64) != 3 {
		t.Fatalf("the identity colour is %v, want the account's colorIndex 3", second["colorIndex"])
	}
}

// A preference that cannot be read is every account closed, never an empty
// sidebar: the accounts are the screen's content and the flag is a decoration.
func TestSidebarAccountsListSurvivesAnUnreadablePreference(t *testing.T) {
	fake := twoAccounts()
	fake.allErr = errors.New("settings column is not json")

	recorder, accounts := serveSidebar(t, handleSidebarAccounts(fake, sidebarUser()), http.MethodGet, "")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d: %s", recorder.Code, recorder.Body.String())
	}
	if len(accounts) != 2 {
		t.Fatalf("%d accounts drawn, want 2", len(accounts))
	}
	for _, account := range accounts {
		if account["expanded"] != false {
			t.Fatalf("an account is drawn open without a readable preference: %v", account)
		}
	}
}

// An account list that cannot be read is one sentence, not a half-drawn sidebar.
func TestSidebarAccountsListRefusesWhenTheRowsCannotBeRead(t *testing.T) {
	fake := twoAccounts()
	fake.listErr = errors.New("connection reset")

	recorder, _ := serveSidebar(t, handleSidebarAccounts(fake, sidebarUser()), http.MethodGet, "")

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "could not be read") {
		t.Fatalf("the refusal is %s", recorder.Body.String())
	}
}

// The write stores what the browser sent: the account and the state, for the
// session's person. `expanded` left out opens the account, the shape an older page
// still sends.
func TestSidebarAccountExpandedStoresTheToggle(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		account  int32
		expanded bool
	}{
		{name: "open", body: `{"account": 2, "expanded": true}`, account: 2, expanded: true},
		{name: "close", body: `{"account": 2, "expanded": false}`, account: 2, expanded: false},
		{name: "an older page names only the account", body: `{"account": 1}`, account: 1, expanded: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fake := twoAccounts()
			recorder, _ := serveSidebar(t, handleSidebarAccountExpanded(fake, sidebarUser()), http.MethodPost, test.body)

			if recorder.Code != http.StatusOK {
				t.Fatalf("status %d: %s", recorder.Code, recorder.Body.String())
			}
			if len(fake.writes) != 1 {
				t.Fatalf("%d writes, want 1", len(fake.writes))
			}
			got := fake.writes[0]
			if got.userID != 7 || got.accountID != test.account || got.expanded != test.expanded {
				t.Fatalf("wrote %+v, want person 7 account %d expanded %v", got, test.account, test.expanded)
			}
		})
	}
}

// An account that is not this person's is 404 and nothing is written, which is the
// rule every view route follows for a named account (ADR 0005).
func TestSidebarAccountExpandedRefusesAForeignAccount(t *testing.T) {
	fake := twoAccounts()
	recorder, _ := serveSidebar(t, handleSidebarAccountExpanded(fake, sidebarUser()), http.MethodPost, `{"account": 99, "expanded": true}`)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", recorder.Code)
	}
	if len(fake.writes) != 0 {
		t.Fatalf("a foreign account was written: %+v", fake.writes)
	}
}

// A body with no account names none of them, and the route has no "close them all"
// behind it, so it is a 400 rather than a write against account 0.
func TestSidebarAccountExpandedRefusesABodyWithNoAccount(t *testing.T) {
	fake := twoAccounts()
	recorder, _ := serveSidebar(t, handleSidebarAccountExpanded(fake, sidebarUser()), http.MethodPost, `{"expanded": true}`)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", recorder.Code)
	}
	if len(fake.writes) != 0 {
		t.Fatalf("a write happened without an account: %+v", fake.writes)
	}
}

// A write that fails is told to the browser, not swallowed: the chevron would
// otherwise look saved and come back closed at the next load.
func TestSidebarAccountExpandedReportsAFailedWrite(t *testing.T) {
	fake := twoAccounts()
	fake.writeErr = errors.New("disk full")

	recorder, _ := serveSidebar(t, handleSidebarAccountExpanded(fake, sidebarUser()), http.MethodPost, `{"account": 1, "expanded": true}`)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "could not be saved") {
		t.Fatalf("the refusal is %s", recorder.Body.String())
	}
}
