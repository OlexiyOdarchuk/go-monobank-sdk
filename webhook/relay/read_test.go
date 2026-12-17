package relay

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The cases below are ported from monobank-rs relay/raw.rs (PR #108), so
// both readers select the same events.

func itemEvent(fields string) event {
	return readEvent([]byte(`{"type":"StatementItem","data":{"account":"a","statementItem":{` + fields + `}}}`))
}

func TestReadEvent_ReadsTheKeysFiltersUse(t *testing.T) {
	e := itemEvent(`"id":"t","amount":-95000,"currencyCode":980,"mcc":5411,"hold":true`)
	assert.Equal(t, event{
		statementItem: true,
		account:       "a", hasAccount: true,
		amount: -95000, hasAmount: true,
		currency: 980, hasCurrency: true,
		mcc: 5411, hasMCC: true,
		hold: true, hasHold: true,
	}, e)
}

func TestReadEvent_AKeyOfTheWrongTypeOrRangeIsMissingAndOnlyIt(t *testing.T) {
	for _, fields := range []string{
		`"amount":100.5`, `"amount":100.0`, `"amount":-0`, `"amount":1e2`, `"amount":"100"`,
		`"amount":9223372036854775808`,
		`"currencyCode":"980"`, `"currencyCode":"UAH"`, `"currencyCode":-1`, `"currencyCode":65536`,
		`"mcc":null`, `"mcc":65536`, `"mcc":[5411]`,
		`"hold":"false"`, `"hold":0`, `"hold":null`,
	} {
		e := itemEvent(fields)
		assert.Equal(t, "a", e.account, fields)
		assert.False(t, e.hasAmount || e.hasCurrency || e.hasMCC || e.hasHold, fields)
	}
	e := itemEvent(`"amount":1.5,"currencyCode":980,"mcc":5411,"hold":false`)
	assert.Equal(t, []any{false, true, uint16(980), true, uint16(5411), true, false},
		[]any{e.hasAmount, e.hasCurrency, e.currency, e.hasMCC, e.mcc, e.hasHold, e.hold})
	e = itemEvent(`"amount":-9223372036854775808`)
	assert.True(t, e.hasAmount)
	assert.Equal(t, int64(math.MinInt64), e.amount)
	e = readEvent([]byte(`{"type":"StatementItem","data":{"account":980}}`))
	assert.False(t, e.hasAccount)
}

func TestReadEvent_ANumberNoReaderCanHoldMakesOnlyItsOwnKeyMissing(t *testing.T) {
	for _, huge := range []string{"1e400", "-1e400", strings.Repeat("9", 400)} {
		e := itemEvent(fmt.Sprintf(`"amount":%s,"currencyCode":980,"mcc":5411,"hold":false`, huge))
		assert.Equal(t, event{statementItem: true, account: "a", hasAccount: true, currency: 980, hasCurrency: true,
			mcc: 5411, hasMCC: true, hasHold: true}, e, huge)
		e = itemEvent(fmt.Sprintf(`"mcc":%s,"hold":true`, huge))
		assert.Equal(t, []bool{false, true, true}, []bool{e.hasMCC, e.hasHold, e.hold}, huge)
		e = readEvent(fmt.Appendf(nil, `{"type":"StatementItem","data":{"account":%s,"statementItem":{"mcc":1}}}`, huge))
		assert.Equal(t, event{statementItem: true, mcc: 1, hasMCC: true}, e, huge)
		e = readEvent(fmt.Appendf(nil, `{"type":"StatementItem","data":{"account":"a","statementItem":%s}}`, huge))
		assert.Equal(t, event{statementItem: true, account: "a", hasAccount: true}, e, huge)
		// Anywhere else: nothing.
		e = itemEvent(fmt.Sprintf(`"balance":%[1]s,"mcc":1,"extra":[%[1]s]`, huge))
		assert.Equal(t, event{statementItem: true, account: "a", hasAccount: true, mcc: 1, hasMCC: true}, e, huge)
		e = readEvent(fmt.Appendf(nil, `{"type":"StatementItem","x":%[1]s,"data":{"account":"a","y":{"z":%[1]s}}}`, huge))
		assert.Equal(t, event{statementItem: true, account: "a", hasAccount: true}, e, huge)
	}
}

// itemBytes is a StatementItem body with fields in statementItem.
func itemBytes(fields []byte) []byte {
	b := []byte(`{"type":"StatementItem","data":{"account":"a","statementItem":{`)
	b = append(b, fields...)

	return append(b, `,"amount":-1,"mcc":5411,"hold":true}}}`...)
}

func allRead(body []byte) bool {
	return readEvent(body) == event{statementItem: true, account: "a", hasAccount: true,
		amount: -1, hasAmount: true, mcc: 5411, hasMCC: true, hold: true, hasHold: true}
}

func TestReadEvent_ContentTheFiltersSkipIsNotChecked(t *testing.T) {
	deepArray := `"x":` + strings.Repeat("[", 1000) + "1" + strings.Repeat("]", 1000)
	deepObject := `"x":` + strings.Repeat(`{"a":`, 1000) + "1" + strings.Repeat("}", 1000)
	for _, fields := range []string{
		// A lone surrogate in a skipped value, leading or trailing.
		`"description":"\ud800"`,
		`"description":"a\udc00b","comment":"\ud800\ud800"`,
		// ... and in a skipped key.
		`"\ud800":1`,
		`"hold\udc00":false`,
		// Deep nesting in a skipped value.
		deepArray,
		deepObject,
		// Bytes that are not UTF-8 in a skipped value, and in a skipped key.
		"\"description\":\"\xff\xfe caf\xe9\"",
		"\"\xff\":1",
	} {
		body := itemBytes([]byte(fields))
		assert.True(t, allRead(body), "%.120q", body)
	}
	// Outside statementItem too.
	assert.True(t, allRead([]byte(`{"\ud800":"\udfff","type":"StatementItem","data":{"x":"\ud800","account":"a","statementItem":{"amount":-1,"mcc":5411,"hold":true}}}`)))
	assert.True(t, allRead([]byte("{\"x\":\"\xff\",\"type\":\"StatementItem\",\"data\":{\"account\":\"a\",\"statementItem\":{\"amount\":-1,\"mcc\":5411,\"hold\":true}}}")))
}

func TestReadEvent_AReadKeyWithALoneSurrogateOrBytesThatAreNotUTF8IsMissing(t *testing.T) {
	for _, account := range []string{
		`"\ud800"`,
		`"a\udc00"`,
		"\"\xff\"",
		// Next to a trailing surrogate, the bytes still do not make a pair.
		"\"\xff\\udc00\"",
		"\"\\ud800\xff\"",
	} {
		body := `{"type":"StatementItem","data":{"account":` + account + `,"statementItem":{"mcc":1}}}`
		assert.Equal(t, event{statementItem: true, mcc: 1, hasMCC: true}, readEvent([]byte(body)), "%q", body)
	}
	// In type: an event of no type.
	assert.Equal(t, event{}, readEvent([]byte("{\"type\":\"StatementItem\xff\",\"data\":{\"account\":\"a\"}}")))
	assert.Equal(t, event{}, readEvent([]byte(`{"type":"StatementItem\ud800","data":{"account":"a"}}`)))
}

func TestReadEvent_BrokenSyntaxStillMakesTheBodyUnreadable(t *testing.T) {
	for _, body := range []string{
		// Not UTF-8 outside a string.
		"{\"type\":\"StatementItem\",\xff\"data\":{\"account\":\"a\"}}",
		// An escape the grammar does not have.
		`{"type":"StatementItem","x":"\x","data":{"account":"a"}}`,
		`{"type":"StatementItem","x":"\u12","data":{"account":"a"}}`,
		// A control character in a string.
		"{\"type\":\"StatementItem\",\"x\":\"\x01\",\"data\":{\"account\":\"a\"}}",
		"{\"type\":\"StatementItem\",\"x\":\"\x01\xff\",\"data\":{\"account\":\"a\"}}",
	} {
		e := readEvent([]byte(body))
		assert.Equal(t, event{}, e, "%q", body)
		assert.True(t, (&Filter{}).matches(&e), "the empty filter still matches")
	}
}

func TestReadEvent_ARepeatedKeyIsMissingAndOnlyIt(t *testing.T) {
	e := itemEvent(`"mcc":5411,"amount":-1,"mcc":5411,"hold":false`)
	assert.Equal(t, []any{false, true, int64(-1), true}, []any{e.hasMCC, e.hasAmount, e.amount, e.hasHold})
	// Compared after unescaping.
	e = itemEvent(`"hold":true,"\u0068old":true,"mcc":1`)
	assert.Equal(t, []bool{false, true}, []bool{e.hasHold, e.hasMCC})
	e = itemEvent(`"hold":true,"hold":true,"hold":true`)
	assert.False(t, e.hasHold)
	e = readEvent([]byte(`{"type":"StatementItem","data":{"account":"a","account":"a","statementItem":{"mcc":1}}}`))
	assert.Equal(t, event{statementItem: true, mcc: 1, hasMCC: true}, e)
	e = readEvent([]byte(`{"type":"StatementItem","data":{"account":"a","statementItem":{"mcc":1},"statementItem":{"mcc":1}}}`))
	assert.Equal(t, event{statementItem: true, account: "a", hasAccount: true}, e)
	e = readEvent([]byte(`{"type":"StatementItem","data":{"account":"a"},"data":{"account":"a"}}`))
	assert.Equal(t, event{statementItem: true}, e)
	e = readEvent([]byte(`{"type":"StatementItem","type":"StatementItem","data":{"account":"a"}}`))
	assert.Equal(t, event{}, e)
	e = itemEvent(`"id":"t","id":"t","mcc":1,"description":"x","description":"y"`)
	assert.True(t, e.hasMCC)
}

func TestReadEvent_OtherTypesAndBodiesThatAreNotEventsHaveNoKeys(t *testing.T) {
	for _, body := range []string{
		`{"type":"AccountUpdate","data":{"account":"a","statementItem":{"mcc":1}}}`,
		`{"type":"statementitem","data":{"account":"a"}}`,
		`{"type":null,"data":{"account":"a"}}`,
		`{"data":{"account":"a"}}`,
		`[{"type":"StatementItem"}]`,
		`{"type":"StatementItem","data":{}} trailing`,
		`not json`,
		``,
	} {
		assert.Equal(t, event{}, readEvent([]byte(body)), body)
	}
	for _, body := range []string{
		`{"type":"StatementItem","data":[{"account":"a"}]}`,
		`{"type":"StatementItem","data":null}`,
		`{"type":"StatementItem"}`,
	} {
		assert.Equal(t, event{statementItem: true}, readEvent([]byte(body)), body)
	}
	e := readEvent([]byte(`{"type":"StatementItem","data":{"account":"a","statementItem":"x"}}`))
	assert.Equal(t, event{statementItem: true, account: "a", hasAccount: true}, e)
}
