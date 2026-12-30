package business

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The id is a property of CreatePaymentResponse, SalaryRegistryCreatedResponse
// and SalaryRegistryBatchAcceptedResponse in the published corp-api spec. No
// schema of a payment or a salary registry answer has a "required" list, so
// its absence there says nothing about the id.

const testRegistryReference = "salary-2026-09-acme-001"

// idCall is a call whose answer carries the id of what it made. do returns
// the id and whether there was a result at all.
type idCall struct {
	name string
	do   func(t *testing.T, c *Client) (id string, got bool, err error)
}

func idCalls() []idCall {
	return []idCall{
		{"PreparePayment", func(t *testing.T, c *Client) (string, bool, error) {
			out, err := c.PreparePayment(t.Context(), testSalaryKey,
				&PaymentRequest{
					SenderIBAN: "UA-from", Receiver: PaymentReceiver{IBAN: "UA-to", EDRPOU: "123", Name: "X"},
					Destination: "test payment", Amount: 100,
				})
			if out == nil {
				return "", false, err
			}

			return out.ID, true, err
		}},
		{"CreateSalaryRegistry", func(t *testing.T, c *Client) (string, bool, error) {
			out, err := c.CreateSalaryRegistry(t.Context(), testSalaryKey,
				&CreateSalaryRegistryRequest{Recipients: SalaryRecipients{{Amount: 1}}})
			if out == nil {
				return "", false, err
			}

			return out.ID, true, err
		}},
		{"SubmitSalaryRegistryBatch", func(t *testing.T, c *Client) (string, bool, error) {
			out, err := c.SubmitSalaryRegistryBatch(t.Context(), testSalaryKey, &SubmitSalaryRegistryBatchRequest{
				RegistryReference: testRegistryReference, Recipients: SalaryRecipients{{Amount: 1}},
			})
			if out == nil {
				return "", false, err
			}

			return out.ID, true, err
		}},
	}
}

func clientAnswering(t *testing.T, body string) *Client {
	t.Helper()
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})

	return c
}

func TestResponseWithoutIDIsAnError(t *testing.T) {
	bodies := []string{
		`{}`, `null`, `{"id":""}`, `{"id":null}`, `{"state":"BODY-MARK"}`, `{"id":"","state":"BODY-MARK"}`,
		`{"registryReference":"r","state":"API_LOADING"}`,
		`{"id":" "}`, `{"id":"\t\r\n"}`, "{\"id\":\"\u00a0\u3000\"}", `{"id":"  ","state":"BODY-MARK"}`,
	}
	for _, call := range idCalls() {
		for _, body := range bodies {
			t.Run(call.name+"/"+body, func(t *testing.T) {
				_, got, err := call.do(t, clientAnswering(t, body))
				require.ErrorIs(t, err, monobank.ErrEmptyResponse)
				assert.EqualError(t, err, "business: the response has no id")
				assert.False(t, got, "no result comes with the error")
				var apiErr *monobank.APIError
				assert.NotErrorAs(t, err, &apiErr)
			})
		}
	}
}

func TestResponseIDOfAnotherTypeIsAnError(t *testing.T) {
	for _, call := range idCalls() {
		for _, body := range []string{`{"id":987654321}`, `{"id":true}`, `{"id":["BODY-MARK"]}`, `["BODY-MARK"]`} {
			t.Run(call.name+"/"+body, func(t *testing.T) {
				_, got, err := call.do(t, clientAnswering(t, body))
				require.ErrorContains(t, err, "decode response")
				assert.False(t, got)
				assert.NotContains(t, err.Error(), "987654321")
				assert.NotContains(t, err.Error(), "BODY-MARK")
			})
		}
	}
}

// Only the id is needed to go on: the rest of the answer stays optional.
func TestResponseWithOnlyAnIDIsAccepted(t *testing.T) {
	for _, call := range idCalls() {
		t.Run(call.name, func(t *testing.T) {
			id, got, err := call.do(t, clientAnswering(t, `{"id":"id-1"}`))
			require.NoError(t, err)
			assert.True(t, got)
			assert.Equal(t, "id-1", id)
			// The check does not change what is returned.
			id, _, err = call.do(t, clientAnswering(t, `{"id":" id-1\t"}`))
			require.NoError(t, err)
			assert.Equal(t, " id-1\t", id)
		})
	}
}

// registryReference is in the "required" list of
// SubmitSalaryRegistryBatchRequest, as in that of FinalizeSalaryRegistryRequest.
func TestSubmitSalaryRegistryBatch_registryReference(t *testing.T) {
	submit := func(t *testing.T, key, reference string, rs SalaryRecipients) (requests int, err error) {
		t.Helper()
		c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			requests++
			_, _ = w.Write([]byte(`{"id":"id-1"}`))
		})
		_, err = c.SubmitSalaryRegistryBatch(t.Context(), key,
			&SubmitSalaryRegistryBatchRequest{RegistryReference: reference, Recipients: rs})

		return requests, err
	}
	one := SalaryRecipients{{Amount: 1}}

	t.Run("empty", func(t *testing.T) {
		requests, err := submit(t, testSalaryKey, "", one)
		require.ErrorIs(t, err, ErrEmptyRegistryReference)
		assert.Zero(t, requests)
	})
	t.Run("filled", func(t *testing.T) {
		requests, err := submit(t, testSalaryKey, testRegistryReference, one)
		require.NoError(t, err)
		assert.Equal(t, 1, requests)
	})
	// The checks that were there before keep their errors.
	t.Run("after the key", func(t *testing.T) {
		_, err := submit(t, strings.Repeat("x", 36), "", one)
		require.ErrorIs(t, err, ErrInvalidRequest)
		assert.NotErrorIs(t, err, ErrEmptyRegistryReference)
	})
	t.Run("after the batch size", func(t *testing.T) {
		_, err := submit(t, testSalaryKey, "", nil)
		require.ErrorIs(t, err, ErrBatchSize)
	})
	t.Run("after the amounts", func(t *testing.T) {
		_, err := submit(t, testSalaryKey, "", SalaryRecipients{{Amount: 0}})
		require.ErrorIs(t, err, ErrInvalidRequest)
	})
}
