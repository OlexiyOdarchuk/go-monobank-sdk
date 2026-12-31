package openbanking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
)

// field is a member of a JSON object of the spec, with a valid value.
type field struct{ name, value string }

// object writes the members, with those of set replaced; an empty
// replacement leaves the member out.
func object(fields []field, set map[string]string) string {
	members := make([]string, 0, len(fields))
	for _, f := range fields {
		value := f.value
		if other, ok := set[f.name]; ok {
			value = other
		}
		if value != "" {
			members = append(members, fmt.Sprintf("%q:%s", f.name, value))
		}
	}

	return "{" + strings.Join(members, ",") + "}"
}

// everyRequiredField is an answer that any call accepts.
const everyRequiredField = `{"access":{},"consentType":"detailed","recurringIndicator":true,"validTo":"2024-12-31",` +
	`"frequencyPerDay":4,"consentStatus":"valid","consentId":"c1","authorisationId":"a1","scaStatus":"started",` +
	`"accounts":[],"account":{},"balances":[],"transactionStatus":"RCVD","paymentId":"p1","authorisationIds":[],` +
	`"status":"pending"}`

// The "required" lists of the spec's 200 answers.
var readAnswers = []struct {
	name     string
	required []field
	call     func(context.Context, *Client) error
}{
	{"Consent", []field{
		{"access", `{}`}, {"consentType", `"detailed"`}, {"recurringIndicator", `false`},
		{"validTo", `"2024-12-31"`}, {"frequencyPerDay", `4`}, {"consentStatus", `"valid"`},
	}, func(ctx context.Context, c *Client) error {
		_, err := c.Consent(ctx, "c1")

		return err
	}},
	{"ConsentStatus", []field{{"consentStatus", `"valid"`}}, func(ctx context.Context, c *Client) error {
		_, err := c.ConsentStatus(ctx, "c1")

		return err
	}},
	{"Accounts", []field{{"accounts", `[]`}}, func(ctx context.Context, c *Client) error {
		_, err := c.Accounts(ctx, AccountsOptions{AccountOptions: AccountOptions{ConsentID: "c1"}})

		return err
	}},
	{"Balances", []field{{"account", `{}`}, {"balances", `[]`}}, func(ctx context.Context, c *Client) error {
		_, err := c.Balances(ctx, "a1", AccountOptions{ConsentID: "c1"})

		return err
	}},
	{"Transactions", []field{{"account", `{}`}}, func(ctx context.Context, c *Client) error {
		_, err := c.Transactions(ctx, "a1", TransactionsOptions{
			AccountOptions: AccountOptions{ConsentID: "c1"}, BookingStatus: BookingBooked,
		})

		return err
	}},
	{"Payment", []field{{"transactionStatus", `"RCVD"`}, {"paymentId", `"p1"`}}, func(ctx context.Context, c *Client) error {
		_, err := c.Payment(ctx, CreditTransfers, "p1")

		return err
	}},
	{"PaymentStatus", []field{{"transactionStatus", `"RCVD"`}}, func(ctx context.Context, c *Client) error {
		_, err := c.PaymentStatus(ctx, CreditTransfers, "p1")

		return err
	}},
	{"PaymentAuthorisations", []field{{"authorisationIds", `[]`}}, func(ctx context.Context, c *Client) error {
		_, err := c.PaymentAuthorisations(ctx, CreditTransfers, "p1")

		return err
	}},
	{"PaymentAuthorisationStatus", []field{{"scaStatus", `"started"`}}, func(ctx context.Context, c *Client) error {
		_, err := c.PaymentAuthorisationStatus(ctx, CreditTransfers, "p1", "a1")

		return err
	}},
	{"TestCertificateStatus", []field{{"status", `"pending"`}}, func(ctx context.Context, c *Client) error {
		_, err := c.TestCertificateStatus(ctx, testCSR())

		return err
	}},
}

func TestReads_requiredFields(t *testing.T) {
	for _, tc := range readAnswers {
		t.Run(tc.name, func(t *testing.T) {
			get := func(body string) error {
				cli, _ := newTestClient(t, jsonHandler(http.StatusOK, body))

				return tc.call(t.Context(), cli)
			}
			require.NoError(t, get(object(tc.required, nil)), "the smallest answer the spec allows")
			for _, f := range tc.required {
				missing := map[string]string{"absent": "", "null": "null"}
				if f.value[0] == '"' {
					missing["empty"] = `""`
					if f.name != "validTo" { // not a date, which is another error
						missing["blank"] = `"  "`
					}
				}
				for name, value := range missing {
					err := get(object(tc.required, map[string]string{f.name: value}))
					require.ErrorIs(t, err, monobank.ErrEmptyResponse, "%s %s", f.name, name)
					assert.ErrorContains(t, err, "the response has no "+f.name, name)
				}
			}
			assert.ErrorIs(t, get(""), monobank.ErrEmptyResponse, "no body")
			assert.ErrorIs(t, get("null"), monobank.ErrEmptyResponse, "null")
			assert.Error(t, get("[]"), "not an object")
		})
	}
}

