package business

import (
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The published corp-api spec names the field state in GetPaymentStateResponse
// and status in SalaryRegistryStatusResponse. Neither schema has a "required"
// list, and neither says that the field can be absent.

// stateCall is a call made to learn a state. do returns that state and
// whether there was a result at all.
type stateCall struct {
	name, field string
	values      []string // the enum of the spec
	do          func(t *testing.T, c *Client) (state string, got bool, err error)
}

func stateCalls() []stateCall {
	payment := []string{"DRAFT", "DECLINED", "IN_STATEMENT"}
	paymentResult := func(out *PaymentState, err error) (string, bool, error) {
		if out == nil {
			return "", false, err
		}

		return string(out.State), true, err
	}

	return []stateCall{
		{"PaymentState", "state", payment, func(t *testing.T, c *Client) (string, bool, error) {
			return paymentResult(c.PaymentState(t.Context(), "pmt-7"))
		}},
		{"PaymentStateByReference", "state", payment, func(t *testing.T, c *Client) (string, bool, error) {
			return paymentResult(c.PaymentStateByReference(t.Context(), "ref-42"))
		}},
		{
			"SalaryRegistryStatus", "status",
			[]string{"SAVED", "IN_PROGRESS", "PREPARED", "CHANGE_REQUIRED", "FAILED", "SUCCEEDED"},
			func(t *testing.T, c *Client) (string, bool, error) {
				out, err := c.SalaryRegistryStatus(t.Context(), testRegistryID)
				if out == nil {
					return "", false, err
				}

				return string(out.Status), true, err
			},
		},
	}
}

func TestResponseWithoutStateIsAnError(t *testing.T) {
	// The field of the other schema does not stand in for the missing one.
	other := map[string]string{"state": "status", "status": "state"}
	for _, call := range stateCalls() {
		for _, body := range []string{
			`{}`, `null`, `{"` + call.field + `":""}`, `{"` + call.field + `":null}`,
			`{"id":"BODY-MARK"}`, `{"` + other[call.field] + `":"BODY-MARK"}`,
			`{"updatedAt":"2026-08-15T11:45:00Z","declineReason":"BODY-MARK"}`,
			`{"` + call.field + `":" "}`, `{"` + call.field + `":"\t\r\n"}`,
			"{\"" + call.field + "\":\"\u00a0\u3000\"}", `{"id":"BODY-MARK","` + call.field + `":"  "}`,
		} {
			t.Run(call.name+"/"+body, func(t *testing.T) {
				_, got, err := call.do(t, clientAnswering(t, body))
				require.ErrorIs(t, err, monobank.ErrEmptyResponse)
				if body == "null" {
					assert.ErrorContains(t, err, "the answer is null")
				} else {
					assert.EqualError(t, err, "business: the response has no "+call.field)
				}
				assert.False(t, got, "no result comes with the error")
				var apiErr *monobank.APIError
				assert.NotErrorAs(t, err, &apiErr)
			})
		}
	}
}

func TestResponseStateOfAnotherTypeIsAnError(t *testing.T) {
	for _, call := range stateCalls() {
		for _, value := range []string{`987654321`, `true`, `["BODY-MARK"]`, `{"BODY-MARK":1}`} {
			t.Run(call.name+"/"+value, func(t *testing.T) {
				_, got, err := call.do(t, clientAnswering(t, `{"`+call.field+`":`+value+`}`))
				require.ErrorContains(t, err, "decode response")
				assert.False(t, got)
				assert.NotContains(t, err.Error(), "987654321")
				assert.NotContains(t, err.Error(), "BODY-MARK")
			})
		}
	}
}

// Only the state is needed: the id of the payment, updatedAt and
// declineReason stay optional. A state the spec does not name is one, and
// spaces around it are kept.
func TestResponseWithOnlyAStateIsAccepted(t *testing.T) {
	for _, call := range stateCalls() {
		for _, want := range append(call.values, "SOME_FUTURE_STATE", " IN_STATEMENT ") {
			t.Run(call.name+"/"+want, func(t *testing.T) {
				state, got, err := call.do(t, clientAnswering(t, `{"`+call.field+`":"`+want+`"}`))
				require.NoError(t, err)
				assert.True(t, got)
				assert.Equal(t, want, state)
			})
		}
	}
}

func TestBlankRegistryReferenceIsRefused(t *testing.T) {
	calls := map[string]func(t *testing.T, c *Client, reference string) error{
		"SubmitSalaryRegistryBatch": func(t *testing.T, c *Client, reference string) error {
			in := validBatch()
			in.RegistryReference = reference
			_, err := c.SubmitSalaryRegistryBatch(t.Context(), testSalaryKey, &in)

			return err
		},
		"FinalizeSalaryRegistry": func(t *testing.T, c *Client, reference string) error {
			return c.FinalizeSalaryRegistry(t.Context(), reference)
		},
	}
	for name, call := range calls {
		do := func(t *testing.T, reference string) (bodies []string, err error) {
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				bodies = append(bodies, string(body))
				_, _ = w.Write([]byte(`{"id":"id-1"}`))
			})

			return bodies, call(t, c, reference)
		}
		for what, blank := range map[string]string{
			"empty": "", "space": " ", "spaces": "   ", "tab and line break": "\t\r\n",
			"no-break space": "\u00a0", "ideographic space": "\u3000",
		} {
			t.Run(name+"/"+what, func(t *testing.T) {
				bodies, err := do(t, blank)
				require.ErrorIs(t, err, ErrEmptyRegistryReference)
				assert.Empty(t, bodies, "no request is made")
			})
		}
		// The check does not change what is sent.
		t.Run(name+"/spaces around are kept", func(t *testing.T) {
			bodies, err := do(t, " salary 1 ")
			require.NoError(t, err)
			require.Len(t, bodies, 1)
			assert.Contains(t, bodies[0], `"registryReference":" salary 1 "`)
		})
	}
}
