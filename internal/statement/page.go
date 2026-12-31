package statement

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
)

// Page decodes the answer of a statement call. It refuses what would look
// like a statement without those rows: null instead of the array, which
// would end a walk as an empty window does, and a row without id, time or
// amount.
//
// An optional field of another JSON type reads as absent. An amount or a
// currency code that cannot be read costs its row, and [Page.Refused] says so:
// 0 would look like data. A row whose id or time cannot be read has no place in
// the walk, so it is an error of the whole page.
//
// The checks are here and not in [bank.Transactions], because that type also
// decodes webhooks and what callers store.
type Page struct {
	// Rows are the rows that could be read.
	Rows bank.Transactions
	// All has a stand-in for each other row too, for [Range]: the walk needs
	// their number and times.
	All bank.Transactions

	refused refusal
	dropped []lenient.Left
}

// UnmarshalJSON decodes the array. An error names the row, not what it holds.
func (p *Page) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		return nofield.Error("the statement is null, not a list of transactions")
	}
	*p = Page{}
	var rows []pageRow
	if err := json.Unmarshal(data, &rows); err != nil {
		return p.oneByOne(data, err)
	}
	out := make(bank.Transactions, len(rows))
	for i := range rows {
		if err := rows[i].check(i, len(rows)); err != nil {
			return err
		}
		out[i] = rows[i].tx
	}
	p.Rows, p.All = out, out

	return nil
}

// oneByOne decodes a page in which something does not fit, as err says.
func (p *Page) oneByOne(data []byte, err error) error {
	var rows []json.RawMessage
	if json.Unmarshal(data, &rows) != nil {
		return err
	}
	good, all := make(bank.Transactions, 0, len(rows)), make(bank.Transactions, 0, len(rows))
	var refused refusal
	var dropped []lenient.Left
	for i, raw := range rows {
		var row pageRow
		lost, err := row.read(raw)
		if err != nil {
			return wrongRow{fmt.Errorf("row %d of %d of the statement: %w", i+1, len(rows), err)}
		}
		if err := row.check(i, len(rows)); err != nil {
			return err
		}
		costly := ""
		for _, f := range lost {
			if name := f.Path[0]; costly == "" && slices.Contains(needed, name) {
				costly = name
			}
		}
		if costly != "" {
			one := refusedRow{at: row.tx.Time.Unix(), field: costly, index: i}
			refused = append(refused, one)
			all = append(all, one.standIn(row.tx))

			continue
		}
		for _, f := range lost {
			dropped = append(dropped, lenient.Left{Path: append([]string{"[]"}, f.Path...), Raw: f.Raw})
		}
		good, all = append(good, row.tx), append(all, row.tx)
	}
	p.Rows, p.All, p.refused, p.dropped = good, all, refused, dropped

	return nil
}

// needed are the fields that cost the row when they cannot be read.
var needed = []string{"amount", "operationAmount", "currencyCode", "balance", "commissionRate", "cashbackAmount"}

// Refused is the error for the rows that are not in Rows, nil if there are
// none. It matches [bank.ErrStatementRowsUnreadable].
func (p *Page) Refused() error { return p.refused.err() }

// Model and Dropped are for the reports of undocumented behaviour, see package
// undocopt.
func (p *Page) Model() any { return p }

// Dropped are the optional fields that were left out.
func (p *Page) Dropped() []lenient.Left { return p.dropped }

// refusal is the error for rows that cannot be read.
type refusal []refusedRow

type refusedRow struct {
	at    int64
	field string
	// index is the place in the page.
	index int
}

func (r refusal) err() error {
	if len(r) == 0 {
		return nil
	}

	return r
}

func (r refusal) Error() string {
	const shown = 3
	var b strings.Builder
	noun := "rows"
	if len(r) == 1 {
		noun = "row"
	}
	fmt.Fprintf(&b, "%v (%d %s): ", bank.ErrStatementRowsUnreadable, len(r), noun)
	for i, row := range r[:min(len(r), shown)] {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s of the row with time %d", row.field, row.at)
	}
	if len(r) > shown {
		b.WriteString(" and others")
	}

	return b.String()
}

// UnusableAnswer marks the error for laravelmonobank, see
// [jsonfield.Unusable].
func (r refusal) UnusableAnswer() {}

func (r refusal) Unwrap() error { return bank.ErrStatementRowsUnreadable }

// FieldAt is the first of the fields, for a report.
func (r refusal) FieldAt() (path string, missing bool) {
	return fmt.Sprintf("[%d].%s", r[0].index, r[0].field), false
}

// standInMark starts the Description of a stand-in. No decoded text has it: it
// is not UTF-8, and encoding/json replaces such bytes.
const standInMark = "\xff"

// standIn has what [bank.DrainWindow] tells the row by. The field stands in the
// Description, so the same row of the next page is equal to it.
func (r refusedRow) standIn(tx bank.Transaction) bank.Transaction {
	return bank.Transaction{ID: tx.ID, Time: tx.Time, Description: standInMark + r.field}
}

// standsFor returns the row that tx stands in for, if it does.
func standsFor(tx *bank.Transaction) (row refusedRow, ok bool) {
	field, ok := strings.CutPrefix(tx.Description, standInMark)

	return refusedRow{at: tx.Time.Unix(), field: field}, ok
}

// wrongRow is an error that says where the fault is and shows no value, so
// package jsonfield leaves it as it is.
type wrongRow struct{ error }

func (e wrongRow) Unwrap() error { return e.error }
func (wrongRow) Explained()      {}

// missingField is the error of a row that lacks a field, which it names.
type missingField struct{ name, text string }

func (e missingField) Error() string { return e.text }

// MissingField is the field's path in the answer, for a report of
// undocumented behaviour.
func (e missingField) MissingField() string { return "[]." + e.name }

// NamesField tells package jsonfield that the text says where the fault is
// and shows no value.
func (missingField) NamesField() {}

// pageRow is a row and the first field it cannot do without that is absent
// or null, "" for none. An empty id is a value: the walk can tell such rows.
type pageRow struct {
	tx      bank.Transaction
	missing string
}

// check returns an error for a field that the row lacks. i is its place among
// the n rows.
func (r *pageRow) check(i, n int) error {
	if r.missing == "" {
		return nil
	}

	return missingField{r.missing, fmt.Sprintf("row %d of %d of the statement has no %s", i+1, n, r.missing)}
}

// read decodes a row of which some fields may not fit, and returns those. id
// and time have to.
func (r *pageRow) read(data json.RawMessage) ([]lenient.Left, error) {
	if json.Unmarshal(data, r) == nil {
		return nil, nil
	}
	data = numericCurrency(data)
	var tx bank.Transaction
	in := lenient.Into(&tx, "id", "time")
	if err := in.UnmarshalJSON(data); err != nil {
		return nil, err
	}
	*r = pageRow{tx: tx, missing: missingIn(data)}

	return in.Dropped(), nil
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
