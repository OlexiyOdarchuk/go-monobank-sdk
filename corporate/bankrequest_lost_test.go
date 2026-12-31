package corporate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// corpServer serves a BankRequestHandler on a real connection.
type corpServer struct {
	t   *testing.T
	b   bankSigner
	h   *BankRequestHandler
	srv *httptest.Server

	mu     sync.Mutex
	bodies []string
	errs   []error
	fail   error
}

func newCorpServer(t *testing.T, opts BankRequestOptions) *corpServer {
	t.Helper()
	s := &corpServer{t: t, b: newBankSigner(t, testBankKeyID)}
	opts.Keys = &fakeKeys{keys: []*bank.ServerKey{s.b.key}}
	opts.OnRequest = func(_ context.Context, body []byte) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.bodies = append(s.bodies, string(body))

		return s.fail
	}
	opts.OnError = func(err error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.errs = append(s.errs, err)
	}
	h, err := NewBankRequestHandler(opts)
	require.NoError(t, err)
	s.h, s.srv = h, httptest.NewServer(h)
	t.Cleanup(s.srv.Close)

	return s
}

// send posts body with sign as it is, or without X-Sign when it is "".
func (s *corpServer) send(body, sign string) int {
	s.t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.srv.URL, strings.NewReader(body))
	require.NoError(s.t, err)
	req.Header.Set("X-Key-Id", testBankKeyID)
	if sign != "" {
		req.Header.Set("X-Sign", sign)
	}
	res, err := s.srv.Client().Do(req)
	require.NoError(s.t, err)
	require.NoError(s.t, res.Body.Close())

	return res.StatusCode
}

func (s *corpServer) post(body string) int {
	s.t.Helper()

	return s.send(body, s.b.sign([]byte(body)))
}

// forgeries are the values of X-Sign that do not verify over body.
func (s *corpServer) forgeries(body string) map[string]string {
	return map[string]string{
		"missing":                 "",
		"wrong":                   s.b.sign([]byte(body))[:44] + s.b.sign([]byte(body + "x"))[44:],
		"of another key":          newBankSigner(s.t, testBankKeyID).sign([]byte(body)),
		"valid over another body": s.b.sign([]byte(body + " ")),
	}
}

// OnRequest gets the raw body, so an event whose account cannot be read is
// given to it and not taken for another account's.
func TestBankRequestHandler_eventWithoutAccountIsNotLost(t *testing.T) {
	s := newCorpServer(t, BankRequestOptions{
		Accounts:       []string{"mine"},
		OnOtherAccount: func(context.Context, []byte) { t.Error("OnOtherAccount called") },
	})
	for i, body := range []string{
		`{"type":"StatementItem","data":{"statementItem":{"id":"op-1"}}}`,
		`{"type":"StatementItem","data":{"account":"","statementItem":{"id":"op-2"}}}`,
		`{"type":"StatementItem","data":{"account":null,"statementItem":{"id":"op-3"}}}`,
		`{"type":"StatementItem"}`,
	} {
		assert.Equal(t, http.StatusOK, s.post(body))
		assert.Len(t, s.bodies, i+1, body)
	}
}

// OnError texts carry no value from the request.
func TestBankRequestHandler_keyIDIsNotQuoted(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	run := newHandlerRun(t, b.key)
	assert.Equal(t, http.StatusUnauthorized, run.post(eventOp1, "SENTVALUE", b.sign([]byte(eventOp1))))
	require.ErrorIs(t, run.lastError(), ErrBankKeyIDMismatch)
	assert.NotContains(t, run.lastError().Error(), "SENTVALUE")
}

// Every path starts after the signature: a request that does not verify is
// refused whatever its body, and nothing but OnError hears of it.
func TestBankRequestHandler_nothingBeforeTheSignature(t *testing.T) {
	for name, body := range map[string]string{
		"event":           `{"type":"StatementItem","data":{"account":"mine","statementItem":{"id":"op-1"}}}`,
		"another account": eventOp1,
		"no account":      `{"type":"StatementItem","data":{"statementItem":{"id":"op-1"}}}`,
		"unknown type":    `{"type":"New","data":{"x":1}}`,
		"not JSON":        `{not json`,
	} {
		for _, forgery := range []string{"missing", "wrong", "of another key", "valid over another body"} {
			t.Run(name+"/"+forgery, func(t *testing.T) {
				s := newCorpServer(t, BankRequestOptions{
					Accounts:       []string{"mine"},
					OnOtherAccount: func(context.Context, []byte) { t.Error("OnOtherAccount called") },
				})
				locked := 0
				s.h.inflight.OnLock = func(string) { locked++ }
				sign := s.forgeries(body)[forgery]
				assert.Equal(t, http.StatusUnauthorized, s.send(body, sign))
				assert.Empty(t, s.bodies)
				assert.Zero(t, locked, "the request took a place in the queue")
				assert.Len(t, s.errs, 1)
			})
		}
	}
}
