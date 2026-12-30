package corporate

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// postCallback sends body to h and returns the answer.
func postCallback(h http.Handler, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))

	return rec
}

// newCallbackHandler returns a handler with the ids it passed on and the
// errors it reported.
func newCallbackHandler(t *testing.T, opts SignatureCallbackOptions) (h *SignatureCallbackHandler, ids *[]string, reported *[]error) {
	t.Helper()
	ids, reported = new([]string), new([]error)
	if opts.OnRequestID == nil {
		opts.OnRequestID = func(_ context.Context, id string) error {
			*ids = append(*ids, id)

			return nil
		}
	}
	opts.OnError = func(err error) { *reported = append(*reported, err) }
	h, err := NewSignatureCallbackHandler(opts)
	require.NoError(t, err)

	return h, ids, reported
}

func TestSignatureCallbackConfirmsKnownID(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/personal/signature/status", r.URL.Path)
		assert.Equal(t, "sig-1", r.URL.Query().Get("requestId"))
		_, _ = w.Write([]byte(`{"requestId":"sig-1","documents":[{"name":"a.pdf","hash":"AB","status":"pending"}]}`))
	})
	var confirmed *SignatureStatusResponse
	h, err := NewSignatureCallbackHandler(SignatureCallbackOptions{OnRequestID: func(ctx context.Context, id string) error {
		if id != "sig-1" {
			return nil
		}
		var err error
		confirmed, err = client.SignatureStatus(ctx, id)
		return err
	}})
	require.NoError(t, err)
	// The callback claims the document is signed. Only the bank's answer counts.
	require.Equal(t, http.StatusOK, postCallback(h, callbackBody).Code)
	require.NotNil(t, confirmed)
	require.Len(t, confirmed.Documents, 1)
	assert.Equal(t, DocPending, confirmed.Documents[0].Status)
}

func TestSignatureCallbackNeedsOnRequestID(t *testing.T) {
	h, err := NewSignatureCallbackHandler(SignatureCallbackOptions{})
	require.ErrorIs(t, err, ErrNilOnRequestID)
	assert.Nil(t, h)

	rec := postCallback(&SignatureCallbackHandler{}, callbackBody)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "a handler made without the constructor")
}

func TestSignatureCallbackRefusesBody(t *testing.T) {
	const id = "sig-secret-1"
	for name, body := range map[string]string{
		"empty":            "",
		"not JSON":         `{"requestId":"` + id + `"`,
		"null":             "null",
		"array":            `["` + id + `"]`,
		"no id":            `{"documents":[]}`,
		"two values":       `{"requestId":"` + id + `"}{}`,
		"another case":     `{"RequestId":"` + id + `"}`,
		"blank":            `{"requestId":" "}`,
		"number":           `{"requestId":2}`,
		"null id":          `{"requestId":null}`,
		"repeated":         `{"requestId":"` + id + `","requestId":"` + id + `"}`,
		"repeated escaped": `{"requestId":"` + id + `","request\u0049d":"b"}`,
		"newline":          `{"requestId":"` + id + `\n"}`,
		"NUL":              `{"requestId":"` + id + `\u0000"}`,
		"DEL":              `{"requestId":"` + id + `\u007f"}`,
		"C1 control":       `{"requestId":"` + id + `\u0085x"}`,
		"over 1 KiB":       `{"requestId":"` + strings.Repeat("a", 1025) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			h, ids, reported := newCallbackHandler(t, SignatureCallbackOptions{})
			rec := postCallback(h, body)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Equal(t, "malformed callback\n", rec.Body.String())
			assert.Empty(t, *ids)
			require.Len(t, *reported, 1)
			text := (*reported)[0].Error()
			assert.NotContains(t, text, id)
			assert.NotContains(t, text, "aaa")
			assert.NotContains(t, text, "{")
			assert.NotContains(t, text, "documents")
		})
	}
}

