# Read a statement in the correct currency

Get account IDs and currencies from `personal.Client.ClientInfo`. Use
`personal.Client.TransactionsRange` for a slice or `personal.Client.TransactionsRangeIter`
to stream. Both give the newest transaction first. Check the iterator error on each
iteration. A late error can follow valid rows. A `to` before `from` is
`bank.ErrInvalidTimeRange`.

The SDK uses 31-day windows and drains full 500-row pages. The bank's
31 days + 1 hour limit is exact and does not depend on summer time (monobank
support, December 2026). If a full page shares one timestamp, handle
`bank.ErrStatementOverflow` as incomplete data. The SDK cannot
page past that second safely. See [limits](limits.md) when budgeting time.

A row's currencyCode identifies the operation currency in observed responses.
Amount and balance belong to the account. Use `bank.Transactions.SetAccountCurrency`
on a slice or `bank.Transaction.SetAccountCurrency` on each streamed row.
An account returned under restricted corporate permissions can lack a balance.
Check HasBalance before interpreting zero.

<!-- example: personal -->
```go
package skill_test

import (
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func TestStatement(t *testing.T) {
	s := monobanktest.NewServer(t)
	s.Handle("GET", "/personal/client-info", monobanktest.JSON(
		`{"clientId":"demo-client","accounts":[{"id":"demo","currencyCode":980,"balance":5000}]}`))
	s.Handle("GET", "/personal/statement/demo/1700000000/1700003600", monobanktest.JSON(
		`[{"id":"tx","time":1700000100,"amount":-4100,"operationAmount":-100,"currencyCode":840}]`))

	c := personal.New("fake", s.Option())
	defer c.Close()
	info, err := c.ClientInfo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Accounts) != 1 {
		t.Fatal("expected one account")
	}
	account := info.Accounts[0]
	from := time.Unix(1700000000, 0)
	rows, err := c.TransactionsRange(t.Context(), account.AccountID, from, from.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	rows.SetAccountCurrency(account.Currency)
	if len(rows) != 1 || rows[0].Amount.Code != currency.UAH || rows[0].OperationAmount.Code != currency.USD {
		t.Fatal("expected a USD purchase on a UAH account")
	}
}
```

## Public data

Cache rates for at least five minutes. `bank.Rates.Convert` uses the row of the
pair in either direction, else converts through UAH, which is an estimate and not a bank rate;
`bank.Rates.Pair` tells whether the row exists. Handle `bank.ErrNoRate` when no suitable rate
exists.

Public jars use undocumented endpoints. `jar.ParseShareLink` takes the short ID out of
a link such as `https://send.monobank.ua/jar/<id>`; `jar.Client.ByShortID` refuses a
whole link. Resolve the short ID once and reuse the long ID for refreshes. In the short answer check
`HasJarAmount` of `jar.SendInfo` before reading a zero balance as an empty jar. A short
lookup error code 7014 can also mean a temporary failure.
For fundraising, `jar.PayLink` builds a donation link with an amount and a comment locally.
Verify incoming funds on the owner's side. For merchant checkout use [acquiring](webhooks.md).
