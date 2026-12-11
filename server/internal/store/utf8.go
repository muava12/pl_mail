package store

import (
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// normalizeUTF8 returns p with every text value forced to valid UTF-8. A real
// mailbox holds messages with a stray 0xA0 in a header; Postgres refuses those
// bytes and the whole import stops on one message (issue #45).
func normalizeUTF8(p mailparse.Parsed) mailparse.Parsed {
	v := reflect.ValueOf(&p).Elem()
	fixValue(v)
	return p
}

func fixValue(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		s := v.String()
		if !utf8.ValidString(s) {
			v.SetString(strings.ToValidUTF8(s, "\uFFFD"))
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
				if s := val.String(); !utf8.ValidString(s) {
					v.SetMapIndex(k, reflect.ValueOf(strings.ToValidUTF8(s, "\uFFFD")).Convert(v.Type().Elem()))
				}
			case reflect.Slice:
				out := reflect.MakeSlice(val.Type(), val.Len(), val.Len())
				for i := 0; i < val.Len(); i++ {
					s := val.Index(i).String()
					out.Index(i).SetString(strings.ToValidUTF8(s, "\uFFFD"))
				}
				v.SetMapIndex(k, out)
			}
		}
	}
}
