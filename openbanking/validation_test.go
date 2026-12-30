package openbanking

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// unreachableClient points at a port nothing listens on: any test
// here that accidentally performs I/O fails loudly instead of
// silently passing.
func unreachableClient(t *testing.T) *Client {
	t.Helper()
	cli := New(monobank.WithBaseURL("http://127.0.0.1:1"))
	t.Cleanup(func() { _ = cli.Close() })

	return cli
}

func TestValidation_noRoundTrip(t *testing.T) {
	ctx := context.Background()
	c := unreachableClient(t)
	opts := InitiationOptions{PSU: PSU{IPAddress: "8.8.8.8"}}
	acc := AccountOptions{ConsentID: "c1"}

	t.Run("CreateConsent/nil body", func(t *testing.T) {
		_, err := c.CreateConsent(ctx, nil, opts)
		assert.ErrorIs(t, err, ErrNilRequest)
	})
	t.Run("CreateConsent/no PSU IP", func(t *testing.T) {
		_, err := c.CreateConsent(ctx, &CreateConsentRequest{}, InitiationOptions{})
		assert.ErrorIs(t, err, ErrMissingPSUIPAddress)
	})
	t.Run("StartConsentAuthorisation/empty id", func(t *testing.T) {
		_, err := c.StartConsentAuthorisation(ctx, "")
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("Consent/empty id", func(t *testing.T) {
		_, err := c.Consent(ctx, "")
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("ConsentStatus/empty id", func(t *testing.T) {
		_, err := c.ConsentStatus(ctx, "")
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("RevokeConsent/empty id", func(t *testing.T) {
		assert.ErrorIs(t, c.RevokeConsent(ctx, ""), ErrEmptyID)
	})

	t.Run("Accounts/no consent", func(t *testing.T) {
		_, err := c.Accounts(ctx, AccountsOptions{})
		assert.ErrorIs(t, err, ErrMissingConsentID)
	})
	t.Run("Balances/empty account", func(t *testing.T) {
		_, err := c.Balances(ctx, "", acc)
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("Balances/no consent", func(t *testing.T) {
		_, err := c.Balances(ctx, "a1", AccountOptions{})
		assert.ErrorIs(t, err, ErrMissingConsentID)
	})
	t.Run("Transactions/empty account", func(t *testing.T) {
		_, err := c.Transactions(ctx, "", TransactionsOptions{AccountOptions: acc, BookingStatus: BookingBooked})
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("Transactions/no consent", func(t *testing.T) {
		_, err := c.Transactions(ctx, "a1", TransactionsOptions{BookingStatus: BookingBooked})
		assert.ErrorIs(t, err, ErrMissingConsentID)
	})
	t.Run("Transactions/no bookingStatus", func(t *testing.T) {
		_, err := c.Transactions(ctx, "a1", TransactionsOptions{AccountOptions: acc})
		assert.ErrorIs(t, err, ErrMissingBookingStatus)
	})

	t.Run("CreatePayment/empty product", func(t *testing.T) {
		_, err := c.CreatePayment(ctx, "", &CreatePaymentRequest{}, opts)
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("CreatePayment/nil body", func(t *testing.T) {
		_, err := c.CreatePayment(ctx, CreditTransfers, nil, opts)
		assert.ErrorIs(t, err, ErrNilRequest)
	})
	t.Run("CreatePayment/no PSU IP", func(t *testing.T) {
		_, err := c.CreatePayment(ctx, CreditTransfers, &CreatePaymentRequest{}, InitiationOptions{})
		assert.ErrorIs(t, err, ErrMissingPSUIPAddress)
	})
	t.Run("Payment/empty id", func(t *testing.T) {
		_, err := c.Payment(ctx, CreditTransfers, "")
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("PaymentStatus/empty product", func(t *testing.T) {
		_, err := c.PaymentStatus(ctx, "", "p1")
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("CancelPayment/empty id", func(t *testing.T) {
		assert.ErrorIs(t, c.CancelPayment(ctx, CreditTransfers, ""), ErrEmptyID)
	})
	t.Run("StartPaymentAuthorisation/empty id", func(t *testing.T) {
		_, err := c.StartPaymentAuthorisation(ctx, CreditTransfers, "", AuthorisationOptions{})
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("PaymentAuthorisations/empty id", func(t *testing.T) {
		_, err := c.PaymentAuthorisations(ctx, CreditTransfers, "")
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("PaymentAuthorisationStatus/empty authorisation", func(t *testing.T) {
		_, err := c.PaymentAuthorisationStatus(ctx, CreditTransfers, "p1", "")
		assert.ErrorIs(t, err, ErrEmptyID)
	})
	t.Run("PaymentAuthorisationStatus/empty payment", func(t *testing.T) {
		_, err := c.PaymentAuthorisationStatus(ctx, CreditTransfers, "", "a1")
		assert.ErrorIs(t, err, ErrEmptyID)
	})

	t.Run("RequestTestCertificate/nil body", func(t *testing.T) {
		_, err := c.RequestTestCertificate(ctx, nil)
		assert.ErrorIs(t, err, ErrNilRequest)
	})
	t.Run("TestCertificateStatus/empty CSR", func(t *testing.T) {
		_, err := c.TestCertificateStatus(ctx, "")
		assert.ErrorIs(t, err, ErrEmptyID)
	})
}

func TestMessages_parsesErrorEnvelope(t *testing.T) {
	cli, _ := newTestClient(t, jsonHandler(http.StatusBadRequest, `{"apiClientMessages":[
		{"category":"ERROR","code":"CURRENCY_MISMATCH","text":"Currency mismatch: expected UAH, got USD"}
	]}`))

	_, err := cli.Balances(context.Background(), "a1", AccountOptions{ConsentID: "c1"})
	require.Error(t, err)

	msgs := Messages(err)
	require.Len(t, msgs, 1)
	assert.Equal(t, "ERROR", msgs[0].Category)
	assert.Equal(t, CodeCurrencyMismatch, msgs[0].Code)
	assert.Contains(t, msgs[0].Text, "expected UAH")

	// The shared APIError and its sentinels still work.
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, CodeCurrencyMismatch, apiErr.ErrorCode)
	assert.Equal(t, msgs[0].Text, apiErr.ErrorDescription)
}

func TestMessages_unauthorizedSentinel(t *testing.T) {
	cli, _ := newTestClient(t, jsonHandler(http.StatusUnauthorized,
		`{"apiClientMessages":[{"category":"ERROR","code":"UNAUTHORIZED"}]}`))

	_, err := cli.Accounts(context.Background(), AccountsOptions{AccountOptions: AccountOptions{ConsentID: "c1"}})
	assert.ErrorIs(t, err, monobank.ErrUnauthorized)
	require.Len(t, Messages(err), 1)
}

func TestMessages_ignoresForeignErrors(t *testing.T) {
	assert.Nil(t, Messages(nil))
	assert.Nil(t, Messages(errors.New("boom")))
	assert.Nil(t, Messages(&monobank.APIError{Body: []byte("<html>gateway</html>")}))
	assert.Nil(t, Messages(&monobank.APIError{}))
}

// One entry of apiClientMessages with a code of every JSON type. A code
// of a type the SDK does not expect must not cost the caller the text
// beside it, nor the other entries of the list.
func TestMessages_codeTypes(t *testing.T) {
	tests := []struct {
		name     string
		entry    string
		wantCode string
		wantText string
	}{
		{"string", `{"category":"ERROR","code":"BAD_REQUEST","text":"bad"}`, "BAD_REQUEST", "bad"},
		{"string of digits", `{"category":"ERROR","code":"1001","text":"bad"}`, "1001", "bad"},
		{"empty string", `{"category":"ERROR","code":"","text":"bad"}`, "", "bad"},
		{"string with an escaped digit", `{"category":"ERROR","code":"\u0031001","text":"bad"}`, "1001", "bad"},
		{"text with an escaped quote", `{"category":"ERROR","code":"X","text":"a\"b"}`, "X", `a"b`},
		{"integer", `{"category":"ERROR","code":1001,"text":"bad"}`, "1001", "bad"},
		{"negative integer", `{"category":"ERROR","code":-5,"text":"bad"}`, "-5", "bad"},
		{"zero", `{"category":"ERROR","code":0,"text":"bad"}`, "0", "bad"},
		{"integer starting with 9", `{"category":"ERROR","code":9,"text":"bad"}`, "9", "bad"},
		{"float", `{"category":"ERROR","code":1001.5,"text":"bad"}`, "1001.5", "bad"},
		{"float with a zero fraction", `{"category":"ERROR","code":1001.0,"text":"bad"}`, "1001.0", "bad"},
		{"exponent", `{"category":"ERROR","code":1e3,"text":"bad"}`, "1e3", "bad"},
		{"number after the text", `{"category":"ERROR","text":"bad","code":1001}`, "1001", "bad"},
		{"number among other fields", `{"x":[1],"category":"ERROR","code":42,"text":"bad","y":{"z":1}}`, "42", "bad"},
		{"number with spaces around it", "{\"category\":\"ERROR\",\"code\": 1001 ,\"text\":\"bad\"}", "1001", "bad"},
		{"null", `{"category":"ERROR","text":"bad","code":null}`, "", "bad"},
		{"object", `{"category":"ERROR","text":"bad","code":{"id":1}}`, "", "bad"},
		{"empty object", `{"category":"ERROR","text":"bad","code":{}}`, "", "bad"},
		{"array", `{"category":"ERROR","text":"bad","code":[1,2]}`, "", "bad"},
		{"empty array", `{"category":"ERROR","text":"bad","code":[]}`, "", "bad"},
		{"true", `{"category":"ERROR","text":"bad","code":true}`, "", "bad"},
		{"false", `{"category":"ERROR","text":"bad","code":false}`, "", "bad"},
		{"object before the text", `{"category":"ERROR","code":{"id":1},"text":"bad"}`, "", "bad"},
		{"array before the text", `{"category":"ERROR","code":[1],"text":"bad"}`, "", "bad"},
		{"number without a text", `{"category":"ERROR","code":1001}`, "1001", ""},
		{"string without a text", `{"category":"ERROR","code":"BAD_REQUEST"}`, "BAD_REQUEST", ""},
		{"another type without a text", `{"category":"ERROR","code":true}`, "", ""},
		{"text a number keeps the code", `{"category":"ERROR","code":"BAD_REQUEST","text":5}`, "BAD_REQUEST", ""},
		{"text a number keeps the digits code", `{"category":"ERROR","code":"1001","text":5}`, "1001", ""},
		{"text a number keeps a number code", `{"category":"ERROR","code":1001,"text":5}`, "1001", ""},
		{"text null keeps the code", `{"category":"ERROR","code":"X","text":null}`, "X", ""},
		{"text an object keeps the code", `{"category":"ERROR","code":"X","text":{"a":1}}`, "X", ""},
		{"text an array keeps the code", `{"category":"ERROR","code":"X","text":["a"]}`, "X", ""},
		{"text a boolean keeps the code", `{"category":"ERROR","code":"X","text":false}`, "X", ""},
		{"text of another type before the code", `{"category":"ERROR","text":5,"code":"X"}`, "X", ""},
		{"both of another type", `{"category":"ERROR","code":[1],"text":[2]}`, "", ""},
		{"later value of another type clears the code", `{"category":"ERROR","code":"A","code":[1],"text":"bad"}`, "", "bad"},
		{"later string replaces the code", `{"category":"ERROR","code":[1],"code":"A","text":"bad"}`, "A", "bad"},
		{"null after a string clears the code", `{"category":"ERROR","code":"A","code":null,"text":"bad"}`, "", "bad"},
		{"string after null sets the code", `{"category":"ERROR","code":null,"code":"A","text":"bad"}`, "A", "bad"},
		{"field names in another case", `{"CATEGORY":"ERROR","CODE":1001,"TEXT":"bad"}`, "1001", "bad"},
		{"text with a quote and a number-like text", `{"category":"ERROR","code":7,"text":"code 1001 \"x\""}`, "7", `code 1001 "x"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msgs := Messages(&monobank.APIError{Body: []byte(`{"apiClientMessages":[` + tc.entry + `]}`)})
			require.Len(t, msgs, 1)
			assert.Equal(t, tc.wantCode, msgs[0].Code, "code")
			assert.Equal(t, tc.wantText, msgs[0].Text, "text")
		})
	}
}

// The category is a plain string like the text: of another type it is
// empty and the rest of the entry stays.
func TestMessages_categoryOfAnotherType(t *testing.T) {
	for _, category := range []string{`5`, `null`, `true`, `{"a":1}`, `["ERROR"]`} {
		t.Run(category, func(t *testing.T) {
			msgs := Messages(&monobank.APIError{Body: []byte(
				`{"apiClientMessages":[{"category":` + category + `,"code":1001,"text":"bad"}]}`)})
			require.Len(t, msgs, 1)
			assert.Empty(t, msgs[0].Category)
			assert.Equal(t, "1001", msgs[0].Code)
			assert.Equal(t, "bad", msgs[0].Text)
		})
	}
}

// An entry that is not an object is no message and is skipped; the
// others of the list stay, in their order.
func TestMessages_listWithAWrongEntryKeepsTheRest(t *testing.T) {
	tests := []struct {
		name      string
		list      string
		wantCodes []string
		wantTexts []string
	}{
		{"number between objects", `[{"code":"A","text":"a"},5,{"code":"B","text":"b"}]`, []string{"A", "B"}, []string{"a", "b"}},
		{"string between objects", `[{"code":"A","text":"a"},"x",{"code":"B","text":"b"}]`, []string{"A", "B"}, []string{"a", "b"}},
		{"null between objects", `[{"code":"A","text":"a"},null,{"code":"B","text":"b"}]`, []string{"A", "B"}, []string{"a", "b"}},
		{"boolean between objects", `[{"code":"A","text":"a"},true,{"code":"B","text":"b"}]`, []string{"A", "B"}, []string{"a", "b"}},
		{"array between objects", `[{"code":"A","text":"a"},[{"code":"X"}],{"code":"B","text":"b"}]`, []string{"A", "B"}, []string{"a", "b"}},
		{"wrong entry first", `[7,{"code":"A","text":"a"}]`, []string{"A"}, []string{"a"}},
		{"wrong entry last", `[{"code":"A","text":"a"},7]`, []string{"A"}, []string{"a"}},
		{"only wrong entries", `[7,"x",null]`, nil, nil},
		{"object with a field of another type stays", `[{"code":"A","text":"a"},{"code":"B","text":7},{"code":"C","text":"c"}]`, []string{"A", "B", "C"}, []string{"a", "", "c"}},
		{"object with a number code stays", `[{"code":"A","text":"a"},{"code":1001,"text":"b"},{"code":"C","text":"c"}]`, []string{"A", "1001", "C"}, []string{"a", "b", "c"}},
		{"empty list", `[]`, nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msgs := Messages(&monobank.APIError{Body: []byte(`{"apiClientMessages":` + tc.list + `}`)})
			assert.NotNil(t, msgs, "a list in the envelope is never nil, even when no entry is an object")
			var codes, texts []string
			for _, m := range msgs {
				codes = append(codes, m.Code)
				texts = append(texts, m.Text)
			}
			assert.Equal(t, tc.wantCodes, codes)
			assert.Equal(t, tc.wantTexts, texts)
		})
	}
}

// The list itself of another type, or a body that is not one complete
// JSON object, gives nothing.
func TestMessages_notTheEnvelope(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"list missing", `{"other":1}`},
		{"list null", `{"apiClientMessages":null}`},
		{"list an object", `{"apiClientMessages":{"code":"A","text":"a"}}`},
		{"list a string", `{"apiClientMessages":"x"}`},
		{"list a number", `{"apiClientMessages":5}`},
		{"list a boolean", `{"apiClientMessages":true}`},
		{"list then a repeat of another type", `{"apiClientMessages":[{"code":"A"}],"apiClientMessages":5}`},
		{"field name in another case", `{"APIClientMessages":[{"code":"A"}]}`},
		{"html", `<html>error</html>`},
		{"truncated in the list", `{"apiClientMessages":[{"code":"A","text":"a"}`},
		{"truncated in an entry", `{"apiClientMessages":[{"code":"A","text":"a`},
		{"trailing text", `{"apiClientMessages":[{"code":"A"}]} tail`},
		{"two objects", `{"apiClientMessages":[{"code":"A"}]}{"x":1}`},
		{"array of envelopes", `[{"apiClientMessages":[{"code":"A"}]}]`},
		{"string", `"bad"`},
		{"number", `1001`},
		{"null", `null`},
		{"true", `true`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Nil(t, Messages(&monobank.APIError{Body: []byte(tc.body)}))
		})
	}
}

// An empty list of an otherwise valid envelope stays an empty list,
// not nil, as before.
func TestMessages_emptyListIsNotNil(t *testing.T) {
	msgs := Messages(&monobank.APIError{Body: []byte(`{"apiClientMessages":[]}`)})
	assert.NotNil(t, msgs)
	assert.Empty(t, msgs)
}

// What the caller gets through a real call: the sentinel by status, and
// every entry of the list, whatever the types of their fields.
func TestMessages_lenientThroughClient(t *testing.T) {
	cli, _ := newTestClient(t, jsonHandler(http.StatusBadRequest, `{"apiClientMessages":[
		{"category":"ERROR","code":1001,"text":"bad"},
		"junk",
		{"category":"ERROR","code":"CURRENCY_MISMATCH","text":5}
	]}`))

	_, err := cli.Balances(context.Background(), "a1", AccountOptions{ConsentID: "c1"})
	require.Error(t, err)

	msgs := Messages(err)
	require.Len(t, msgs, 2)
	assert.Equal(t, ClientMessage{Category: "ERROR", Code: "1001", Text: "bad"}, msgs[0])
	assert.Equal(t, ClientMessage{Category: "ERROR", Code: CodeCurrencyMismatch}, msgs[1])
}

func TestDate_roundTrip(t *testing.T) {
	var d Date
	require.NoError(t, json.Unmarshal([]byte(`"2024-12-31"`), &d))
	assert.Equal(t, "2024-12-31", d.String())
	assert.Equal(t, 2024, d.Time().Year())
	assert.False(t, d.IsZero())

	out, err := json.Marshal(d)
	require.NoError(t, err)
	assert.JSONEq(t, `"2024-12-31"`, string(out))
}

func TestDate_zeroAndInvalid(t *testing.T) {
	var zero Date
	assert.True(t, zero.IsZero())
	assert.Empty(t, zero.String())
	out, err := json.Marshal(zero)
	require.NoError(t, err)
	assert.JSONEq(t, `""`, string(out))

	// An empty string decodes to the zero Date, not an error.
	var d Date
	require.NoError(t, json.Unmarshal([]byte(`""`), &d))
	assert.True(t, d.IsZero())

	assert.Error(t, json.Unmarshal([]byte(`"31.12.2024"`), &d))
	assert.Error(t, json.Unmarshal([]byte(`42`), &d))
}

// NewDate keeps the day and drops the clock: two times of one day are
// one Date, and Time is midnight of that day.
func TestNewDate_dropsClock(t *testing.T) {
	morning := NewDate(time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))
	night := NewDate(time.Date(2026, 1, 1, 23, 0, 0, 0, time.UTC))
	assert.Equal(t, morning, night)
	assert.True(t, morning == night)
	assert.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), morning.Time())

	var decoded Date
	require.NoError(t, json.Unmarshal([]byte(`"2026-01-01"`), &decoded))
	assert.True(t, decoded == morning, "a decoded Date equals NewDate of the same day")

	// Time drops the clock even for a Date converted directly.
	assert.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Date(time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)).Time())

	assert.True(t, NewDate(time.Time{}).IsZero())
	assert.True(t, Date{}.Time().IsZero())
}

// The day is the one t's own location shows, and it stays that day
// whatever the location: the wire value does not move with the clock.
func TestNewDate_dayOfOwnLocation(t *testing.T) {
	kyivWinter := time.FixedZone("UTC+2", 2*60*60)
	instant := time.Date(2026, 1, 1, 23, 30, 0, 0, time.UTC)

	inUTC := NewDate(instant)
	inKyiv := NewDate(instant.In(kyivWinter))
	assert.Equal(t, "2026-01-01", inUTC.String())
	assert.Equal(t, "2026-01-02", inKyiv.String())
	assert.Equal(t, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), inKyiv.Time())

	out, err := json.Marshal(inKyiv)
	require.NoError(t, err)
	assert.JSONEq(t, `"2026-01-02"`, string(out))
}

func TestNextPageID_edgeCases(t *testing.T) {
	_, ok := NextPageID(nil)
	assert.False(t, ok)

	_, ok = NextPageID(&TransactionsResponse{Transactions: &AccountReport{}})
	assert.False(t, ok, "no next link means the last page")

	_, ok = NextPageID(&TransactionsResponse{Transactions: &AccountReport{
		Links: AccountReportLinks{Next: &Href{Href: "https://ob/x?bookingStatus=booked"}},
	}})
	assert.False(t, ok, "a next link without pageId carries no cursor")

	id, ok := NextPageID(&TransactionsResponse{Transactions: &AccountReport{
		Links: AccountReportLinks{Next: &Href{Href: "https://ob/x?pageId=abc%20def"}},
	}})
	assert.True(t, ok)
	assert.Equal(t, "abc def", id)
}

func TestNew_defaultsToProduction(t *testing.T) {
	// The base URL is private to monobank.Client, so assert it the
	// only way a caller can: by where the request would go. A bogus
	// transport records the URL and fails the call.
	var seen string
	cli := New(monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
		seen = r.URL.String()

		return nil, errors.New("blocked")
	})))
	t.Cleanup(func() { _ = cli.Close() })

	_, _ = cli.ConsentStatus(context.Background(), "c1")
	assert.Equal(t, BaseURLProduction+"/ext/v2/consents/account-access/c1/status", seen)
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewMTLSHTTPClient(t *testing.T) {
	certPEM, keyPEM := selfSignedPEM(t)

	t.Run("builds a client presenting the certificate", func(t *testing.T) {
		cli, err := NewMTLSHTTPClient(MTLSConfig{CertPEM: certPEM, KeyPEM: keyPEM})
		require.NoError(t, err)
		assert.Equal(t, DefaultTimeout, cli.Timeout)

		tr, ok := cli.Transport.(*http.Transport)
		require.True(t, ok)
		require.Len(t, tr.TLSClientConfig.Certificates, 1)
		assert.Equal(t, uint16(0x0303), tr.TLSClientConfig.MinVersion) // TLS 1.2
		assert.Nil(t, tr.TLSClientConfig.RootCAs, "no CA bundle means the system trust store")
	})

	t.Run("honors a custom CA bundle and timeout", func(t *testing.T) {
		cli, err := NewMTLSHTTPClient(MTLSConfig{
			CertPEM:    certPEM,
			KeyPEM:     keyPEM,
			RootCAsPEM: certPEM,
			Timeout:    5 * time.Second,
		})
		require.NoError(t, err)
		assert.Equal(t, 5*time.Second, cli.Timeout)
		tr, ok := cli.Transport.(*http.Transport)
		require.True(t, ok)
		assert.NotNil(t, tr.TLSClientConfig.RootCAs)
	})

	t.Run("rejects a missing certificate", func(t *testing.T) {
		_, err := NewMTLSHTTPClient(MTLSConfig{KeyPEM: keyPEM})
		assert.ErrorIs(t, err, ErrNoClientCert)
		_, err = NewMTLSHTTPClient(MTLSConfig{CertPEM: certPEM})
		assert.ErrorIs(t, err, ErrNoClientCert)
	})

	t.Run("rejects an unparsable CA bundle", func(t *testing.T) {
		_, err := NewMTLSHTTPClient(MTLSConfig{
			CertPEM: certPEM, KeyPEM: keyPEM, RootCAsPEM: []byte("not a PEM"),
		})
		assert.ErrorIs(t, err, ErrInvalidCA)
	})

	t.Run("rejects a mismatched key", func(t *testing.T) {
		_, otherKey := selfSignedPEM(t)
		_, err := NewMTLSHTTPClient(MTLSConfig{CertPEM: certPEM, KeyPEM: otherKey})
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNoClientCert)
	})
}

func TestNewMTLSHTTPClientFromFiles(t *testing.T) {
	certPEM, keyPEM := selfSignedPEM(t)
	dir := t.TempDir()
	certFile := filepath.Join(dir, "qwac.pem")
	keyFile := filepath.Join(dir, "qwac.key")
	require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))

	cli, err := NewMTLSHTTPClientFromFiles(certFile, keyFile, "")
	require.NoError(t, err)
	assert.NotNil(t, cli.Transport)

	cli, err = NewMTLSHTTPClientFromFiles(certFile, keyFile, certFile)
	require.NoError(t, err)
	assert.NotNil(t, cli.Transport)

	_, err = NewMTLSHTTPClientFromFiles(filepath.Join(dir, "missing.pem"), keyFile, "")
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = NewMTLSHTTPClientFromFiles(certFile, filepath.Join(dir, "missing.key"), "")
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = NewMTLSHTTPClientFromFiles(certFile, keyFile, filepath.Join(dir, "missing.ca"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// selfSignedPEM mints a throwaway ECDSA certificate and key. The test
// QWAC the bank issues is ECDSA-signed too, so this exercises the
// same code path without shipping a fixture.
func selfSignedPEM(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "openbanking-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		IsCA:         true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}
