package site_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// region: accounts
// printAccounts shows the type and the balance of every account and jar.
func printAccounts(ctx context.Context, w io.Writer, client *personal.Client) error {
	info, err := client.ClientInfo(ctx)
	if err != nil {
		return err
	}
	for _, account := range info.Accounts {
		fmt.Fprintln(w, account.Type, account.Balance)
	}
	for _, jar := range info.Jars {
		fmt.Fprintln(w, "jar", jar.Title, jar.Balance)
	}
	return nil
}

// endregion

// region: spent
// spent adds up the money that left the account since from.
func spent(ctx context.Context, client *personal.Client, account bank.Account, from time.Time) (money.Money, error) {
	total := money.New(0, account.Currency)
	for tx, err := range client.TransactionsRangeIter(ctx, account.AccountID, from, time.Time{}) {
		if err != nil {
			return total, err // the total is not complete
		}
		tx.SetAccountCurrency(account.Currency) // a row does not name it
		if tx.Amount.Minor >= 0 {
			continue
		}
		if total, err = total.Sub(tx.Amount); err != nil {
			return total, err
		}
	}
	return total, nil
}

// endregion

// region: limiter
// newPatientClient makes a client that waits for its turn instead of
// getting 429. Keep one such client for one kind of request.
func newPatientClient(token string, opts ...monobank.Option) *personal.Client {
	limiter := monobank.NewLimiter(time.Minute, 1)
	return personal.New(token, append(opts, monobank.WithRateLimiter(limiter))...)
}

// endregion

func TestPersonal(t *testing.T) {
	s := monobanktest.NewServer(t)
	s.Handle("GET", "/personal/client-info", monobanktest.JSON(`{"clientId":"demo","accounts":[
		{"id":"uah","type":"black","currencyCode":980,"balance":12550}],
		"jars":[{"id":"jar","title":"Concert","currencyCode":980,"balance":500000}]}`))
	s.HandlePrefix("GET", "/personal/statement/uah/", monobanktest.JSON(`[
		{"id":"3","time":`+nowUnix()+`,"amount":-4100,"operationAmount":-100,"currencyCode":840},
		{"id":"2","time":`+nowUnix()+`,"amount":100000,"operationAmount":100000,"currencyCode":980},
		{"id":"1","time":`+nowUnix()+`,"amount":-900,"operationAmount":-900,"currencyCode":980}]`))
	client := newPatientClient("fake", s.Option())
	defer client.Close()
	var out strings.Builder
	if err := printAccounts(t.Context(), &out, client); err != nil {
		t.Fatal(err)
	}
	if want := "black 125.50 UAH\njar Concert 5000.00 UAH\n"; out.String() != want {
		t.Fatalf("got %q", out.String())
	}

	// The limiter has no token left, and the deadline is before the next one.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := client.ClientInfo(ctx); !errors.Is(err, context.DeadlineExceeded) || !monobank.NotSent(err) {
		t.Fatal("expected a refusal before sending:", err)
	}

	plain := personal.New("fake", s.Option())
	defer plain.Close()
	account := bank.Account{AccountID: "uah", Currency: currency.UAH}
	total, err := spent(t.Context(), plain, account, time.Now().Add(-time.Hour))
	if err != nil || total != money.New(50_00, currency.UAH) {
		t.Fatal(total, err)
	}
}
