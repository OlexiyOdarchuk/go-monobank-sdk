package installment

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// decodeError is an error of encoding/json with a text that names the field
// and never quotes the body: the bank's answers and callbacks hold personal
// data, and error text ends up in logs.
type decodeError struct {
	msg string
	err error
}

func (e *decodeError) Error() string { return e.msg }
func (e *decodeError) Unwrap() error { return e.err }

// decodeJSON decodes data into out, or through the types of out when it is a
// [*wire]. Its errors name the field and not its value.
func decodeJSON(data []byte, out any) error {
	t := reflect.TypeOf(out)
	var err error
	if w, ok := out.(*wire); ok {
		t = w.typ()
		err = w.decode(data)
	} else {
		err = json.Unmarshal(data, out)
	}
	if err == nil {
		return nil
	}
	if se, ok := errors.AsType[*json.SyntaxError](err); ok {
		return &decodeError{msg: fmt.Sprintf("not JSON (offset %d)", se.Offset), err: se}
	}
	// encoding/json does not name the field that an UnmarshalJSON failed for,
	// or not in every Go version, so the field is looked for here.
	path, cause := unreadable(data, t)
	if cause != nil {
		err = cause
	}
	te, ok := errors.AsType[*json.UnmarshalTypeError](err)
	if !ok {
		if path != "" {
			err = fmt.Errorf("field %q: %w", path, err)
		}

		return err
	}
	// Value is "number 3.5" for a number that does not fit the type.
	clean := *te
	clean.Value, _, _ = strings.Cut(te.Value, " ")
	var msg string
	switch {
	case cause == nil: // in a repeated key, of which unreadable sees one value
		msg = "a field has a value of another type"
	case path == "":
		msg = "not a JSON object"
	default:
		msg = fmt.Sprintf("field %q is not %s", path, wanted(te.Type))
		clean.Field = listIndex.ReplaceAllString(path, "") // as encoding/json writes it
	}

	return &decodeError{msg: msg, err: &clean}
}

var listIndex = regexp.MustCompile(`\[\d+\]`)

// wanted names what a field of type t is read from.
func wanted(t reflect.Type) string {
	switch t.Kind() {
	case reflect.String:
		return "text"
	case reflect.Bool:
		return "true or false"
	case reflect.Int:
		return "a whole number"
	case reflect.Float64:
		return "a number"
	case reflect.Slice:
		return "a list"
	default:
		return "an object"
	}
}

// unreadable finds the first part of data, JSON for a value of type t, that
// does not decode, and returns its path, "orders[2].commission" for example,
// and the error it gives. The path is empty for data itself. The error is nil
// when everything decodes.
func unreadable(data json.RawMessage, t reflect.Type) (path string, err error) {
	if t.Kind() == reflect.Pointer {
		return unreadable(data, t.Elem())
	}
	leaf := reflect.PointerTo(t).Implements(reflect.TypeFor[json.Unmarshaler]())
	switch {
	case !leaf && t.Kind() == reflect.Slice:
		var items []json.RawMessage
		if json.Unmarshal(data, &items) != nil {
			break
		}
		for i, item := range items {
			if path, err = unreadable(item, t.Elem()); err != nil {
				return joinPath("["+strconv.Itoa(i)+"]", path), err
			}
		}

		return "", nil
	case !leaf && t.Kind() == reflect.Struct:
		var fields map[string]json.RawMessage
		if json.Unmarshal(data, &fields) != nil {
			break
		}
		for i := range t.NumField() {
			name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			for key, value := range fields {
				// encoding/json ignores the case too.
				if !strings.EqualFold(key, name) {
					continue
				}
				if path, err = unreadable(value, t.Field(i).Type); err != nil {
					return joinPath(name, path), err
				}
			}
		}

		return "", nil
	}

	return "", json.Unmarshal(data, reflect.New(t).Interface())
}

func joinPath(first, rest string) string {
	if rest == "" || rest[0] == '[' {
		return first + rest
	}

	return first + "." + rest
}

