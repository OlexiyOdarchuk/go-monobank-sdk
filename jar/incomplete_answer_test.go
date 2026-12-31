package jar_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// Without the balance, the currency or the id an answer would show a jar
// with nothing collected, an amount of no currency, or no jar at all.
func TestByLongID_requiredFields(t *testing.T) {
	for _, tc := range []struct{ body, missing string }{
		{`{"amount":1,"currency":980}`, "jarId"},
		{`{"jarId":null,"amount":1,"currency":980}`, "jarId"},
		{`{"jarId":"","amount":1,"currency":980}`, "jarId"},
		{`{"jarId":" ","amount":1,"currency":980}`, "jarId"},
		{`{"jarId":"a","currency":980}`, "amount"},
		{`{"jarId":"a","amount":null,"currency":980}`, "amount"},
		{`{"jarId":"a","amount":1}`, "currency"},
		{`{"jarId":"a","amount":1,"currency":null}`, "currency"},
		{`{"jarId":"a","amount":1,"currency":0}`, "currency"},
		{`{"title":"Збір"}`, "jarId"},
	} {
		info, err := clientFor(t, tc.body).ByLongID(t.Context(), "abc123")
		assert.Nil(t, info, tc.body)
		if assert.Error(t, err, tc.body) {
			assertError200(t, err, tc.body, "jar: response has no "+tc.missing+": jar: 200")
		}
	}
}

func TestByLongID_repeatedField(t *testing.T) {
	for field, body := range map[string]string{
		"amount": `{"jarId":"a","amount":5,"amount":null,"currency":980}`,
		"closed": `{"jarId":"a","amount":5,"currency":980,"closed":true,"CLOSED":"?"}`,
	} {
		info, err := clientFor(t, body).ByLongID(t.Context(), "abc123")
		assert.Nil(t, info)
		require.EqualError(t, err, `jar: decode response: field "`+field+`" is repeated: jar: 200`)
	}
}

func TestByLongID_zeroAmountAndNamesInAnyCase(t *testing.T) {
	for _, body := range []string{
		`{"jarId":"a","amount":0,"currency":980}`,
		`{"JARID":"a","Amount":0,"CURRENCY":980}`,
	} {
		info, err := clientFor(t, body).ByLongID(t.Context(), "abc123")
		require.NoError(t, err, body)
		assert.Equal(t, &jar.Info{JarID: "a", Currency: 980}, info)
	}
}

func TestByLongID_descriptionAndClosed(t *testing.T) {
	const required = `"jarId":"a","amount":1,"currency":980`
	for _, tc := range []struct {
		fields, description string
		closed, hasClosed   bool
	}{
		{`"description":"опис","closed":true`, "опис", true, true},
		{`"DESCRIPTION":"опис","CLOSED":true`, "опис", true, true},
		{`"description":"","closed":false`, "", false, true},
		{`"description":null,"closed":null`, "", false, false},
		{`"title":""`, "", false, false},
		// Another JSON type costs the field, not the answer.
		{`"description":7,"closed":"true"`, "", false, false},
		{`"description":{},"closed":1`, "", false, false},
		{`"description":"опис","closed":[]`, "опис", false, false},
		{`"new":1,"new":2`, "", false, false},
	} {
		info, err := clientFor(t, `{`+required+`,`+tc.fields+`}`).ByLongID(t.Context(), "abc123")
		require.NoError(t, err, tc.fields)
		assert.Equal(t, &jar.Info{
			JarID: "a", Amount: 1, Currency: 980, Description: tc.description, Closed: tc.closed,
			HasClosed: tc.hasClosed,
		}, info)
	}
}

func TestByShortID_missingAmountIsNotZero(t *testing.T) {
	for _, tc := range []struct {
		body   string
		amount int64
		has    bool
	}{
		{`{"extJarId":"e"}`, 0, false},
		{`{"extJarId":"e","jarAmount":null}`, 0, false},
		{`{"extJarId":"e","jarAmount":0}`, 0, true},
		{`{"extJarId":"e","jarAmount":-1}`, -1, true},
		{`{"extJarId":"e","JARAMOUNT":4242}`, 4242, true},
	} {
		info, err := clientFor(t, tc.body).ByShortID(t.Context(), "abc123")
		require.NoError(t, err, tc.body)
		assert.Equal(t, &jar.SendInfo{LongJarID: "e", JarAmount: tc.amount, HasJarAmount: tc.has}, info, tc.body)
	}
}

// send.monobank.ua sends the currency as text ("980"), api.monobank.ua as
// a number. One that names no currency leaves the rest of the answer.
func TestByShortID_ownerAndCurrency(t *testing.T) {
	for wire, want := range map[string]int{
		`"980"`: 980, `980`: 980, `"840"`: 840, `"UAH"`: 980, `"7777"`: 0, `"999"`: 999, `"\u0039\u0038\u0030"`: 980,
		`null`: 0, `""`: 0, `"0"`: 0, `0`: 0, `-980`: 0, `"гривня"`: 0, `9.8`: 0, `{}`: 0, `true`: 0,
	} {
		info, err := clientFor(t, `{"extJarId":"e","ownerName":"Власник","currency":`+wire+`}`).
			ByShortID(t.Context(), "abc123")
		if assert.NoError(t, err, wire) {
			assert.Equal(t, &jar.SendInfo{LongJarID: "e", OwnerName: "Власник", Currency: want}, info, wire)
		}
	}

	for _, wire := range []string{`null`, `7`, `{}`, `true`} {
		info, err := clientFor(t, `{"extJarId":"e","ownerName":`+wire+`}`).ByShortID(t.Context(), "abc123")
		require.NoError(t, err, wire)
		assert.Equal(t, &jar.SendInfo{LongJarID: "e"}, info, wire)
	}
}

func TestSendInfo_currencySurvivesJSON(t *testing.T) {
	want := jar.SendInfo{OwnerName: "Власник", Currency: 980, JarAmount: 5, HasJarAmount: true}
	b, err := json.Marshal(want)
	require.NoError(t, err)
	var got jar.SendInfo
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, want, got)
}

func TestNewJarFieldsAreMasked(t *testing.T) {
	info := fmt.Sprint(jar.Info{Description: "MARKdescription", Closed: true})
	assert.NotContains(t, info, "MARK")
	assert.Contains(t, info, "descriptionSet:true")
	assert.Contains(t, info, "closed:true")
	assert.Contains(t, info, "closedSet:false")
	assert.Contains(t, fmt.Sprint(jar.Info{HasClosed: true}), "closedSet:true")

	send := fmt.Sprint(jar.SendInfo{OwnerName: "MARKowner", Currency: 980})
	assert.NotContains(t, send, "MARK")
	assert.Contains(t, send, "ownerNameSet:true")
	assert.Contains(t, send, "currency:UAH")
	assert.Contains(t, send, "jarAmountSet:false")
	assert.Contains(t, fmt.Sprint(jar.SendInfo{HasJarAmount: true}), "jarAmountSet:true")
}

// The field that is named is the one that cannot be read.
func TestByLongID_namesTheFieldThatIsWrong(t *testing.T) {
	c, err := jar.New(jar.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"jarId":"a","amount":"s3cret","currency":980,"title":"t","description":7,"closed":"x"}`

		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}))
	require.NoError(t, err)
	_, err = c.ByLongID(t.Context(), "a")
	require.EqualError(t, err, `jar: decode response: field "amount" is not a whole number: jar: 200`)
}
