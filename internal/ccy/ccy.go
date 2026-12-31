// Package ccy reads the currency codes of the bank's answers. Which number is a
// code is for [currency.Parse] to say, so that a number, a text and a request
// follow one rule.
package ccy

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// Valid reports whether c can be a code of ISO 4217: 1 to 999, whether or not
// the SDK knows its name.
func Valid(c currency.Code) bool {
	_, ok := currency.Parse(strconv.Itoa(int(c)))

	return ok
}

// Outside reports whether raw, a JSON value, is an integer that is neither 0
// nor a code. Where an answer is of use without a currency, the call reads it
// as none.
func Outside(raw json.RawMessage) bool {
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return errors.Is(err, strconv.ErrRange)
	}

	return n < 0 || n > 999
}

// OutsideOrText is [Outside] that also takes the integer as text.
func OutsideOrText(raw json.RawMessage) bool {
	var s string
	if len(raw) != 0 && raw[0] == '"' && json.Unmarshal(raw, &s) == nil {
		raw = json.RawMessage(s)
	}

	return Outside(raw)
}

// errNotACode does not quote what came.
var errNotACode = errors.New("not a currency code from 1 to 999")

// Code is a currency code sent as a JSON number.
//
// 0 is no currency, as if none had come: whether that is an error is for the
// type or the call that reads it to say. The exported types write a missing
// code as 0, so they have to read it.
type Code currency.Code

// UnmarshalJSON refuses a number that is neither 0 nor a code. null leaves c as
// it was, as it does for a plain number.
func (c *Code) UnmarshalJSON(data []byte) error {
	n := currency.Code(*c)
	if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	if n != 0 && !Valid(n) {
		return errNotACode
	}
	*c = Code(n)

	return nil
}

// ReadsAs says which type a report of undocumented behaviour gives.
func (*Code) ReadsAs() reflect.Type { return reflect.TypeFor[int32]() }

// CodeOrText is a [Code] that may also come as text: "980" or "UAH". A text
// that names no currency is an error, a blank one too.
type CodeOrText currency.Code

// UnmarshalJSON implements [json.Unmarshaler].
func (c *CodeOrText) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '"' {
		return (*Code)(c).UnmarshalJSON(data)
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	code, ok := currency.Parse(s)
	if !ok {
		return errNotACode
	}
	*c = CodeOrText(code)

	return nil
}

// ReadsAs says which type a report of undocumented behaviour gives.
func (*CodeOrText) ReadsAs() reflect.Type { return reflect.TypeFor[int32]() }

// CodeOrDigits is a [Code] that may also come as text with its digits, but not
// with its letters: webhooks decode it, and an event with
// something else in the field is one that could not be read.
type CodeOrDigits currency.Code

// UnmarshalJSON implements [json.Unmarshaler].
func (c *CodeOrDigits) UnmarshalJSON(data []byte) error {
	var s string
	if len(data) != 0 && data[0] == '"' {
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		if _, err := strconv.Atoi(s); err != nil {
			return errNotACode
		}
	}

	return (*CodeOrText)(c).UnmarshalJSON(data)
}

// ReadsAs says which type a report of undocumented behaviour gives.
func (*CodeOrDigits) ReadsAs() reflect.Type { return reflect.TypeFor[int32]() }
