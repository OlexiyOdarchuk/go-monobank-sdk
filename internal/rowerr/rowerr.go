// Package rowerr makes the errors for the rows of a list that cannot be read.
// The other rows come beside them; see [monobank.RowError] for what a caller
// may conclude.
package rowerr

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// maxNamed limits the rows that the text of one error names.
const maxNamed = 3

// Lost is a row that was left out.
type Lost struct {
	// Index is its place in the list, from 0.
	Index int
	// Field is the path of the field in the row, "" when the row as a whole is
	// not what it should be. Missing says that the field did not come.
	Field   string
	Missing bool
	// Err says what is wrong, for the text of the error, without a value.
	Err error
	// Raw is the row as it came, for a caller that compares two of them.
	Raw json.RawMessage
}

// Rows are the errors for the rows of one list that were left out.
type Rows struct {
	rows    []*monobank.RowError
	prefix  string
	path    string
	missing bool
}

// New returns the error for lost, nil if it is empty. text makes the error of
// one row, beginning with prefix, which the text of several has once. list is
// the path of the list in the answer, "" when it is the answer.
func New(list string, lost []Lost, prefix string, text func(Lost) error) error {
	if len(lost) == 0 {
		return nil
	}
	out := &Rows{prefix: prefix}
	if first := lost[0]; first.Field != "" || errors.Is(first.Err, ErrNotObject) {
		out.path = strings.TrimSuffix(fmt.Sprintf("%s[%d].%s", list, first.Index, first.Field), ".")
		out.missing = first.Missing
	}
	for _, l := range lost {
		out.rows = append(out.rows, &monobank.RowError{Index: l.Index, Err: jsonfield.Unusable(text(l))})
	}

	return out
}

// Join returns one error for all of rows, nil if there are none.
func Join(rows []*monobank.RowError, prefix string) error { return JoinAt(rows, prefix, "", false) }

// JoinAt is [Join] with the field of the first row, see [Rows.FieldAt].
func JoinAt(rows []*monobank.RowError, prefix, path string, missing bool) error {
	if len(rows) == 0 {
		return nil
	}

	return &Rows{rows: rows, prefix: prefix, path: path, missing: missing}
}

// At is err, about the field at path of an answer, for a report of undocumented
// behaviour.
func At(err error, path string, missing bool) error { return &atField{err, path, missing} }

type atField struct {
	error

	path    string
	missing bool
}

func (e *atField) Unwrap() error { return e.error }

func (e *atField) FieldAt() (path string, missing bool) { return e.path, e.missing }

// Nested is err, for rows of a list inside a single object, such as the refunds
// of one invoice; nil stays nil. [errors.As] finds no [monobank.RowError] in it,
// because that stands for a row of the list that a call is about: here the object
// itself is not whole. It finds anything else.
func Nested(err error) error {
	if err == nil {
		return nil
	}

	return &nested{err}
}

type nested struct{ err error }

func (e *nested) Error() string { return e.err.Error() }

func (e *nested) Is(target error) bool { return errors.Is(e.err, target) }

func (e *nested) As(target any) bool {
	if _, ok := target.(**monobank.RowError); ok {
		return false
	}

	return errors.As(e.err, target)
}

// Of returns the rows of err, an error of [New] or [Join], nil for any other.
func Of(err error) []*monobank.RowError {
	if r, ok := err.(*Rows); ok { //nolint:errorlint // one that is wrapped says more than its rows
		return r.rows
	}

	return nil
}

// Error implements error.
func (r *Rows) Error() string {
	texts := make([]string, 0, maxNamed)
	for i, row := range r.rows[:min(len(r.rows), maxNamed)] {
		text := row.Error()
		if i > 0 {
			text = strings.TrimPrefix(text, r.prefix)
		}
		texts = append(texts, text)
	}
	out := strings.Join(texts, "; ")
	if more := len(r.rows) - maxNamed; more > 0 {
		out += fmt.Sprintf("; and %d more", more)
	}

	return out
}

// Unwrap returns the error of each row.
func (r *Rows) Unwrap() []error {
	out := make([]error, len(r.rows))
	for i, row := range r.rows {
		out[i] = row
	}

	return out
}

// UnusableAnswer marks the error for laravelmonobank, see [jsonfield.Unusable].
func (*Rows) UnusableAnswer() {}

// FieldAt is the field of the first row, for a report of undocumented
// behaviour, "" if that is not known.
func (r *Rows) FieldAt() (path string, missing bool) { return r.path, r.missing }

// End returns err, for which the rest of a list was not read, beside rows, an
// error for rows that were left out before. Either may be nil. [errors.Is]
// finds what both are; [errors.As] finds no [monobank.RowError], because more is
// missing than rows.
func End(rows, err error) error {
	switch {
	case err == nil:
		return rows
	case rows == nil:
		return err
	}

	return &ended{err: err, rows: rows}
}

type ended struct{ err, rows error }

func (e *ended) Error() string { return e.err.Error() + "; before that: " + e.rows.Error() }

func (e *ended) Unwrap() error { return e.err }

