package statement

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// Page decodes the answer of a statement call. It refuses null instead of the
// array, which would end a walk as an empty window does.
//
// A row that cannot be read is left out, and [Page.Lost] says so: one that is
// no object, that lacks an id, a time or an amount, or of which one of these,
// another amount or the currency code cannot be read. 0 would look like data.
// Any other field of another JSON type reads as absent.
//
// The checks are here and not in [bank.Transactions], because that type also
// decodes webhooks and what callers store.
type Page struct {
	// Rows are the rows that could be read.
	Rows bank.Transactions

	lost    []lostRow
	dropped []lenient.Left
}

// lostRow is a row that cannot be read.
type lostRow struct {
	rowerr.Lost
	// raw tells the row from others.
	raw string
	// at is its time; without a readable one timed is false.
	at    epoch.Seconds
	timed bool
}

// UnmarshalJSON decodes the array.
func (p *Page) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		return nofield.Error("the statement is null, not a list of transactions")
	}
	*p = Page{}
	var rows []pageRow
	if lenient.Repeated(data, &p.Rows) != nil || json.Unmarshal(data, &rows) != nil || slices.ContainsFunc(rows, func(r pageRow) bool { return r.missing != "" }) {
		return p.oneByOne(data)
	}
	p.Rows = make(bank.Transactions, len(rows))
	for i := range rows {
		p.Rows[i] = rows[i].tx
	}

	return nil
}

// oneByOne decodes a page in which something does not fit.
func (p *Page) oneByOne(data []byte) error {
	var rows []json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil {
		return err
	}
	p.Rows = make(bank.Transactions, 0, len(rows))
	for i, raw := range rows {
		var good pageRow // most rows are
		if lenient.RepeatedInRow(raw, &good.tx) == nil && json.Unmarshal(raw, &good) == nil && good.missing == "" {
			p.Rows = append(p.Rows, good.tx)

			continue
		}
		tx, dropped, lost := readRow(raw)
		if lost != nil {
			lost.Index, lost.raw = i, string(raw)
			p.lost = append(p.lost, *lost)

			continue
		}
		for _, f := range dropped {
			p.dropped = append(p.dropped, lenient.Left{Path: append([]string{"[]"}, f.Path...), Raw: f.Raw})
		}
		p.Rows = append(p.Rows, tx)
	}

	return nil
}

// needed are the fields that cost the row when they cannot be read.
var needed = []string{"id", "time", "amount", "operationAmount", "currencyCode", "balance", "commissionRate", "cashbackAmount"}

// readRow decodes one row, and returns the optional fields that were left out,
// or why the row is lost.
func readRow(raw json.RawMessage) (tx bank.Transaction, dropped []lenient.Left, lost *lostRow) {
	if err := rowerr.NotObject(raw); err != nil {
		return tx, nil, &lostRow{Lost: rowerr.Lost{Err: err}}
	}
	if err := lenient.RepeatedInRow(raw, &tx); err != nil {
		lenient.Fill(raw, &tx) // for the time

		return bank.Transaction{}, nil, &lostRow{
			Lost: rowerr.Lost{Field: rowerr.FieldOf(err), Err: err}, at: tx.Time, timed: !tx.Time.IsZero(),
		}
	}
	in := lenient.IntoRow(&tx)
	if err := in.UnmarshalJSON(numericCurrency(raw)); err != nil {
		return tx, nil, &lostRow{Lost: rowerr.Lost{Err: err}}
	}
	missing := missingIn(raw)
	unreadable := func(name string) bool {
		return slices.ContainsFunc(in.Dropped(), func(f lenient.Left) bool { return f.Path[0] == name })
	}
	l := lostRow{at: tx.Time, timed: !tx.Time.IsZero()}
	at := slices.IndexFunc(needed, unreadable)
	switch {
	case missing != "":
		l.Field, l.Missing, l.Err = missing, true, errors.New("no "+missing)
	case at >= 0:
		l.Field, l.Err = needed[at], fmt.Errorf("%s cannot be read", needed[at])
	default:
		return tx, in.Dropped(), nil
	}

	return tx, nil, &l
}

