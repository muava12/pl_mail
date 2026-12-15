package main

import (
	"html"
	"strconv"
	"strings"

	"github.com/muava12/pl_mail/server/internal/render"
	"github.com/muava12/pl_mail/server/internal/store"
)

// readableBody cuts one stored body at its reply history and answers the two
// halves the view draws: what the sender wrote now, and the history behind the
// toggle. One place decides where that seam is, so the page and the body it
// folded agree.
func readableBody(body store.MessageBody) (newText, history string) {
	if body.HTML != "" {
		return render.Split(body.HTML)
	}

	// A message with no HTML body still has to read as something. The plain text
	// is escaped here, never trusted: it is sender input like any other.
	return plainTextToHTML(body.Text), ""
}

// plainTextToHTML draws the plain-text body as one paragraph with its line
// breaks kept, which is the one shape a text-only message has.
func plainTextToHTML(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}

	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	var out strings.Builder
	out.WriteString("<p>")
	for index, line := range lines {
		if index > 0 {
			out.WriteString("<br>")
		}
		out.WriteString(html.EscapeString(line))
	}
	out.WriteString("</p>")

	return out.String()
}

// threadAttachments is the downloadable half of a message's parts, in part
// order. An inline part is left out: it is drawn inside the body and is no
// separate download.
func threadAttachments(parts []store.MessageAttachment) []threadAttachment {
	attachments := make([]threadAttachment, 0, len(parts))
	for _, part := range parts {
		if part.Inline {
			continue
		}
		id := strconv.FormatInt(int64(part.ID), 10)
		attachments = append(attachments, threadAttachment{
			ID:          id,
			Name:        part.Name,
			ContentType: part.ContentType,
			Size:        part.Size,
			Inline:      part.Inline,
			URL:         "/mail/attachment/" + id,
		})
	}

	return attachments
}
