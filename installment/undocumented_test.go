package installment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/cookiejar"
	"reflect"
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
		"known":    undoctest.Signed(cbBody, 200),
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
