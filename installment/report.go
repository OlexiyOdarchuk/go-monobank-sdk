package installment

import (
	"context"
	"fmt"
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// DailyReport returns the merchant's daily report of operations
// (issuances, returns, commissions) for a date in "YYYY-MM-DD"
// format. A response of up to 32 MiB is read; a longer one is
// [ErrResponseTooLarge].
//
// The date is checked before sending, in this order: empty or only
// whitespace is [ErrEmptyDate]; one that is not a real date in that form,
// for example 2024-1-15, 2024-02-30 or a date with a time or with spaces
// around it, is [ErrInvalidDate]. Whether there is a report for the date, a
// future one included, is left to the bank.
//
// A day without operations is expected as "orders":[] and is an empty
// list; the SDK has not seen the bank's answer for such a day. A response without the
// list, or with a missing or blank order_id in any operation, is
// [ErrIncompleteResponse], and no operations are returned: a report cut
// short would not add up. The error names the operation by its position,
// counting from 1.
//
// An operation whose total_sum, transferred_sum or commission is missing or
// cannot be read is left out: it is never one of 0.00. The error, an
// ErrIncompleteResponse too, names it by its position and comes beside the
// other operations, so the sums of the result are then not those of the day.
// Any other field may be missing or have an odd type and is then zero or
// empty. A commission_percent or pay_parts that is a string holding a number
// is read as that number; decoding a [ReportOrder] yourself does not do that.
//
// POST /api/store/report  (200 → DailyReportResponse)
func (c *Client) DailyReport(ctx context.Context, date string) ([]ReportOrder, error) {
	if err := checkReportDate(date); err != nil {
		return nil, err
	}
	var out reportWire
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	if err := c.doJSONLimit(ctx, "/api/store/report",
		DailyReportRequest{Date: date}, &out, maxDailyReportResponseBytes, http.StatusOK); err != nil {
		return nil, err
	}
	if out.Orders == nil {
		return nil, incomplete(seen, "orders", "no orders")
	}
	for i := range out.Orders {
		if isBlank(string(out.Orders[i].OrderID)) {
			return nil, incomplete(seen, "orders[].order_id", fmt.Sprintf("operation %d: no order_id", i+1))
		}
	}

	orders, lost := out.read()
	if err := lost.err(); err != nil {
		return orders, seen.Missing(lost.path, err)
	}

	return orders, nil
}
