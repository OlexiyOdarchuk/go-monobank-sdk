package openbanking

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// statement answers with the page of each cursor ("" is the first) and
// records the requests.
type statement struct {
	pages map[string]string
	seen  []string // cursors
	ids   []string // X-Request-ID
}

func (s *statement) client(t *testing.T) *Client {
	t.Helper()
	cli, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		cursor := r.URL.Query().Get("pageId")
		s.seen = append(s.seen, cursor)
		s.ids = append(s.ids, r.Header.Get(HeaderRequestID))
		assert.Equal(t, "c1", r.Header.Get(HeaderConsentID))
		assert.Equal(t, "both", r.URL.Query().Get("bookingStatus"))
		assert.Equal(t, "2024-01-02", r.URL.Query().Get("dateFrom"))
		page, ok := s.pages[cursor]
		if !ok {
			w.WriteHeader(http.StatusBadRequest)

			return
		}
		jsonHandler(http.StatusOK, page)(w, r)
	})

	return cli
}

// page has the booked and the pending rows and, unless next is empty, a link.
func page(next string, booked, pending []string) string {
	rows := func(ids []string) string {
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			out = append(out, statementRow(id, `"2024-01-02"`))
		}

		return "[" + strings.Join(out, ",") + "]"
	}
	links := ""
	if next != "" {
		links = fmt.Sprintf(`,"_links":{"next":{"href":"https://ob/x?pageId=%s"}}`, next)
	}

	return `{"account":{},"transactions":{"booked":` + rows(booked) + `,"pending":` + rows(pending) + links + `}}`
}

func statementOptions() TransactionsOptions {
	return TransactionsOptions{
		AccountOptions: AccountOptions{ConsentID: "c1"}, BookingStatus: BookingBoth,
		DateFrom: NewDate(time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)),
	}
}

// drain reads the iterator to its end, also after an error.
func drain(ctx context.Context, c *Client, opts TransactionsOptions) (ids []string, errs []error) {
	for tx, err := range c.TransactionsAll(ctx, "a1", opts) {
		if err != nil {
			errs = append(errs, err)

			continue
		}
		ids = append(ids, tx.TransactionID)
	}

	return ids, errs
}

func TestTransactionsAll_pages(t *testing.T) {
	s := &statement{pages: map[string]string{
		"":  page("A", []string{"b1", "b2"}, []string{"p1"}),
		"A": page("B", nil, nil), // an empty page is not the last one
		"B": `{"account":{},"transactions":{"_links":{"next":{"href":"/x?pageId=C"}}}}`,
		"C": page("", []string{"b3"}, nil),
	}}
	cli := s.client(t)
	all := cli.TransactionsAll(t.Context(), "a1", statementOptions())
	// The second loop starts from the first page again.
	for range 2 {
		s.seen = nil
		var ids []string
		for tx, err := range all {
			require.NoError(t, err)
			ids = append(ids, tx.TransactionID)
		}
		assert.Equal(t, []string{"b1", "b2", "p1", "b3"}, ids)
		assert.Equal(t, []string{"", "A", "B", "C"}, s.seen)
	}
}

func TestTransactionsAll_noTransactions(t *testing.T) {
	s := &statement{pages: map[string]string{"": `{"account":{}}`}}
	ids, errs := drain(t.Context(), s.client(t), statementOptions())
	assert.Empty(t, ids)
	assert.Empty(t, errs)
	assert.Len(t, s.seen, 1)
}

func TestTransactionsAll_startsFromPageID(t *testing.T) {
	s := &statement{pages: map[string]string{"A": page("", []string{"b1"}, nil)}}
	opts := statementOptions()
	opts.PageID = "A"
	ids, errs := drain(t.Context(), s.client(t), opts)
	assert.Equal(t, []string{"b1"}, ids)
	assert.Empty(t, errs)
}

