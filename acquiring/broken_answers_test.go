package acquiring_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// breakingOff is a client of a server that promises 500 bytes more than body
// and closes the connection after body.
func breakingOff(t *testing.T, body string) *acquiring.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)+500))
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	return acquiring.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithRetry(1, 0, 0))
}

// bothProtocols returns clients of a server with handler over HTTP/1.1 and
// over HTTP/2.
func bothProtocols(t *testing.T, handler http.HandlerFunc) map[string]*acquiring.Client {
	t.Helper()
	out := map[string]*acquiring.Client{}
	for proto, major := range map[string]int{"HTTP/1.1": 1, "HTTP/2": 2} {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, major, r.ProtoMajor)
			handler(w, r)
		}))
		srv.EnableHTTP2 = major == 2
		srv.StartTLS()
		t.Cleanup(srv.Close)
		out[proto] = acquiring.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPDoer(srv.Client()))
	}

	return out
}

func paymentDirect(ctx context.Context, c *acquiring.Client) (*acquiring.PaymentDirectResponse, error) {
	return c.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{Amount: 1, CardData: docsCard(), InitiationKind: acquiring.InitMerchant})
}

func TestAnswers_connectionBreaksOff(t *testing.T) {
	for _, tc := range answerCases() {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, tc.call(t.Context(), breakingOff(t, tc.good)), "the JSON value came whole")
			require.NoError(t, tc.call(t.Context(), breakingOff(t, tc.good+" \n")))

			for name, body := range map[string]string{
				"nothing came": "", "half": tc.good[:len(tc.good)/2], "one byte short": tc.good[:len(tc.good)-1], "an open brace": "{",
			} {
				err := tc.call(t.Context(), breakingOff(t, body))
				require.ErrorIs(t, err, io.ErrUnexpectedEOF, name)
				assert.Equal(t, tc.write, strings.Contains(err.Error(), mayHaveBeenDone), "%s: %v", name, err)
				assert.Equal(t, tc.write, monobank.MayHaveBeenDone(err), "%v", err)
			}
		})
	}
}

// A read is asked for again only if its JSON did not come whole.
func TestReads_brokenAnswerIsRepeated(t *testing.T) {
	for _, tc := range answerCases() {
		if tc.write {
			continue
		}
		for name, c := range map[string]struct {
			first  string
			status int // of the second answer
			sent   int
		}{
			"whole": {tc.good, 500, 1}, "cut": {tc.good[:1], 200, 2}, "cut, then 404": {tc.good[:1], 404, 2},
		} {
			sent := 0
			cli := acquiring.New("tok", monobank.WithRetry(3, time.Nanosecond, time.Nanosecond), monobank.WithHTTPDoer(
				doerFunc(func(*http.Request) (*http.Response, error) {
					sent++
					if sent == 1 {
						body := io.MultiReader(strings.NewReader(c.first), iotest.ErrReader(io.ErrUnexpectedEOF))
						return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(body)}, nil
					}

					return &http.Response{StatusCode: c.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.good))}, nil
				})))
			err := tc.call(t.Context(), cli)
			assert.Equal(t, c.sent, sent, "%s, %s", tc.name, name)
			if c.status == http.StatusNotFound {
				require.ErrorIs(t, err, monobank.ErrNotFound)
				assert.NotErrorIs(t, err, io.ErrUnexpectedEOF)
			} else {
				require.NoError(t, err, "%s, %s", tc.name, name)
			}
		}
	}
}

func TestAnswers_tooLong(t *testing.T) {
	limited := func(body string) *acquiring.Client {
		return acquiring.New("tok", monobank.WithMaxResponseSize(int64(len(body))), monobank.WithHTTPDoer(
			doerFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body + strings.Repeat(" ", 100))),
				}, nil
			})))
	}
	for _, tc := range answerCases() {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, tc.call(t.Context(), limited(tc.good)), "all that was cut off is spaces")

			err := tc.call(t.Context(), limited(tc.good[:len(tc.good)-1]))
			require.ErrorIs(t, err, monobank.ErrResponseTooLarge)
			assert.Equal(t, tc.write, strings.Contains(err.Error(), mayHaveBeenDone), "%v", err)
			assert.Equal(t, tc.write, monobank.MayHaveBeenDone(err), "%v", err)
		})
	}
}