// encoding/json fills a struct field from a name in any case, so such a
// field is not missing.
func TestReads_fieldNameInAnotherCase(t *testing.T) {
	cli, _ := newTestClient(t, jsonHandler(http.StatusOK, `{"ConsentStatus":"valid"}`))
	st, err := cli.ConsentStatus(t.Context(), "c1")
	require.NoError(t, err)
	assert.Equal(t, ConsentValid, st.ConsentStatus)
}

func TestPaymentAuthorisations_blankID(t *testing.T) {
	for _, ids := range []string{`[""]`, `["a1"," "]`, `[null]`} {
		cli, _ := newTestClient(t, jsonHandler(http.StatusOK, `{"authorisationIds":`+ids+`}`))
		_, err := cli.PaymentAuthorisations(t.Context(), CreditTransfers, "p1")
		assert.ErrorIs(t, err, monobank.ErrEmptyResponse, ids)
	}
}

// createCalls are the calls whose 201 names something new. required are the
// fields without which the answer is not usable: the spec's lists without
// _links, which the SDK does not need, and for a consent, where the spec
// has no list, the id. read gives the id that stands in the result.
var createCalls = []struct {
	name     string
	required []field
	call     func(context.Context, *Client) (id string, got bool, err error)
}{
	{"CreateConsent", []field{{"consentId", `"new1"`}}, func(ctx context.Context, c *Client) (string, bool, error) {
		out, err := c.CreateConsent(ctx, validConsent(), testConsentOptions())
		if out == nil {
			return "", false, err
		}

		return out.ConsentID, true, err
	}},
	{
		"StartConsentAuthorisation", []field{{"scaStatus", `"started"`}, {"authorisationId", `"new1"`}},
		func(ctx context.Context, c *Client) (string, bool, error) {
			out, err := c.StartConsentAuthorisation(ctx, "c1")
			if out == nil {
				return "", false, err
			}

			return out.AuthorisationID, true, err
		},
	},
	{
		"CreatePayment", []field{{"transactionStatus", `"RCVD"`}, {"paymentId", `"new1"`}},
		func(ctx context.Context, c *Client) (string, bool, error) {
			out, err := c.CreatePayment(ctx, CreditTransfers, validPayment(), testConsentOptions())
			if out == nil {
				return "", false, err
			}

			return out.PaymentID, true, err
		},
	},
	{
		"StartPaymentAuthorisation", []field{{"scaStatus", `"started"`}, {"authorisationId", `"new1"`}},
		func(ctx context.Context, c *Client) (string, bool, error) {
			out, err := c.StartPaymentAuthorisation(ctx, CreditTransfers, "p1", AuthorisationOptions{})
			if out == nil {
				return "", false, err
			}

			return out.AuthorisationID, true, err
		},
	},
}

// requireAccepted checks the error of a 201 whose answer is not usable.
func requireAccepted(t *testing.T, err error, call, body string) {
	t.Helper()
	var accepted *AcceptedError
	require.ErrorAs(t, err, &accepted)
	assert.Equal(t, call, accepted.Call)
	assert.Equal(t, body, string(accepted.Body))
	assert.ErrorContains(t, err, "do not repeat")
	var apiErr *monobank.APIError
	assert.NotErrorAs(t, err, &apiErr)
}