func TestTransactionsAll_breakStopsRequests(t *testing.T) {
	s := &statement{pages: map[string]string{
		"": page("A", []string{"b1", "b2"}, []string{"p1"}), "A": page("", []string{"b3"}, nil),
	}}
	cli := s.client(t)
	for _, last := range []string{"b1", "b2", "p1"} {
		s.seen = nil
		for tx, err := range cli.TransactionsAll(t.Context(), "a1", statementOptions()) {
			require.NoError(t, err)
			if tx.TransactionID == last {
				break
			}
		}
		assert.Equal(t, []string{""}, s.seen, last)
	}
}

func TestTransactionsAll_repeatedCursor(t *testing.T) {
	for name, tc := range map[string]struct {
		start string
		pages map[string]string
		ids   []string
	}{
		"the same page": {pages: map[string]string{
			"": page("A", []string{"1"}, nil), "A": page("A", []string{"2"}, nil),
		}, ids: []string{"1", "2"}},
		"a page before it": {pages: map[string]string{
			"": page("A", []string{"1"}, nil), "A": page("B", []string{"2"}, nil), "B": page("A", []string{"3"}, nil),
		}, ids: []string{"1", "2", "3"}},
		"the page it began with": {start: "S", pages: map[string]string{
			"S": page("A", []string{"1"}, nil), "A": page("S", []string{"2"}, nil),
		}, ids: []string{"1", "2"}},
		"empty pages": {pages: map[string]string{"": page("A", nil, nil), "A": page("A", nil, nil)}},
	} {
		t.Run(name, func(t *testing.T) {
			s := &statement{pages: tc.pages}
			opts := statementOptions()
			opts.PageID = tc.start
			ids, errs := drain(t.Context(), s.client(t), opts)
			assert.Equal(t, tc.ids, ids, "the rows of every page are given")
			require.Len(t, errs, 1)
			require.ErrorIs(t, errs[0], ErrRepeatedPage)
			assert.Len(t, s.seen, len(tc.pages), "no page is read twice")
		})
	}
}

func TestTransactionsAll_unreadableLink(t *testing.T) {
	s := &statement{pages: map[string]string{
		"": strings.Replace(page("A", []string{"b1"}, []string{"p1"}), "pageId", "other", 1),
	}}
	ids, errs := drain(t.Context(), s.client(t), statementOptions())
	assert.Equal(t, []string{"b1", "p1"}, ids)
	require.Len(t, errs, 1)
	assert.ErrorIs(t, errs[0], ErrUnreadablePageLink)
}

