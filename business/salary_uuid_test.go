package business_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
)

// The expected values below are from the published corp-api spec (corp.yaml, as
// printed there). Each is a string with format uuid:
//
//	POST /ext/v1/payments/salary/registries                     idempotency-key  header, required   (lines 371-377)
//	GET  /ext/v1/payments/salary/registries/{id}/status         id               path, required     (lines 461-467)
//	POST /ext/v2/payments/salary/registries                     idempotency-key  header, required   (lines 517-523)
//	POST /ext/v2/payments/salary/registries/recipients/search   registryId       body, optional     (lines 2405-2407)
//
// The search answers 400 VALIDATION_ERROR for a registryId that is not a UUID
// (line 622). The spec sets no version or variant, so the shape is checked and
// the bits are not; the tables of valid and invalid UUIDs are in
// request_limits_test.go.

const (
	salaryKeyRefusal      = "Idempotency-Key must be a UUID"
	salaryIDRefusal       = "id must be a UUID"
	salaryRegistryRefusal = "registryId must be a UUID"
	salaryRecipientINN    = "3096889974"
)

// salaryUUIDCall is a call that takes one value the spec describes as a UUID.
// do puts v there and fills everything else with values that pass.
type salaryUUIDCall struct {
	name string
	do   func(p *limitsProbe, v string) error
	// field is what the refusal names.
	field string
	// sent checks the one request that reached the server for a valid v.
	sent func(t *testing.T, r seenRequest, v string)
}

func salaryUUIDCalls() []salaryUUIDCall {
	return []salaryUUIDCall{
		{"CreateSalaryRegistry key", func(p *limitsProbe, v string) error {
			_, err := p.c.CreateSalaryRegistry(context.Background(), v, &business.CreateSalaryRegistryRequest{
				Recipients: business.SalaryRecipients{salaryRecipient(100)},
			})

			return err
		}, salaryKeyRefusal, func(t *testing.T, r seenRequest, v string) {
			t.Helper()
			assert.Equal(t, http.MethodPost, r.method)
			assert.Equal(t, "/ext/v1/payments/salary/registries", r.path)
			assert.Equal(t, []string{v}, r.header.Values("Idempotency-Key"))
		}},
		{"SubmitSalaryRegistryBatch key", func(p *limitsProbe, v string) error {
			_, err := p.c.SubmitSalaryRegistryBatch(context.Background(), v, &business.SubmitSalaryRegistryBatchRequest{
				RegistryReference: "salary-2026-09-001", // required since #399
				Recipients:        business.SalaryRecipients{salaryRecipient(100)},
			})

			return err
		}, salaryKeyRefusal, func(t *testing.T, r seenRequest, v string) {
			t.Helper()
			assert.Equal(t, http.MethodPost, r.method)
			assert.Equal(t, "/ext/v2/payments/salary/registries", r.path)
			assert.Equal(t, []string{v}, r.header.Values("Idempotency-Key"))
		}},
		{"SalaryRegistryStatus id", func(p *limitsProbe, v string) error {
			_, err := p.c.SalaryRegistryStatus(context.Background(), v)

			return err
		}, salaryIDRefusal, func(t *testing.T, r seenRequest, v string) {
			t.Helper()
			assert.Equal(t, http.MethodGet, r.method)
			assert.Equal(t, "/ext/v1/payments/salary/registries/"+v+"/status", r.path)
		}},
		{"SearchSalaryRegistryRecipients registryId", func(p *limitsProbe, v string) error {
			_, err := p.c.SearchSalaryRegistryRecipients(context.Background(), &business.SearchSalaryRegistryRecipientRequest{
				RegistryID: v, RegistryReference: "salary-2026-09-001", INN: salaryRecipientINN,
			})

			return err
		}, salaryRegistryRefusal, func(t *testing.T, r seenRequest, v string) {
			t.Helper()
			assert.Equal(t, http.MethodPost, r.method)
			assert.Equal(t, "/ext/v2/payments/salary/registries/recipients/search", r.path)
			assert.JSONEq(t, `{"registryId":"`+v+`","registryReference":"salary-2026-09-001","inn":"`+salaryRecipientINN+`"}`,
				string(r.body))
		}},
	}
}