// lostPrefix begins the error of every lost row.
var lostPrefix = bank.ErrStatementRowsUnreadable.Error() + ": "

// Lost is the error for the rows that are not in Rows, nil if there are none.
// It matches [bank.ErrStatementRowsUnreadable].
func (p *Page) Lost() error { return p.lostIn("") }

// lostIn is [Page.Lost] with the window of the page in the text, "" for none.
func (p *Page) lostIn(window string) error {
	if window != "" {
		window = " of " + window
	}
	lost := make([]rowerr.Lost, len(p.lost))
	for i := range p.lost {
		lost[i] = p.lost[i].Lost
	}

	return rowerr.New("", lost, lostPrefix, func(l rowerr.Lost) error {
		return fmt.Errorf("%w: row %d%s: %w", bank.ErrStatementRowsUnreadable, l.Index+1, window, l.Err)
	})
}

// LogValue and Format mask the page, which has the text of the lost rows.
func (Page) LogValue() slog.Value { return slog.StringValue(redact.Mask) }

// Format prints the mask for every verb.
func (p Page) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// Model and Dropped are for the reports of undocumented behaviour, see package
// undocopt.
func (p *Page) Model() any { return p }

// Dropped are the optional fields that were left out.
func (p *Page) Dropped() []lenient.Left { return p.dropped }

// standInMark starts the ID of a stand-in. No decoded text has it: it is not
// UTF-8, and encoding/json replaces such bytes.
const standInMark = "\xff"

// standIns returns a row for each lost one, so that [bank.DrainWindow] counts
// it and gives it in its place. The ID has the text of the row: the same row of
// the next page is equal to it, and no readable row is. One without a time, or
// with one outside the window from..to that was asked for, gets the end of the
// window: there it does not move the walk, and is not passed over. timed counts
// the rest.
func (p *Page) standIns(from, to time.Time) (rows bank.Transactions, timed int) {
	rows = make(bank.Transactions, len(p.lost))
	for i, l := range p.lost {
		rows[i] = bank.Transaction{ID: standInMark + l.raw, Time: epoch.NewSeconds(to)}
		if at := l.at.Unix(); l.timed && from.Unix() <= at && at <= to.Unix() {
			rows[i].Time = l.at
			timed++
		}
	}

	return rows, timed
}

// pageRow is a row and the first field it cannot do without that is absent
// or null, "" for none. An empty id is a value: the walk can tell such rows.
type pageRow struct {
	tx      bank.Transaction
	missing string
}

// numericCurrency turns the letters of a currency code into its number.
// [bank.Transaction] does not read them, because webhooks decode it too.
func numericCurrency(row json.RawMessage) json.RawMessage {
	const name = "currencyCode"
	var fields map[string]json.RawMessage
	var letters string
	if json.Unmarshal(row, &fields) != nil || json.Unmarshal(fields[name], &letters) != nil {
		return row
	}
	code, ok := currency.Parse(letters)
	if !ok {
		return row
	}
	fields[name] = json.RawMessage(strconv.Itoa(int(code)))
	out, err := json.Marshal(fields)
	if err != nil {
		return row
	}

	return out
}

func (r *pageRow) UnmarshalJSON(data []byte) error {
	r.missing = missingIn(data)

	return json.Unmarshal(data, &r.tx)
}

// missingIn names the first of the fields that a row cannot do without and
// this one lacks. A row that is no object has another error.
func missingIn(data []byte) string {
	var sent struct {
		ID     *json.RawMessage `json:"id"`
		Time   *json.RawMessage `json:"time"`
		Amount *json.RawMessage `json:"amount"`
	}
	if err := json.Unmarshal(data, &sent); err != nil {
		return ""
	}
	switch {
	case sent.ID == nil:
		return "id"
	case sent.Time == nil:
		return "time"
	case sent.Amount == nil:
		return "amount"
	}

	return ""
}