func TestTransactionsAll_errors(t *testing.T) {
	t.Run("of a later page", func(t *testing.T) {
		s := &statement{pages: map[string]string{"": page("gone", []string{"b1"}, nil)}}
		ids, errs := drain(t.Context(), s.client(t), statementOptions())
		assert.Equal(t, []string{"b1"}, ids)
		require.Len(t, errs, 1)
		assertStatusError(t, errs[0], http.StatusBadRequest)
	})
	t.Run("of the arguments", func(t *testing.T) {
		s := &statement{}
		_, errs := drain(t.Context(), s.client(t), TransactionsOptions{AccountOptions: AccountOptions{ConsentID: "c1"}})
		require.Len(t, errs, 1)
		assert.ErrorIs(t, errs[0], ErrMissingBookingStatus)
		assert.Empty(t, s.seen)
	})
	t.Run("context ended between pages", func(t *testing.T) {
		s := &statement{pages: map[string]string{"": page("A", []string{"b1", "b2"}, nil), "A": page("", []string{"b3"}, nil)}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var ids []string
		var errs []error
		for tx, err := range s.client(t).TransactionsAll(ctx, "a1", statementOptions()) {
			if err != nil {
				errs = append(errs, err)

				continue
			}
			ids = append(ids, tx.TransactionID)
			cancel()
		}
		assert.Equal(t, []string{"b1", "b2"}, ids, "the page that came is given whole")
		// The context's own error: no request was tried.
		assert.Equal(t, []error{context.Canceled}, errs)
		assert.Equal(t, []string{""}, s.seen)
	})
}

// An X-Request-ID is unique to one call, so a pinned one goes with the first
// page only.
func TestTransactionsAll_requestIDs(t *testing.T) {
	const pinned = "99391c7e-ad88-49ec-a2ad-99ddcb1f7721"
	s := &statement{pages: map[string]string{"": page("A", nil, nil), "A": page("B", nil, nil), "B": page("", nil, nil)}}
	_, errs := drain(ContextWithRequestID(t.Context(), pinned), s.client(t), statementOptions())
	require.Empty(t, errs)
	require.Len(t, s.ids, 3)
	assert.Equal(t, pinned, s.ids[0])
	assert.NotEqual(t, pinned, s.ids[1])
	assert.NotEqual(t, pinned, s.ids[2])
	assert.NotEqual(t, s.ids[1], s.ids[2])

	// Nor does it go with the first page of a second loop.
	s.ids = nil
	all := s.client(t).TransactionsAll(ContextWithRequestID(t.Context(), pinned), "a1", statementOptions())
	for range 2 {
		for _, err := range all {
			require.NoError(t, err)
		}
	}
	require.Len(t, s.ids, 6)
	assert.Equal(t, pinned, s.ids[0])
	assert.NotContains(t, s.ids[1:], pinned)
}

// The spec lists Location for the 201 of a consent and of the authorisation
// of a payment, and ASPSP-SCA-Approach for a payment and both authorisations.
func TestCreates_responseHeaders(t *testing.T) {
	const location = "https://ob-ext.mono.st4g3.com/ext/v2/consents/account-access/2409105jHHToBoHe3Lqw"
	serve := func(status int, body string) *Client {
		cli, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", location)
			w.Header().Set("Aspsp-Sca-Approach", "DECOUPLED")
			jsonHandler(status, body)(w, r)
		})

		return cli
	}
	// The headers are read also when the body is not usable.
	for _, body := range []string{everyRequiredField, `{}`} {
		cli := serve(http.StatusCreated, body)
		consent, _ := cli.CreateConsent(t.Context(), validConsent(), testConsentOptions())
		require.NotNil(t, consent)
		assert.Equal(t, location, consent.Location)

		started, _ := cli.StartConsentAuthorisation(t.Context(), "c1")
		require.NotNil(t, started)
		assert.Equal(t, SCADecoupled, started.SCAApproach)

		payment, _ := cli.CreatePayment(t.Context(), CreditTransfers, validPayment(), testConsentOptions())
		require.NotNil(t, payment)
		assert.Equal(t, SCADecoupled, payment.SCAApproach)

		started, _ = cli.StartPaymentAuthorisation(t.Context(), CreditTransfers, "p1", AuthorisationOptions{})
		require.NotNil(t, started)
		assert.Equal(t, SCADecoupled, started.SCAApproach)
		assert.Equal(t, location, started.Location)
	}

	cli, _ := newTestClient(t, jsonHandler(http.StatusCreated, everyRequiredField))
	started, err := cli.StartConsentAuthorisation(t.Context(), "c1")
	require.NoError(t, err)
	assert.Empty(t, started.SCAApproach)
	assert.Empty(t, started.Location)

	// They are not part of the body, and a link is not printed.
	started.SCAApproach, started.Location = SCARedirect, location
	out, err := json.Marshal(started)
	require.NoError(t, err)
	assert.NotContains(t, string(out), "REDIRECT")
	for _, v := range []any{*started, CreateConsentResponse{Location: location}} {
		printed := fmt.Sprintf("%+v", v)
		assert.NotContains(t, printed, "st4g3")
		assert.Contains(t, printed, "locationSet:true")
	}
	assert.Contains(t, fmt.Sprintf("%v", *started), "REDIRECT")
	assert.Contains(t, fmt.Sprintf("%v", CreatePaymentResponse{SCAApproach: SCADecoupled}), "DECOUPLED")
}

