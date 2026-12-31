package otelmonobank_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/otelmonobank"
	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// Identifiers that must not reach a span. Every one contains "MARK", except
// regID and contactID, which have to be UUIDs: they are checked on their own,
// and so are the timestamps.
const (
	accID     = "acc-MARK-1"
	iban      = "UA00MARK000000000000000000000"
	payID     = "pay-MARK-2"
	regID     = "f00dcafe-4b1d-4bad-8bad-0123456789ab"
	contactID = "d00dfeed-4b1d-4bad-8bad-0123456789ab"
	consentID = "consent-MARK-5"
	authID    = "auth-MARK-6"
	queryMark = "query-MARK-7"
	dateMark  = "2031-07-19" // a date, which AccountBalances requires
)

var (
	from = time.Unix(1700000000, 0)
	to   = time.Unix(1700086400, 0)
)

// spanText is everything a span exports as text: name, attribute
// values, status description and the recorded error.
func spanText(s *recordedSpan) string {
	parts := []string{s.name, s.status.desc}
	for _, kv := range s.attrs {
		parts = append(parts, kv.Value.String())
	}
	if s.err != nil {
		parts = append(parts, s.err.Error())
	}

	return strings.Join(parts, "\n")
}

func attr(s *recordedSpan, key string) string {
	for _, kv := range s.attrs {
		if string(kv.Key) == key {
			return kv.Value.String()
		}
	}

	return ""
}

// placeholder is a segment of a route template that stands for a value.
var placeholder = regexp.MustCompile(`\{[a-z]+\}`)

func assertNoIdentifiers(t *testing.T, s *recordedSpan) {
	t.Helper()
	text := spanText(s)
	for _, m := range []string{"MARK", dateMark, regID, contactID, "1700000000", "1700086400"} {
		assert.NotContains(t, text, m)
	}
}