func TestCreates_incompleteAnswer(t *testing.T) {
	for _, tc := range createCalls {
		t.Run(tc.name, func(t *testing.T) {
			post := func(body string) (string, bool, error) {
				cli, _ := newTestClient(t, jsonHandler(http.StatusCreated, body))

				return tc.call(t.Context(), cli)
			}
			complete, _, firstErr := post(object(tc.required, nil))
			require.NoError(t, firstErr)
			require.Equal(t, "new1", complete)

			for _, f := range tc.required {
				for _, value := range []string{"", "null", `""`, `" "`} {
					body := object(tc.required, map[string]string{f.name: value})
					id, got, err := post(body)
					requireAccepted(t, err, tc.name, body)
					require.ErrorIs(t, err, monobank.ErrEmptyResponse)
					require.ErrorContains(t, err, "the response has no "+f.name)
					require.True(t, got, "what was read is returned")
					if !strings.HasSuffix(f.name, "Id") {
						assert.Equal(t, "new1", id, "without %s", f.name)
					}
				}
			}

			// The answer is not JSON, or a field beside the id has another type.
			for _, body := range []string{"", "null", "<html>", "[]", `{"` + tc.required[0].name} {
				_, got, err := post(body)
				requireAccepted(t, err, tc.name, body)
				assert.True(t, got)
			}
			body := object(append([]field{{"_links", `5`}}, tc.required...), nil)
			id, _, err := post(body)
			requireAccepted(t, err, tc.name, body)
			assert.Equal(t, "new1", id)
		})
	}
}

// A body that breaks off after a complete object is a usable answer; one
// that breaks off inside it leaves what came in the error.
func TestCreates_bodyBreaksOff(t *testing.T) {
	for _, tc := range createCalls {
		full := object(tc.required, nil)
		for body, usable := range map[string]bool{full: true, full[:len(full)-1]: false} {
			t.Run(fmt.Sprintf("%s/%t", tc.name, usable), func(t *testing.T) {
				cli, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Length", "1000")
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, body)
				})
				id, _, err := tc.call(t.Context(), cli)
				if usable {
					require.NoError(t, err)
					assert.Equal(t, "new1", id)

					return
				}
				requireAccepted(t, err, tc.name, body)
				assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
			})
		}
	}
}

// An answer over the limit of the client is an accepted one too.
func TestCreates_answerTooLarge(t *testing.T) {
	const body = `{"consentId":"new1"}`
	cli, _ := newTestClient(t, jsonHandler(http.StatusCreated, body), monobank.WithMaxResponseSize(5))
	_, err := cli.CreateConsent(t.Context(), validConsent(), testConsentOptions())
	requireAccepted(t, err, "CreateConsent", body[:5])
	assert.ErrorIs(t, err, monobank.ErrResponseTooLarge)
}

// Any other status stays the APIError of that status, without a result.
func TestCreates_otherStatusIsNotAccepted(t *testing.T) {
	for _, tc := range createCalls {
		for _, status := range []int{http.StatusOK, http.StatusBadRequest, http.StatusBadGateway} {
			cli, _ := newTestClient(t, jsonHandler(status, `{}`))
			_, got, err := tc.call(t.Context(), cli)
			assertStatusError(t, err, status)
			var accepted *AcceptedError
			assert.NotErrorAs(t, err, &accepted)
			assert.False(t, got)
		}
	}
}

func TestAcceptedError_textHasNoBody(t *testing.T) {
	err := &AcceptedError{Call: "CreateConsent", Body: []byte(`{"x":"SECRET"}`), Err: io.ErrUnexpectedEOF}
	assert.Contains(t, err.Error(), "CreateConsent")
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		for _, v := range []any{err, *err} {
			out := fmt.Sprintf(verb, v)
			assert.Contains(t, out, "do not repeat")
			assert.NotContains(t, out, "SECRET")
		}
	}
	assert.NotContains(t, err.LogValue().String(), "SECRET")
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

