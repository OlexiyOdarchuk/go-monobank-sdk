package installment_test

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// clientAnswering returns a client whose server answers 200 with head
// followed by pad copies of fill. The body is streamed, so the size
// limits can be tested without building tens of megabytes in memory.
func clientAnswering(t *testing.T, head string, fill byte, pad int) *installment.Client {
	t.Helper()
	cli, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(head))
		chunk := bytes.Repeat([]byte{fill}, 64<<10)
		for left := pad; left > 0; left -= len(chunk) {
			if _, err := w.Write(chunk[:min(left, len(chunk))]); err != nil {
				return
			}
		}
	})

	return cli
}

func TestGuaranteeLetterPDF_sizeLimit(t *testing.T) {
	const head = "%PDF-1.4\n"
	req := &installment.OrderDataRequest{OrderID: "o"}

	t.Run("at the limit", func(t *testing.T) {
		cli := clientAnswering(t, head, 'a', installment.MaxPDFResponseBytes-len(head))
		pdf, err := cli.GuaranteeLetterPDF(context.Background(), req)
		require.NoError(t, err)
		assert.Len(t, pdf, installment.MaxPDFResponseBytes)
	})
	t.Run("one byte over", func(t *testing.T) {
		cli := clientAnswering(t, head, 'a', installment.MaxPDFResponseBytes-len(head)+1)
		pdf, err := cli.GuaranteeLetterPDF(context.Background(), req)
		require.ErrorIs(t, err, installment.ErrResponseTooLarge)
		require.ErrorIs(t, err, installment.ErrIncompleteResponse)
		assert.Nil(t, pdf)
	})
}

func TestJSONResponse_sizeLimit(t *testing.T) {
	// Trailing whitespace keeps the body valid JSON, also when it is
	// cut: only the size check can reject it.
	const head = `{"order_id":"o","state":"IN_PROCESS"}`

	t.Run("at the limit", func(t *testing.T) {
		cli := clientAnswering(t, head, ' ', installment.MaxJSONResponseBytes-len(head))
		st, err := cli.OrderState(context.Background(), "o")
		require.NoError(t, err)
		assert.Equal(t, installment.StateInProcess, st.State)
	})
	t.Run("one byte over", func(t *testing.T) {
		cli := clientAnswering(t, head, ' ', installment.MaxJSONResponseBytes-len(head)+1)
		st, err := cli.OrderState(context.Background(), "o")
		require.ErrorIs(t, err, installment.ErrResponseTooLarge)
		assert.Nil(t, st)
	})
	t.Run("cut in the middle of a value", func(t *testing.T) {
		cli := clientAnswering(t, `{"order_id":"`, 'a', 2*installment.MaxJSONResponseBytes)
		_, err := cli.OrderState(context.Background(), "o")
		require.ErrorIs(t, err, installment.ErrResponseTooLarge)
	})
}

func TestDailyReport_sizeLimit(t *testing.T) {
	const limit = 32 << 20

	t.Run("more operations than fit in MaxJSONResponseBytes", func(t *testing.T) {
		const row = `{"order_id":"fa4a8249-336e-4e6d-9b85-79bc8be62377","total_sum":2499.99,"transferred_sum":2437.49,"commission":62.5},`
		n := 2 * installment.MaxJSONResponseBytes / len(row)
		body := `{"orders":[` + strings.Repeat(row, n) + `{"order_id":"last","total_sum":1,"transferred_sum":1,"commission":1}]}`
		cli := clientAnswering(t, body, ' ', 0)
		orders, err := cli.DailyReport(context.Background(), "2026-05-13")
		require.NoError(t, err)
		require.Len(t, orders, n+1)
		assert.Equal(t, "last", orders[n].OrderID)
	})
	t.Run("one byte over", func(t *testing.T) {
		const head = `{"orders":[]}`
		cli := clientAnswering(t, head, ' ', limit-len(head)+1)
		orders, err := cli.DailyReport(context.Background(), "2026-05-13")
		require.ErrorIs(t, err, installment.ErrResponseTooLarge)
		require.ErrorIs(t, err, installment.ErrIncompleteResponse)
		assert.Nil(t, orders)
	})
}

// What the bank says in an answer over the limit is not known, so it is no
// success, also of the calls that return none of it.
func TestQRCart_answerOverTheLimit(t *testing.T) {
	for size, tooLarge := range map[int]bool{installment.MaxJSONResponseBytes: false, installment.MaxJSONResponseBytes + 1: true} {
		cancelled := clientAnswering(t, "", ' ', size).CancelQRCart(t.Context(), "qr-1")
		created := clientReturning(t, http.StatusCreated, strings.Repeat(" ", size)).
			CreateQRCart(t.Context(), validCart()) //nolint:staticcheck // deprecated
		for _, err := range []error{cancelled, created} {
			if !tooLarge {
				require.NoError(t, err)

				continue
			}
			require.ErrorIs(t, err, installment.ErrResponseTooLarge)
			require.ErrorIs(t, err, installment.ErrIncompleteResponse)
			assert.ErrorContains(t, err, "; the operation may have been done")
		}
	}
}
