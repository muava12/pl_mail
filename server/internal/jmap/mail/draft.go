package mail

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/muava12/pl_mail/server/internal/store"
)

// UndoWindow is how long a composed message waits before the send queue may
// take it. It is the server's number, not the browser's: a client that never
// comes back still sends, and a client that cancels inside the window is obeyed
// because the row is not due yet.
const UndoWindow = 10 * time.Second

// errNoSuchMailbox means the client named a mailbox id this account does not own.
//
// It is a sentinel rather than an answer because the two writers answer it
// differently: Email/set has nowhere to file the draft (invalidProperties), while
// Email/import must refuse to write into another account's folder at all
// (forbidden). One resolution, two answers.
var errNoSuchMailbox = errors.New("mailbox is not in this account")

// A draft is written through two ordinary JMAP methods: Email/set create makes
// one, Email/set update edits one. The parsers below are pure, so the payload a
// client sends is checked by a unit test without a database.

// draftFields is the part of an Email/set patch that writes what a person typed.
// Each field is optional on an update and required on a create: absent means
// "leave it as it is", which is why the set flags are here.
type draftFields struct {
	setSubject bool
	subject    string
	setTo      bool
	to         []store.DraftAddress
	setCc      bool
	cc         []store.DraftAddress
	setBody    bool
	body       string
}

// draftProperties is the create and update body as a client sends it.
//
// bodyValues and textBody are the RFC 8621 pair: textBody names a part, and
// bodyValues holds that part's text. A client that sends neither is a draft with
// an empty body, not an error.
type draftProperties struct {
	MailboxIDs map[string]bool `json:"mailboxIds"`
	Keywords   map[string]bool `json:"keywords"`
	Subject    *string         `json:"subject"`
	To         json.RawMessage `json:"to"`
	Cc         json.RawMessage `json:"cc"`
	BodyValues map[string]struct {
		Value string `json:"value"`
	} `json:"bodyValues"`
	TextBody []struct {
		PartID string `json:"partId"`
	} `json:"textBody"`
}

// draftFromCreate reads the properties of an Email/set create into the fields a
// new draft is stored with. A create that does not say $draft is refused: the
// only message this port can make is one a person wrote, and a create that
// quietly became an ordinary message would be filed as an arrived one.
func draftFromCreate(raw json.RawMessage) (draftProperties, draftFields, *MethodError) {
	var props draftProperties
	if err := json.Unmarshal(raw, &props); err != nil {
		return props, draftFields{}, &MethodError{
			Type:        CodeInvalidArguments,
			Description: "Each created email must be an object.",
		}
	}

	if !props.Keywords["$draft"] {
		return props, draftFields{}, &MethodError{
			Type:        "invalidProperties",
			Description: "Only a draft can be created: set the $draft keyword.",
		}
	}

	fields := draftFields{setSubject: true, setTo: true, setCc: true, setBody: true}
	if props.Subject != nil {
		fields.subject = *props.Subject
	}

	to, err := jmapAddresses(props.To)
	if err != nil {
		return props, draftFields{}, err
	}
	cc, err := jmapAddresses(props.Cc)
	if err != nil {
		return props, draftFields{}, err
	}
	fields.to = to
	fields.cc = cc
	fields.body = bodyText(props)

	return props, fields, nil
}

// draftFieldsFromPatch reads the draft half of an Email/set update. A property
// the patch does not carry stays unset, so an edit that only fixes the subject
// does not wipe the body.
func draftFieldsFromPatch(raw json.RawMessage) (draftFields, *MethodError) {
	var props draftProperties
	if err := json.Unmarshal(raw, &props); err != nil {
		return draftFields{}, &MethodError{
			Type:        CodeInvalidArguments,
			Description: "Each updated email must be an object.",
		}
	}

	var fields draftFields
	if props.Subject != nil {
		fields.setSubject = true
		fields.subject = *props.Subject
	}
	if !isNull(props.To) {
		to, err := jmapAddresses(props.To)
		if err != nil {
			return draftFields{}, err
		}
		fields.setTo = true
		fields.to = to
	}
	if !isNull(props.Cc) {
		cc, err := jmapAddresses(props.Cc)
		if err != nil {
			return draftFields{}, err
		}
		fields.setCc = true
		fields.cc = cc
	}
	if len(props.BodyValues) > 0 {
		fields.setBody = true
		fields.body = bodyText(props)
	}

	return fields, nil
}

// touched reports whether the patch writes any property a person typed. An
// update carrying none of them is the keyword and mailbox patch the port already
// answered.
func (f draftFields) touched() bool {
	return f.setSubject || f.setTo || f.setCc || f.setBody
}

// apply returns the draft an existing row becomes, given what it holds now.
func (f draftFields) apply(current store.Draft) store.Draft {
	if f.setSubject {
		current.Subject = f.subject
	}
	if f.setTo {
		current.To = f.to
	}
	if f.setCc {
		current.Cc = f.cc
	}
	if f.setBody {
		current.Body = f.body
	}
	return current
}

