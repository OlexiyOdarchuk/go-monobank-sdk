package webhook

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// ErrUnknownType is returned from [Parse] when the top-level "type"
// field of the payload is not in the known list of Type* constants.
// This is not a verification error — the payload is authentic, its
// type just is not represented in the SDK yet.
var ErrUnknownType = errors.New("unknown webhook type")

// Known webhook event types.
const (
	// TypeStatementItem is a single account-statement entry (the
	// only type Mono documents as of today).
	TypeStatementItem = "StatementItem"
)

// Response is the top-level Mono webhook payload.
type Response struct {
	Type string `json:"type"` // see the Type* constants
	Data Data   `json:"data"`
}

// Data is the webhook payload. For TypeStatementItem, Transaction
// holds the full transaction (as in /personal/statement) and
// AccountID is the id of the account it happened on.
//
// The event does not carry that account's currency, so
// Transaction.Amount and Balance may come with a zero Code
// ([bank.Transaction] says when); look the account up in
// client-info and call [bank.Transaction.SetAccountCurrency].
type Data struct {
	AccountID   string           `json:"account"`
	Transaction bank.Transaction `json:"statementItem"`
}

// Parse decodes the raw webhook body into a [Response]. If "type" is
// not in the known Type* constants, Response is still returned (with
// the parsed type) along with [ErrUnknownType]. The caller can then
// either ignore such events or handle them with generic code.
//
// A field that is absent or null is left at its zero value, so check that
// the id, the time, the amount and the currency came before acting on the
// event; [Handler] does. The final state of a payment, which has no "type",
// gives ErrUnknownType too: see [Options.OnPayment].
//
// A body in which an object, at any depth, has a key twice is an error: which
// of the two values the bank meant is not known. The names of the SDK's
// fields count as the same key in any letter case, as encoding/json matches
// them; any other key only when it is the same. The error names the field,
// and never a key the SDK does not know.
//
// Body-size: Parse does NOT enforce a maximum body size — it expects
// the caller to wrap r.Body in [http.MaxBytesReader] (or use
// [Handler], which sets a default of 1 MiB via
// Options.MaxBodyBytes). Without that, an attacker can send a
// gigabyte body and exhaust heap before json.Unmarshal returns.
func Parse(body []byte) (*Response, error) {
	v, err := decode(body)
	if err != nil && !errors.Is(err, ErrUnknownType) {
		return nil, err
	}
	if reason := repeatedKey(body); reason != "" {
		return nil, fmt.Errorf("decode webhook: %s", reason)
	}

	return v, err
}

// decode is Parse without the check for repeated keys: the last value stands.
func decode(body []byte) (*Response, error) {
	var v Response
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("decode webhook: %w", err)
	}
	switch v.Type {
	case TypeStatementItem:
		return &v, nil
	default:
		return &v, fmt.Errorf("%w: %q", ErrUnknownType, v.Type)
	}
}
