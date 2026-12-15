package main

import (
	"sort"
	"strconv"
)

// membershipOf is the mailboxes one message sits in: the folder read, and the
// answer Email/get carried, so neither source alone decides what the list shows.
func membershipOf(message listMessage, membership map[int32][]string) map[string]bool {
	boxesOf := make(map[string]bool, len(message.MailboxIDs)+1)
	for id, member := range message.MailboxIDs {
		if member {
			boxesOf[id] = true
		}
	}
	if value, err := strconv.ParseInt(message.ID, 10, 32); err == nil {
		for _, id := range membership[int32(value)] {
			boxesOf[id] = true
		}
	}
	return boxesOf
}

// derefOr reads a nullable string the row can print: a message with no subject
// draws an empty subject line, never the word null.
func derefOr(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

// labelsOf names the other mailboxes a message sits in, which is what the row's
// pills show: a label in the reference is a mailbox (_thread_labels.html.twig).
func labelsOf(mailboxIDs map[string]bool, names map[string]string, inboxID string) []string {
	labels := make([]string, 0, len(mailboxIDs))
	for id, member := range mailboxIDs {
		if !member || id == inboxID {
			continue
		}
		if name, ok := names[id]; ok && name != "" {
			labels = append(labels, name)
		}
	}
	sort.Strings(labels)
	return labels
}
