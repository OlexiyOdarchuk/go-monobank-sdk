package undoc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// answerAll puts a transport that answers with body into
// http.DefaultTransport, so that no request of a client with the SDK's own
// HTTP client leaves the test.
func answerAll(t *testing.T, body string) {
	t.Helper()
	def := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = def })
	http.DefaultTransport = doFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK, Request: r, Body: io.NopCloser(strings.NewReader(body)),
			Header: http.Header{"Content-Type": {"application/json"}, "X-Secret": {"SECRET"}},
		}, nil
	})
}

// quietDefault drops what a client without a logger logs.
func quietDefault(t *testing.T) {
	t.Helper()
	was := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(was) })
}

// partsOf is the one report that call makes.
func partsOf(t *testing.T, call func(t *testing.T)) (parts struct {
	Where    string
	Options  []string
	Expected struct{ Path string }
	Request  json.RawMessage
	Response json.RawMessage
},
) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		reports := capture(t)
		call(t)
		synctest.Wait()
		require.Len(t, *reports, 1)
		require.NoError(t, json.Unmarshal((*reports)[0].JSON(), &parts))
	})

	return parts
}

// The options of a report are those that differ from the client that New
// makes. The other transport here counts as the application's.
func TestClientParts_Options(t *testing.T) {
	quiet := monobank.WithLogger(slog.New(slog.DiscardHandler))
	quietDefault(t)
	answerAll(t, `"text"`)

	clients := map[string]func(t *testing.T, o ...monobank.Option) error{
		"bank": func(t *testing.T, o ...monobank.Option) error {
			_, err := bank.New(o...).Rates(t.Context())
			return err
		},
		"personal": func(t *testing.T, o ...monobank.Option) error {
			_, err := personal.New("SECRET", o...).ClientInfo(t.Context())
			return err
		},
		"corporate": func(t *testing.T, o ...monobank.Option) error {
			c, err := corporate.New(corpAuth{}, o...)
			require.NoError(t, err)
			_, err = c.RegistrationStatus(t.Context(), []byte("SECRET"))
			return err
		},
		"business": func(t *testing.T, o ...monobank.Option) error {
			_, err := business.New("SECRET", o...).Accounts(t.Context())
			return err
		},
		"acquiring": func(t *testing.T, o ...monobank.Option) error {
			_, err := acquiring.New("SECRET", o...).InvoiceStatus(t.Context(), callID)
			return err
		},
		"openbanking": func(t *testing.T, o ...monobank.Option) error {
			_, err := openbanking.New(o...).PaymentStatus(t.Context(), openbanking.CreditTransfers, callID)
			return err
		},
	}
	for name, call := range clients {
		t.Run(name, func(t *testing.T) {
			options := func(o ...monobank.Option) []string {
				return partsOf(t, func(t *testing.T) { require.Error(t, call(t, o...)) }).Options
			}
			assert.Equal(t, []string{"http-client"}, options())
			for want, o := range map[string]monobank.Option{
				"base-url":          monobank.WithBaseURL("https://example.test"),
				"retry":             monobank.WithRetry(2, time.Second, time.Minute),
				"rate-limiter":      monobank.WithRateLimiter(monobank.NewKeyedLimiter(time.Second, 1, 0)),
				"logger":            quiet,
				"request-hook":      monobank.WithRequestHook(func(*http.Request) {}),
				"response-hook":     monobank.WithResponseHook(func(*http.Response, error) {}),
				"max-response-size": monobank.WithMaxResponseSize(1 << 20),
				"user-agent":        monobank.WithUserAgent("SECRET"),
				"unsafe-retries":    monobank.WithUnsafeRetries(true),
			} {
				assert.ElementsMatch(t, []string{"http-client", want}, options(o), want)
			}
			assert.Equal(t, []string{
				"base-url", "http-client", "logger", "max-response-size", "rate-limiter", "request-hook",
				"response-hook", "retry", "user-agent",
			}, options(
				monobank.WithBaseURL("https://example.test"), monobank.WithRetry(2, time.Second, time.Minute), quiet,
				monobank.WithRateLimiter(monobank.NewKeyedLimiter(time.Second, 1, 0)),
				monobank.WithRequestHook(func(*http.Request) {}), monobank.WithResponseHook(func(*http.Response, error) {}),
				monobank.WithMaxResponseSize(1<<20), monobank.WithUserAgent("SECRET"),
			))
		})
	}
}

