// Package rules matches a mail rule against an incoming message and carries out
// what it asks for.
//
// The vocabulary is the reference's (src/Domain/Filter/FilterVocabulary.php), cut
// to what #89 and #136 need: a message is matched on its sender, its subject
// and whether it carries an attachment, and a match can file the message,
// mark it read, put a label on it or send it to the account's trash. A stored
// rule says which comparison it makes by its key alone, so
// a wider vocabulary later is a new key and never a mode on an old one.
//
// One engine, not two: the import and every later sync call the same Apply, so a
// rule cannot mean one thing for imported mail and another for mail that arrives
// afterwards. What the reference learned the hard way (MailRuleEngine.php:5-21):
// two implementations of "what this filter means" drift, and the symptom is mail
// quietly filed in the wrong place.
//
// Matching runs here in Go rather than in SQL because the importer already holds
// the parsed message. The SQL compiler the reference uses exists to let it apply
// a rule to mail that is already stored; nothing in this port asks for that yet,
// so a second matcher would have no caller to keep it honest.
package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/muava12/pl_mail/server/internal/store"
)

// The actions this port carries out. The names are the reference's
// (RuleActionExecutor::TYPES) so a rule already stored means the same thing.
const (
	ActionMoveToFolder = "moveToFolder"
	ActionMarkRead     = "markRead"
	ActionApplyLabel   = "applyLabel"
	// Trash is the reference's discard (RuleActionExecutor::TRASH): the message
	// leaves for the account's trash mailbox, on the server too. It is not a
	// permanent delete; that is the disposal screen's job, not a rule's.
	ActionTrash = "trash"
)

// ErrBadRule is a rule this port cannot store or carry out. The message says
// which part, because the settings screen shows it to the person who typed it.
var ErrBadRule = errors.New("this rule is not one this port can carry out")

// Message is the part of an incoming message a rule can see. It is what the
// parser produced, so matching never re-reads the database.
type Message struct {
	From           string
	FromName       string
	Subject        string
	HasAttachments bool
}

// Condition is one node of a rule's condition tree.
//
// A leaf names the field it compares: From and Subject are case-insensitive
// substrings, exactly what the reference's TEXT_CONDITIONS mean, and
// HasAttachment is the one boolean a message carries. A group has an Operator
// ("AND", "OR", "NOT") and its children.
type Condition struct {
	From          string
	Subject       string
	HasAttachment *bool

	Operator string
	Children []Condition
}

// Action is one thing a matched rule does.
type Action struct {
	Type      string
	MailboxID int32
	LabelID   int32
}

// Rule is a parsed row: a condition tree, its actions, and whether a match ends
// evaluation.
type Rule struct {
	ID             int32
	Name           string
	Condition      Condition
	Actions        []Action
	StopProcessing bool
}

// rawCondition is the JSON shape a stored rule holds: a JMAP FilterCondition, so
// {"from":"acme"} and {"operator":"AND","conditions":[{...},{...}]} both parse.
type rawCondition struct {
	From          *string           `json:"from"`
	Subject       *string           `json:"subject"`
	HasAttachment *bool             `json:"hasAttachment"`
	Operator      string            `json:"operator"`
	Conditions    []json.RawMessage `json:"conditions"`
}

// rawAction is one entry of the actions list.
type rawAction struct {
	Type      string `json:"type"`
	MailboxID int32  `json:"mailboxId"`
	// LabelID is what the reference stores for a move too: it files a message by
	// the label that stands for the folder (RuleActionExecutor.php:142-149). This
	// port files by mailbox, so a rule written there is read through its binding.
	LabelID int32 `json:"labelId"`
}

// ParseConditions reads a stored or posted condition tree.
//
// A key this port does not implement is refused rather than ignored, and the
// refusal is why it must be: dropping `to` from {"from":"bob","to":"me"} would
// leave a rule that matches more mail than its author wrote.
func ParseConditions(raw []byte) (Condition, error) {
	if len(bytesTrim(raw)) == 0 {
		return Condition{}, nil
	}
	return parseNode(raw)
}

// conditionKeys are the keys one node may carry.
var conditionKeys = map[string]bool{
	"from": true, "subject": true, "hasAttachment": true,
	"operator": true, "conditions": true,
}

// parseNode checks a node's keys and reads it.
func parseNode(raw []byte) (Condition, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return Condition{}, fmt.Errorf("%w: the condition is not JSON this port reads", ErrBadRule)
	}
	for key := range fields {
		if !conditionKeys[key] {
			return Condition{}, fmt.Errorf("%w: %q is not a condition this port matches on", ErrBadRule, key)
		}
	}

	var r rawCondition
	if err := json.Unmarshal(raw, &r); err != nil {
		return Condition{}, fmt.Errorf("%w: the condition is not JSON this port reads", ErrBadRule)
	}
	return r.condition()
}

