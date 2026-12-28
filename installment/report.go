package installment

import (
	"context"
	"fmt"
	"net/http"
)

// DailyReport returns the merchant's daily report of operations
// (issuances, returns, commissions) for a date in "YYYY-MM-DD"
// format. A response of up to 32 MiB is read; a longer one is
// [ErrResponseTooLarge].
//
// A day without operations is expected as "orders":[] and is an empty
// list; the SDK has not seen the bank's answer for such a day. A response without the
// list, or with an operation that has no order_id, is
// [ErrIncompleteResponse], and no operations are returned: a report cut
// short would not add up. The error names the operation by its position,
// counting from 1. Any other field of an operation may be missing and is
// then zero.
//
// POST /api/store/report  (200 → DailyReportResponse)
//
//monobank:endpoint POST /api/store/report
func (c *Client) DailyReport(ctx context.Context, date string) ([]ReportOrder, error) {
	if date == "" {
		return nil, ErrEmptyDate
	}
	var out DailyReportResponse
	if err := c.doJSONLimit(ctx, "/api/store/report",
		DailyReportRequest{Date: date}, &out, http.StatusOK, maxDailyReportResponseBytes); err != nil {
		return nil, err
	}
	if out.Orders == nil {
		return nil, fmt.Errorf("%w: no orders", ErrIncompleteResponse)
	}
	for i := range out.Orders {
		if out.Orders[i].OrderID == "" {
			return nil, fmt.Errorf("%w: operation %d: no order_id", ErrIncompleteResponse, i+1)
		}
	}

	return out.Orders, nil
}
