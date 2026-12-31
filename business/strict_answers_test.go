package business

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// Every method of the package that sends a request. do returns the id of the
// result, if it has one.
type anyCall struct {
	name  string
	write bool
	do    func(ctx context.Context, c *Client) (id string, err error)
}

func noResult(name string, do func(context.Context, *Client) error) anyCall {
	return anyCall{name, true, func(ctx context.Context, c *Client) (string, error) { return "", do(ctx, c) }}
}

// doneCalls are the writes that need nothing from their answer.
var doneCalls = []anyCall{
	noResult("FinalizeSalaryRegistry", func(ctx context.Context, c *Client) error { return c.FinalizeSalaryRegistry(ctx, "r") }),
	noResult("CreateContact", func(ctx context.Context, c *Client) error {
		return c.CreateContact(ctx, &CreateContactRequest{INN: "3096889974"})
	}),
	noResult("DeleteContact", func(ctx context.Context, c *Client) error { return c.DeleteContact(ctx, testContactID) }),
	noResult("DeleteContactsBatch", func(ctx context.Context, c *Client) error {
		return c.DeleteContactsBatch(ctx, []string{testContactID})
	}),
	noResult("SaveWebhook", func(ctx context.Context, c *Client) error {
		in := testWebhook()
		return c.SaveWebhook(ctx, &in)
	}),
	noResult("DeletePayslips", func(ctx context.Context, c *Client) error {
		return c.DeletePayslips(ctx, &DeletePayslipsRequest{Period: "2026-01", Identifications: []string{"1"}})
	}),
	noResult("DeleteImport", func(ctx context.Context, c *Client) error { return c.DeleteImport(ctx, "2026-01") }),
}

func everyCall(t *testing.T) []anyCall {
	t.Helper()
	calls := append([]anyCall{}, doneCalls...)
	for _, call := range idCalls() {
		calls = append(calls, anyCall{call.name, true, func(_ context.Context, c *Client) (string, error) {
			id, _, err := call.do(t, c)
			return id, err
		}})
	}
	for _, call := range []answerCall{accountsCall, accountCall, balancesCall, statementCall, operationCall,
		contactCall, searchCall, importCall, uploadCall, sendCall} {
		calls = append(calls, anyCall{call.name, call.name == uploadCall.name || call.name == sendCall.name,
			func(ctx context.Context, c *Client) (string, error) {
				_, err := call.do(ctx, c)
				return "", err
			}})
	}

	return append(calls,
		anyCall{"Contacts", false, func(ctx context.Context, c *Client) (string, error) {
			_, err := c.Contacts(ctx, 0, 0)
			return "", err
		}},
		anyCall{"SearchContacts", false, func(ctx context.Context, c *Client) (string, error) {
			_, err := c.SearchContacts(ctx, "", 0, 0)
			return "", err
		}},
		anyCall{"SalaryRegistryTypes", false, func(ctx context.Context, c *Client) (string, error) {
			_, err := c.SalaryRegistryTypes(ctx)
			return "", err
		}},
		anyCall{"SalaryRegistryStatus", false, func(ctx context.Context, c *Client) (string, error) {
			_, err := c.SalaryRegistryStatus(ctx, testRegistryID)
			return "", err
		}},
		anyCall{"PaymentState", false, func(ctx context.Context, c *Client) (string, error) {
			_, err := c.PaymentState(ctx, "p")
			return "", err
		}},
		anyCall{"PaymentStateByReference", false, func(ctx context.Context, c *Client) (string, error) {
			_, err := c.PaymentStateByReference(ctx, "ref")
			return "", err
		}},
		anyCall{"PayslipPDF", false, func(ctx context.Context, c *Client) (string, error) {
			_, err := c.PayslipPDF(ctx, "1", "2026-01")
			return "", err
		}},
	)
}

// counting answers every request with body and counts them.
func counting(t *testing.T, body string, opts ...monobank.Option) (*Client, *int) {
	t.Helper()
	calls := new(int)
	_, srv := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		*calls++
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, body)
	})

	return New("tok", append(opts, monobank.WithBaseURL(srv.URL), monobank.WithRetry(3, 1, 1))...), calls
}

