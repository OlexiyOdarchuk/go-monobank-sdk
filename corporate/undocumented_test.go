package corporate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

func TestBankRequestHandler_Undocumented(t *testing.T) {
	signer, stranger := newBankSigner(t, "1"), newBankSigner(t, "1")
	request := func(body, sign, keyID string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("X-Sign", sign)
		r.Header.Set("X-Key-Id", keyID)

		return r
	}
	handler := func(result error) func() http.Handler {
		return func() http.Handler {
			h, err := NewBankRequestHandler(BankRequestOptions{
				Keys:      &fakeKeys{keys: []*bank.ServerKey{signer.key}},
				OnRequest: func(_ context.Context, body []byte) error { clear(body); return result },
				Accounts:  []string{"SECRET"},
			})
			require.NoError(t, err)

			return h
		}
	}
	signed := func(body string) *http.Request { return request(body, signer.sign([]byte(body)), "1") }
	forgeries := map[string]func(string) *http.Request{
		"missing":         func(body string) *http.Request { return request(body, "", "1") },
		"without key id":  func(body string) *http.Request { return request(body, signer.sign([]byte(body)), "") },
		"not a signature": func(body string) *http.Request { return request(body, "%%%", "1") },
		"of another body": func(body string) *http.Request { return request(body, signer.sign([]byte(body+" ")), "1") },
		"foreign":         func(body string) *http.Request { return request(body, stranger.sign([]byte(body)), "1") },
		"foreign key id":  func(body string) *http.Request { return request(body, stranger.sign([]byte(body)), "2") },
	}
	const (
		at     = "webhook:statement "
		broken = `{"type":"StatementItem","data":{"account":"SECRET","statementItem":{"id":"SECRET","time":1789043696,"amount":"SECRET"}}}`
	)
	undoctest.Receiver(t, handler(nil), signed, map[string]undoctest.Delivery{
		"broken field":  undoctest.Signed(broken, 200, at+`unparsed "data.statementItem.amount" passed-raw-to-OnRequest 200`),
		"new type":      undoctest.Signed(`{"type":"NewKind","data":["SECRET"]}`, 200, at+`unknown-value "type" passed-raw-to-OnRequest 200`),
		"whole":         undoctest.Signed(`{"type":"StatementItem","data":{"account":"SECRET","statementItem":{"id":"SECRET","time":1789043696,"amount":1}}}`, 200),
		"no id":         undoctest.Signed(`{"type":"StatementItem","data":{"account":"SECRET","statementItem":{}}}`, 200),
		"other account": undoctest.Signed(strings.Replace(broken, `"account":"SECRET"`, `"account":"x"`, 1), 200),
		"other case":    undoctest.Signed(`{"Type":"NewKind","data":["SECRET"]}`, 200),
		"two types":     undoctest.Signed(`{"type":"StatementItem","type":"NewKind","data":["SECRET"]}`, 200),
		"both cases":    undoctest.Signed(strings.Replace(broken, `{`, `{"TYPE":"NewKind",`, 1), 200, at+`unparsed "data.statementItem.amount" passed-raw-to-OnRequest 200`),
		"no type":       undoctest.Signed(`{"requestId":"SECRET"}`, 200),
		"not JSON":      undoctest.Signed(`SECRET`, 200),
	}, forgeries)
	undoctest.Receiver(t, handler(assert.AnError), signed, map[string]undoctest.Delivery{
		"it fails": undoctest.Signed(broken, 500, at+`unparsed "data.statementItem.amount" passed-raw-to-OnRequest 500`),
	}, forgeries)
}

// A monoKEP callback is not signed, so nothing of it is looked at.
type wrappedKeys struct{ *bank.Client }

func TestBankRequestHandler_ReportsVia(t *testing.T) {
	own := bank.New()
	for name, tt := range map[string]struct {
		keys webhook.KeyProvider
		want undoc.Via
	}{
		"own client":  {own, undoc.Via{KeysFromBank: true}},
		"HTTP client": {bank.New(monobank.WithHTTPClient(&http.Client{})), undoc.Via{Options: undoc.OptHTTPClient, KeysFromBank: true}},
		"base URL":    {bank.New(monobank.WithBaseURL("https://example.com")), undoc.Via{Options: undoc.OptBaseURL, KeysFromBank: true}},
		"wrapped":     {wrappedKeys{own}, undoc.Via{}},
		"application": {&fakeKeys{}, undoc.Via{}},
	} {
		h := &BankRequestHandler{opts: BankRequestOptions{Keys: tt.keys}}
		d := h.delivered(httptest.NewRequest(http.MethodPost, "/", http.NoBody), nil)
		assert.Equal(t, tt.want, d.Via, name)
	}
}

// A monoKEP callback is not signed, so nothing of it is looked at.
func TestSignatureCallbackHandler_ReportsNothing(t *testing.T) {
	h, err := NewSignatureCallbackHandler(SignatureCallbackOptions{
		OnRequestID: func(context.Context, string) error { return nil },
	})
	require.NoError(t, err)
	for body, status := range map[string]int{
		`{"requestId":"SECRET","status":"newStatus"}`: 200,
		`{"requestId":5}`: 400,
	} {
		undoctest.NoTrace(t, h, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)), status)
	}
}

func TestEventModels_Described(t *testing.T) {
	assert.Empty(t, eventModels().Undescribed(reflect.TypeFor[webhook.Response]()))
}