// A request hook may replace the context, and one that makes a request of its
// own with it does not write to the result of the outer call.
func TestCreates_responseHeadersWithHooks(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://other")
	}))
	defer other.Close()
	inner := monobank.New(monobank.WithBaseURL(other.URL))
	nested := func(ctx context.Context) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/x", nil)
		if assert.NoError(t, err) {
			assert.NoError(t, inner.Do(req, nil))
		}
	}
	for name, opts := range map[string][]monobank.Option{
		"nested call": {
			monobank.WithRequestHook(func(r *http.Request) { nested(r.Context()) }),
			monobank.WithResponseHook(func(r *http.Response, _ error) { nested(r.Request.Context()) }),
		},
		"replaced context": {
			monobank.WithRequestHook(func(r *http.Request) { *r = *r.WithContext(context.Background()) }),
		},
	} {
		cli, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ASPSP-SCA-Approach", "DECOUPLED")
			jsonHandler(http.StatusCreated, everyRequiredField)(w, r)
		}, opts...)
		out, err := cli.StartConsentAuthorisation(t.Context(), "c1")
		require.NoError(t, err, name)
		assert.Equal(t, SCADecoupled, out.SCAApproach, name)
		assert.Empty(t, out.Location, name)
	}
}

// The check of the base URL is for the application alone, not for a request
// that a hook makes with its context.
func TestRequestTestCertificate_nestedCallToProduction(t *testing.T) {
	inner := monobank.New(monobank.WithBaseURL(BaseURLProduction), monobank.WithHTTPDoer(doerFunc(
		func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
		})))
	calls := 0
	cli, _ := newTestClient(t, csrAnswers, monobank.WithRequestHook(func(r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "/x", nil)
		if assert.NoError(t, err) {
			assert.NoError(t, inner.Do(req, nil))
			calls++
		}
	}))
	_, err := cli.RequestTestCertificate(t.Context(), validCertificateRequest())
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
}

// Calls that run at the same time on one client each get their own headers.
func TestCreates_responseHeadersOfConcurrentCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.Split(r.URL.Path, "/")[5]
		w.Header().Set("Location", "https://ob/"+id)
		w.Header().Set("ASPSP-SCA-Approach", id)
		jsonHandler(http.StatusCreated, `{"scaStatus":"started","authorisationId":"`+id+`"}`)(w, r)
	}))
	defer srv.Close()
	cli := New(monobank.WithBaseURL(srv.URL))
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			id := fmt.Sprint("c", i)
			out, err := cli.StartConsentAuthorisation(context.Background(), id)
			if assert.NoError(t, err) {
				assert.Equal(t, id, out.AuthorisationID)
				assert.Equal(t, SCAApproach(id), out.SCAApproach)
				assert.Equal(t, "https://ob/"+id, out.Location)
			}
		})
	}
	wg.Wait()
}

func TestNewSandbox(t *testing.T) {
	var hosts []string
	doer := doerFunc(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Scheme+"://"+r.URL.Host)

		return nil, http.ErrHandlerTimeout
	})
	_, err := NewSandbox(monobank.WithHTTPDoer(doer)).RequestTestCertificate(t.Context(), validCertificateRequest())
	require.ErrorIs(t, err, http.ErrHandlerTimeout)
	_, err = NewSandbox(monobank.WithHTTPDoer(doer), monobank.WithBaseURL("https://proxy.example")).
		RequestTestCertificate(t.Context(), validCertificateRequest())
	require.ErrorIs(t, err, http.ErrHandlerTimeout)
	assert.Equal(t, []string{"https://ob-ext.mono.st4g3.com", "https://proxy.example"}, hosts)
}