// Of an answer cut in the middle, the fields before the cut are read.
func TestWriteAnswers_cutOffKeepTheID(t *testing.T) {
	const start = `{"invoiceId":"p2_x","status":"proc`
	for name, c := range map[string]*acquiring.Client{"cut": breakingOff(t, start), "cut without an error": answering(start)} {
		out, err := paymentDirect(t.Context(), c)
		require.ErrorContains(t, err, "p2_x", name)
		assert.Contains(t, err.Error(), mayHaveBeenDone)
		require.NotNil(t, out, name)
		assert.Equal(t, "p2_x", out.InvoiceID)
		assert.Empty(t, out.Status)
	}
	out, err := paymentDirect(t.Context(), breakingOff(t, `{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980}`))
	require.NoError(t, err)
	assert.Equal(t, acquiring.StatusSuccess, out.Status)

	for _, body := range []string{`{"invoiceId":"p2_x"`, `{"invoiceId":"p2_x",`} {
		out, err = paymentDirect(t.Context(), breakingOff(t, body))
		require.ErrorContains(t, err, "p2_x", "the closing quote says that the id is whole")
		require.NotNil(t, out)
		assert.Equal(t, "p2_x", out.InvoiceID)
	}
	pos, err := breakingOff(t, `{"tranId":"555","status":"pro`).POSTransactionCancelWithResponse(t.Context(),
		&acquiring.POSTransactionCancelRequest{RRN: "601891", Amount: 5})
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.ErrorContains(t, err, "601891")
	assert.Equal(t, &acquiring.POSTransactionCancelResponse{TranID: "555"}, pos)

	// Half an id is not an id.
	for _, body := range []string{`{"invoiceId":"p2_`, `{"invoiceId":4815162342`} {
		_, err := paymentDirect(t.Context(), breakingOff(t, body))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "p2_", body)
		assert.NotContains(t, err.Error(), "4815162342", body)
	}

	// The answers without an id: that of the request.
	_, err = breakingOff(t, `{"sta`).CancelInvoicePartial(t.Context(), &acquiring.PartialCancelRequest{InvoiceID: "p2_y", Amount: 5})
	require.ErrorContains(t, err, "p2_y")
	_, err = breakingOff(t, "").FinalizeInvoice(t.Context(), &acquiring.FinalizeRequest{InvoiceID: "p2_y", Amount: 5})
	require.ErrorContains(t, err, "p2_y")
	_, err = breakingOff(t, "").POSTransactionCancelWithResponse(t.Context(), &acquiring.POSTransactionCancelRequest{RRN: "601891", Amount: 5})
	require.ErrorContains(t, err, "601891")
	require.ErrorContains(t, err, mayHaveBeenDone)
}

// A lost answer leaves open what became of a write; a read has nothing to say.
func TestWriteAnswers_noAnswer(t *testing.T) {
	lost := errors.New("connection reset")
	cli := acquiring.New("tok", monobank.WithRetry(1, 0, 0), monobank.WithHTTPDoer(doerFunc(
		func(*http.Request) (*http.Response, error) { return nil, lost })))
	_, err := paymentDirect(t.Context(), cli)
	require.ErrorIs(t, err, lost)
	assert.ErrorContains(t, err, "; the operation may have been done")

	_, err = cli.InvoiceStatus(t.Context(), "i")
	require.ErrorIs(t, err, lost)
	assert.NotContains(t, err.Error(), "may have been")
}

func TestReceipt_connectionBreaksOff(t *testing.T) {
	_, err := breakingOff(t, `{"file":"cG`).Receipt(t.Context(), "p2_x", "me@mail.com")
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.ErrorContains(t, err, "letter may have been sent")
	assert.NotContains(t, err.Error(), "me@mail.com")

	_, err = breakingOff(t, `{"file":"cG`).Receipt(t.Context(), "p2_x", "")
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.NotContains(t, err.Error(), "letter")
}

