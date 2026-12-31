package corporate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress/inprogresstest"
)

func TestBankRequestHandler_Waits(t *testing.T) {
	signer, stranger := newBankSigner(t, "1"), newBankSigner(t, "1")
	const body = `{"type":"StatementItem","data":{"account":"a","statementItem":{"id":"tx","time":1789043696,"amount":1}}}`
	request := func(sign string) func(*testing.T) *http.Request {
		return func(*testing.T) *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			r.Header.Set("X-Key-Id", "1")
			r.Header.Set("X-Sign", sign)

			return r
		}
	}
	inprogresstest.Receiver{
		Package: "corporate",
		New: func(t *testing.T, hooks inprogresstest.Hooks) inprogresstest.Handler {
			h, err := NewBankRequestHandler(BankRequestOptions{
				Keys:         &fakeKeys{keys: []*bank.ServerKey{signer.key}},
				OnRequest:    func(ctx context.Context, _ []byte) error { return hooks.OnEvent(ctx) },
				OnError:      hooks.OnError,
				DedupContext: hooks.Store,
			})
			require.NoError(t, err)

			return h
		},
		Signed: request(signer.sign([]byte(body))),
		Forged: map[string]func(*testing.T) *http.Request{
			"missing": request(""),
			"wrong":   request(signer.sign([]byte("another body"))),
			"foreign": request(stranger.sign([]byte(body))),
		},
	}.Check(t)
}