// isKeyCall tells the two calls whose value is the Idempotency-Key header.
func (c salaryUUIDCall) isKeyCall() bool { return strings.HasSuffix(c.name, " key") }

func TestSalaryUUID_validIsSentAsGiven(t *testing.T) {
	for _, call := range salaryUUIDCalls() {
		t.Run(call.name, func(t *testing.T) {
			for name, v := range validUUIDs {
				t.Run(name, func(t *testing.T) {
					p := newLimitsProbe(t)
					require.NoError(t, call.do(p, v))
					call.sent(t, p.requireOneRequest(t), v)
				})
			}
		})
	}
}

func TestSalaryUUID_invalidIsRefused(t *testing.T) {
	for _, call := range salaryUUIDCalls() {
		t.Run(call.name, func(t *testing.T) {
			for name, v := range invalidUUIDs {
				if v == "" {
					// An empty value is its own case, see below.
					continue
				}
				t.Run(name, func(t *testing.T) {
					p := newLimitsProbe(t)
					p.requireRefusal(t, call.do(p, v), call.field)
				})
			}
		})
	}
}

// Values with path or query characters are not UUIDs either.
func TestSalaryRegistryStatus_pathCharactersAreRefused(t *testing.T) {
	for name, v := range map[string]string{
		"dot dot":           "..",
		"dot dot slash":     "../accounts",
		"encoded dot dot":   "%2e%2e",
		"encoded slash, 36": "123e4567-e89b-12d3-a456-4266141%2f00",
		"hash, 36":          "123e4567-e89b-12d3-a456-4266141740#0",
		"query mark, 36":    "123e4567-e89b-12d3-a456-4266141740?0",
		"status suffix":     uuidLower + "/status",
		"two ids":           uuidLower + "/" + uuidOther,
	} {
		t.Run(name, func(t *testing.T) {
			p := newLimitsProbe(t)
			_, err := p.c.SalaryRegistryStatus(t.Context(), v)
			p.requireRefusal(t, err, salaryIDRefusal)
		})
	}
}

// An empty key keeps the error it had: the sentinel for a missing key, not the
// new refusal. An empty id of the status call is not a UUID. An empty registryId
// of the search is not sent, since the spec lets registryReference stand
// instead.
func TestSalaryUUID_emptyValue(t *testing.T) {
	for _, call := range salaryUUIDCalls() {
		t.Run(call.name, func(t *testing.T) {
			p := newLimitsProbe(t)
			err := call.do(p, "")
			switch {
			case call.isKeyCall():
				require.ErrorIs(t, err, business.ErrIdempotencyKeyRequired)
				assert.NotErrorIs(t, err, business.ErrInvalidRequest)
				assert.EqualError(t, err, "business: Idempotency-Key is required")
				p.requireNothingSent(t)
			case call.field == salaryIDRefusal:
				p.requireRefusal(t, err, salaryIDRefusal)
			default:
				require.NoError(t, err)
				assert.JSONEq(t, `{"registryReference":"salary-2026-09-001","inn":"`+salaryRecipientINN+`"}`,
					string(p.requireOneRequest(t).body))
			}
		})
	}
}

