package store

import (
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// sqlText returns s as a value a text column can hold. Postgres refuses a byte
// that is not UTF-8 and it refuses a NUL byte, which is valid UTF-8 and which
// utf8.ValidString alone therefore lets through. Both become U+FFFD: a stray
// 0xA0 in a header or a 0x00 in a card stopped a whole import at the row, and
// one message or one contact is not the run (issues #45 and #191).
func sqlText(s string) string {
	if utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 {
		return s
	}
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", "\uFFFD"), "\uFFFD")
}

// normalizeAddress returns an email address as this package stores and looks it
// up: trimmed, lower case, and storable. An address arrives from a header, a
// card or a form, so it is outside data at every one of those boundaries, and a
// query parameter holding a NUL byte fails the same way a value does.
func normalizeAddress(s string) string {
	return sqlText(strings.ToLower(strings.TrimSpace(s)))
}

// truncateText cuts s to max bytes without splitting a character, so that what
// a shortened value leaves behind is still text a column can take.
func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// normalizeUTF8 returns p with every text value forced to what a text column can
// hold. A real mailbox holds messages with a stray 0xA0 in a header; Postgres
// refuses those bytes and the whole import stops on one message (issue #45).
func normalizeUTF8(p mailparse.Parsed) mailparse.Parsed {
	v := reflect.ValueOf(&p).Elem()
	fixValue(v)
	return p
}

func fixValue(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		s := v.String()
		if fixed := sqlText(s); fixed != s {
			v.SetString(fixed)
		}
	case reflect.Ptr:
		if !v.IsNil() {
			fixValue(v.Elem())
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).CanSet() {
				fixValue(v.Field(i))
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			fixValue(v.Index(i))
		}
	case reflect.Map:
		if v.Type().Elem().Kind() != reflect.Slice && v.Type().Elem().Kind() != reflect.String {
			return
		}
		if v.IsNil() {
			return
		}
		for _, k := range v.MapKeys() {
			val := v.MapIndex(k)
			switch val.Kind() {
			case reflect.String:
				s := val.String()
				if fixed := sqlText(s); fixed != s {
					v.SetMapIndex(k, reflect.ValueOf(fixed).Convert(v.Type().Elem()))
				}
			case reflect.Slice:
				out := reflect.MakeSlice(val.Type(), val.Len(), val.Len())
				for i := 0; i < val.Len(); i++ {
					out.Index(i).SetString(sqlText(val.Index(i).String()))
				}
				v.SetMapIndex(k, out)
			}
		}
	}
}