func TestTransactions_nextLink(t *testing.T) {
	const row = `"booked":[{"transactionId":"t1","transactionAmount":{"currency":"UAH","amount":"1"}}]`
	for _, tc := range []struct {
		name, links, cursor string
		unreadable          bool
	}{
		{name: "no links"},
		{name: "links null", links: `null`},
		{name: "links empty", links: `{}`},
		{name: "only first", links: `{"first":{"href":"https://ob/x"}}`},
		{name: "links a list", links: `[]`},
		{name: "links a string", links: `"x"`},
		{name: "next null", links: `{"next":null}`},
		{name: "next a list", links: `{"next":[]}`},
		{name: "next empty", links: `{"next":""}`},
		{name: "href absent", links: `{"next":{}}`},
		{name: "href null", links: `{"next":{"href":null}}`},
		{name: "href empty", links: `{"next":{"href":""}}`},
		{name: "href blank", links: `{"next":{"href":" "}}`},
		{name: "absolute", links: `{"next":{"href":"https://ob/x?a=1&pageId=abc"}}`, cursor: "abc"},
		{name: "relative", links: `{"next":{"href":"/x?pageId=abc"}}`, cursor: "abc"},
		{name: "escaped", links: `{"next":{"href":"https://ob/x?pageId=a%2Bb%20c+d"}}`, cursor: "a+b c d"},
		{name: "path that does not parse", links: `{"next":{"href":"https://ob/%zz?pageId=abc"}}`, cursor: "abc"},
		{name: "before a fragment", links: `{"next":{"href":"https://ob/x?pageId=abc#f"}}`, cursor: "abc"},
		{name: "next a string with a pageId", links: `{"next":"/x?pageId=abc"}`, cursor: "abc"},
		{name: "first of an odd type", links: `{"first":5,"next":{"href":"/x?pageId=abc"}}`, cursor: "abc"},

		{name: "in the fragment", links: `{"next":{"href":"https://ob/x#?pageId=abc"}}`, unreadable: true},
		{name: "no pageId", links: `{"next":{"href":"https://ob/x?a=1"}}`, unreadable: true},
		{name: "no query", links: `{"next":{"href":"https://ob/x"}}`, unreadable: true},
		{name: "pageId empty", links: `{"next":{"href":"https://ob/x?pageId="}}`, unreadable: true},
		{name: "pageId blank", links: `{"next":{"href":"https://ob/x?pageId=%20"}}`, unreadable: true},
		{name: "pageId with a bad escape", links: `{"next":{"href":"https://ob/x?pageId=a%zz"}}`, unreadable: true},
		{name: "href a number", links: `{"next":{"href":5}}`, unreadable: true},
		{name: "next a string", links: `{"next":"https://ob/x"}`, unreadable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := `{` + row + `}`
			if tc.links != "" {
				report = `{` + row + `,"_links":` + tc.links + `}`
			}
			page, err := statementPage(t, BookingBooked, report)
			require.NotNil(t, page)
			assert.Equal(t, []string{"t1"}, rowIDs(page.Transactions.Booked), "the rows are returned")
			cursor, ok := NextPageID(page)
			assert.Equal(t, tc.cursor, cursor)
			assert.Equal(t, tc.cursor != "", ok)
			if tc.unreadable {
				assert.ErrorIs(t, err, ErrUnreadablePageLink)
				assert.NotContains(t, err.Error(), "ob/x", "the link is not repeated")

				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.cursor != "", page.Transactions.Links.Next != nil)
		})
	}
}