// The order of checks of the two key calls: a nil request, then an empty key,
// then the key, then the other fields. A key that is not a UUID is therefore
// reported before the size of the batch and before an amount.
func TestSalaryKeyCalls_orderOfChecks(t *testing.T) {
	type keyCall struct {
		name  string
		do    func(p *limitsProbe, key string, rs business.SalaryRecipients) error
		nilIn func(p *limitsProbe, key string) error
	}
	calls := []keyCall{
		{"CreateSalaryRegistry", func(p *limitsProbe, key string, rs business.SalaryRecipients) error {
			_, err := p.c.CreateSalaryRegistry(context.Background(), key,
				&business.CreateSalaryRegistryRequest{Recipients: rs})

			return err
		}, func(p *limitsProbe, key string) error {
			_, err := p.c.CreateSalaryRegistry(context.Background(), key, nil)

			return err
		}},
		{"SubmitSalaryRegistryBatch", func(p *limitsProbe, key string, rs business.SalaryRecipients) error {
			_, err := p.c.SubmitSalaryRegistryBatch(context.Background(), key,
				&business.SubmitSalaryRegistryBatchRequest{Recipients: rs})

			return err
		}, func(p *limitsProbe, key string) error {
			_, err := p.c.SubmitSalaryRegistryBatch(context.Background(), key, nil)

			return err
		}},
	}
	for _, call := range calls {
		t.Run(call.name, func(t *testing.T) {
			t.Run("nil request before a bad key", func(t *testing.T) {
				p := newLimitsProbe(t)
				err := call.nilIn(p, "not a uuid")
				require.ErrorIs(t, err, business.ErrNilRequest)
				assert.NotErrorIs(t, err, business.ErrInvalidRequest)
				p.requireNothingSent(t)
			})
			t.Run("nil request before an empty key", func(t *testing.T) {
				p := newLimitsProbe(t)
				err := call.nilIn(p, "")
				require.ErrorIs(t, err, business.ErrNilRequest)
				assert.NotErrorIs(t, err, business.ErrIdempotencyKeyRequired)
				p.requireNothingSent(t)
			})
			t.Run("empty key before a bad amount", func(t *testing.T) {
				p := newLimitsProbe(t)
				err := call.do(p, "", business.SalaryRecipients{salaryRecipient(0)})
				require.ErrorIs(t, err, business.ErrIdempotencyKeyRequired)
				p.requireNothingSent(t)
			})
			t.Run("bad key before a bad amount", func(t *testing.T) {
				p := newLimitsProbe(t)
				err := call.do(p, "not a uuid", business.SalaryRecipients{salaryRecipient(0)})
				p.requireRefusal(t, err, salaryKeyRefusal)
			})
			t.Run("good key and a bad amount", func(t *testing.T) {
				p := newLimitsProbe(t)
				err := call.do(p, uuidLower, business.SalaryRecipients{salaryRecipient(1), salaryRecipient(0)})
				p.requireRefusal(t, err, "recipient 2: amount must be 1 to 10000000000 minor units")
			})
		})
	}

	// The size of a v2 batch is a different error and comes after the key.
	t.Run("SubmitSalaryRegistryBatch: bad key before the batch size", func(t *testing.T) {
		p := newLimitsProbe(t)
		err := calls[1].do(p, "not a uuid", nil)
		p.requireRefusal(t, err, salaryKeyRefusal)
		assert.NotErrorIs(t, err, business.ErrBatchSize)
	})
	t.Run("SubmitSalaryRegistryBatch: good key and an empty batch", func(t *testing.T) {
		p := newLimitsProbe(t)
		err := calls[1].do(p, uuidLower, nil)
		require.ErrorIs(t, err, business.ErrBatchSize)
		assert.NotErrorIs(t, err, business.ErrInvalidRequest)
		p.requireNothingSent(t)
	})
	// The v1 spec sets no limit on the list, so an empty one is sent.
	t.Run("CreateSalaryRegistry: good key and an empty list", func(t *testing.T) {
		p := newLimitsProbe(t)
		require.NoError(t, calls[0].do(p, uuidLower, nil))
		assert.Equal(t, []string{uuidLower}, p.requireOneRequest(t).header.Values("Idempotency-Key"))
	})
}

// The registryId of the search is looked at after the nil check, and whatever
// else the request holds is the bank's business.
func TestSearchSalaryRegistryRecipients_registryIDOrderOfChecks(t *testing.T) {
	t.Run("nil request", func(t *testing.T) {
		p := newLimitsProbe(t)
		_, err := p.c.SearchSalaryRegistryRecipients(t.Context(), nil)
		require.ErrorIs(t, err, business.ErrNilRequest)
		assert.NotErrorIs(t, err, business.ErrInvalidRequest)
		p.requireNothingSent(t)
	})
	t.Run("a bad id is refused even when the reference is good", func(t *testing.T) {
		p := newLimitsProbe(t)
		_, err := p.c.SearchSalaryRegistryRecipients(t.Context(),
			&business.SearchSalaryRegistryRecipientRequest{RegistryID: "bad", RegistryReference: "ref-1", INN: salaryRecipientINN})
		p.requireRefusal(t, err, salaryRegistryRefusal)
	})
	t.Run("a good id with no other field is sent: the bank validates the rest", func(t *testing.T) {
		p := newLimitsProbe(t)
		_, err := p.c.SearchSalaryRegistryRecipients(t.Context(),
			&business.SearchSalaryRegistryRecipientRequest{RegistryID: uuidLower})
		require.NoError(t, err)
		assert.JSONEq(t, `{"registryId":"`+uuidLower+`"}`, string(p.requireOneRequest(t).body))
	})
	t.Run("no id and no reference is sent: the bank validates the combination", func(t *testing.T) {
		p := newLimitsProbe(t)
		_, err := p.c.SearchSalaryRegistryRecipients(t.Context(),
			&business.SearchSalaryRegistryRecipientRequest{INN: salaryRecipientINN})
		require.NoError(t, err)
		assert.JSONEq(t, `{"inn":"`+salaryRecipientINN+`"}`, string(p.requireOneRequest(t).body))
	})
}

