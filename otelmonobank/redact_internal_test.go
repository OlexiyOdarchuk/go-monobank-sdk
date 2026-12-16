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

	plain := errors.New("connection reset")
	assert.Same(t, plain, redactError(plain, inv), "an error without request values is returned as it is")
}