// A field of a row that has another type than the spec's is read as far as
// it can be, and costs neither the row nor the page.
func TestTransactions_oddFieldKeepsThePage(t *testing.T) {
	const good = `{"transactionId":"g","bookingDate":"2024-01-02","transactionAmount":{"currency":"UAH","amount":"1.50"},` +
		`"creditor":{"name":"C"},"debtor":{"name":"D"},"cardTransaction":{"transactionDateTime":"2024-01-02T03:04:05Z",` +
		`"tradeName":"T","merchantCategoryCode":"5411"},"remittanceInformationUnstructured":["purpose"]}`
	want := Transaction{
		TransactionID: "g", BookingDate: NewDate(time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)),
		TransactionAmount: Amount{Currency: "UAH", Value: "1.50"},
		Creditor:          &Party{Name: "C"}, Debtor: &Party{Name: "D"},
		CardTransaction: &CardTransactionDetails{
			TransactionDateTime: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC), TradeName: "T", MerchantCategoryCode: "5411",
		},
		RemittanceInformationUnstructured: []string{"purpose"},
	}
	card := func(set func(*CardTransactionDetails)) func(*Transaction) {
		return func(tx *Transaction) {
			c := *tx.CardTransaction
			set(&c)
			tx.CardTransaction = &c
		}
	}
	for _, tc := range []struct {
		name, from, to string
		change         func(*Transaction)
	}{
		{"id a number", `"transactionId":"g"`, `"transactionId":5`, func(tx *Transaction) { tx.TransactionID = "5" }},
		{"id an object", `"transactionId":"g"`, `"transactionId":{}`, func(tx *Transaction) { tx.TransactionID = "" }},
		{"amount a number", `"amount":"1.50"`, `"amount":-100.02`, func(tx *Transaction) { tx.TransactionAmount.Value = "-100.02" }},
		{"amount a list", `"amount":"1.50"`, `"amount":[1]`, func(tx *Transaction) { tx.TransactionAmount.Value = "" }},
		{"currency a number", `"currency":"UAH"`, `"currency":980`, func(tx *Transaction) { tx.TransactionAmount.Currency = "980" }},
		{"transactionAmount a string", `{"currency":"UAH","amount":"1.50"}`, `"1"`, func(tx *Transaction) { tx.TransactionAmount = Amount{} }},
		{"creditor a string", `{"name":"C"}`, `"C"`, func(tx *Transaction) { tx.Creditor = nil }},
		{"creditor null", `{"name":"C"}`, `null`, func(tx *Transaction) { tx.Creditor = nil }},
		{"debtor name a number", `{"name":"D"}`, `{"name":7}`, func(tx *Transaction) { tx.Debtor = &Party{Name: "7"} }},
		{"MCC a number", `"5411"`, `5411`, card(func(*CardTransactionDetails) {})},
		{"trade name a boolean", `"T"`, `true`, card(func(c *CardTransactionDetails) { c.TradeName = "" })},
		{"card a list", `"cardTransaction":{`, `"cardTransaction":[],"x":{`, func(tx *Transaction) { tx.CardTransaction = nil }},
		{"purpose a string", `["purpose"]`, `"purpose"`, func(*Transaction) {}},
		{"purpose an object", `["purpose"]`, `{"a":1}`, func(tx *Transaction) { tx.RemittanceInformationUnstructured = nil }},
		{"purpose a list of a number", `["purpose"]`, `[42]`, func(tx *Transaction) { tx.RemittanceInformationUnstructured = []string{"42"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			odd := strings.Replace(good, tc.from, tc.to, 1)
			require.NotEqual(t, good, odd)
			for _, list := range []string{"booked", "pending"} {
				page, err := statementPage(t, BookingBoth, `{"`+list+`":[`+good+`,`+odd+`,`+good+`]}`)
				require.NoError(t, err)
				rows := slices.Concat(page.Transactions.Booked, page.Transactions.Pending)
				require.Len(t, rows, 3)
				assert.Equal(t, want, rows[0])
				changed := want
				tc.change(&changed)
				assert.Equal(t, changed, rows[1])
				assert.Equal(t, want, rows[2])
			}
		})
	}
	t.Run("account of the page", func(t *testing.T) {
		cli, _ := newTestClient(t, jsonHandler(http.StatusOK, `{"account":{"iban":[],"currency":980,"product":"Card"}}`))
		page, err := cli.Transactions(t.Context(), "a1", TransactionsOptions{
			AccountOptions: AccountOptions{ConsentID: "c1"}, BookingStatus: BookingBooked,
		})
		require.NoError(t, err)
		assert.Equal(t, AccountReference{Currency: "980", Product: "Card"}, page.Account)
	})
	t.Run("list of another type", func(t *testing.T) {
		// Rows are lost here, so it stays an error.
		for _, report := range []string{`{"booked":"x"}`, `{"booked":[5]}`, `{"booked":[null]}`, `{"pending":[null]}`, `{"pending":{}}`} {
			_, err := statementPage(t, BookingBoth, report)
			assert.Error(t, err, report)
		}
	})
}

func TestAPIError_textIsTheFirstMessage(t *testing.T) {
	const none = "no readable message"
	for _, tc := range []struct{ name, body, code, text, want string }{
		{
			"code and text", `{"apiClientMessages":[{"category":"ERROR","code":"BAD_REQUEST","text":"Некоректний запит"},` +
				`{"code":"B","text":"b"}],"other":"tail"}`,
			"BAD_REQUEST", "Некоректний запит", "BAD_REQUEST: Некоректний запит",
		},
		{"only a code", `{"apiClientMessages":[{"code":"BAD_REQUEST"}],"other":"tail"}`, "BAD_REQUEST", "", "BAD_REQUEST"},
		{"only a text", `{"apiClientMessages":[{"text":"bad"}],"other":"tail"}`, "", "bad", "bad"},
		{"code a number", `{"apiClientMessages":[{"code":1001,"text":"bad"}],"other":"tail"}`, "1001", "bad", "1001: bad"},
		{"tppMessages", `{"tppMessages":[{"code":"T","text":"t"}],"other":"tail"}`, "T", "t", "T: t"},
		{"on one line", `{"apiClientMessages":[{"code":"A\nB","text":"c\nd"}]}`, "A\nB", "c\nd", `A\nB: c\nd`},
		{"errorDescription", `{"errorDescription":"down","other":"tail"}`, "", "down", "down"},
		{"message before errorDescription", `{"errorDescription":"down","apiClientMessages":[{"code":"A"}]}`, "A", "", "A"},
		{"empty message", `{"apiClientMessages":[{}],"other":"tail"}`, "", "", none},
		{"no message", `{"other":"tail"}`, "", "", none},
		{"not JSON", `tail`, "", "", none},
		{"no body", ``, "", "", none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
				cli, _ := newTestClient(t, jsonHandler(status, tc.body), monobank.WithRetry(2, time.Millisecond, time.Millisecond))
				for i, call := range []func() error{
					func() error {
						_, err := cli.ConsentStatus(t.Context(), "c1")

						return err
					},
					func() error {
						_, err := cli.CreateConsent(t.Context(), validConsent(), testConsentOptions())

						return err
					},
					func() error { return cli.RevokeConsent(t.Context(), "c1") },
				} {
					err := call()
					var apiErr *monobank.APIError
					require.ErrorAs(t, err, &apiErr)
					assert.Equal(t, tc.body, string(apiErr.Body))
					assert.Equal(t, tc.code, apiErr.ErrorCode)
					assert.Equal(t, tc.text, apiErr.ErrorDescription)
					want := "): " + tc.want
					if i > 0 && status == http.StatusInternalServerError { // a write
						want += "; the operation may have been done"
					}
					assert.True(t, strings.HasSuffix(err.Error(), want), err.Error())
					assert.NotContains(t, err.Error(), "tail")
				}
			}
		})
	}
}

