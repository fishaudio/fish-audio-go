package fishaudio

import (
	"fmt"
	"reflect"
	"strconv"
)

// redacted is what a credential field shows when its object is printed.
const redacted = "[redacted]"

// formatObject prints a struct of the Agent API as fmt prints a struct with
// the same verb and flags, but with its exported fields only. fmt would also
// print the unexported RawJSON, which holds the body as the API sent it, with
// every credential in it. A field tagged fishaudio:"sensitive" (a signed URL,
// a token, a secret) is shown as [redacted] when it holds a value; its value
// stays in the field, and MarshalJSON writes it.
//
// Each field is printed through fmt, so a struct, Opt or union inside the
// object, or in a slice or map of it, is printed by its own Format method.
func formatObject(f fmt.State, verb rune, obj any) {
	v := reflect.ValueOf(obj)
	t := v.Type()
	format := fmt.FormatString(f, verb)
	sharp := verb == 'v' && f.Flag('#')
	plus := verb == 'v' && f.Flag('+')
	if sharp {
		writeString(f, t.String())
	}
	writeString(f, "{")
	first := true
	for i := range t.NumField() {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		if !first {
			if sharp {
				writeString(f, ", ")
			} else {
				writeString(f, " ")
			}
		}
		first = false
		if sharp || plus {
			writeString(f, field.Name+":")
		}
		value := v.Field(i)
		if field.Tag.Get("fishaudio") == "sensitive" && holdsValue(value) {
			writeString(f, redacted)
			continue
		}
		_, _ = fmt.Fprintf(f, format, value.Interface())
	}
	writeString(f, "}")
}

// formatUnion prints the member of a union that is set, through its Format
// method. With none set, it prints the tag of a member this version of the
// SDK does not know, read from the object as the API sent it, and never the
// rest of that object.
func formatUnion(f fmt.State, verb rune, union any, key string, members ...any) {
	for _, m := range members {
		if !reflect.ValueOf(m).IsNil() {
			_, _ = fmt.Fprintf(f, fmt.FormatString(f, verb), m)
			return
		}
	}
	u := reflect.ValueOf(union)
	tag, ok := unionTag(u.FieldByName("raw").Bytes(), key)
	sharp := verb == 'v' && f.Flag('#')
	if sharp {
		writeString(f, u.Type().String())
	}
	switch {
	case !ok:
		writeString(f, "{}")
	case sharp:
		writeString(f, "{"+key+":"+strconv.Quote(tag)+"}")
	case verb == 'v' && f.Flag('+'):
		writeString(f, "{"+key+":"+printableTag(tag)+"}")
	default:
		writeString(f, "{"+printableTag(tag)+"}")
	}
}

// printableTag returns a tag as the API sent it when every character in it
// prints, and else quoted, so a newline or other control character in a tag
// never reaches the output as itself.
func printableTag(tag string) string {
	for _, r := range tag {
		if !strconv.IsPrint(r) {
			return strconv.Quote(tag)
		}
	}
	return tag
}

// holdsValue reports whether a field holds a value to hide: an Opt with a
// value, or any other field that is not its zero value.
func holdsValue(v reflect.Value) bool {
	if _, ok := v.Interface().(optional); ok {
		_, set := optGet(v)
		return set
	}
	return !v.IsZero()
}

func writeString(f fmt.State, s string) { _, _ = f.Write([]byte(s)) }
