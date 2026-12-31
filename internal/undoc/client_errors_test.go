package undoc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// ofTheAnswer matches every text and number that spoiled writes.
var ofTheAnswer = regexp.MustCompile(`(?i)Zq\d{4}|7155\d{5}`)

// spoiled is a random variation of a decoded answer: values of other types,
// keys that no model has, keys in capitals, keys left out.
func spoiled(r *rand.Rand, v any) any {
	text := func() string { return fmt.Sprintf("Zq%06d", r.IntN(1_000_000)) }
	number := func(form string) json.Number { return json.Number(fmt.Sprintf(form, r.IntN(100_000))) }
	leaf := func() any {
		return []any{
			text(), number("7155%05d"), number("7155%05d.5"), number("-7155%05de3"), true, nil,
			map[string]any{text(): text()}, []any{text(), number("7155%05d"), map[string]any{"gender": text()}},
		}[r.IntN(8)]
	}
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range v {
			switch n := r.IntN(300); {
			case n < 25:
				out[k] = leaf()
			case n < 40:
				out[strings.ToUpper(k)] = spoiled(r, e)
			case n < 52: // left out
			default:
				out[k] = spoiled(r, e)
			}
		}
		if r.IntN(4) == 0 {
			out[text()] = leaf()
		}

		return out
	case []any:
		out := []any{}
		for _, e := range v {
			out = append(out, spoiled(r, e))
			if r.IntN(6) == 0 {
				out = append(out, leaf())
			}
		}

		return out
	case string:
		return text()
	default:
		if r.IntN(3) == 0 {
			return leaf()
		}

		return v
	}
}

// namedOnPurpose matches the ids that the errors of acquiring name, so that the
// operation or the row can be found or the id of another object be told from the
// one asked for, the time of a statement row for the same reason, the last status
// of a poll, and the status and the bank's message of a return that is not OK.
var namedOnPurpose = regexp.MustCompile(`the answer has (?:invoiceId|subscriptionId|qrId|keyId|externalPaymentId|cancelRef|id) [-.\w]+, but \w+ was asked for|the operation \([^)]*\)|\] \(\w+ [^)]*\)|of the row with time \d+|last status "[^"]*"|incomplete response: status [^;]*`)

// ofLaravel matches the methods of the clients that laravelmonobank has. It
// answers 502 for an error that unusable knows.
var ofLaravel = regexp.MustCompile(`^(personal|acquiring|business|installment)\.`)

// unusable reports whether err says that the bank's answer is at fault, by the
// errors that isBankError of laravelmonobank looks for.
func unusable(err error) bool {
	var (
		marked  interface{ UnusableAnswer() }
		refused *monobank.APIError
		inst    *installment.APIError
	)

	return errors.As(err, &marked) || errors.As(err, &refused) || errors.As(err, &inst) ||
		errors.Is(err, monobank.ErrEmptyResponse) || errors.Is(err, installment.ErrIncompleteResponse) ||
		errors.Is(err, business.ErrStatementOrder)
}

// TestClientCalls_SpoiledAnswers gives every method random answers with a
// status of success. The text of an error quotes nothing of the answer, and the
// error says that the answer is what could not be used.
func TestClientCalls_SpoiledAnswers(t *testing.T) {
	if testing.Short() {
		t.Skip("compares a table, one call after another")
	}
	csr := certificateRequest(t)
	failed := map[string]bool{}
	for round := range uint64(40) {
		r := rand.New(rand.NewPCG(7, round))
		for name, got := range callAll(t, csr, false, func(_ int, body string, status int) (int, string) {
			var v any
			dec := json.NewDecoder(strings.NewReader(enumValue.ReplaceAllString(body, "$1")))
			dec.UseNumber()
			if dec.Decode(&v) != nil {
				return status, body // there is no model to read it
			}
			b, _ := json.Marshal(spoiled(r, v))

			return status, string(b)
		}) {
			if got.failed == nil {
				continue
			}
			failed[name] = true
			assert.NotRegexp(t, ofTheAnswer, namedOnPurpose.ReplaceAllString(got.err, ""), name)
			ended := errors.Is(got.failed, context.Canceled) || errors.Is(got.failed, context.DeadlineExceeded)
			if ofLaravel.MatchString(name) && !ended && !unusable(got.failed) {
				t.Errorf("%s: %q (%T) does not say that the answer is at fault", name, got.err, got.failed)
			}
		}
	}
	assert.Greater(t, len(failed), 60, "the answers were hardly spoiled")
}