// The text stays the same when the request hook replaces the context.
func TestAPIError_textWithAReplacedContext(t *testing.T) {
	cli, _ := newTestClient(t, jsonHandler(http.StatusBadRequest, `{"other":"tail"}`),
		monobank.WithRequestHook(func(r *http.Request) { *r = *r.WithContext(context.Background()) }))
	_, err := cli.ConsentStatus(t.Context(), "c1")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "tail")
}

// The id a caller sets belongs to the DELETE; the status read has its own.
func TestDelete_statusReadHasItsOwnRequestID(t *testing.T) {
	const pinned = "99391c7e-ad88-49ec-a2ad-99ddcb1f7721"
	for _, tc := range deleteCases {
		t.Run(tc.name, func(t *testing.T) {
			var deletes, reads []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id := r.Header.Get(HeaderRequestID)
				if r.Method == http.MethodGet {
					reads = append(reads, id)
					_, _ = io.WriteString(w, tc.done)

					return
				}
				deletes = append(deletes, id)
				w.WriteHeader([]int{http.StatusBadGateway, http.StatusBadRequest}[len(deletes)-1])
			}))
			defer srv.Close()
			cli := New(monobank.WithBaseURL(srv.URL), monobank.WithRetry(2, time.Millisecond, time.Millisecond))

			require.NoError(t, tc.call(ContextWithRequestID(t.Context(), pinned), cli))
			assert.Equal(t, []string{pinned, pinned}, deletes)
			require.Len(t, reads, 1)
			assert.Regexp(t, uuidPattern, reads[0])
			assert.NotEqual(t, pinned, reads[0])
		})
	}
}

func TestPSU_typeWithoutID(t *testing.T) {
	for header, psu := range map[string]PSU{
		HeaderPSUIDType:          {IPAddress: "8.8.8.8", IDType: PSUIDTypeIBAN},
		HeaderPSUCorporateIDType: {IPAddress: "8.8.8.8", CorporateIDType: PSUIDTypeIBAN},
	} {
		got, err := createConsent(t, validConsent(), InitiationOptions{PSU: psu})
		requireRefused(t, err, got, header)
		got, err = createPayment(t, validPayment(), InitiationOptions{PSU: psu})
		requireRefused(t, err, got, header)
	}
}

// Only a statement is read leniently: a balance or a payment with an amount
// of another type is an error.
func TestReads_amountOfAnotherType(t *testing.T) {
	for _, amount := range []string{
		`{"currency":"UAH","amount":1.5}`, `{"currency":980,"amount":"1.5"}`, `{"currency":"UAH","amount":{}}`, `"1.5"`,
	} {
		cli, _ := newTestClient(t, jsonHandler(http.StatusOK,
			`{"account":{},"balances":[{"balanceAmount":`+amount+`,"balanceType":"closingBooked"}]}`))
		_, err := cli.Balances(t.Context(), "a1", AccountOptions{ConsentID: "c1"})
		assert.ErrorContains(t, err, "decode response", amount)

		cli, _ = newTestClient(t, jsonHandler(http.StatusOK,
			`{"transactionStatus":"RCVD","paymentId":"p1","instructedAmount":`+amount+`}`))
		_, err = cli.Payment(t.Context(), CreditTransfers, "p1")
		assert.ErrorContains(t, err, "decode response", amount)
	}
	cli, _ := newTestClient(t, jsonHandler(http.StatusOK, `{"account":{"currency":980},"balances":[]}`))
	_, err := cli.Balances(t.Context(), "a1", AccountOptions{ConsentID: "c1"})
	assert.ErrorContains(t, err, "decode response")
}