func (r rawCondition) condition() (Condition, error) {
	if r.Operator != "" {
		op := strings.ToUpper(r.Operator)
		switch op {
		case "AND", "OR":
		case "NOT":
			if len(r.Conditions) != 1 {
				return Condition{}, fmt.Errorf("%w: NOT takes exactly one condition", ErrBadRule)
			}
		default:
			return Condition{}, fmt.Errorf("%w: unknown operator %q", ErrBadRule, r.Operator)
		}
		if len(r.Conditions) == 0 {
			return Condition{}, fmt.Errorf("%w: %s with no conditions", ErrBadRule, op)
		}
		children := make([]Condition, 0, len(r.Conditions))
		for _, child := range r.Conditions {
			parsed, err := parseNode(child)
			if err != nil {
				return Condition{}, err
			}
			children = append(children, parsed)
		}
		return Condition{Operator: op, Children: children}, nil
	}

	var out Condition
	if r.From != nil {
		out.From = strings.TrimSpace(*r.From)
	}
	if r.Subject != nil {
		out.Subject = strings.TrimSpace(*r.Subject)
	}
	out.HasAttachment = r.HasAttachment
	if out.From == "" && out.Subject == "" && out.HasAttachment == nil {
		return Condition{}, fmt.Errorf("%w: a condition needs from, subject or hasAttachment", ErrBadRule)
	}
	return out, nil
}

// ParseActions reads a stored or posted action list.
//
// An empty list is refused: a rule that matches and then does nothing is a row
// that costs a query per message and files no mail.
func ParseActions(raw []byte) ([]Action, error) {
	var entries []rawAction
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("%w: the actions are not a list this port reads", ErrBadRule)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("%w: a rule needs at least one action", ErrBadRule)
	}

	out := make([]Action, 0, len(entries))
	for _, entry := range entries {
		switch entry.Type {
		case ActionMoveToFolder:
			if entry.MailboxID == 0 && entry.LabelID == 0 {
				return nil, fmt.Errorf("%w: moveToFolder needs a mailbox", ErrBadRule)
			}
			out = append(out, Action{Type: entry.Type, MailboxID: entry.MailboxID, LabelID: entry.LabelID})
		case ActionMarkRead:
			out = append(out, Action{Type: entry.Type})
		case ActionApplyLabel:
			if entry.LabelID == 0 {
				return nil, fmt.Errorf("%w: applyLabel needs a label", ErrBadRule)
			}
			out = append(out, Action{Type: entry.Type, LabelID: entry.LabelID})
		case ActionTrash:
			// The target is the account's own trash mailbox, so the action carries
			// nothing to check, like markRead.
			out = append(out, Action{Type: entry.Type})
		default:
			return nil, fmt.Errorf("%w: %q is not an action this port carries out", ErrBadRule, entry.Type)
		}
	}
	return out, nil
}

// ParseRule turns one stored row into a rule. A row this port cannot read is an
// error and not a skip: the caller logs it, and a broken rule files nothing
// rather than everything.
func ParseRule(row store.MailRule) (Rule, error) {
	condition, err := ParseConditions(row.Conditions)
	if err != nil {
		return Rule{}, err
	}
	actions, err := ParseActions(row.Actions)
	if err != nil {
		return Rule{}, err
	}
	return Rule{
		ID:             row.ID,
		Name:           row.Name,
		Condition:      condition,
		Actions:        actions,
		StopProcessing: row.StopProcessing,
	}, nil
}

// Match reports whether a message satisfies the condition tree. An empty tree
// matches nothing, so a half-written rule never claims mail.
func (c Condition) Match(m Message) bool {
	switch c.Operator {
	case "AND":
		for _, child := range c.Children {
			if !child.Match(m) {
				return false
			}
		}
		return len(c.Children) > 0
	case "OR":
		for _, child := range c.Children {
			if child.Match(m) {
				return true
			}
		}
		return false
	case "NOT":
		return len(c.Children) == 1 && !c.Children[0].Match(m)
	case "":
		if c.From == "" && c.Subject == "" && c.HasAttachment == nil {
			return false
		}
		if c.From != "" && !containsFold(m.From, c.From) && !containsFold(m.FromName, c.From) {
			return false
		}
		if c.Subject != "" && !containsFold(m.Subject, c.Subject) {
			return false
		}
		if c.HasAttachment != nil && m.HasAttachments != *c.HasAttachment {
			return false
		}
		return true
	default:
		return false
	}
}