// The spec has a server of its own for test certificates, so an application
// does not go to the production one, however its address is written.
func TestRequestTestCertificate_refusedOnProduction(t *testing.T) {
	doer := doerFunc(func(*http.Request) (*http.Response, error) {
		t.Error("the application was sent")

		return nil, http.ErrHandlerTimeout
	})
	for _, base := range []string{
		"", BaseURLProduction, "https://openbanking.mono.bank/", "https://OpenBanking.mono.bank:443", "https://openbanking.mono.bank./x",
	} {
		opts := []monobank.Option{monobank.WithHTTPDoer(doer)}
		if base != "" {
			opts = append(opts, monobank.WithBaseURL(base))
		}
		_, err := New(opts...).RequestTestCertificate(t.Context(), validCertificateRequest())
		require.ErrorIs(t, err, ErrInvalidRequest, base)
		assert.ErrorContains(t, err, "NewSandbox", base)
	}
}

// The spec does not require the status in the 201.
func TestRequestTestCertificate_answers(t *testing.T) {
	for body, want := range map[string]CertificateStatus{
		"": "", " \n": "", "{}": "", "null": "", `{"status":null}`: "", `{"status":"pending"}`: CertPending,
	} {
		cli, _ := newTestClient(t, jsonHandler(http.StatusCreated, body))
		out, err := cli.RequestTestCertificate(t.Context(), validCertificateRequest())
		require.NoError(t, err, body)
		assert.Equal(t, want, out.Status, body)
	}
	for _, body := range []string{"<html>", `{"status":5}`, `{"status"`} {
		cli, _ := newTestClient(t, jsonHandler(http.StatusCreated, body))
		out, err := cli.RequestTestCertificate(t.Context(), validCertificateRequest())
		requireAccepted(t, err, "RequestTestCertificate", body)
		assert.NotNil(t, out)
	}
}

// csrBlock is a PEM block of the given type with a new throwaway request, and
// keyBlock one with a throwaway key.
func csrBlock(blockType string) string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "test"},
	}, key)
	if err != nil {
		panic(err)
	}

	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}))
}

func keyBlock(blockType string) string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		panic(err)
	}

	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}))
}