// A struct of a caller that embeds one of these types keeps its own fields.
func TestTypes_embedded(t *testing.T) {
	const body = `{"amount":"1","iban":"UA41","name":"N","next":{"href":"/x"},"extra":"e"}`
	var one struct {
		Amount
		Party
		AccountReportLinks
		Extra string `json:"extra"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &one))
	assert.Equal(t, []string{"1", "N", "e"}, []string{one.Value, one.Name, one.Extra})
	assert.Equal(t, &Href{Href: "/x"}, one.Next)
	var two struct {
		AccountReference
		Extra string `json:"extra"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &two))
	assert.Equal(t, []string{"UA41", "e"}, []string{two.IBAN, two.Extra})
}

// A decoding error names the field and not its value.
func TestReads_decodingErrorHasNoValue(t *testing.T) {
	const marker = "271828"
	consent := func(ctx context.Context, c *Client) error {
		_, err := c.Consent(ctx, "c1")

		return err
	}
	for _, tc := range []struct {
		name, field, body string
		call              func(context.Context, *Client) error
	}{
		{"date a text", "validTo", `{"validTo":"` + marker + `"}`, consent},
		{"date a number", "validTo", `{"validTo":` + marker + `}`, consent},
		{"date with a time", "validTo", `{"validTo":"2024-12-31T` + marker + `"}`, consent},
		{"number too large", "frequencyPerDay", `{"frequencyPerDay":` + marker + `99999999999999999999}`, consent},
		{"number with a fraction", "frequencyPerDay", `{"frequencyPerDay":1.` + marker + `}`, consent},
		{"number for a text", "currency", `{"account":{},"balances":[{"balanceAmount":{"currency":` + marker + `}}]}`,
			func(ctx context.Context, c *Client) error {
				_, err := c.Balances(ctx, "a1", AccountOptions{ConsentID: "c1"})

				return err
			}},
		{"text for a row", "booked", `{"account":{},"transactions":{"booked":["` + marker + `"]}}`,
			func(ctx context.Context, c *Client) error {
				_, err := c.Transactions(ctx, "a1", TransactionsOptions{
					AccountOptions: AccountOptions{ConsentID: "c1"}, BookingStatus: BookingBooked,
				})

				return err
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli, _ := newTestClient(t, jsonHandler(http.StatusOK, tc.body))
			err := tc.call(t.Context(), cli)
			require.ErrorContains(t, err, tc.field)
			var log strings.Builder
			slog.New(slog.NewTextHandler(&log, nil)).Info("x", "err", err)
			outs := []string{log.String()}
			for e := err; e != nil; e = errors.Unwrap(e) {
				outs = append(outs, fmt.Sprintf("%v", e), fmt.Sprintf("%+v", e), fmt.Sprintf("%#v", e),
					fmt.Errorf("wrapped: %w", e).Error())
			}
			for _, out := range outs {
				assert.NotContains(t, out, marker)
			}
		})
	}
	var d Date
	for _, bad := range []string{`"` + marker + `"`, marker, marker + "e999"} {
		err := json.Unmarshal([]byte(bad), &d)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), marker)
	}
}

// The error names the first field that cannot be read, whichever way
// encoding/json words it in this version of Go.
func TestAnswer_namesTheField(t *testing.T) {
	for body, want := range map[string]string{
		`{"validTo":"x"}`: `field "validTo" `,
		`{"consentStatus":"valid","access":{"cards":[],"loans":5},"validTo":"x"}`: `field "access.loans" `,
		`{"access":[],"validTo":"x"}`: `field "access" `,
		`[]`:                          "not a JSON object",
	} {
		assert.ErrorContains(t, jsonfield.Unmarshal([]byte(body), new(Consent)), want, body)
	}
	assert.NoError(t, jsonfield.Unmarshal([]byte(`{"validTo":"2024-12-31"}`), new(Consent)))
	assert.ErrorContains(t, jsonfield.Unmarshal([]byte(`{"transactions":{"booked":[null]}}`), new(statementWire)),
		`"transactions.booked[0]"`, "through a pointer")
}

// brokenBody is an answer whose body gives text and then err.
func brokenBody(status int, text string, err error) monobank.Option {
	return monobank.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: status, Header: http.Header{}, Request: r,
			Body: io.NopCloser(io.MultiReader(strings.NewReader(text), iotest.ErrReader(err))),
		}, nil
	})})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The reason stays in the error of a read.