// letterText is a text field of the guarantee letter. The bank's signature
// covers its value as it came, so a number is kept as the text it was
// written with. A type that has no text is an error.
type letterText string

func (t *letterText) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}
	s, err := textOrNumber(data)
	if err != nil {
		return err
	}
	*t = letterText(s)

	return nil
}

// letterAmount is the text of an amount of the letter.
type letterAmount struct {
	text string
	set  bool
}

func (a *letterAmount) UnmarshalJSON(data []byte) error {
	*a = letterAmount{set: true}
	if string(data) == "null" {
		return nil
	}
	s, err := textOrNumber(data)
	a.text = s

	return err
}

// letterCount is a whole number that the letter may carry as text.
type letterCount int

func (n *letterCount) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*n = 0

		return nil
	}
	s, err := textOrNumber(data)
	if err != nil {
		return err
	}
	i := 0
	if s = strings.TrimSpace(s); s != "" {
		if i, err = strconv.Atoi(s); err != nil {
			return &json.UnmarshalTypeError{Value: jsonKind(data), Type: reflect.TypeFor[int]()}
		}
	}
	*n = letterCount(i)

	return nil
}

// textOrNumber returns the contents of a JSON string or the text of a number.
func textOrNumber(data []byte) (string, error) {
	switch jsonKind(data) {
	case "string":
		var s string
		err := json.Unmarshal(data, &s)

		return s, err
	case "number":
		return string(data), nil
	default:
		return "", &json.UnmarshalTypeError{Value: jsonKind(data), Type: reflect.TypeFor[string]()}
	}
}

// jsonKind names the type of the JSON value data as encoding/json does in its
// errors.
func jsonKind(data []byte) string {
	switch data[0] {
	case '"':
		return "string"
	case '{':
		return "object"
	case '[':
		return "array"
	case 't', 'f':
		return "bool"
	case 'n':
		return "null"
	default:
		return "number"
	}
}

// wire decodes JSON into dst, a pointer to an exported type, reading some
// fields as other types. The exported types have plain fields that cannot
// change, and an UnmarshalJSON of theirs would be promoted into every struct
// that embeds them, so wire decodes into a type of the same shape with the
// other types in it and copies the values.
//
// The text of a [letterAmount] X goes to the field XRaw; X itself is zero when
// the text is not an exact amount. A field that is not in the JSON keeps the
// value of dst if it is not a struct, a pointer or a list.
type wire struct {
	dst    any
	readAs *fieldTypes
}

// fieldTypes says what to read the fields as. It is told apart by its address.
type fieldTypes struct {
	of func(reflect.Type) reflect.Type
}

// asLetter decodes into dst, a type of the guarantee letter, reading its texts
// as [letterText], its amounts as [letterAmount] and its counts as
// [letterCount].
func asLetter(dst any) *wire { return &wire{dst, letterFields} }

// asReport decodes into dst, a daily report, reading percents as [percent].
func asReport(dst any) *wire { return &wire{dst, reportFields} }

var (
	letterFields = &fieldTypes{func(t reflect.Type) reflect.Type {
		switch {
		case t == reflect.TypeFor[Money]():
			return reflect.TypeFor[letterAmount]()
		case t.Kind() == reflect.String:
			return reflect.TypeFor[letterText]()
		case t.Kind() == reflect.Int:
			return reflect.TypeFor[letterCount]()
		default:
			return t
		}
	}}
	reportFields = &fieldTypes{func(t reflect.Type) reflect.Type {
		if t.Kind() == reflect.Float64 {
			return reflect.TypeFor[percent]()
		}

		return t
	}}
)

// typ is the type that w decodes into.
func (w *wire) typ() reflect.Type { return wireType(reflect.TypeOf(w.dst).Elem(), w.readAs) }

func (w *wire) decode(data []byte) error {
	to, from := reflect.ValueOf(w.dst).Elem(), reflect.New(w.typ()).Elem()
	for i := range to.NumField() {
		if t := from.Field(i).Type(); to.Field(i).CanConvert(t) {
			from.Field(i).Set(to.Field(i).Convert(t))
		}
	}
	if err := json.Unmarshal(data, from.Addr().Interface()); err != nil {
		return err
	}
	copyWire(to, from)

	return nil
}