func base64Of(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// testCSR is a request in the form of the spec: "CSR у PEM форматі,
// закодований у base64".
var testCSR = sync.OnceValue(func() string { return base64Of(csrBlock("CERTIFICATE REQUEST")) })

// csrCalls are the two calls that take a CSR.
var csrCalls = map[string]func(context.Context, *Client, string) error{
	"RequestTestCertificate": func(ctx context.Context, c *Client, csr string) error {
		in := validCertificateRequest()
		in.CSRPEM = csr
		_, err := c.RequestTestCertificate(ctx, in)
		if in.CSRPEM != csr {
			panic("the caller's request was changed")
		}

		return err
	},
	"TestCertificateStatus": func(ctx context.Context, c *Client, csr string) error {
		_, err := c.TestCertificateStatus(ctx, csr)

		return err
	},
}

// csrAnswers answers both calls.
func csrAnswers(w http.ResponseWriter, r *http.Request) {
	status := http.StatusCreated
	if strings.HasSuffix(r.URL.Path, "/status") {
		status = http.StatusOK
	}
	jsonHandler(status, `{"status":"pending"}`)(w, r)
}

func TestCSR_isSentInTheFormOfTheSpec(t *testing.T) {
	block, other := csrBlock("CERTIFICATE REQUEST"), csrBlock("NEW CERTIFICATE REQUEST")
	require.True(t, strings.HasPrefix(base64Of(block), "LS0tLS1CRUdJTi"), "the start of the spec's example")
	wrapped := base64Of(block)[:64] + "\n" + base64Of(block)[64:] + "\n"
	const dump = "Certificate Request:\n    Data:\n        Subject: CN=test\n"
	for _, tc := range []struct{ name, given, want string }{
		{"right", base64Of(block), base64Of(block)},
		{"right, on lines", wrapped, wrapped},
		{"PEM", block, base64Of(block)},
		{"PEM of the other type", other, base64Of(other)},
		{"PEM without the last line end", strings.TrimSpace(block), base64Of(strings.TrimSpace(block))},
		{"text before PEM", dump + block, base64Of(block)},
		{"text before PEM in base64", base64Of(dump + block), base64Of(block)},
		{"text after PEM", block + dump, base64Of(block)},
		{"byte order mark", "\ufeff" + block, base64Of(block)},
		{"space around PEM", "\n " + block + "\n\n", base64Of(block)},
	} {
		for name, call := range csrCalls {
			cli, last := newTestClient(t, csrAnswers)
			require.NoError(t, call(t.Context(), cli, tc.given), "%s %s", name, tc.name)
			var body struct {
				CSRPEM string `json:"csrPem"`
			}
			require.NoError(t, json.Unmarshal(last().Body, &body))
			assert.Equal(t, tc.want, body.CSRPEM, "%s %s", name, tc.name)
		}
	}
}

func TestCSR_onlyARequestIsAccepted(t *testing.T) {
	csr, key := csrBlock("CERTIFICATE REQUEST"), keyBlock("PRIVATE KEY")
	const marker = "MARKER"
	inBlock := func(blockType string, headers map[string]string, bytes []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Headers: headers, Bytes: bytes}))
	}
	der, _ := pem.Decode([]byte(csr))
	for name, given := range map[string]string{
		"key":                      key,
		"EC key":                   keyBlock("EC PRIVATE KEY"),
		"key called a request":     keyBlock("CERTIFICATE REQUEST"),
		"key, then request":        key + csr,
		"request, then key":        csr + key,
		"broken key, then request": strings.Replace(key, "-----END", "", 1) + csr,
		"request, then broken key": csr + key[:len(key)/2],
		"key inside the text":      "text " + key + csr,
		"two requests":             csr + csr,
		"certificate":              inBlock("CERTIFICATE", nil, der.Bytes),
		"unknown type":             inBlock(marker, nil, der.Bytes),
		"headers":                  inBlock("CERTIFICATE REQUEST", map[string]string{"X": marker}, der.Bytes),
		"not a request":            inBlock("CERTIFICATE REQUEST", nil, []byte(marker)),
		"cut":                      csr[:len(csr)-10],
		"text":                     marker,
		"text that is base64":      "MARKERxx",
		"base64 of base64":         base64Of(base64Of(csr)),
	} {
		for _, text := range []string{given, base64Of(given)} {
			for call, do := range csrCalls {
				cli, last := newTestClient(t, csrAnswers)
				err := do(t.Context(), cli, text)
				require.ErrorIs(t, err, ErrInvalidRequest, "%s %s", call, name)
				assert.Empty(t, last().Method, "nothing may be sent")
				assert.Equal(t, ErrInvalidRequest.Error()+": csrPem must be one PEM block with a certificate request, "+
					"or the base64 of it", err.Error(), "a fixed text")
			}
		}
	}
}

// The status call is a POST that only reads; the application is a write.
func TestTestCertificateStatus_isRetried(t *testing.T) {
	for name, tc := range map[string]struct {
		want int32
		call func(*Client) error
	}{
		"status": {3, func(c *Client) error { _, err := c.TestCertificateStatus(t.Context(), testCSR()); return err }},
		"application": {1, func(c *Client) error {
			_, err := c.RequestTestCertificate(t.Context(), validCertificateRequest())

			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			var n atomic.Int32
			cli, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				n.Add(1)
				w.WriteHeader(http.StatusBadGateway)
			}, monobank.WithRetry(3, time.Millisecond, time.Millisecond))
			assertStatusError(t, tc.call(cli), http.StatusBadGateway)
			assert.Equal(t, tc.want, n.Load())
		})
	}
}

func TestConsentStatus_finalAndValid(t *testing.T) {
	for status, want := range map[ConsentStatus]struct{ final, valid bool }{
		ConsentReceived:        {},
		ConsentValid:           {valid: true},
		ConsentRejected:        {final: true},
		ConsentExpired:         {final: true},
		ConsentRevokedByPSU:    {final: true},
		ConsentTerminatedByTPP: {final: true},
		ConsentReplacedByTPP:   {final: true},
		"":                     {},
		"Valid":                {},
		"suspended":            {},
	} {
		assert.Equal(t, want.final, status.IsFinal(), status)
		assert.Equal(t, want.valid, status.IsValid(), status)
	}
}