func TestPollInvoice_goesOnAfterABrokenAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := 0
		cli := acquiring.New("tok", monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
			n++
			var body io.Reader = strings.NewReader(invoiceAnswer)
			if n == 1 {
				body = io.MultiReader(strings.NewReader(invoiceAnswer[:20]), errReader{})
			}

			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(body)}, nil
		})))
		inv, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Timeout: time.Minute})
		require.NoError(t, err)
		assert.Equal(t, acquiring.InvoiceSuccess, inv.Status)
		assert.Equal(t, 2, n)
	})
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// The writes whose 200 has no body in the spec.
func TestWritesWithoutAnAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		id   string // of the request, as far as the error may show it
		call func(context.Context, *acquiring.Client) error
	}{
		"RemoveInvoice": {"p2_y", func(ctx context.Context, c *acquiring.Client) error { return c.RemoveInvoice(ctx, "p2_y") }},
		"SubscriptionEdit": {"s2_y", func(ctx context.Context, c *acquiring.Client) error {
			return c.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{SubscriptionID: "s2_y", Action: acquiring.SubscriptionCancel})
		}},
		"SubscriptionRemove": {"s2_y", func(ctx context.Context, c *acquiring.Client) error { return c.SubscriptionRemove(ctx, "s2_y") }},
		"POSTransactionCancel": {"601891", func(ctx context.Context, c *acquiring.Client) error {
			return c.POSTransactionCancel(ctx, &acquiring.POSTransactionCancelRequest{RRN: "601891", Amount: 1})
		}},
		"QRResetAmount":    {"OBJE", func(ctx context.Context, c *acquiring.Client) error { return c.QRResetAmount(ctx, "OBJE") }},
		"DeleteCard":       {"", func(ctx context.Context, c *acquiring.Client) error { return c.DeleteCard(ctx, "card-token-y") }},
		"MonoPayKeyDelete": {"key-y", func(ctx context.Context, c *acquiring.Client) error { return c.MonoPayKeyDelete(ctx, "key-y") }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, body := range []string{
				``, " \n", `{}`, `null`, `[]`, `"ok"`, `true`, `12`, ` {"status":"ok"} `, `{"errCode":null}`, `{"errCode":""}`, `{"errCode":" "}`,
				`{"errCode":{}}`,
			} {
				require.NoError(t, tc.call(t.Context(), answering(body)), body)
			}
			// A page of a proxy does not say that the bank did anything.
			for _, body := range []string{
				`<html>SECRET</html>`, `OK`, `{"status":`, `{"status":"ok"} SECRET`, `{}{}`, `{"errCode":"INTERNAL_ERROR"} SECRET`,
			} {
				sent := 0
				c := acquiring.New("tok", monobank.WithUnsafeRetries(true), monobank.WithRetry(3, time.Millisecond, time.Millisecond),
					monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
						sent++

						return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
					})))
				err := tc.call(t.Context(), c)
				require.Error(t, err, body)
				assert.Equal(t, 1, strings.Count(err.Error(), mayHaveBeenDone), "%s: %v", body, err)
				assert.Equal(t, 1, sent, body)
				assert.False(t, monobank.NotSent(err), body)
				assert.Contains(t, err.Error(), tc.id)
				assert.NotContains(t, err.Error(), "SECRET")
				assert.NotContains(t, err.Error(), "card-token-y")
				assert.Equal(t, strings.Contains(body, "INTERNAL_ERROR"), strings.Contains(err.Error(), "INTERNAL_ERROR"), "%s: %v", body, err)
			}
			for _, body := range []string{`{}`, `[]`, `"ok"`, `{"status":"ok"} `, `{"errCode":""}`} {
				require.NoError(t, tc.call(t.Context(), breakingOff(t, body)), "a whole value came: %s", body)
			}
			// What was cut off may have been an errCode.
			for _, body := range []string{
				``, ` \n`, `{`, `<html>`, `null`, `true`, `false`, `12`, `{"status":`, `{"status":"ok"`, `{"errCode":59`, `{"errCode":"INTERNAL_ER`, `{"errCode":"INTERNAL_ERROR"`,
			} {
				err := tc.call(t.Context(), breakingOff(t, body))
				require.ErrorIs(t, err, io.ErrUnexpectedEOF, body)
				require.ErrorContains(t, err, mayHaveBeenDone, body)
				assert.Contains(t, err.Error(), tc.id)
				assert.NotContains(t, err.Error(), "card-token-y")
				assert.Equal(t, strings.HasSuffix(body, `ERROR"`), strings.Contains(err.Error(), "INTERNAL_ERROR"), "%s: %v", body, err)
				assert.NotContains(t, err.Error(), "errCode 59")
			}
			for name, answer := range map[string]http.HandlerFunc{
				"no body":            func(http.ResponseWriter, *http.Request) {},
				"content length 0":   func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Length", "0") },
				"finished empty one": func(w http.ResponseWriter, _ *http.Request) { _ = http.NewResponseController(w).Flush() },
				"204":                func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) },
			} {
				for proto, c := range bothProtocols(t, answer) {
					require.NoError(t, tc.call(t.Context(), c), "%s, %s", name, proto)
				}
			}
			for name, answer := range map[string]http.HandlerFunc{
				"content length": func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Length", "42")
					_ = http.NewResponseController(w).Flush()
					panic(http.ErrAbortHandler)
				},
				"no length": func(w http.ResponseWriter, _ *http.Request) {
					_ = http.NewResponseController(w).Flush()
					panic(http.ErrAbortHandler)
				},
			} {
				for proto, c := range bothProtocols(t, answer) {
					err := tc.call(t.Context(), c)
					require.ErrorContains(t, err, mayHaveBeenDone, "%s, %s", name, proto)
					assert.Contains(t, err.Error(), tc.id)
				}
			}
			tooLong := acquiring.New("tok", monobank.WithMaxResponseSize(1), monobank.WithHTTPDoer(doerFunc(
				func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"a":1}`))}, nil
				})))
			err := tc.call(t.Context(), tooLong)
			require.ErrorIs(t, err, monobank.ErrResponseTooLarge)
			require.ErrorContains(t, err, mayHaveBeenDone)

			const refusal = `{"errCode":"INTERNAL_ERROR","errText":"x"}`
			for form, c := range map[string]*acquiring.Client{
				"whole": answering(refusal), "broken off": breakingOff(t, refusal), "cut in the middle": breakingOff(t, refusal[:30]),
			} {
				err := tc.call(t.Context(), c)
				require.ErrorContains(t, err, "INTERNAL_ERROR", form)
				require.ErrorContains(t, err, mayHaveBeenDone, form)
				if form == "cut in the middle" {
					require.ErrorIs(t, err, monobank.ErrEmptyResponse)
				} else {
					assert.Equal(t, acquiring.CodeInternalError, acquiring.Code(err), form)
				}
				assert.Contains(t, err.Error(), tc.id)
				assert.NotContains(t, err.Error(), "card-token-y")
				assert.NotContains(t, err.Error(), "\n")
			}
			require.ErrorContains(t, tc.call(t.Context(), answering(`{"errCode":59}`)), "59")
		})
	}
}

// What came of a write's answer before the break may say why it was refused.
func TestWrite_cutAfterAFailure(t *testing.T) {
	for body, want := range map[string]string{
		`{"errCode":7,"x":`:                 "the answer has errCode 7",
		`{"errorCode":"Q7","x":`:            "the answer has errorCode Q7",
		`{"errorDescription":"no way","x":`: "the answer has errorDescription no way",
		`{"errorDescription":7,"x":`:        "the answer has errorDescription 7",
		`{"errorCode":["s3cret"],"x":`:      "the answer has errorCode;",
		`{"errorCode":false,"x":`:           "",
		`{"x":1,"y":`:                       "",
	} {
		c := acquiring.New("tok", monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
			cut := io.MultiReader(strings.NewReader(body), iotest.ErrReader(io.ErrUnexpectedEOF))

			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(cut)}, nil
		})))
		err := c.RemoveInvoice(t.Context(), "i")
		require.ErrorIs(t, err, io.ErrUnexpectedEOF, body)
		if want == "" {
			assert.NotContains(t, err.Error(), "the answer has", body)
		} else {
			assert.ErrorContains(t, err, want, body)
		}
	}
}
