package statement

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
)

// Page decodes the answer of a statement call. It refuses what would look
// like a statement without those rows: null instead of the array, which
// would end a walk as an empty window does, and a row without id, time or
// amount.
//
// The checks are here and not in [bank.Transactions], because that type also
// decodes webhooks and what callers store.
type Page struct{ Rows bank.Transactions }

// UnmarshalJSON decodes the array. An error names the row, not what it holds.
func (p *Page) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		return nofield.Error("the statement is null, not a list of transactions")
	}
	var rows []pageRow
	if err := json.Unmarshal(data, &rows); err != nil {
		return err
	}
	out := make(bank.Transactions, len(rows))
	for i := range rows {
		if rows[i].missing != "" {
			return missingField{rows[i].missing,
				fmt.Sprintf("row %d of %d of the statement has no %s", i+1, len(rows), rows[i].missing)}
		}
		out[i] = rows[i].tx
	}
	p.Rows = out

	return nil
}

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

func (r *pageRow) UnmarshalJSON(data []byte) error {
	var sent struct {
		ID     *json.RawMessage `json:"id"`
		Time   *json.RawMessage `json:"time"`
		Amount *json.RawMessage `json:"amount"`
	}
	if err := json.Unmarshal(data, &sent); err != nil {
		return err
	}
	switch {
	case sent.ID == nil:
		r.missing = "id"
	case sent.Time == nil:
		r.missing = "time"
	case sent.Amount == nil:
		r.missing = "amount"
	}

	return json.Unmarshal(data, &r.tx)
}
