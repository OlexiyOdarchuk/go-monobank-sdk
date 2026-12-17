package acquiring_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

func TestCancelInvoice_emptyInvoiceIDNotSent(t *testing.T) {
	cli := failIfSent(t, "/api/merchant/invoice/cancel")

	out, err := cli.CancelInvoice(context.Background(), &acquiring.CancelRequest{Amount: 100})
	require.ErrorIs(t, err, acquiring.ErrEmptyID)
	assert.Nil(t, out)
}

func TestFinalizeInvoice_emptyInvoiceIDNotSent(t *testing.T) {
	cli := failIfSent(t, "/api/merchant/invoice/finalize")

	out, err := cli.FinalizeInvoice(context.Background(), &acquiring.FinalizeRequest{Amount: 100})
	require.ErrorIs(t, err, acquiring.ErrEmptyID)
	assert.Nil(t, out)
}

func TestErrNilRequest_namesThePackage(t *testing.T) {
	assert.EqualError(t, acquiring.ErrNilRequest, "acquiring: request body is nil")
}