// The refusal names the field, never the value, and never anything else the
// request holds: a recipient row carries a name, a tax id and an IBAN.
func TestSalaryUUID_refusalNeverCarriesTheValue(t *testing.T) {
	const bad = "zzzzzzzz-zzzz-zzzz-zzzz-zzzzzzzzzzzz"
	for _, call := range salaryUUIDCalls() {
		t.Run(call.name, func(t *testing.T) {
			p := newLimitsProbe(t)
			err := call.do(p, bad)
			require.ErrorIs(t, err, business.ErrInvalidRequest)
			for _, text := range formsOf(err) {
				assert.NotContains(t, text, "zzzz")
				assert.NotContains(t, text, salaryRecipientINN)
				assert.NotContains(t, text, "Петренко")
				assert.NotContains(t, text, "UA2132")
				assert.NotContains(t, text, "salary-2026-09-001")
			}
		})
	}
	t.Run("the other value of a request that has two", func(t *testing.T) {
		p := newLimitsProbe(t)
		_, err := p.c.SearchSalaryRegistryRecipients(t.Context(),
			&business.SearchSalaryRegistryRecipientRequest{RegistryID: bad, RegistryReference: uuidLower})
		require.ErrorIs(t, err, business.ErrInvalidRequest)
		for _, text := range formsOf(err) {
			assert.NotContains(t, text, "zzzz")
			assert.NotContains(t, text, "123e4567")
		}
	})
	t.Run("a non-ASCII value", func(t *testing.T) {
		const wide = "ψψψψψψψψ-ψψψψ-ψψψψ-ψψψψ-ψψψψψψψψψψψψ"
		for _, call := range salaryUUIDCalls() {
			p := newLimitsProbe(t)
			err := call.do(p, wide)
			require.ErrorIs(t, err, business.ErrInvalidRequest)
			for _, text := range formsOf(err) {
				assert.NotContains(t, text, "ψ")
			}
		}
	})
}

// The refusal is wrapped with %w: the sentinel stays reachable through a
// caller's own wrapping, and it is not an API error.
func TestSalaryUUID_refusalWrapsSentinel(t *testing.T) {
	for _, call := range salaryUUIDCalls() {
		t.Run(call.name, func(t *testing.T) {
			p := newLimitsProbe(t)
			err := call.do(p, "bad")
			wrapped := fmt.Errorf("loading a registry: %w", err)
			assert.True(t, errors.Is(wrapped, business.ErrInvalidRequest))
			assert.NotErrorIs(t, err, business.ErrNilRequest)
			assert.NotErrorIs(t, err, business.ErrIdempotencyKeyRequired)
		})
	}
}

// The SDK's own key generator makes what the two calls accept, every time.
func TestSalaryKeyCalls_acceptGeneratedKeys(t *testing.T) {
	for _, call := range salaryUUIDCalls() {
		if !call.isKeyCall() {
			continue
		}
		t.Run(call.name, func(t *testing.T) {
			p := newLimitsProbe(t)
			const n = 200
			for range n {
				key, err := business.NewIdempotencyKey()
				require.NoError(t, err)
				// The key is not printed on failure.
				require.NoError(t, call.do(p, key))
			}
			assert.Len(t, p.sent(), n)
		})
	}
}
