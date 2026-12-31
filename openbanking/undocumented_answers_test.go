package openbanking

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// A row of another type is a mismatch, which has a report, and one without a
// field a warn that the field was missing.
func TestUndocumented_unreadableRows(t *testing.T) {
	accounts := func(c *Client) error {
		_, err := c.Accounts(t.Context(), AccountsOptions{AccountOptions: AccountOptions{ConsentID: "c1"}})

		return err
	}
	for body, tc := range map[string]struct {
		call    func(*Client) error
		path    string
		missing bool
	}{
		`{"account":{},"transactions":{"booked":[7]}}`: {func(c *Client) error { _, err := c.Transactions(t.Context(), "a", statementOptions()); return err }, "transactions.booked[]", false},
		`{"account":{},"balances":[7]}`: {func(c *Client) error {
			_, err := c.Balances(t.Context(), "a", AccountOptions{ConsentID: "c1"})
			return err
		}, "balances[]", false},
		`{"accounts":[7]}`:                                  {accounts, "accounts[]", false},
		`{"accounts":[{"iban":"MARK"}]}`:                    {accounts, "accounts[].resourceId", true},
		`{"accounts":[{"resourceId":"a","balances":[{}]}]}`: {accounts, "accounts[].balances[].balanceAmount", true},
		`{"accounts":[{"resourceId":"a","balances":7}]}`:    {accounts, "accounts[].balances", false},
	} {
		undoc.ResetForTests()
		var reports []string
		stop, ok := undoc.Capture(func(r *undoc.Report) { reports = append(reports, string(r.JSON())) })
		require.True(t, ok)
		var log strings.Builder
		cli, _ := newTestClient(t, jsonHandler(http.StatusOK, body), monobank.WithLogger(slog.New(slog.NewTextHandler(&log, nil))))
		require.Error(t, tc.call(cli), body)
		stop()
		undoc.ResetForTests()
		assert.NotContains(t, log.String(), "MARK")
		assert.Equal(t, 1, strings.Count(log.String(), "undocumented API behaviour"), "%s: %s", body, log.String())
		if tc.missing {
			assert.Contains(t, log.String(), ", and "+tc.path+" was missing", body)
			assert.Empty(t, reports, body)

			continue
		}
		assert.NotContains(t, log.String(), "was missing", body)
		require.Len(t, reports, 1, body)
		assert.Contains(t, reports[0], `"path":"`+tc.path+`"`, body)
	}
}