// Each SDK endpoint with an identifier in the path gets a span whose
// path is the route template.
func TestWithTracer_spansUseRouteTemplates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	ctx := context.Background()
	opts := func(tr *recordingTracer) []monobank.Option {
		return []monobank.Option{
			monobank.WithBaseURL(srv.URL),
			monobank.WithHTTPClient(srv.Client()),
			otelmonobank.WithTracer(tr),
		}
	}
	type call func(tr *recordingTracer) error
	persCall := func(fn func(*personal.Client) error) call {
		return func(tr *recordingTracer) error { return fn(personal.New("tok", opts(tr)...)) }
	}
	bizCall := func(fn func(*business.Client) error) call {
		return func(tr *recordingTracer) error { return fn(business.New("tok", opts(tr)...)) }
	}
	obCall := func(fn func(*openbanking.Client) error) call {
		return func(tr *recordingTracer) error { return fn(openbanking.New(opts(tr)...)) }
	}
	const prod = openbanking.CreditTransfers
	ao := openbanking.AccountOptions{ConsentID: consentID}

	cases := []struct {
		name string
		want string // alternatives separated by "|"
		call call
	}{
		{"personal statement", "/personal/statement/{account}/{from}/{to}", persCall(func(c *personal.Client) error {
			return errOf(c.Transactions(ctx, accID, from, to))
		})},
		// Root module versions before 2.3.0 send a to segment here too.
		{"personal statement open-ended",
			"/personal/statement/{account}/{from}|/personal/statement/{account}/{from}/{to}", persCall(func(c *personal.Client) error {
				return errOf(c.Transactions(ctx, accID, from, time.Time{}))
			})},
		{"business statement", "/ext/v1/statement/{account}/{from}/{to}", bizCall(func(c *business.Client) error {
			return errOf(c.Statement(ctx, iban, from, to, "", 0))
		})},
		{"business account", "/ext/v1/accounts/{iban}", bizCall(func(c *business.Client) error {
			return errOf(c.Account(ctx, iban))
		})},
		{"business balances", "/ext/v1/accounts/{iban}/balances", bizCall(func(c *business.Client) error {
			return errOf(c.AccountBalances(ctx, iban, dateMark, dateMark))
		})},
		{"business payment state", "/ext/v1/payment/{id}/state", bizCall(func(c *business.Client) error {
			return errOf(c.PaymentState(ctx, payID))
		})},
		{"business registry status", "/ext/v1/payments/salary/registries/{id}/status", bizCall(func(c *business.Client) error {
			return errOf(c.SalaryRegistryStatus(ctx, regID))
		})},
		{"business registry batch", "/ext/v2/payments/salary/registries", bizCall(func(c *business.Client) error {
			return errOf(c.SubmitSalaryRegistryBatch(ctx, regID, &business.SubmitSalaryRegistryBatchRequest{
				RegistryReference: "r", SenderIBAN: iban, SalaryRegistryType: "SALARY", From: "2026-01-01", To: "2026-01-31",
				Recipients: business.SalaryRecipients{{INN: "1234567890", IBAN: iban, Amount: 1}},
			}))
		})},
		{"business contact", "/ext/v1/salary-contacts/{id}", bizCall(func(c *business.Client) error {
			return errOf(c.ContactByID(ctx, contactID))
		})},
		{"business delete contact", "/ext/v1/salary-contacts/{id}", bizCall(func(c *business.Client) error {
			return c.DeleteContact(ctx, contactID)
		})},
		{"business contact search", "/ext/v1/salary-contacts/search", bizCall(func(c *business.Client) error {
			return errOf(c.SearchContacts(ctx, "query", 1, 0))
		})},
		{"business contact batch", "/ext/v1/salary-contacts/batch", bizCall(func(c *business.Client) error {
			return c.DeleteContactsBatch(ctx, []string{contactID})
		})},
		{"openbanking balances", "/ext/v2/accounts/{account}/balances", obCall(func(c *openbanking.Client) error {
			return errOf(c.Balances(ctx, accID, ao))
		})},
		{"openbanking transactions", "/ext/v2/accounts/{account}/transactions", obCall(func(c *openbanking.Client) error {
			return errOf(c.Transactions(ctx, accID, openbanking.TransactionsOptions{AccountOptions: ao, BookingStatus: "booked"}))
		})},
		{"openbanking consent", "/ext/v2/consents/account-access/{consent}", obCall(func(c *openbanking.Client) error {
			return errOf(c.Consent(ctx, consentID))
		})},
		{"openbanking consent status", "/ext/v2/consents/account-access/{consent}/status", obCall(func(c *openbanking.Client) error {
			return errOf(c.ConsentStatus(ctx, consentID))
		})},
		{"openbanking consent authorisation",
			"/ext/v2/consents/account-access/{consent}/authorisations",
			obCall(func(c *openbanking.Client) error {
				return errOf(c.StartConsentAuthorisation(ctx, consentID))
			})},
		{"openbanking revoke consent", "/ext/v2/consents/account-access/{consent}", obCall(func(c *openbanking.Client) error {
			return c.RevokeConsent(ctx, consentID)
		})},
		{"openbanking payment", "/ext/v2/payments/{product}/{payment}", obCall(func(c *openbanking.Client) error {
			return errOf(c.Payment(ctx, prod, payID))
		})},
		{"openbanking payment status", "/ext/v2/payments/{product}/{payment}/status", obCall(func(c *openbanking.Client) error {
			return errOf(c.PaymentStatus(ctx, prod, payID))
		})},
		{"openbanking cancel payment", "/ext/v2/payments/{product}/{payment}", obCall(func(c *openbanking.Client) error {
			return c.CancelPayment(ctx, prod, payID)
		})},
		{"openbanking payment authorisations", "/ext/v2/payments/{product}/{payment}/authorisations", obCall(func(c *openbanking.Client) error {
			return errOf(c.PaymentAuthorisations(ctx, prod, payID))
		})},
		{"openbanking authorisation status",
			"/ext/v2/payments/{product}/{payment}/authorisations/{authorisation}",
			obCall(func(c *openbanking.Client) error {
				return errOf(c.PaymentAuthorisationStatus(ctx, prod, payID, authID))
			})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &recordingTracer{}
			require.Error(t, tc.call(tr)) // the fake server answers 404
			spans := tr.recorded()
			require.Len(t, spans, 1)
			wants := strings.Split(tc.want, "|")
			target := attr(spans[0], "url.template")
			assert.Contains(t, wants, target)
			assert.Equal(t, srv.URL+placeholder.ReplaceAllString(target, "REDACTED"), attr(spans[0], "url.full"))
			assert.True(t, strings.HasSuffix(spans[0].name, " "+target), spans[0].name)
			assertNoIdentifiers(t, spans[0])
		})
	}
}