func TestAmount_Money(t *testing.T) {
	for _, tc := range []struct {
		currency, value string
		minor           int64
		code            currency.Code
		ok              bool
	}{
		{"UAH", "100.02", 10002, currency.UAH, true}, // the spec's example
		{"UAH", "100", 10000, currency.UAH, true},
		{"UAH", "100.5", 10050, currency.UAH, true},
		{"UAH", "-1.50", -150, currency.UAH, true},
		{"UAH", "0", 0, currency.UAH, true},
		{"UAH", "100.020", 10002, currency.UAH, true}, // the third decimal is nothing
		{"UAH", "100.000", 10000, currency.UAH, true},
		{"UAH", "99999999999999.99", 9999999999999999, currency.UAH, true},
		{"JPY", "100", 100, currency.JPY, true},
		{"JPY", "100.00", 100, currency.JPY, true},

		{currency: "UAH", value: "100.021"}, // has no exact form in kopecks
		{currency: "JPY", value: "100.5"},
		{currency: "XXQ", value: "1"},
		{currency: "uah", value: "1"},
		{value: "1"},
		{currency: "UAH"},
		{currency: "UAH", value: "1e2"},
		{currency: "UAH", value: "+1"},
		{currency: "UAH", value: ".5"},
		{currency: "UAH", value: "1."},
		{currency: "UAH", value: "1,5"},
		{currency: "UAH", value: " 1"},
		{currency: "UAH", value: "1.0200"},
		{currency: "UAH", value: "100000000000000"},
	} {
		got, ok := Amount{Currency: tc.currency, Value: tc.value}.Money()
		assert.Equal(t, tc.ok, ok, "%s %q", tc.value, tc.currency)
		assert.Equal(t, money.Money{Minor: tc.minor, Code: tc.code}, got, "%s %q", tc.value, tc.currency)
	}
}

// Property: the money of a two-decimal amount is its digits.
func TestAmount_MoneyProperty(t *testing.T) {
	for minor := int64(-100_003); minor < 100_003; minor += 101 {
		sign, n := "", minor
		if n < 0 {
			sign, n = "-", -n
		}
		for _, zeros := range []string{"", "0"} {
			value := fmt.Sprintf("%s%d.%02d%s", sign, n/100, n%100, zeros)
			got, ok := Amount{Currency: "UAH", Value: value}.Money()
			require.True(t, ok, value)
			require.Equal(t, minor, got.Minor, value)
		}
	}
}

// Buckets: frequencyPerDay is a field of the consent, so the account calls
// of one consent share a bucket, and the caller's key wins.
func TestAccountCalls_limiterKey(t *testing.T) {
	calls := map[string]func(context.Context, *Client, string) error{
		"Accounts": func(ctx context.Context, c *Client, consent string) error {
			_, err := c.Accounts(ctx, AccountsOptions{AccountOptions: AccountOptions{ConsentID: consent}})

			return err
		},
		"Balances": func(ctx context.Context, c *Client, consent string) error {
			_, err := c.Balances(ctx, "a1", AccountOptions{ConsentID: consent})

			return err
		},
		"Transactions": func(ctx context.Context, c *Client, consent string) error {
			_, err := c.Transactions(ctx, "a1", TransactionsOptions{
				AccountOptions: AccountOptions{ConsentID: consent}, BookingStatus: BookingBooked,
			})

			return err
		},
		"ConsentStatus": func(ctx context.Context, c *Client, consent string) error {
			_, err := c.ConsentStatus(ctx, consent)

			return err
		},
	}
	// limited reports whether the second call has to wait for the first.
	limited := func(t *testing.T, first, second func(context.Context, *Client) error) bool {
		t.Helper()
		lim := monobank.NewKeyedLimiter(time.Hour, 1, 0)
		cli, _ := newTestClient(t, jsonHandler(http.StatusOK, everyRequiredField), monobank.WithRateLimiter(lim))
		require.NoError(t, first(t.Context(), cli))
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		err := second(ctx, cli)
		if err != nil {
			require.ErrorIs(t, err, context.DeadlineExceeded)
		}

		return err != nil
	}
	with := func(name, consent string) func(context.Context, *Client) error {
		return func(ctx context.Context, c *Client) error { return calls[name](ctx, c, consent) }
	}
	keyed := func(call func(context.Context, *Client) error) func(context.Context, *Client) error {
		return func(ctx context.Context, c *Client) error { return call(monobank.WithLimiterKey(ctx, "mine"), c) }
	}
	for _, name := range []string{"Accounts", "Balances", "Transactions"} {
		assert.True(t, limited(t, with(name, "c1"), with("Accounts", "c1")), "%s: one consent", name)
		assert.False(t, limited(t, with(name, "c1"), with(name, "c2")), "%s: two consents", name)
		assert.True(t, limited(t, keyed(with(name, "c1")), keyed(with(name, "c2"))), "%s: the caller's key", name)
		assert.False(t, limited(t, with(name, "c1"), with("ConsentStatus", "c1")), "%s: another call", name)
	}
}