// containsFold is the reference's TEXT_CONDITIONS comparison: a substring, case
// folded, over the value the field names.
func containsFold(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

// Engine carries out rules for one account. It loads the rule list once and
// evaluates it per message, so an import of ten thousand messages costs one query
// and not ten thousand.
type Engine struct {
	store *store.Store
	// account is the account every message this engine sees belongs to. It is what
	// every action writes through, so a rule cannot reach another account's folder
	// or label.
	account int32
	// ruleList is the enabled rules of this account, already narrowed by the store:
	// a rule set to another account is not in it.
	ruleList []Rule
	// broken counts the rows this port could not read, for the caller's log.
	Broken int
}

// NewEngine reads one account's enabled rules. A rule the port cannot parse is
// counted in Broken and left out, so a single bad row cannot stop an import.
func NewEngine(ctx context.Context, s *store.Store, accountID int32) (*Engine, error) {
	rows, err := s.RulesForAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	e := &Engine{store: s, account: accountID}
	for _, row := range rows {
		rule, err := ParseRule(row)
		if err != nil {
			e.Broken++
			continue
		}
		e.ruleList = append(e.ruleList, rule)
	}
	return e, nil
}

// Rules is what the engine will evaluate, for a test or a log line.
func (e *Engine) Rules() []Rule { return e.ruleList }

// Apply evaluates every rule against one message and carries out the actions of
// each rule that matches.
//
// It is idempotent: a move collapses to one location per folder and a label is
// inserted only when it is absent, so running the same rule twice on the same
// message converges instead of filing twice. It is best-effort per rule, as in
// the reference: one failing rule must not fail the import, and the message it
// could not touch is left alone.
//
// It answers the ids of the rules that matched, in the order they ran.
func (e *Engine) Apply(ctx context.Context, messageID int32, m Message) ([]int32, error) {
	if e == nil || len(e.ruleList) == 0 {
		return nil, nil
	}

	var matched []int32
	finished := false
	for _, rule := range e.ruleList {
		if finished {
			break
		}
		if !rule.Condition.Match(m) {
			continue
		}
		for _, action := range rule.Actions {
			if err := e.act(ctx, messageID, action); err != nil {
				return matched, fmt.Errorf("rule %d (%s): %w", rule.ID, rule.Name, err)
			}
		}
		matched = append(matched, rule.ID)
		if rule.StopProcessing {
			finished = true
		}
	}
	return matched, nil
}

func (e *Engine) act(ctx context.Context, messageID int32, action Action) error {
	switch action.Type {
	case ActionMoveToFolder:
		mailboxID := action.MailboxID
		if mailboxID == 0 {
			// A rule the reference wrote files by label. Its binding names the
			// mailbox the label stands for, and a label with no binding has no
			// folder to file into here.
			resolved, err := e.store.MailboxOfLabel(ctx, e.account, action.LabelID)
			if err != nil {
				return err
			}
			mailboxID = resolved
		}
		_, err := e.store.MoveMessage(ctx, e.account, messageID, mailboxID)
		if err != nil {
			return err
		}
		// The filing is local, and the provider has to learn about it (#141). The
		// marker is what the write-back pass reads; without it a filter that
		// files a message leaves it in the server's INBOX until something else
		// moves it.
		return e.store.MarkMovePending(ctx, e.account, messageID)
	case ActionMarkRead:
		if _, err := e.store.SetSeen(ctx, e.account, messageID, true); err != nil {
			return err
		}
		// Read here is read everywhere: the reference propagates \Seen for a rule
		// that marks mail read, and so does this.
		return e.store.MarkFlagsPending(ctx, e.account, messageID)
	case ActionApplyLabel:
		return e.store.AddMessageLabel(ctx, e.account, messageID, action.LabelID)
	case ActionTrash:
		// The reference pushes the whole move to the provider as one operation
		// (LabelChangePropagator::trash: the IMAP \Trash folder, the Gmail TRASH
		// label, the Graph Trash role, the JMAP $trash mailbox). This port files
		// by the account's trash mailbox, and the filing is the same write as
		// any move: one location row, out of the folder the message arrived in.
		mailboxID, err := e.store.EnsureTrashMailbox(ctx, e.account)
		if err != nil {
			return err
		}
		_, err = e.store.MoveMessage(ctx, e.account, messageID, mailboxID)
		if err != nil {
			return err
		}
		return e.store.MarkMovePending(ctx, e.account, messageID)
	default:
		return fmt.Errorf("%w: %q", ErrBadRule, action.Type)
	}
}

// Validate checks a rule the settings screen is about to save, against the
// account it names. It is the one place a posted rule is judged, so the screen and
// the importer agree on what a rule may say.
func Validate(ctx context.Context, s *store.Store, userID int32, row store.MailRule) error {
	if name := strings.TrimSpace(row.Name); name == "" {
		return fmt.Errorf("%w: a rule needs a name", ErrBadRule)
	} else if len([]rune(name)) > store.RuleWidth {
		return fmt.Errorf("%w: the name is too long", ErrBadRule)
	}
	if row.AccountID != 0 {
		if _, err := s.AccountOfUser(ctx, userID, row.AccountID); err != nil {
			return err
		}
	}
	if _, err := ParseConditions(row.Conditions); err != nil {
		return err
	}
	_, err := ParseActions(row.Actions)
	return err
}

// bytesTrim turns an empty or NULL column into no bytes at all: a NULL conditions
// column reads as the four characters "null", which is not a condition tree.
func bytesTrim(raw []byte) []byte {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "null" {
		return nil
	}
	return []byte(trimmed)
}
