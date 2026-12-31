// Command spending reads the statement of one account for a period and prints
// how much was spent in each group of merchant category codes (MCC).
//
// Usage:
//
//	MONO_TOKEN=xxx go run ./examples/spending 2026-11-01 2026-11-30
//
// Both days are included, in the time zone of this computer. The bank gives at
// most 31 days in one request and allows one request a minute, so a longer
// period is read in parts with a pause between them: two months take over a
// minute.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"slices"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func main() {
	token := os.Getenv("MONO_TOKEN")
	if token == "" || len(os.Args) != 3 {
		log.Fatal("usage: MONO_TOKEN=xxx spending FROM TO, two days as 2026-11-01")
	}
	from, to, err := period(os.Args[1], os.Args[2], time.Local)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	cli := personal.New(token)
	info, err := cli.ClientInfo(ctx)
	if err != nil {
		log.Fatal(err)
	}
	accounts := info.Accounts.ByCurrency(currency.UAH)
	if len(accounts) == 0 {
		log.Fatal("no account in hryvnias")
	}
	account := accounts[0]

	var spent []group
	for tx, err := range cli.TransactionsRangeIter(ctx, account.AccountID, from, to) {
		if row, ok := errors.AsType[*monobank.RowError](err); ok {
			log.Printf("the totals are not complete: %v", row)
			continue
		}
		if err != nil {
			log.Fatal(err)
		}
		// A row names only the currency of the operation.
		tx.SetAccountCurrency(account.Currency)
		if spent, err = add(spent, tx); err != nil {
			log.Fatal(err)
		}
	}
	slices.SortFunc(spent, func(a, b group) int { return cmp.Compare(b.total.Minor, a.total.Minor) })
	for _, g := range spent {
		fmt.Printf("%-16s %14s  %d\n", g.category, g.total, g.count)
	}
}

// group is the spending in one category.
type group struct {
	category mcc.Category
	total    money.Money
	count    int
}

// add counts tx if it is spending. All rows are of one account, so the totals
// have one currency; Add refuses to mix two. A refund by a shop is income in the
// statement and is not taken off here.
func add(groups []group, tx bank.Transaction) ([]group, error) {
	if tx.Amount.Minor >= 0 {
		return groups, nil
	}
	category := tx.MCCCode().Category()
	i := slices.IndexFunc(groups, func(g group) bool { return g.category == category })
	if i < 0 {
		return append(groups, group{category, tx.Amount.Neg(), 1}), nil
	}
	total, err := groups[i].total.Add(tx.Amount.Neg())
	if err != nil {
		return groups, err
	}
	groups[i].total = total
	groups[i].count++

	return groups, nil
}

// period is from the first second of one day to the last second of another.
func period(first, last string, zone *time.Location) (from, to time.Time, err error) {
	if from, err = time.ParseInLocation(time.DateOnly, first, zone); err != nil {
		return from, to, err
	}
	if to, err = time.ParseInLocation(time.DateOnly, last, zone); err != nil {
		return from, to, err
	}
	// Not 24 hours later: a day with a change of the clock is shorter or longer.
	return from, to.AddDate(0, 0, 1).Add(-time.Second), nil
}
