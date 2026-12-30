package installment

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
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

// newDecodeError describes err, which json.Unmarshal returned for data and a
// value of type t.
func newDecodeError(err error, data []byte, t reflect.Type) error {
	if se, ok := errors.AsType[*json.SyntaxError](err); ok {
		return &decodeError{msg: fmt.Sprintf("not JSON (offset %d)", se.Offset), err: se}
	}
	if te, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		// Value is "number 3.5" for a number that does not fit the type.
		clean := *te
		clean.Value, _, _ = strings.Cut(te.Value, " ")
		msg := "not a JSON object"
		if te.Field != "" {
			msg = fmt.Sprintf("field %q is not %s", te.Field, wanted(te.Type))
		}

		return &decodeError{msg: msg, err: &clean}
	}
	if errors.Is(err, ErrInvalidMoney) {
		if path := invalidMoneyPath(data, t); path != "" {
			return fmt.Errorf("field %q: %w", path, err)
		}
	}

	return err
}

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

// invalidMoneyPath finds the amount in data, JSON for a value of type t, that
// [Money] refuses: encoding/json does not say which field an UnmarshalJSON
// failed for. It returns "" when it finds none.
func invalidMoneyPath(data []byte, t reflect.Type) string {
	switch {
	case t == reflect.TypeFor[Money]():
		return ""
	case t.Kind() == reflect.Pointer:
		return invalidMoneyPath(data, t.Elem())
	case t.Kind() == reflect.Slice:
		var items []json.RawMessage
		_ = json.Unmarshal(data, &items) // no list, no items
		for i, item := range items {
			if inner, bad := invalidMoneyIn(item, t.Elem()); bad {
				return "[" + strconv.Itoa(i) + "]" + inner
			}
		}
	case t.Kind() == reflect.Struct:
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(data, &fields) // no object, no fields
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if inner, bad := invalidMoneyIn(fields[name], f.Type); bad {
				return name + inner
			}
		}
	}

	return ""
}

// invalidMoneyIn is invalidMoneyPath for one field or item: it also reports
// whether it is, or holds, an amount that Money refuses, and returns the rest
// of the path with its separator.
func invalidMoneyIn(data json.RawMessage, t reflect.Type) (rest string, bad bool) {
	if len(data) == 0 {
		return "", false
	}
	if t == reflect.TypeFor[Money]() {
		return "", new(Money).UnmarshalJSON(data) != nil
	}
	rest = invalidMoneyPath(data, t)
	if rest != "" && rest[0] != '[' {
		rest = "." + rest
	}

	return rest, rest != ""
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

// decodeLetter decodes data into dst, a type of the guarantee letter, reading
// its texts as [letterText], its amounts as [letterAmount] and its counts as
// [letterCount].
func decodeLetter[T any](data []byte, dst *T) error {
	return decodeFields(data, dst, letterFieldType)
}

// decodeFields decodes data into the struct dst, reading each field as the
// type that readAs gives for it. The exported types have plain fields, so it
// decodes into a struct with the same fields of those types and copies them.
// The text of a [letterAmount] X goes to the field XRaw; X itself is zero when
// the text is not an exact amount.
func decodeFields[T any](data []byte, dst *T, readAs func(reflect.Type) reflect.Type) error {
	to := reflect.ValueOf(dst).Elem()
	fields := reflect.VisibleFields(to.Type())
	for i := range fields {
		fields[i].Type = readAs(fields[i].Type)
	}
	from := reflect.New(reflect.StructOf(fields)).Elem()
	for i := range fields {
		if to.Field(i).CanConvert(fields[i].Type) {
			from.Field(i).Set(to.Field(i).Convert(fields[i].Type))
		}
	}
	if err := json.Unmarshal(data, from.Addr().Interface()); err != nil {
		return err
	}
	amounts := map[string]letterAmount{}
	for i, f := range fields {
		if a, ok := from.Field(i).Interface().(letterAmount); ok {
			amounts[f.Name] = a

			continue
		}
		to.Field(i).Set(from.Field(i).Convert(to.Field(i).Type()))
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

	return nil
}

func letterFieldType(t reflect.Type) reflect.Type {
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
}

// UnmarshalJSON decodes a Header. A number in place of a text is read as the
// text it was written with, in every type of the letter, because
// [OrderData.SignedString] needs the values as they came.
func (h *Header) UnmarshalJSON(data []byte) error { return decodeLetter(data, h) }

// UnmarshalJSON decodes an Expansion; see [Header.UnmarshalJSON].
func (e *Expansion) UnmarshalJSON(data []byte) error { return decodeLetter(data, e) }

// UnmarshalJSON decodes a Customer; see [Header.UnmarshalJSON].
func (c *Customer) UnmarshalJSON(data []byte) error { return decodeLetter(data, c) }

// UnmarshalJSON decodes a document; see [Header.UnmarshalJSON].
func (d *PassportOrResidencePermitDocument) UnmarshalJSON(data []byte) error {
	return decodeLetter(data, d)
}

// UnmarshalJSON decodes a document; see [Header.UnmarshalJSON].
func (d *IDCardDocument) UnmarshalJSON(data []byte) error { return decodeLetter(data, d) }

// UnmarshalJSON decodes a document; see [Header.UnmarshalJSON].
func (d *InternationalPassport) UnmarshalJSON(data []byte) error { return decodeLetter(data, d) }

// UnmarshalJSON decodes a Payment; see [Header.UnmarshalJSON].
func (p *Payment) UnmarshalJSON(data []byte) error { return decodeLetter(data, p) }

// UnmarshalJSON decodes an Invoice; see [Header.UnmarshalJSON]. It keeps the
// text of invoice_amount in InvoiceAmountRaw, also when the text is not an
// exact amount and InvoiceAmount is therefore zero.
func (in *Invoice) UnmarshalJSON(data []byte) error { return decodeLetter(data, in) }

// UnmarshalJSON decodes a Bank; see [Header.UnmarshalJSON]. It keeps the text
// of credit_amount and customer_pay_amount as [Invoice.UnmarshalJSON] does,
// and accepts available_parts_count both as a number and as a numeric string.
func (bk *Bank) UnmarshalJSON(data []byte) error { return decodeLetter(data, bk) }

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

// UnmarshalJSON decodes a ReportOrder and accepts commission_percent both as
// a number and as a string that holds a JSON number.
func (r *ReportOrder) UnmarshalJSON(data []byte) error {
	return decodeFields(data, r, func(t reflect.Type) reflect.Type {
		if t.Kind() == reflect.Float64 {
			return reflect.TypeFor[percent]()
		}

		return t
	})
}