// The error schema of corp-api has errorCode and errorDescription.
func TestErrorCodeInASuccess(t *testing.T) {
	calls := everyCall(t)
	require.Len(t, calls, 27, "the operations of corp-api")
	for _, call := range calls {
		t.Run(call.name, func(t *testing.T) {
			for _, body := range []string{
				`{"errorCode":"VALIDATION_ERROR","errorDescription":"text"}`,
				`{"errorCode":"VALIDATION_ERROR","id":"id-1","iban":"UA1","currency":980,"balance":1,"amount":1,"state":"S","status":"S","registryState":"S"}`,
				`{"errorCode":"VALIDATION_ERROR","errCode":"OTHER"}`,
			} {
				c, sent := counting(t, body)
				id, err := call.do(t.Context(), c)
				var refused *monobank.APIError
				require.ErrorAs(t, err, &refused, body)
				assert.Equal(t, http.StatusOK, refused.StatusCode)
				assert.Equal(t, "VALIDATION_ERROR", refused.ErrorCode)
				assert.ErrorContains(t, err, "VALIDATION_ERROR")
				assert.Equal(t, 1, *sent, "sent once")
				if id != "" {
					assert.Equal(t, "id-1", id)
				}
			}
		})
	}
	// What was made is not lost.
	for _, call := range idCalls() {
		for _, field := range []string{"errorCode", "errorDescription"} {
			id, got, err := call.do(t, clientAnswering(t, `{"`+field+`":"why","id":"id-1"}`))
			require.ErrorContains(t, err, "why")
			assert.True(t, got, call.name)
			assert.Equal(t, "id-1", id, call.name)
		}
	}
	// Nothing said of an error.
	for _, body := range []string{`{"errorDescription":" "}`, `{"errorCode":null}`, `{"errorCode":" "}`, `{"errorCode":{}}`, `[{"errorCode":"X"}]`} {
		for _, call := range doneCalls {
			_, err := call.do(t.Context(), clientAnswering(t, body))
			assert.NoError(t, err, "%s: %s", call.name, body)
		}
	}
}

func TestPayslipPDF_onlyAPDF(t *testing.T) {
	const pdf = "%PDF-1.7\n\x00\xff"
	got, err := clientAnswering(t, pdf).PayslipPDF(t.Context(), "1", "2026-01")
	require.NoError(t, err)
	assert.Equal(t, pdf, string(got))

	for _, body := range []string{``, `{}`, `{"message":"MARK"}`, `<html>MARK</html>`, `%PDF`, ` %PDF-1.7`, "MARK %PDF-1.7"} {
		got, err := clientAnswering(t, body).PayslipPDF(t.Context(), "1", "2026-01")
		require.Error(t, err, body)
		assert.Nil(t, got)
		assert.NotContains(t, err.Error(), "MARK")
		if body == "" {
			assert.ErrorIs(t, err, monobank.ErrEmptyResponse)
		} else {
			assert.ErrorContains(t, err, "not a PDF")
			var marked interface{ UnusableAnswer() }
			assert.ErrorAs(t, err, &marked, "laravelmonobank answers 502")
			assert.NotErrorIs(t, err, monobank.ErrEmptyResponse)
		}
	}
}

// The rule is agreed with monobank-rs: an empty body and any whole JSON value
// without an error code say "done", anything else leaves that open.
func TestWriteWithoutAResult_answer(t *testing.T) {
	const note = "the operation may have been done"
	for _, call := range doneCalls {
		t.Run(call.name, func(t *testing.T) {
			for _, body := range []string{``, " \r\n", `{}`, `null`, `[]`, `"ok"`, `true`, `7`, " {\"a\":1}\n"} {
				c, sent := counting(t, body)
				_, err := call.do(t.Context(), c)
				assert.NoError(t, err, "%q", body)
				assert.Equal(t, 1, *sent)
			}
			for _, body := range []string{`<html>MARK</html>`, `OK MARK`, `{"a":`, `{} MARK`, `{}{}`} {
				for _, opts := range [][]monobank.Option{nil, {monobank.WithUnsafeRetries(true)}} {
					c, sent := counting(t, body, opts...)
					_, err := call.do(t.Context(), c)
					require.Error(t, err, "%q", body)
					assert.Equal(t, 1, countOf(err.Error(), note), err.Error())
					assert.True(t, monobank.MayHaveBeenDone(err))
					assert.NotContains(t, err.Error(), "MARK")
					assert.Equal(t, 1, *sent, "sent once: %q", body)
				}
			}
		})
	}
}

func countOf(s, part string) (n int) {
	for i := 0; i+len(part) <= len(s); i++ {
		if s[i:i+len(part)] == part {
			n++
		}
	}

	return n
}

// The spec gives the timestamps the type string. They decide nothing, so
// another type does not make the answer an error.
func TestRegistry_timestampOfAnotherType(t *testing.T) {
	registry, batch := validRegistry(), validBatch()
	for value, want := range map[string]string{
		`"2025-08-15T10:30:00Z"`: "2025-08-15T10:30:00Z", `1789043696000`: "1789043696000",
		`[2026,1,1]`: "", `{"a":1}`: "", `null`: "", `true`: "",
	} {
		created, err := clientAnswering(t, `{"id":"id-1","state":"SAVED","createTimestamp":`+value+`}`).
			CreateSalaryRegistry(t.Context(), testSalaryKey, &registry)
		require.NoError(t, err, value)
		assert.Equal(t, SalaryRegistryCreated{ID: "id-1", State: "SAVED", CreateTimestamp: want}, *created)

		accepted, err := clientAnswering(t, `{"id":"id-1","registryReference":"r","state":"ADDED","createTimestamp":`+value+`}`).
			SubmitSalaryRegistryBatch(t.Context(), testSalaryKey, &batch)
		require.NoError(t, err, value)
		assert.Equal(t, SalaryRegistryBatchAccepted{ID: "id-1", RegistryReference: "r", State: RegistryAdded, CreateTimestamp: want}, *accepted)

		status, err := clientAnswering(t, `{"status":"FAILED","declineReason":"d","updatedAt":`+value+`}`).
			SalaryRegistryStatus(t.Context(), testRegistryID)
		require.NoError(t, err, value)
		assert.Equal(t, SalaryRegistryStatus{Status: RegistryFailed, UpdatedAt: want, DeclineReason: "d"}, *status)
	}
}