// The spec requires no field of this answer.
func TestRequestTestCertificate_errCode(t *testing.T) {
	for _, body := range []string{`{"errCode":"Q7"}`, `{"errCode":"Q7","status":"pending"}`} {
		cli, _ := newTestClient(t, jsonHandler(http.StatusCreated, body))
		_, err := cli.RequestTestCertificate(t.Context(), validCertificateRequest())
		var accepted *AcceptedError
		require.ErrorAs(t, err, &accepted, body)
		require.ErrorContains(t, err, "Q7", body)
	}
}

// An entry that is no object costs neither the other entries nor the next pages.
func TestTransactionsAll_unreadableRows(t *testing.T) {
	odd := func(s string) string { return strings.Replace(s, `"booked":[`, `"booked":[7,`, 1) }
	s := &statement{pages: map[string]string{
		"":  odd(page("A", []string{"b1"}, []string{"p1"})),
		"A": odd(page("", []string{"b2"}, nil)),
	}}
	ids, errs := drain(t.Context(), s.client(t), statementOptions())
	assert.Equal(t, []string{"b1", "p1", "b2"}, ids)
	require.Len(t, errs, 2)
	for _, err := range errs {
		row, ok := errors.AsType[*monobank.RowError](err)
		require.True(t, ok)
		assert.Zero(t, row.Index)
		require.EqualError(t, err, ErrUnreadableRow.Error()+": transactions.booked[0] is not an object")
	}

	// With the next page out of reach more than rows is missing.
	s.pages["A"] = strings.Replace(odd(page("B", []string{"b2"}, nil)), "pageId", "other", 1)
	ids, errs = drain(t.Context(), s.client(t), statementOptions())
	assert.Equal(t, []string{"b1", "p1", "b2"}, ids)
	require.Len(t, errs, 2)
	require.ErrorIs(t, errs[1], ErrUnreadablePageLink)
	require.ErrorIs(t, errs[1], ErrUnreadableRow)
	_, only := errors.AsType[*monobank.RowError](errs[1])
	assert.False(t, only)
}

// Which balances an account has is not known then, so it is not only a row.
func TestAccounts_balancesNotAList(t *testing.T) {
	cli, _ := newTestClient(t, jsonHandler(http.StatusOK, `{"accounts":[{"resourceId":"a","balances":7},7]}`))
	accounts, err := cli.Accounts(t.Context(), AccountsOptions{AccountOptions: AccountOptions{ConsentID: "c1"}, WithBalance: true})
	assert.Len(t, accounts, 1)
	require.ErrorIs(t, err, ErrUnreadableRow)
	require.ErrorContains(t, err, "accounts[0].balances is not a list")
	require.ErrorContains(t, err, "accounts[1] is not an object")
	_, only := errors.AsType[*monobank.RowError](err)
	assert.False(t, only)
}
