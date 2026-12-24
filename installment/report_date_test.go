package installment_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// The spec: DailyReportRequest.date is required, format date, "у форматі
// YYYY-MM-DD", example 2024-01-15. That whitespace counts as empty is the
// SDK's own rule.

func dailyReport(t *testing.T, date string) func(*installment.Client) error {
	t.Helper()

	return func(c *installment.Client) error { return errOf(c.DailyReport(t.Context(), date)) }
}

func requireDateRefused(t *testing.T, date string, want error, text string) {
	t.Helper()
	sent, err := send(t, dailyReport(t, date))
	require.ErrorIs(t, err, want, "%q", date)
	require.EqualError(t, err, text)
	require.Empty(t, sent, "a refused request is not sent")
}

func TestDailyReport_blankDate(t *testing.T) {
	for _, date := range blanksAnd("") {
		requireDateRefused(t, date, installment.ErrEmptyDate, "installment: date is empty")
	}
}

func TestDailyReport_malformedDate(t *testing.T) {
	for _, date := range []string{
		"x", "2024", "2024-01", "20240115", "2024/01/15", "2024.01.15", "15.01.2024", "15-01-2024",
		"2024-1-15", "2024-01-5", "24-01-15", "02024-01-15", "-024-01-15", "2024-01-15T00:00:00Z", "2024-01-15 00:00",
		" 2024-01-15", "2024-01-15 ", "2024-01-15\n", "２０２４-01-15", "2024‐01‐15", "2024-01-1\x00",
		// Days and months that no calendar has.
		"2024-00-15", "2024-13-15", "2024-01-00", "2024-01-32", "2024-04-31", "2023-02-29", "1900-02-29",
	} {
		requireDateRefused(t, date, installment.ErrInvalidDate,
			"installment: date must be a real date in the form YYYY-MM-DD")
	}
}

// Whether there is a report for a date, a future one included, is left to
// the bank.
func TestDailyReport_dateSent(t *testing.T) {
	for _, date := range []string{"2024-01-15", "2024-02-29", "2000-02-29", "2024-01-01", "2024-12-31", "2999-01-31"} {
		sent, err := send(t, dailyReport(t, date))
		require.NotErrorIs(t, err, installment.ErrInvalidDate, "%q", date)
		require.NotErrorIs(t, err, installment.ErrEmptyDate, "%q", date)
		require.Len(t, sent, 1)
		require.JSONEq(t, `{"date":"`+date+`"}`, string(sent[0]))
	}
}