// A field that does not decode costs its value, not the id of the registry.
func TestRegistry_idBesideAFieldOfAnotherType(t *testing.T) {
	for _, call := range idCalls()[1:] {
		for _, body := range []string{`{"id":"id-1","state":["MARK"]}`, `{"state":5,"id":"id-1"}`} {
			c, sent := counting(t, body)
			id, got, err := call.do(t, c)
			require.ErrorContains(t, err, `field "state" is not text`, call.name)
			assert.Equal(t, 1, countOf(err.Error(), "may have been done"), err.Error())
			assert.True(t, monobank.MayHaveBeenDone(err))
			assert.NotContains(t, err.Error(), "MARK")
			assert.True(t, got, call.name)
			assert.Equal(t, "id-1", id, call.name)
			assert.Equal(t, 1, *sent)
		}
	}
	batch := validBatch()
	out, err := clientAnswering(t, `{"id":"id-1","registryReference":7,"state":"ADDED"}`).
		SubmitSalaryRegistryBatch(t.Context(), testSalaryKey, &batch)
	require.ErrorContains(t, err, `field "registryReference" is not text`)
	assert.Equal(t, &SalaryRegistryBatchAccepted{ID: "id-1", State: RegistryAdded}, out)
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

type failingLimiter struct{ err error }

func (l failingLimiter) Wait(context.Context) error { return l.err }

type brokenReader struct{ err error }

func (r brokenReader) Read([]byte) (int, error) { return 0, r.err }

func (brokenReader) Close() error { return nil }

// An error of the application's own transport or limiter may match
// ErrEmptyResponse, for example when it asks the bank for something itself. It is
// no empty answer to the write.
func TestWriteWithoutAResult_foreignErrEmptyResponse(t *testing.T) {
	foreign := fmt.Errorf("mine: %w", monobank.ErrEmptyResponse)
	for name, opts := range map[string][]monobank.Option{
		"doer": {monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) { return nil, foreign }))},
		"limiter": {monobank.WithRateLimiter(failingLimiter{foreign}),
			monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) { panic("sent") }))},
		"body": {monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: brokenReader{foreign}, Request: r}, nil
		}))},
	} {
		for _, call := range doneCalls {
			_, err := call.do(t.Context(), New("tok", append(opts, monobank.WithRetry(3, 1, 1))...))
			require.ErrorIs(t, err, monobank.ErrEmptyResponse, "%s: %s", name, call.name)
		}
	}
}

// The id came before the answer broke off, or before text that is no JSON.
func TestWrite_idBeforeTheBreak(t *testing.T) {
	for _, call := range idCalls() {
		for body, want := range map[string]string{
			`{"id":"id-1","state":`: "id-1", `{"id":"id-1"} MARK`: "id-1", `{"state":"MARK","id":"id-1"`: "id-1",
			`{"id":"id-`: "", `{"id":" ","state":`: "", `{"state":`: "", `<html>MARK`: "",
		} {
			for _, cut := range []error{nil, io.ErrUnexpectedEOF} {
				c := New("tok", monobank.WithRetry(3, 1, 1), monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
					var in io.Reader = strings.NewReader(body)
					if cut != nil {
						in = io.MultiReader(in, brokenReader{cut})
					}

					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(in), Request: r}, nil
				})))
				id, got, err := call.do(t, c)
				require.Error(t, err, "%s: %s", call.name, body)
				assert.Equal(t, 1, countOf(err.Error(), "may have been done"), err.Error())
				assert.True(t, monobank.MayHaveBeenDone(err))
				assert.NotContains(t, err.Error(), "MARK")
				assert.Equal(t, want != "", got, "%s: %s", call.name, body)
				assert.Equal(t, want, id, "%s: %s", call.name, body)
			}
		}
	}
}

// The SDK repeats a call whose answer broke off. An id that came in an earlier
// attempt is that of the same operation, since the key is the same, and is not
// lost when the next answer breaks off before its own.
func TestWrite_idOfAnEarlierAttempt(t *testing.T) {
	for _, call := range idCalls() {
		for second, want := range map[string]string{
			`{"st`: "id-1", `{"id":"id-`: "id-1", `{"id":" ","state":`: "id-1", "": "id-1", `{"id":"id-2","x":`: "id-2",
		} {
			calls := 0
			c := New("tok", monobank.WithRetry(2, 1, 1), monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
				body := `{"id":"id-1","x":`
				if calls++; calls == 2 {
					body = second
				}
				in := io.MultiReader(strings.NewReader(body), brokenReader{io.ErrUnexpectedEOF})

				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(in), Request: r}, nil
			})))
			id, _, err := call.do(t, c)
			require.Error(t, err, "%s: %s", call.name, second)
			assert.Equal(t, 2, calls, "%s: %s", call.name, second)
			assert.Equal(t, want, id, "%s: %s", call.name, second)
		}
	}
}