// The clients with options of their own say them the same way.
func TestClientParts_OwnOptions(t *testing.T) {
	quietDefault(t)
	answerAll(t, `"text"`)
	inst := func(o ...installment.Option) []string {
		return partsOf(t, func(t *testing.T) {
			c, err := installment.New("SECRET", "SECRET", o...)
			require.NoError(t, err)
			_, err = c.OrderState(t.Context(), callID)
			require.Error(t, err)
		}).Options
	}
	jars := func(o ...jar.Option) []string {
		return partsOf(t, func(t *testing.T) {
			c, err := jar.New(o...)
			require.NoError(t, err)
			_, err = c.ByLongID(t.Context(), callID)
			require.Error(t, err)
		}).Options
	}
	const other = "https://example.test"
	for _, tt := range []struct{ got, want []string }{
		{inst(), []string{"http-client"}},
		{inst(installment.WithBaseURL(other)), []string{"base-url", "http-client"}},
		{inst(installment.WithBaseURL(installment.BaseURLProduction)), []string{"base-url", "http-client"}},
		{inst(installment.WithInsecureBaseURL(true)), []string{"http-client", "insecure-base-url"}},
		{inst(installment.WithRetry(2, time.Second, time.Minute)), []string{"http-client", "retry"}},
		{inst(installment.WithUserAgentPrefix("SECRET")), []string{"http-client", "user-agent"}},
		{jars(), []string{"http-client"}},
		{jars(jar.WithAPIBaseURL(other)), []string{"base-url", "http-client"}},
		{jars(jar.WithAPIBaseURL("https://api.monobank.ua")), []string{"base-url", "http-client"}},
		{jars(jar.WithSendBaseURL("https://send.monobank.ua")), []string{"base-url", "http-client"}},
		{jars(jar.WithInsecureBaseURL(true)), []string{"http-client", "insecure-base-url"}},
		{jars(jar.WithRetry(2, time.Second, time.Minute)), []string{"http-client", "retry"}},
		{jars(jar.WithUserAgentPrefix("SECRET")), []string{"http-client", "user-agent"}},
	} {
		assert.Equal(t, tt.want, tt.got)
	}
}