// A path the SDK does not know keeps only segments that look like
// fixed words; the query is dropped.
func TestWithTracer_unknownPathKeepsOnlyWords(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	tr := &recordingTracer{}
	c := monobank.New(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()), otelmonobank.WithTracer(tr))
	req, _ := http.NewRequest(http.MethodGet, "/api/v3/new-thing/"+accID+"/items/1700000000?q="+queryMark, http.NoBody)
	require.NoError(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.Equal(t, "/api/v3/new-thing/{id}/items/{id}", attr(spans[0], "url.template"))
	assertNoIdentifiers(t, spans[0])
}

// The recorded error and the status description show URLs as scheme,
// host and route template.
func TestWithTracer_errorTextOmitsPathAndQuery(t *testing.T) {
	cases := []struct {
		name string
		opts []monobank.Option
	}{
		{"transport error", []monobank.Option{
			monobank.WithBaseURL("http://127.0.0.1:1"), // closed port
			monobank.WithHTTPClient(&http.Client{Timeout: 100 * time.Millisecond}),
		}},
		{"custom doer", []monobank.Option{
			monobank.WithBaseURL("http://127.0.0.1:1"),
			monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("proxy refused %s (path %s, query %s)", r.URL, r.URL.Path, r.URL.RawQuery)
			})),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &recordingTracer{}
			c := monobank.New(slices.Concat(tc.opts, []monobank.Option{
				monobank.WithRetry(1, time.Millisecond, time.Millisecond),
				otelmonobank.WithTracer(tr),
			})...)
			req, _ := http.NewRequest(http.MethodGet, "/personal/statement/"+accID+"/1700000000?x="+queryMark, http.NoBody)
			err := c.Do(req, nil)
			require.Error(t, err)

			spans := tr.recorded()
			require.Len(t, spans, 1)
			require.Error(t, spans[0].err)
			assert.Contains(t, spans[0].err.Error(), "127.0.0.1")
			assert.Equal(t, "/personal/statement/{account}/{from}", attr(spans[0], "url.template"))
			assertNoIdentifiers(t, spans[0])
		})
	}
}

// errOf drops a call's result, for test cases that only need the span.
func errOf[T any](_ T, err error) error { return err }

// A route with values only in the query keeps its endpoint name, and a
// value named on its own in an error is removed too.
func TestWithTracer_errorTextKeepsEndpointName(t *testing.T) {
	cases := []struct {
		name, path, want, wantInErr string
		doer                        func(r *http.Request) error
	}{
		{"query-only route", "/api/merchant/invoice/status?invoiceId=" + payID, "/api/merchant/invoice/status",
			"http://127.0.0.1:1/api/merchant/invoice/status",
			func(r *http.Request) error { return fmt.Errorf("refused %s", r.URL) }},
		{"path segment on its own", "/personal/statement/" + accID + "/1700000000", "/personal/statement/{account}/{from}",
			"{account}",
			func(r *http.Request) error {
				return fmt.Errorf("account %s rejected", strings.Split(r.URL.Path, "/")[3])
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &recordingTracer{}
			c := monobank.New(
				monobank.WithBaseURL("http://127.0.0.1:1"),
				monobank.WithRetry(1, time.Millisecond, time.Millisecond),
				monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) { return nil, tc.doer(r) })),
				otelmonobank.WithTracer(tr),
			)
			req, _ := http.NewRequest(http.MethodGet, tc.path, http.NoBody)
			require.Error(t, c.Do(req, nil))

			spans := tr.recorded()
			require.Len(t, spans, 1)
			require.Error(t, spans[0].err)
			assert.Equal(t, tc.want, attr(spans[0], "url.template"))
			assertNoIdentifiers(t, spans[0])
			assert.Contains(t, spans[0].err.Error(), tc.wantInErr)
		})
	}
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

// The base URL of a reverse proxy has a path of its own.
func TestWithTracer_routeBehindABasePath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	tr := &recordingTracer{}
	c := personal.New("tok", monobank.WithBaseURL(srv.URL+"/mono"), monobank.WithHTTPClient(srv.Client()), otelmonobank.WithTracer(tr))
	_, err := c.Transactions(context.Background(), "lowercaseid", from, to)
	require.Error(t, err)
	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.Equal(t, "/mono/personal/statement/{account}/{from}/{to}", attr(spans[0], "url.template"))
}