// bodyText reads the body from the bodyValues pair. The parts textBody names win;
// a create with one body part and no textBody still has a body, because refusing
// it would lose text a person typed.
func bodyText(props draftProperties) string {
	if len(props.BodyValues) == 0 {
		return ""
	}
	for _, part := range props.TextBody {
		if value, ok := props.BodyValues[part.PartID]; ok {
			return value.Value
		}
	}
	if len(props.BodyValues) == 1 {
		for _, value := range props.BodyValues {
			return value.Value
		}
	}
	return ""
}

// jmapAddresses reads a JMAP EmailAddress list. "email" is the RFC's name for
// the address; "address" is the name the stored column uses, and both are read
// so a client written against either works.
func jmapAddresses(raw json.RawMessage) ([]store.DraftAddress, *MethodError) {
	if isNull(raw) {
		return nil, nil
	}

	var entries []struct {
		Name    string `json:"name"`
		Email   string `json:"email"`
		Address string `json:"address"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, &MethodError{
			Type:        "invalidProperties",
			Description: `"to" and "cc" must be a list of addresses.`,
		}
	}

	list := make([]store.DraftAddress, 0, len(entries))
	for _, entry := range entries {
		address := entry.Email
		if address == "" {
			address = entry.Address
		}
		if address == "" {
			return nil, &MethodError{
				Type:        "invalidProperties",
				Description: "Every recipient needs an email address.",
			}
		}
		list = append(list, store.DraftAddress{Name: entry.Name, Address: address})
	}
	return list, nil
}

// createDraft stores one created email and writes the JMAP answer for it. The
// mailbox the drafts live in is the one the create names, or the account's
// Drafts mailbox when it names none.
func (h *Handler) createDraft(ctx context.Context, accountID int32, props draftProperties, fields draftFields,
	created, notCreated map[string]any, tempID string) {

	mailboxID, err := h.draftMailbox(ctx, accountID, props.MailboxIDs)
	if err != nil {
		notCreated[tempID] = errorObject(err)
		return
	}

	id, err := h.Store.SaveDraft(ctx, accountID, mailboxID, fields.apply(store.Draft{}))
	if err != nil {
		notCreated[tempID] = errorObject(unexpected("Email/set", err))
		return
	}

	// A draft is a message in a thread like any other: the composer's own reply
	// has to land in one place, and a draft with no thread would be invisible to
	// Thread/get.
	if err := h.Store.ThreadMessage(ctx, id); err != nil {
		notCreated[tempID] = errorObject(unexpected("Email/set", err))
		return
	}

	created[tempID] = map[string]any{"id": strconv.Itoa(int(id)), "blobId": nil}
}

// draftMailbox resolves the mailbox a draft is filed into. The create may name
// one of the account's mailboxes; anything else is invalidProperties rather than
// a draft that vanishes into a mailbox the client cannot list.
func (h *Handler) draftMailbox(ctx context.Context, accountID int32, named map[string]bool) (int32, error) {
	if len(named) == 0 {
		id, err := h.Store.EnsureDraftMailbox(ctx, accountID)
		if err != nil {
			return 0, unexpected("Email/set", err)
		}
		return id, nil
	}

	target, err := h.ownedMailbox(ctx, accountID, named)
	if err == nil {
		return target, nil
	}
	var methodErr *MethodError
	if errors.As(err, &methodErr) {
		// The ids themselves are malformed, and moveTarget already said how.
		return 0, methodErr
	}
	if errors.Is(err, errNoSuchMailbox) {
		return 0, &MethodError{
			Type:        "invalidProperties",
			Description: "mailboxIds names no mailbox of this account.",
		}
	}
	return 0, unexpected("Email/set", err)
}

// ownedMailbox resolves the one mailbox a client named to a row this account
// owns.
//
// Both writers go through it. A mailbox id is a small integer a client can type,
// so the account is part of the lookup rather than a check afterwards: Email/set
// would otherwise file a draft, and Email/import a whole message, into another
// person's folder.
func (h *Handler) ownedMailbox(ctx context.Context, accountID int32, named map[string]bool) (int32, error) {
	target, err := moveTarget(named)
	if err != nil {
		return 0, err
	}

	boxes, err := h.Store.Mailboxes(ctx, accountID)
	if err != nil {
		return 0, err
	}
	for _, box := range boxes {
		if box.ID == target {
			return target, nil
		}
	}
	return 0, errNoSuchMailbox
}

// updateDraft applies the draft half of an Email/set update to a row that is
// already a draft.
func (h *Handler) updateDraft(ctx context.Context, accountID, messageID int32, fields draftFields) error {
	current, err := h.Store.Draft(ctx, accountID, messageID)
	if err != nil {
		if errors.Is(err, store.ErrNoDraft) {
			return &MethodError{
				Type:        "invalidProperties",
				Description: "Only a draft can be edited.",
			}
		}
		return unexpected("Email/set", err)
	}

	if err := h.Store.UpdateDraft(ctx, accountID, messageID, fields.apply(current)); err != nil {
		if errors.Is(err, store.ErrNoDraft) {
			return &MethodError{Type: "invalidProperties", Description: "Only a draft can be edited."}
		}
		return unexpected("Email/set", err)
	}
	return nil
}