func TestSignatureCallbackPassesTheIDOn(t *testing.T) {
	for name, id := range map[string]string{
		"the spec's example": "sGtN4FnxYORZQU5Me1HbYhQ",
		"not ASCII":          "заявка",
		"exactly 1 KiB":      strings.Repeat("a", 1024),
	} {
		t.Run(name, func(t *testing.T) {
			h, ids, reported := newCallbackHandler(t, SignatureCallbackOptions{})
			body, err := json.Marshal(map[string]any{"requestId": id, "documents": false})
			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, postCallback(h, string(body)).Code, "documents are not read")
			assert.Equal(t, []string{id}, *ids)
			assert.Empty(t, *reported)
		})
	}
}

// The callback has the structure of the status answer: up to 10 documents,
// each with its signers and their signatures in base64.
func TestSignatureCallbackAcceptsTenSignedDocuments(t *testing.T) {
	signature := base64.StdEncoding.EncodeToString(make([]byte, 30<<10))
	body := SignatureStatusResponse{RequestID: "sig-1"}
	for i := range 10 {
		signer := Signer{
			Name: "Шевченко Роман Петрович", TIN: "1234567890", Signature: signature,
			CertSerial: "382367105294AF970400000058B38300BAE33C02", Date: "2025-01-21T18:15:00Z",
		}
		body.Documents = append(body.Documents, Document{
			Name: fmt.Sprintf("Договір %d", i), Hash: strings.Repeat("de", 32), HashType: HashDstu256,
			Type: DocTypePDF, Link: "https://example.com/agreement.pdf", Status: DocSigned,
			Signers: []Signer{signer, signer},
		})
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	require.Greater(t, len(raw), 800<<10)

	h, ids, reported := newCallbackHandler(t, SignatureCallbackOptions{})
	assert.Equal(t, http.StatusOK, postCallback(h, string(raw)).Code)
	assert.Equal(t, []string{"sig-1"}, *ids)
	assert.Empty(t, *reported)
}

func TestSignatureCallbackMaxBodyBytes(t *testing.T) {
	assert.Equal(t, 1<<20, DefaultSignatureCallbackMaxBodyBytes)
	for name, tc := range map[string]struct{ option, limit int64 }{
		"not set":  {0, 1 << 20},
		"negative": {-1, 1 << 20},
		"set":      {64, 64},
	} {
		t.Run(name, func(t *testing.T) {
			h, ids, reported := newCallbackHandler(t, SignatureCallbackOptions{MaxBodyBytes: tc.option})
			body := `{"requestId":"sig-1"}`
			body += strings.Repeat(" ", int(tc.limit)-len(body))
			assert.Equal(t, http.StatusOK, postCallback(h, body).Code, "exactly the limit")
			require.Len(t, *ids, 1)

			rec := postCallback(h, body+" ")
			assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
			assert.Equal(t, "request body too large\n", rec.Body.String())
			assert.Len(t, *ids, 1)
			require.Len(t, *reported, 1)
			var tooLarge *http.MaxBytesError
			require.ErrorAs(t, (*reported)[0], &tooLarge)
			assert.NotContains(t, (*reported)[0].Error(), "sig-1")
		})
	}
}

func TestSignatureCallbackMethods(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodOptions} {
		t.Run(method, func(t *testing.T) {
			h, ids, reported := newCallbackHandler(t, SignatureCallbackOptions{})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(method, "/", strings.NewReader(callbackBody)))
			assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
			assert.Equal(t, "POST", rec.Header().Get("Allow"))
			assert.Empty(t, *ids)
			assert.Empty(t, *reported)
		})
	}
}

func TestSignatureCallbackReportsOnRequestIDError(t *testing.T) {
	cause := errors.New("cause")
	h, _, reported := newCallbackHandler(t, SignatureCallbackOptions{
		OnRequestID: func(context.Context, string) error { return cause },
	})
	rec := postCallback(h, callbackBody)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "callback failed\n", rec.Body.String())
	require.Len(t, *reported, 1)
	require.ErrorIs(t, (*reported)[0], cause)
	assert.NotContains(t, (*reported)[0].Error(), "sig-1")
	assert.NotContains(t, (*reported)[0].Error(), "a.pdf")
}

