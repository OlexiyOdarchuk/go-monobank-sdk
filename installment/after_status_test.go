package installment_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

var errConnReset = errors.New("connection reset by peer")

// failingReader fails with err once the bytes of r are read.
type failingReader struct {
	r   io.Reader
	err error
}

func (f failingReader) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if errors.Is(err, io.EOF) {
		return n, f.err
	}

	return n, err
}

// clientAnsweredWith returns a client whose requests are answered with
// status and body, without a server.
func clientAnsweredWith(t *testing.T, status int, body io.Reader) *installment.Client {
	t.Helper()
	cli, err := installment.New(testStoreID, testSecret, installment.WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(body)}, nil
		}),
	}))
	require.NoError(t, err)

	return cli
}

func isSyntaxError(err error) bool {
	var e *json.SyntaxError

	return errors.As(err, &e)
}

func isTypeError(err error) bool {
	var e *json.UnmarshalTypeError

	return errors.As(err, &e)
}

// The bank has accepted the request by the time these fail, so a
// caller that reconciles on ErrIncompleteResponse must see it for every
// one of them, and still be able to tell them apart.
func TestFailureAfterExpectedStatusIsIncompleteResponse(t *testing.T) {
	ctx := context.Background()
	calls := []struct {
		name      string
		call      func(*installment.Client) error
		truncated string
		wrongType string
	}{
		{
			name:      "ConfirmOrder",
			call:      func(c *installment.Client) error { return errOf(c.ConfirmOrder(ctx, "o")) },
			truncated: `{"order_id":"o","state":"SUC`,
			wrongType: `{"order_id":"o","state":5}`,
		},
		{
			name: "ReturnOrder",
			call: func(c *installment.Client) error {
				return errOf(c.ReturnOrder(ctx, &installment.ReturnRequest{OrderID: "o", StoreReturnID: "RET-1", Sum: installment.NewMoney(1, 0)}))
			},
			truncated: `{"status":"O`,
			wrongType: `{"status":5}`,
		},
	}
	for _, c := range calls {
		failures := []struct {
			name  string
			body  io.Reader
			cause func(error) bool
		}{
			{"truncated body", strings.NewReader(c.truncated), isSyntaxError},
			{"gateway page", strings.NewReader("<html><body>Bad Gateway</body></html>"), isSyntaxError},
			{"wrong type", strings.NewReader(c.wrongType), isTypeError},
			{
				"read error mid-body",
				failingReader{strings.NewReader(c.truncated), errConnReset},
				func(err error) bool { return errors.Is(err, errConnReset) },
			},
			{
				"timeout mid-body",
				failingReader{strings.NewReader(c.truncated), context.DeadlineExceeded},
				func(err error) bool { return errors.Is(err, context.DeadlineExceeded) },
			},
			{
				"too large",
				strings.NewReader(strings.Repeat(" ", installment.MaxJSONResponseBytes+1)),
				func(err error) bool { return errors.Is(err, installment.ErrResponseTooLarge) },
			},
		}
		for _, f := range failures {
			t.Run(c.name+"/"+f.name, func(t *testing.T) {
				err := c.call(clientAnsweredWith(t, http.StatusOK, f.body))
				require.ErrorIs(t, err, installment.ErrIncompleteResponse)
				assert.Truef(t, f.cause(err), "the cause must stay matchable: %v", err)
			})
		}
	}
}

func TestGuaranteeLetterPDF_readErrorIsIncompleteResponse(t *testing.T) {
	cli := clientAnsweredWith(t, http.StatusOK, failingReader{strings.NewReader("%PDF-1.4"), errConnReset})
	pdf, err := cli.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{OrderID: "o"})
	require.ErrorIs(t, err, installment.ErrIncompleteResponse)
	require.ErrorIs(t, err, errConnReset)
	assert.Nil(t, pdf)
}

// CancelQRCart does not decode its response, so it reads the body on a
// path of its own.
func TestCancelQRCart_readErrorIsIncompleteResponse(t *testing.T) {
	cli := clientAnsweredWith(t, http.StatusOK, failingReader{strings.NewReader(""), errConnReset})
	err := cli.CancelQRCart(context.Background(), "qr-1")
	require.ErrorIs(t, err, installment.ErrIncompleteResponse)
	require.ErrorIs(t, err, errConnReset)
}

// ErrIncompleteResponse is about failures after the expected status.
// Another status is an APIError, and a request that got no answer is
// neither.
func TestFailureWithoutExpectedStatusIsNotIncompleteResponse(t *testing.T) {
	for _, status := range []int{
		http.StatusCreated, http.StatusBadRequest, http.StatusNotFound,
		http.StatusInternalServerError, http.StatusBadGateway, http.StatusGatewayTimeout,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			cli := clientAnsweredWith(t, status, strings.NewReader(`{"message":"no"}`))
			_, err := cli.ConfirmOrder(context.Background(), "o")
			var apiErr *installment.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, status, apiErr.StatusCode)
			assert.NotErrorIs(t, err, installment.ErrIncompleteResponse)
		})
	}
	t.Run("no answer", func(t *testing.T) {
		cli, err := installment.New(testStoreID, testSecret, installment.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, context.DeadlineExceeded
			}),
		}))
		require.NoError(t, err)
		_, err = cli.ConfirmOrder(context.Background(), "o")
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.NotErrorIs(t, err, installment.ErrIncompleteResponse)
	})
}
