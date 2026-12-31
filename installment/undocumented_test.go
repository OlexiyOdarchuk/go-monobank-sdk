package installment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
)

func signedWith(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))

	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestCallbackHandler_Undocumented(t *testing.T) {
	request := func(body, sign string) *http.Request { return cbRequest(context.Background(), body, sign) }
	handler := func(result error) func() http.Handler {
		return func() http.Handler {
			h, err := NewCallbackHandler(CallbackHandlerOptions{
				Client: cbClient(t),
				OnEvent: func(_ context.Context, info *OrderStateInfo) error {
					info.State = "changed by the application"

					return result
				},
			})
			require.NoError(t, err)

			return h
		}
	}
	signed := func(body string) *http.Request { return request(body, signedWith(cbSecret, body)) }
	forgeries := map[string]func(string) *http.Request{
		"missing":         func(body string) *http.Request { return request(body, "") },
		"not a signature": func(body string) *http.Request { return request(body, "%%%") },
		"of another body": func(body string) *http.Request { return request(body, signedWith(cbSecret, body+" ")) },
		"foreign":         func(body string) *http.Request { return request(body, signedWith("another store", body)) },
	}
	const (
		at       = "webhook:installment "
		newState = `{"order_id":"SECRET","state":"NEW_STATE","order_sub_state":"NEW_SUB"}`
	)
	undoctest.Receiver(t, handler(nil), signed, map[string]undoctest.Delivery{
		"new states": undoctest.Signed(newState, 200,
			at+`unknown-value "state" decoded-as-unknown 200`, at+`unknown-value "order_sub_state" decoded-as-unknown 200`,
		),
		"broken":   undoctest.Signed(`{"order_id":5,"state":"SUCCESS"}`, 400, at+`unparsed "order_id" answered-400 400`),
		"no order": undoctest.Signed(`{"state":"NEW_STATE"}`, 400),
		"new field": undoctest.Signed(`{"order_id":"SECRET","state":"SUCCESS","SECRET":true}`, 200,
			at+`new-field "?" decoded-as-unknown 200`),
		"known": undoctest.Signed(cbBody, 200),
	}, forgeries)
	undoctest.Receiver(t, handler(assert.AnError), signed, map[string]undoctest.Delivery{
		"it fails": undoctest.Signed(`{"order_id":"SECRET","state":"NEW_STATE"}`, 500, at+`unknown-value "state" decoded-as-unknown 500`),
	}, forgeries)
}

func TestCallbackHandler_ReportsVia(t *testing.T) {
	usual := cbClient(t).h
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	for name, tt := range map[string]struct {
		opts []Option
		want undoc.Options
	}{
		"default":           {nil, 0},
		"other options":     {[]Option{WithRetry(1, 0, 0), WithUserAgentPrefix("x/1")}, 0},
		"sandbox":           {[]Option{WithBaseURL(BaseURLSandbox)}, undoc.OptBaseURL},
		"the same base URL": {[]Option{WithBaseURL(BaseURLProduction)}, undoc.OptBaseURL},
		"insecure base URL": {[]Option{WithInsecureBaseURL(true)}, undoc.OptInsecureBaseURL},
		"transport":         {[]Option{WithHTTPClient(&http.Client{Timeout: usual.Timeout, Transport: new(http.Transport)})}, undoc.OptHTTPClient},
		"cookie jar":        {[]Option{WithHTTPClient(&http.Client{Timeout: usual.Timeout, Transport: usual.Transport, Jar: jar})}, undoc.OptHTTPClient},
		"the same client":   {[]Option{WithHTTPClient(&http.Client{Timeout: usual.Timeout, Transport: usual.Transport})}, 0},
		"HTTP client":       {[]Option{WithHTTPClient(&http.Client{Timeout: time.Second})}, undoc.OptHTTPClient},
	} {
		c, err := New("store", "secret", tt.opts...)
		require.NoError(t, err)
		h := &CallbackHandler{opts: CallbackHandlerOptions{Client: c}}
		d := h.delivered(cbRequest(context.Background(), "", ""), nil)
		assert.Equal(t, undoc.Via{Options: tt.want}, d.Via, name)
	}

	was := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = was })
	http.DefaultTransport = was.(*http.Transport).Clone()
	h := &CallbackHandler{opts: CallbackHandlerOptions{Client: cbClient(t)}}
	assert.Equal(t, undoc.OptHTTPClient, h.delivered(cbRequest(context.Background(), "", ""), nil).Via.Options)
}

func TestUndocumented_Models(t *testing.T) {
	undoctest.Models(t, reflect.TypeFor[Client]().PkgPath(), undocumented(),
		reflect.TypeFor[OrderStateInfo](), reflect.TypeFor[OrderShortInfo](), reflect.TypeFor[CreateOrderResponse](),
		reflect.TypeFor[ReturnResponse](), reflect.TypeFor[CheckInstallmentsResponse](), reflect.TypeFor[QRCartIdentifierResponse](),
		reflect.TypeFor[ValidateClientResponse](), reflect.TypeFor[ValidateClientSimpleResponse](),
		asReport(new(DailyReportResponse)).typ(), asLetter(new(OrderData)).typ(),
	)
}

// The types that also read a text are named by what the spec says.
func TestUndocumented_ExpectedTypes(t *testing.T) {
	report, letter := asReport(new(DailyReportResponse)).typ(), asLetter(new(OrderData)).typ()
	for _, tt := range []struct {
		model      reflect.Type
		body, want string
	}{
		{report, `{"orders":[{"commission_percent":"1.5","total_sum":"x"}]}`, "orders[].total_sum: expected a number, got a string"},
		{report, `{"orders":[{"commission_percent":true}]}`, "orders[].commission_percent: expected a number, got a boolean"},
		{letter, `{"header":{"request_id":5,"contract_number":true}}`, "header.contract_number: expected a string, got a boolean"},
		{letter, `{"expansion":{"invoice":{"invoice_amount":true}}}`, "expansion.invoice.invoice_amount: expected a number, got a boolean"},
		{letter, `{"expansion":{"bank":{"available_parts_count":"three"}}}`, "expansion.bank.available_parts_count: expected an integer, got a string"},
	} {
		m, ok := undocumented().Models.Mismatch([]byte(tt.body), tt.model)
		assert.True(t, ok, tt.want)
		assert.Equal(t, tt.want, m.Text())
	}
}

// The warn of an order without any field of the model names one that every
// order has.
func TestUndocumented_NoOrderFields(t *testing.T) {
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
	var log strings.Builder
	undoc.Configure(&undoc.Settings{Logger: slog.New(slog.NewTextHandler(&log, nil))})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"a":1}`) }))
	defer srv.Close()
	c, err := New("store", "secret", WithBaseURL(srv.URL))
	require.NoError(t, err)
	_, err = c.OrderInfo(t.Context(), "a")
	require.ErrorIs(t, err, ErrIncompleteResponse)
	assert.Contains(t, log.String(), ", and total_sum was missing")
}