func TestReads_bodyBreaksOff(t *testing.T) {
	for _, tc := range readAnswers {
		cause := errors.New("broken")
		full := object(tc.required, nil)
		once := monobank.WithRetry(1, 0, 0)
		assert.ErrorIs(t, tc.call(t.Context(), New(brokenBody(http.StatusOK, full[:len(full)-1], cause), once)), cause, tc.name)
		assert.NoError(t, tc.call(t.Context(), New(brokenBody(http.StatusOK, full, cause))), tc.name)
	}
}

// A read whose answer broke off is repeated, and what came first is not in the
// result.
func TestReads_brokenAnswerIsRepeated(t *testing.T) {
	for _, tc := range readAnswers {
		full, calls := object(tc.required, nil), 0
		opts := []monobank.Option{
			monobank.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				body := io.Reader(strings.NewReader(full))
				if calls < 3 {
					body = io.MultiReader(strings.NewReader(full[:calls]), iotest.ErrReader(io.ErrUnexpectedEOF))
				}

				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r, Body: io.NopCloser(body)}, nil
			})}),
			monobank.WithRetry(3, time.Nanosecond, time.Nanosecond),
		}
		assert.NoError(t, tc.call(t.Context(), New(opts...)), tc.name)
		assert.Equal(t, 3, calls, tc.name)

		// JSON that came whole before the break needs no other answer.
		calls = 0
		opts[0] = monobank.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			body := io.MultiReader(strings.NewReader(full), iotest.ErrReader(io.ErrUnexpectedEOF))

			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r, Body: io.NopCloser(body)}, nil
		})})
		assert.NoError(t, tc.call(t.Context(), New(opts...)), tc.name)
		assert.Equal(t, 1, calls, tc.name)
	}
}

// Callers repeat a request after a net.Error that is a timeout, and an
// accepted one must not be repeated.
func TestAcceptedError_isNotATimeout(t *testing.T) {
	for _, tc := range createCalls {
		_, _, err := tc.call(t.Context(), New(brokenBody(http.StatusCreated, "{", context.DeadlineExceeded)))
		requireAccepted(t, err, tc.name, "{")
		require.ErrorIs(t, err, context.DeadlineExceeded)
		for _, e := range []error{err, fmt.Errorf("wrapped: %w", err)} {
			var netErr net.Error
			if errors.As(e, &netErr) {
				assert.False(t, netErr.Timeout(), tc.name)
				assert.False(t, netErr.Temporary(), tc.name) //nolint:staticcheck // callers may still ask
			}
			var timeout interface{ Timeout() bool }
			assert.False(t, errors.As(e, &timeout) && timeout.Timeout(), tc.name)
		}
		assert.False(t, os.IsTimeout(err), tc.name)
	}
}

func TestAPIError_longCodeIsCut(t *testing.T) {
	cli, _ := newTestClient(t, jsonHandler(http.StatusBadRequest,
		`{"apiClientMessages":[{"code":"`+strings.Repeat("я", 513)+`"}]}`))
	_, err := cli.ConsentStatus(t.Context(), "c1")
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, strings.Repeat("я", 512), apiErr.ErrorCode)
}

// A request a hook makes with the context of the outer one is another API's:
// its error keeps the ordinary text.
func TestAPIError_textOfANestedCall(t *testing.T) {
	// Only this package reads the list; the root client does not know it.
	const nestedBody = `{"apiClientMessages":[{"code":"C1","text":"tail"}]}`
	srv := httptest.NewServer(jsonHandler(http.StatusBadRequest, nestedBody))
	defer srv.Close()
	inner := monobank.New(monobank.WithBaseURL(srv.URL))
	var nested []error
	call := func(ctx context.Context) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/x", nil)
		if assert.NoError(t, err) {
			nested = append(nested, inner.Do(req, nil))
		}
	}
	cli, _ := newTestClient(t, jsonHandler(http.StatusBadRequest, nestedBody),
		monobank.WithRequestHook(func(r *http.Request) { call(r.Context()) }),
		monobank.WithResponseHook(func(r *http.Response, _ error) { call(r.Request.Context()) }))
	_, err := cli.ConsentStatus(t.Context(), "c1")
	require.Error(t, err)
	assert.ErrorContains(t, err, "tail")
	require.Len(t, nested, 2)
	for _, err := range nested {
		assert.NotContains(t, err.Error(), "tail")
	}
}
