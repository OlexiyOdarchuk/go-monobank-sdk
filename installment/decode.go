package installment

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
)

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

	return jsonfield.Explain(err, data, t)
}

// decodeAnswer is [decodeJSON] for an answer of the bank: a field of out that is
// repeated is an error, see [lenient.Repeated], and out then has the others.
func decodeAnswer(data []byte, out any) error {
	t := reflect.TypeOf(out)
	if w, ok := out.(*wire); ok {
		t = w.typ()
	}
	if err := lenient.RepeatedAs(data, t); err != nil {
		if _, ok := out.(*wire); !ok {
			lenient.Fill(data, out)
		}

		return err
	}

	return decodeJSON(data, out)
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
