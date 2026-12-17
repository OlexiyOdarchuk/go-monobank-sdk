package installment_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// Раніше NDS/ExtInitialSum були значеннями Money (структура), тож
// omitempty не діяв і в payload завжди летіло "nds":"0.00" —
// хибне ПДВ, якого продавець не задавав. Тепер вони вказівники.
func TestCreateAdditionalParams_omitsUnsetMoney(t *testing.T) {
	b, err := json.Marshal(installment.CreateAdditionalParams{SellerPhone: "+380501234567"})
	require.NoError(t, err)
	assert.NotContains(t, string(b), "nds")
	assert.NotContains(t, string(b), "ext_initial_sum")
}

func TestCreateAdditionalParams_includesSetMoney(t *testing.T) {
	nds := installment.NewMoney(0, 50) // 0.50
	init := installment.NewMoney(100, 0)
	b, err := json.Marshal(installment.CreateAdditionalParams{
		NDS:           &nds,
		ExtInitialSum: &init,
	})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"nds":0.50`)
	assert.Contains(t, string(b), `"ext_initial_sum":100.00`)
}

func TestReturnAdditionalParams_omitsUnsetNDS(t *testing.T) {
	b, err := json.Marshal(installment.ReturnAdditionalParams{})
	require.NoError(t, err)
	assert.Equal(t, "{}", string(b))
}

func TestOrderState_IsTerminal(t *testing.T) {
	assert.True(t, installment.StateSuccess.IsTerminal())
	assert.True(t, installment.StateFail.IsTerminal())
	assert.False(t, installment.StateInProcess.IsTerminal())
	assert.False(t, installment.OrderState("SOME_FUTURE_STATE").IsTerminal())

	assert.True(t, installment.StateSuccess.IsSuccess())
	assert.False(t, installment.StateFail.IsSuccess())
}

func TestParseCallback(t *testing.T) {
	body := []byte(`{"order_id":"ord-1","state":"SUCCESS","order_sub_state":"DONE"}`)
	info, err := installment.ParseCallback(body)
	require.NoError(t, err)
	assert.Equal(t, "ord-1", info.OrderID)
	assert.Equal(t, installment.StateSuccess, info.State)
	assert.Equal(t, installment.SubDone, info.OrderSubState)
	assert.True(t, info.State.IsTerminal())
}

func TestParseCallback_incomplete(t *testing.T) {
	bodies := map[string]string{
		"empty object":      `{}`,
		"null":              `null`,
		"empty body":        ``,
		"not JSON":          `<html>`,
		"no order_id":       `{"state":"FAIL","order_sub_state":"FAIL"}`,
		"empty order_id":    `{"order_id":"","state":"FAIL"}`,
		"null order_id":     `{"order_id":null,"state":"FAIL"}`,
		"no state":          `{"order_id":"o-1","order_sub_state":"WAITING_FOR_STORE_CONFIRM"}`,
		"empty state":       `{"order_id":"o-1","state":""}`,
		"null state":        `{"order_id":"o-1","state":null}`,
		"other field names": `{"orderId":"o-1","orderState":"FINISHED"}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			info, err := installment.ParseCallback([]byte(body))
			require.ErrorIs(t, err, installment.ErrIncompleteResponse)
			assert.Nil(t, info)
		})
	}
}

func TestParseCallback_keepsDecodeError(t *testing.T) {
	_, err := installment.ParseCallback([]byte(`{"order_id":1,"state":"FAIL"}`))
	require.ErrorIs(t, err, installment.ErrIncompleteResponse)
	var typeErr *json.UnmarshalTypeError
	assert.ErrorAs(t, err, &typeErr)
}

// The bodies are the callback example of the spec and the statuses it
// says a callback is sent for. order_sub_state is not required.
func TestParseCallback_accepted(t *testing.T) {
	bodies := map[string]string{
		"spec example": `{
  "order_id": "fa4a8249-336e-4e6d-9b85-79bc8be62377",
  "state": "IN_PROCESS",
  "order_sub_state": "WAITING_FOR_STORE_CONFIRM"
}`,
		"rejected":             `{"order_id":"o-1","state":"FAIL","order_sub_state":"REJECTED_BY_CLIENT"}`,
		"QR cart active":       `{"order_id":"o-1","state":"SUCCESS","order_sub_state":"ACTIVE"}`,
		"QR cart expired":      `{"order_id":"o-1","state":"FAIL","order_sub_state":"CONFIRM_TIME_EXPIRED"}`,
		"no order_sub_state":   `{"order_id":"o-1","state":"FAIL"}`,
		"state not in the SDK": `{"order_id":"o-1","state":"SOME_FUTURE_STATE"}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			info, err := installment.ParseCallback([]byte(body))
			require.NoError(t, err)
			assert.NotEmpty(t, info.OrderID)
			assert.NotEmpty(t, info.State)
		})
	}
}