// Is finds the sentinels of the rows; Unwrap leads to the other error.
func (e *ended) Is(target error) bool { return errors.Is(e.rows, target) }

// Lacker is a row that can be decoded and still lack a field it is read for:
// Lacks names the first, "" for none.
type Lacker interface{ Lacks() string }

// List decodes a JSON array of objects row by row, so that one that cannot be
// read, or has a field twice, does not cost the others.
type List[T any] struct {
	// Rows are the ones that could be read, nil only if no array came.
	Rows []T
	// Lost are the others.
	Lost []Lost
}

// Len is the number of rows that came.
func (l *List[T]) Len() int { return len(l.Rows) + len(l.Lost) }

// UnmarshalJSON fails only for what is no array; null leaves Rows nil.
func (l *List[T]) UnmarshalJSON(data []byte) error {
	*l = List[T]{}
	// Most answers have no such row, and then one pass is enough. A pointer
	// tells null, which leaves a struct as it was.
	var whole []*T
	if lenient.Repeated(data, new([]T)) == nil && json.Unmarshal(data, &whole) == nil && !slices.ContainsFunc(whole, func(row *T) bool { return row == nil || lacks(row) != "" }) {
		if whole != nil {
			l.Rows = make([]T, len(whole))
		}
		for i, row := range whole {
			l.Rows[i] = *row
		}

		return nil
	}
	var raws []json.RawMessage
	if err := jsonfield.Unmarshal(data, &raws); err != nil {
		return err
	}
	l.Rows = make([]T, 0, len(raws))
	for i, raw := range raws {
		var row T
		lost := Lost{Index: i, Raw: raw}
		if lost.Err = NotObject(raw); lost.Err != nil {
			l.Lost = append(l.Lost, lost)

			continue
		}
		if err := lenient.UnmarshalRow(raw, &row); err != nil {
			lost.Field, lost.Err = FieldOf(err), err
		} else if missing := lacks(&row); missing != "" {
			lost.Field, lost.Missing = missing, true
			lost.Err = errors.New("no " + lost.Field)
		}
		if lost.Err != nil {
			l.Lost = append(l.Lost, lost)

			continue
		}
		l.Rows = append(l.Rows, row)
	}

	return nil
}

func lacks(row any) string {
	if r, ok := row.(Lacker); ok {
		return r.Lacks()
	}

	return ""
}

// LogValue and Format mask the rows, which are as the bank sent them.
func (List[T]) LogValue() slog.Value { return slog.StringValue(redact.Mask) }

// Format prints the mask for every verb.
func (l List[T]) Format(f fmt.State, verb rune) { redact.Format(f, verb, l.LogValue()) }

// ReadsAs, Model and Dropped are for the reports of undocumented behaviour, see
// package undocopt.
func (*List[T]) ReadsAs() reflect.Type { return reflect.TypeFor[[]T]() }

// ChecksRepeats is for [lenient.Repeated]: a field that is repeated costs only
// its row.
func (*List[T]) ChecksRepeats() {}

// Model is what the list was decoded into.
func (l *List[T]) Model() any { return &l.Rows }

// Dropped is empty: no field is left out of a row.
func (*List[T]) Dropped() []lenient.Left { return nil }

// Row decodes a row of a list that is read with an eye on each: an error in it
// is in Err, and does not cost the other rows.
type Row[T any] struct {
	// Value is nil if Err is set.
	Value *T
	// Err matches [ErrNotObject] or says which field cannot be read.
	Err error
}

// UnmarshalJSON never fails.
func (r *Row[T]) UnmarshalJSON(data []byte) error {
	*r = Row[T]{Err: NotObject(data)}
	if r.Err != nil {
		return nil
	}
	var v T
	if r.Err = lenient.UnmarshalRow(data, &v); r.Err == nil {
		r.Value = &v
	}

	return nil
}

// ReadsAs is for the reports of undocumented behaviour, see package undocopt.
func (*Row[T]) ReadsAs() reflect.Type { return reflect.TypeFor[T]() }

// ChecksRepeats is for [lenient.Repeated].
func (*Row[T]) ChecksRepeats() {}

// ErrNotObject is the error of a row that is something else.
var ErrNotObject = errors.New("not an object")

var errNull = &joined{text: "null, not an object", errs: []error{ErrNotObject, monobank.ErrEmptyResponse}}

type joined struct {
	text string
	errs []error
}

func (e *joined) Error() string   { return e.text }
func (e *joined) Unwrap() []error { return e.errs }

// NotObject returns an error matching [ErrNotObject] if raw, a value of a JSON
// document, is no object. That of null matches [monobank.ErrEmptyResponse] too.
func NotObject(raw json.RawMessage) error {
	switch {
	case len(raw) > 0 && raw[0] == '{':
		return nil
	case string(raw) == "null":
		return errNull
	default:
		return ErrNotObject
	}
}

// FieldOf is the path of the field that err, of [lenient.Unmarshal], is
// about, "" if it does not say.
func FieldOf(err error) string {
	if at, ok := errors.AsType[lenient.RepeatedError](err); ok {
		return string(at)
	}
	if at, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return at.Field
	}

	return ""
}
