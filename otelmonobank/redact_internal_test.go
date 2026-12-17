package otelmonobank

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The scrubbing works on its own, for root module versions that pass
// errors to the response hook with the full URL.
func TestRedactError(t *testing.T) {
	stmt, err := url.Parse("http://h/personal/statement/acc-MARK-1/1700000000?x=qv-MARK-2")
	require.NoError(t, err)
	got := redactError(fmt.Errorf("account acc-MARK-1 at 1700000000 (x=qv-MARK-2): %w", context.DeadlineExceeded), stmt)
	assert.Equal(t, "account {account} at {from} ([redacted]): context deadline exceeded", got.Error())
	assert.True(t, errors.Is(got, context.DeadlineExceeded))

	inv, err := url.Parse("http://h/api/merchant/invoice/status?invoiceId=inv-MARK-3")
	require.NoError(t, err)
	got = redactError(&url.Error{Op: "Get", URL: inv.String(), Err: errors.New("refused")}, inv)
	assert.Equal(t, `Get "http://h/api/merchant/invoice/status": refused`, got.Error())
	got = redactError(errors.New("refused /api/merchant/invoice/status?invoiceId=inv-MARK-3"), inv)
	assert.Equal(t, "refused /api/merchant/invoice/status", got.Error())

	// One pass: "account" in the query does not change "{account}".
	stmt2, err := url.Parse("http://h/personal/statement/acc-MARK-42/1700000000?x=account")
	require.NoError(t, err)
	assert.Equal(t, "id {account}, [redacted]", redactError(errors.New("id acc-MARK-42, x=account"), stmt2).Error())

	// No level of the chain keeps the values.
	wrapped := fmt.Errorf("proxy: %w", &url.Error{Op: "Get", URL: stmt.String(), Err: fmt.Errorf("dial %s: %w", stmt.Path, context.Canceled)})
	got = redactError(wrapped, stmt)
	for e := got; e != nil; e = errors.Unwrap(e) {
		assert.NotContains(t, e.Error(), "MARK")
		if ue, ok := e.(*url.Error); ok { //nolint:errorlint // each level is checked
			assert.NotContains(t, ue.URL, "MARK")
		}
	}
	assert.True(t, errors.Is(got, context.Canceled))

	plain := errors.New("connection reset")
	assert.Same(t, plain, redactError(plain, inv), "an error without request values is returned as it is")
}

// panickingError is an error whose Error panics. The panic value stands
// for anything that must not reach the error text.
type panickingError struct{}

func (panickingError) Error() string { panic("acc-MARK-1") }

// Root module versions that pass the transport's error to the response
// hook as it is can pass a typed nil *url.Error, which panics on Error
// and Unwrap, or an error whose Error panics.
func TestRedactError_errorThatPanics(t *testing.T) {
	const (
		shown    = "http://h/personal/statement/{account}/{from}"
		panicked = "error text unavailable: Error method panicked"
	)
	u, err := url.Parse("http://h/personal/statement/acc-MARK-1/1700000000?x=qv-MARK-2")
	require.NoError(t, err)
	nilURLError := (*url.Error)(nil)

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"typed nil", nilURLError, "<nil>"},
		{"wrapped typed nil", fmt.Errorf("proxy %s: %w", u, nilURLError), "proxy " + shown + ": <nil>"},
		{"url.Error around a typed nil", &url.Error{Op: "Get", URL: u.String(), Err: nilURLError}, `Get "` + shown + `": <nil>`},
		{"joined typed nil", errors.Join(fmt.Errorf("dial %s", u), nilURLError), panicked},
		{"Error panics", panickingError{}, panicked},
		{"url.Error around an Error that panics", &url.Error{Op: "Get", URL: u.String(), Err: panickingError{}}, `Get "` + shown + `": ` + panicked},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got error
			require.NotPanics(t, func() { got = redactError(tc.err, u) })
			require.NotPanics(t, func() {
				assert.Equal(t, tc.want, got.Error())
				assert.False(t, errors.Is(got, context.Canceled))
				walkEveryLevel(got, func(e error) { assert.NotContains(t, e.Error(), "MARK") })
			})
		})
	}
}

// walkEveryLevel calls visit for err and every error it wraps.
func walkEveryLevel(err error, visit func(error)) {
	if err == nil {
		return
	}
	visit(err)
	switch x := err.(type) { //nolint:errorlint // each level is visited
	case interface{ Unwrap() []error }:
		for _, e := range x.Unwrap() {
			walkEveryLevel(e, visit)
		}
	case interface{ Unwrap() error }:
		walkEveryLevel(x.Unwrap(), visit)
	}
}