type wireKey struct {
	t      reflect.Type
	readAs *fieldTypes
}

var wireTypes sync.Map // of wireKey to reflect.Type

// wireType is t with the types of readAs in place of its fields', at any depth.
func wireType(t reflect.Type, readAs *fieldTypes) reflect.Type {
	if as := readAs.of(t); as != t || t == reflect.TypeFor[Money]() {
		return as
	}
	switch t.Kind() {
	case reflect.Pointer:
		return reflect.PointerTo(wireType(t.Elem(), readAs))
	case reflect.Slice:
		return reflect.SliceOf(wireType(t.Elem(), readAs))
	case reflect.Struct:
		if known, ok := wireTypes.Load(wireKey{t, readAs}); ok {
			return known.(reflect.Type)
		}
		fields := reflect.VisibleFields(t)
		for i := range fields {
			fields[i].Type = wireType(fields[i].Type, readAs)
		}
		made := reflect.StructOf(fields)
		wireTypes.Store(wireKey{t, readAs}, made)

		return made
	default:
		return t
	}
}

// copyWire copies from, of the [wireType] of to's type, into to.
func copyWire(to, from reflect.Value) {
	if from.CanConvert(to.Type()) {
		to.Set(from.Convert(to.Type()))

		return
	}
	switch from.Kind() {
	case reflect.Pointer:
		to.SetZero()
		if !from.IsNil() {
			to.Set(reflect.New(to.Type().Elem()))
			copyWire(to.Elem(), from.Elem())
		}
	case reflect.Slice:
		to.SetZero()
		if !from.IsNil() {
			to.Set(reflect.MakeSlice(to.Type(), from.Len(), from.Len()))
			for i := range from.Len() {
				copyWire(to.Index(i), from.Index(i))
			}
		}
	case reflect.Struct:
		// The amounts come last: their texts go to other fields.
		amounts := map[string]letterAmount{}
		for i := range from.NumField() {
			if a, ok := from.Field(i).Interface().(letterAmount); ok {
				amounts[from.Type().Field(i).Name] = a
			} else {
				copyWire(to.Field(i), from.Field(i))
			}
		}
		for name, a := range amounts {
			if !a.set {
				continue
			}
			k, err := parseKopecks(a.text)
			if err != nil {
				k = 0
			}
			to.FieldByName(name).Set(reflect.ValueOf(Money{Kopecks: k}))
			to.FieldByName(name + "Raw").SetString(a.text)
		}
	}
}

// UnmarshalJSON decodes an Invoice. It reads a number in place of a text as
// the text it was written with, because [OrderData.SignedString] needs the
// values as they came, and keeps the text of invoice_amount in
// InvoiceAmountRaw, also when the text is not an exact amount and
// InvoiceAmount is therefore zero.
func (in *Invoice) UnmarshalJSON(data []byte) error { return asLetter(in).decode(data) }

// UnmarshalJSON decodes a Bank as [Invoice.UnmarshalJSON] does an Invoice: it
// keeps the text of credit_amount and customer_pay_amount, and accepts
// available_parts_count both as a number and as a numeric string.
func (bk *Bank) UnmarshalJSON(data []byte) error { return asLetter(bk).decode(data) }

// percent is commission_percent, which may come as a number or as a string
// that holds one.
type percent float64

func (p *percent) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}
	refused := &json.UnmarshalTypeError{Value: jsonKind(data), Type: reflect.TypeFor[float64]()}
	s, err := textOrNumber(data)
	if err != nil {
		return refused
	}
	// json.Unmarshal checks the form of a JSON number, which is narrower than
	// that of strconv.ParseFloat. It also takes null, a string and spaces.
	if s == "" || jsonKind([]byte(s)) != "number" || strings.TrimSpace(s) != s {
		return refused
	}
	var f float64
	if json.Unmarshal([]byte(s), &f) != nil {
		return refused
	}
	*p = percent(f)

	return nil
}