func TestSignatureCallbackWithoutOnError(t *testing.T) {
	h, err := NewSignatureCallbackHandler(SignatureCallbackOptions{
		OnRequestID: func(context.Context, string) error { return errors.New("cause") },
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, postCallback(h, "{").Code)
	assert.Equal(t, http.StatusInternalServerError, postCallback(h, callbackBody).Code)
}

// The callback has no signature headers; if a request has them, the handler
// does not look at them.
func TestSignatureCallbackIgnoresSignatureHeaders(t *testing.T) {
	h, ids, reported := newCallbackHandler(t, SignatureCallbackOptions{})
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(callbackBody))
	req.Header.Set("X-Sign", "not a signature")
	req.Header.Set("X-Key-Id", "unknown")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"sig-1"}, *ids)
	assert.Empty(t, *reported)
}

// Every callback is passed on, also one with the same id.
func TestSignatureCallbackDoesNotMergeRepeats(t *testing.T) {
	h, ids, _ := newCallbackHandler(t, SignatureCallbackOptions{})
	for range 3 {
		require.Equal(t, http.StatusOK, postCallback(h, callbackBody).Code)
	}
	assert.Equal(t, []string{"sig-1", "sig-1", "sig-1"}, *ids)

	// Two callbacks of one id run at the same time: each waits for the other.
	arrived, both := make(chan struct{}, 2), make(chan struct{})
	h, _, _ = newCallbackHandler(t, SignatureCallbackOptions{
		OnRequestID: func(_ context.Context, _ string) error {
			arrived <- struct{}{}
			select {
			case <-both:
				return nil
			case <-time.After(10 * time.Second):
				return errors.New("alone")
			}
		},
	})
	codes := make(chan int, 2)
	for range 2 {
		go func() { codes <- postCallback(h, callbackBody).Code }()
	}
	go func() {
		<-arrived
		<-arrived
		close(both)
	}()
	assert.Equal(t, http.StatusOK, <-codes)
	assert.Equal(t, http.StatusOK, <-codes)
}

func TestSignatureCallbackEventTimeout(t *testing.T) {
	for name, tc := range map[string]struct{ option, want time.Duration }{
		"not set":  {0, 30 * time.Second},
		"negative": {-time.Second, 30 * time.Second},
		"set":      {5 * time.Second, 5 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			var left time.Duration
			h, _, _ := newCallbackHandler(t, SignatureCallbackOptions{
				EventTimeout: tc.option,
				OnRequestID: func(ctx context.Context, _ string) error {
					deadline, _ := ctx.Deadline()
					left = time.Until(deadline)

					return nil
				},
			})
			require.Equal(t, http.StatusOK, postCallback(h, callbackBody).Code)
			assert.InDelta(t, tc.want.Seconds(), left.Seconds(), 1)
		})
	}

	h, _, reported := newCallbackHandler(t, SignatureCallbackOptions{
		EventTimeout: 20 * time.Millisecond,
		OnRequestID: func(ctx context.Context, _ string) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
				return errors.New("the context did not end")
			}
		},
	})
	assert.Equal(t, http.StatusInternalServerError, postCallback(h, callbackBody).Code)
	require.Len(t, *reported, 1)
	assert.ErrorIs(t, (*reported)[0], context.DeadlineExceeded)
}

// The sender hangs up while OnRequestID runs: its context keeps the request's
// values and does not end with the request.
func TestSignatureCallbackOutlivesTheRequest(t *testing.T) {
	entered, finished := make(chan struct{}), make(chan error, 1)
	h, _, _ := newCallbackHandler(t, SignatureCallbackOptions{
		OnRequestID: func(ctx context.Context, _ string) error {
			close(entered)
			request, ok := ctx.Value(ctxKey{}).(*http.Request)
			if !ok {
				finished <- errors.New("the request's values are lost")

				return nil
			}
			select {
			case <-request.Context().Done():
				finished <- ctx.Err()
			case <-time.After(10 * time.Second):
				finished <- errors.New("the server did not notice the hang-up")
			}

			return nil
		},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, r)))
	}))
	defer srv.Close()

	ctx, hangUp := context.WithCancel(t.Context())
	defer hangUp()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(callbackBody))
	require.NoError(t, err)
	go func() {
		<-entered
		hangUp()
	}()
	resp, err := srv.Client().Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	require.ErrorIs(t, err, context.Canceled)
	assert.NoError(t, <-finished)
}
