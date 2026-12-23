package fishaudio

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

// Opt is a field that may be absent, null or a value. The zero value is
// absent: in a request the field is not sent, so on an update the API keeps
// what it has. Value sends a value. Null sends null in a JSON body; the API
// decides what null does for each field, on an update most often to reset the
// setting to its default. A query parameter that is null is not sent.
//
// In a response, Get tells a value from an absent or null field, and IsNull
// and IsSet tell those two apart; the SDK never fills in a value the API did
// not send.
//
// The SDK leaves an absent Opt, or a nil *Opt, out of every request it
// builds. In RequestOptions.AdditionalBodyParams and in a map Body or Form
// of Client.Request, this holds for the top-level entries of the map only:
// a map or struct inside them is encoded by encoding/json, which writes an
// absent Opt as null. There, and in a struct of your own that you marshal
// with encoding/json, tag the field omitzero (Go 1.24 or later) to leave it
// out when absent: IsZero reports absent.
type Opt[T any] struct {
	value T
	state optState
}

type optState uint8

const (
	optAbsent optState = iota
	optNull
	optValue
)

// Value returns an Opt that holds v.
func Value[T any](v T) Opt[T] { return Opt[T]{value: v, state: optValue} }

// Null returns an Opt that is sent as null.
func Null[T any]() Opt[T] { return Opt[T]{state: optNull} }

// Get returns the value and true, or the zero value and false when the field
// is absent or null.
func (o Opt[T]) Get() (T, bool) { return o.value, o.state == optValue }

// Or returns the value, or def when the field is absent or null.
func (o Opt[T]) Or(def T) T {
	if o.state == optValue {
		return o.value
	}
	return def
}

// IsNull reports whether the field is null.
func (o Opt[T]) IsNull() bool { return o.state == optNull }

// IsSet reports whether the field is present, as a value or as null.
func (o Opt[T]) IsSet() bool { return o.state != optAbsent }

// IsZero reports whether the field is absent, for the omitzero option of
// encoding/json.
func (o Opt[T]) IsZero() bool { return o.state == optAbsent }

// MarshalJSON writes the value, or null for a null or absent Opt. A struct
// of the Agent API leaves an absent Opt out altogether. A nil slice or map
// given to Value is a value, written as [] or {}: send null with Null. A nil
// json.RawMessage is the exception: it is written as null, as encoding/json
// writes it.
func (o Opt[T]) MarshalJSON() ([]byte, error) {
	if o.state != optValue {
		return []byte("null"), nil
	}
	switch v := reflect.ValueOf(&o.value).Elem(); {
	case v.Type() == rawMessageType:
	case v.Kind() == reflect.Slice && v.IsNil():
		return json.Marshal(reflect.MakeSlice(v.Type(), 0, 0).Interface())
	case v.Kind() == reflect.Map && v.IsNil():
		return json.Marshal(reflect.MakeMap(v.Type()).Interface())
	}
	return json.Marshal(o.value)
}

// UnmarshalJSON reads null as null and anything else as the value. A value
// of another type than T leaves the Opt absent, without an error: the
// object's RawJSON still has it, and the fields after it are still read.
func (o *Opt[T]) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*o = Opt[T]{state: optNull}
		return nil
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		*o = Opt[T]{}
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return nil
		}
		return err
	}
	*o = Opt[T]{value: v, state: optValue}
	return nil
}

var rawMessageType = reflect.TypeOf(json.RawMessage(nil))

// absent reports whether a struct field of this type is left out of a
// request.
func (o Opt[T]) absent() bool { return o.state == optAbsent }

// optional is implemented by every Opt and *Opt.
type optional interface{ absent() bool }

// isAbsent reports whether v is an Opt that is left out of a request: an
// absent Opt, or a nil *Opt.
func isAbsent(v any) bool {
	o, ok := v.(optional)
	if !ok {
		return false
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer && rv.IsNil() {
		return true
	}
	return o.absent()
}

// optGet returns the value of an Opt or *Opt and true, or false when it is
// absent, null or a nil *Opt.
func optGet(v reflect.Value) (reflect.Value, bool) {
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return reflect.Value{}, false
	}
	out := v.MethodByName("Get").Call(nil)
	return out[0], out[1].Bool()
}

// Format prints the value through fmt, so a struct of the Agent API inside
// is printed by its own Format method; a null Opt prints as null, and an
// absent one as <absent>.
func (o Opt[T]) Format(f fmt.State, verb rune) {
	switch o.state {
	case optValue:
		_, _ = fmt.Fprintf(f, fmt.FormatString(f, verb), o.value)
	case optNull:
		writeString(f, "null")
	default:
		writeString(f, "<absent>")
	}
}