// All that a report says of a request and its answer.
func TestClientParts_RequestAndResponse(t *testing.T) {
	quietDefault(t)
	quiet := monobank.WithLogger(slog.New(slog.DiscardHandler))
	for name, tt := range map[string]struct {
		body                     string
		call                     func(t *testing.T) error
		where, request, response string
		path                     string // of what differs
	}{
		// An id with a slash is one segment of the path.
		"GET with a query": {
			body: `[{"date":"SECRET","balance":true,"SECRET":1}]`,
			call: func(t *testing.T) error {
				_, err := business.New("SECRET", quiet).AccountBalances(t.Context(), "SECRET/1", "2026-01-01", "2026-01-02")
				return err
			},
			where:    "GET /ext/v1/accounts/{iban}/balances",
			path:     "[].balance",
			request:  `{"client":"business","query":["dateFrom","dateTo"],"body":null,"attempt":1}`,
			response: `[{"date":"string","balance":"boolean","?":"integer"}]`,
		},
		"POST": {
			body: `{"paymentId":"SECRET","status":5}`,
			call: func(t *testing.T) error {
				_, err := personal.New("SECRET", quiet).PaymentStatus(t.Context(), callID)
				return err
			},
			where:    "POST /personal/payment/status",
			path:     "status",
			request:  `{"client":"personal","query":[],"body":{"paymentId":"string"},"attempt":1}`,
			response: `{"paymentId":"string","status":"integer"}`,
		},
		"POST of acquiring": {
			body: `{"invoiceId":5,"pageUrl":"SECRET"}`,
			call: func(t *testing.T) error {
				_, err := acquiring.New("SECRET", quiet).CreateInvoice(t.Context(), &acquiring.CreateInvoiceRequest{Amount: 1})
				return err
			},
			where:    "POST /api/merchant/invoice/create",
			path:     "invoiceId",
			request:  `{"client":"acquiring","query":[],"body":{"amount":"integer"},"attempt":1}`,
			response: `{"invoiceId":"integer","pageUrl":"string"}`,
		},
		"POST of installment": {
			body: `{"order_id":"SECRET","state":5,"message":"SECRET"}`,
			call: func(t *testing.T) error {
				c, err := installment.New("SECRET", "SECRET")
				require.NoError(t, err)
				_, err = c.OrderState(t.Context(), callID)
				return err
			},
			where:    "POST /api/order/state",
			path:     "state",
			request:  `{"client":"installment","query":[],"body":{"order_id":"string"},"attempt":1}`,
			response: `{"order_id":"string","state":"integer","message":"string"}`,
		},
		// The percent comes as a text too, so the sum is what differs.
		"a daily report": {
			body: `{"orders":[{"order_id":"SECRET","commission_percent":"1.5","total_sum":true}]}`,
			call: func(t *testing.T) error {
				c, err := installment.New("SECRET", "SECRET")
				require.NoError(t, err)
				_, err = c.DailyReport(t.Context(), "2026-01-02")
				return err
			},
			where:    "POST /api/store/report",
			path:     "orders[].total_sum",
			request:  `{"client":"installment","query":[],"body":{"date":"string"},"attempt":1}`,
			response: `{"orders":[{"order_id":"string","commission_percent":"string","total_sum":"boolean"}]}`,
		},
		"GET of jar": {
			body: `{"jarId":"SECRET","title":5,"amount":"x","SECRET":1}`,
			call: func(t *testing.T) error {
				c, err := jar.New()
				require.NoError(t, err)
				_, err = c.ByLongID(t.Context(), "SECRET/1")
				return err
			},
			where:    "GET /bank/jar/{longJarId}",
			path:     "amount",
			request:  `{"client":"jar","query":[],"body":null,"attempt":1}`,
			response: `{"jarId":"string","amount":"string","title":"integer","?":"integer"}`,
		},
		"POST of jar": {
			body: `{"extJarId":5,"currency":"zz","jarAmount":1}`,
			call: func(t *testing.T) error {
				c, err := jar.New()
				require.NoError(t, err)
				_, err = c.ByShortID(t.Context(), "2vVf3uGx9K")
				return err
			},
			where:    "POST /api/handler",
			path:     "extJarId",
			request:  `{"client":"jar","query":[],"body":{"c":"string","clientId":"string","Pc":"string"},"attempt":1}`,
			response: `{"extJarId":"integer","jarAmount":"integer","currency":"string"}`,
		},
		"POST of corporate": {
			body: `{"status":5}`,
			call: func(t *testing.T) error {
				c, err := corporate.New(corpAuth{}, quiet)
				require.NoError(t, err)
				_, err = c.RegistrationStatus(t.Context(), []byte("SECRET"))
				return err
			},
			where:    "POST /personal/auth/registration/status",
			path:     "status",
			request:  `{"client":"corporate","query":[],"body":{"pubkey":"string"},"attempt":1}`,
			response: `{"status":"integer"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			answerAll(t, tt.body)
			got := partsOf(t, func(t *testing.T) { require.Error(t, tt.call(t)) })
			assert.Equal(t, tt.where, got.Where)
			assert.Equal(t, tt.path, got.Expected.Path)
			assert.Equal(t, tt.request, string(got.Request))
			assert.Equal(t, `{"status":200,"contentType":"application/json","headers":["Content-Type"],"otherHeaders":1,`+
				`"rateLimitHeaders":false,"retryAfter":false,"body":`+tt.response+`,"bodyCut":false}`, string(got.Response))
		})
	}
}

// panicsOnWarn is a handler that takes the client's debug records only.
type panicsOnWarn struct {
	records
	asked *int
}

func (p *panicsOnWarn) Handle(_ context.Context, r slog.Record) error {
	if r.Level < slog.LevelWarn {
		return nil
	}
	*p.asked++
	panic("handler")
}

// A logger that panics on the warn does not change what the call returns.
func TestClientCall_LoggerThatPanics(t *testing.T) {
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
	answerAll(t, strings.ReplaceAll(clientInfoJSON, "ENUM(black)", "newCard"))
	asked := 0
	c := personal.New("SECRET", monobank.WithLogger(slog.New(&panicsOnWarn{asked: &asked})))
	for range 2 { // the second call has no warn
		info, err := c.ClientInfo(t.Context())
		require.NoError(t, err)
		assert.EqualValues(t, "newCard", info.Accounts[0].Type)
	}
	assert.Positive(t, asked)
}

// A value that the log and the link may show is quoted as it is.
func TestReason_QuotesTheValue(t *testing.T) {
	r := registry()
	reasonOf := func(value string) string {
		hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), value)
		return r.Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown,
			undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200}, &hit, nil).Reason()
	}
	var allowed []string
	for c := range 256 {
		for _, value := range []string{string([]byte{byte(c)}), "a" + string([]byte{byte(c)}), string(rune(c))} {
			if undoc.EnumValueShown(value) {
				allowed = append(allowed, value)
			}
		}
	}
	// 26 letters twice, 10 digits and the underscore, alone twice and after a letter.
	require.Len(t, allowed, 3*63)
	for value := range strings.SplitSeq("newCard SCREAMING_SNAKE_CASE a1234 "+strings.Repeat("Z", 32), " ") {
		allowed = append(allowed, value)
	}
	for _, value := range allowed {
		assert.Contains(t, reasonOf(value), `, and accounts[].type was "`+value+`", which`)
	}
}

// ownClients makes the clients with an HTTP layer of their own over answer, each
// with a call that only reads.
func ownClients(t *testing.T, answer doFunc) map[string]func(context.Context) error {
	t.Helper()
	h := &http.Client{Transport: answer}
	inst, err := installment.New("SECRET", "SECRET", installment.WithHTTPClient(h), installment.WithRetry(2, 1, 1))
	require.NoError(t, err)
	jars, err := jar.New(jar.WithHTTPClient(h), jar.WithRetry(2, 1, 1))
	require.NoError(t, err)

	return map[string]func(context.Context) error{
		"installment": func(ctx context.Context) error { return errOf(inst.OrderState(ctx, callID)) },
		"jar":         func(ctx context.Context) error { return errOf(jars.ByLongID(ctx, callID)) },
	}
}

// A call that is repeated gives one report, of its last attempt.
func TestClientParts_OwnClientsLastAttempt(t *testing.T) {
	quietDefault(t)
	n := 0
	for name, call := range ownClients(t, func(r *http.Request) (*http.Response, error) {
		n++
		status, body := http.StatusServiceUnavailable, `{"a":1}`
		if n == 2 {
			status, body = http.StatusOK, `"text"`
		}

		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}) {
		n = 0
		got := partsOf(t, func(t *testing.T) { require.Error(t, call(t.Context())) })
		assert.Contains(t, string(got.Request), `"attempt":2`, name)
		assert.Contains(t, string(got.Response), `"status":200`, name)
	}
}

// Of an answer with another status that breaks off nothing is said.
func TestClientParts_OwnClientsCutError(t *testing.T) {
	quietDefault(t)
	for _, status := range []int{http.StatusTeapot, http.StatusAccepted} {
		for name, call := range ownClients(t, func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: brokenBody{strings.NewReader(`{"a":1}`)}, Request: r}, nil
		}) {
			t.Run(fmt.Sprint(name, " ", status), func(t *testing.T) {
				reports := capture(t)
				require.Error(t, call(t.Context()))
				assert.Empty(t, *reports)
			})
		}
	}
}

// A call that the transport makes with the context of the request has an answer
// of its own.
func TestClientParts_OwnClientsFromTheTransport(t *testing.T) {
	quietDefault(t)
	other := monobank.New(monobank.WithHTTPClient(&http.Client{
		Transport: transportFunc(func(*http.Request) (int, string) { return http.StatusOK, `[]` }),
	}))
	for name, call := range ownClients(t, func(r *http.Request) (*http.Response, error) {
		body := readFunc{strings.NewReader(`"text"`), func() {
			req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "/bank/currency", http.NoBody)
			assert.NoError(t, err)
			var out any
			assert.NoError(t, other.Do(req, &out, http.StatusOK))
		}}

		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: body, Request: r}, nil
	}) {
		got := partsOf(t, func(t *testing.T) { require.Error(t, call(t.Context())) })
		assert.Contains(t, string(got.Request), `"client":"`+name+`"`)
	}
}
