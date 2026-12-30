package acquiring_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

func TestStatement_unusualMetadataKeepsOtherRows(t *testing.T) {
	cases := map[string]string{
		"empty string":       `""`,
		"array":              `[]`,
		"number value":       `{"a":1}`,
		"number":             `42`,
		"null":               `null`,
		"nested object":      `{"a":{"b":"c"}}`,
		"mixed string value": `{"a":"x","b":true}`,
	}
	for name, md := range cases {
		t.Run(name, func(t *testing.T) {
			srv := monobanktest.NewServer(t)
			srv.Handle(http.MethodGet, "/api/merchant/statement",
				monobanktest.ResponderFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(`{"list":[
						{"invoiceId":"odd","status":"success","amount":100,"ccy":980,"metadata":` + md + `},
						{"invoiceId":"ok","status":"success","amount":200,"ccy":980,"metadata":{"orderId":"42"}}
					]}`))
				}))
			cli := acquiring.New("tok", srv.Option())

			list, err := cli.Statement(context.Background(), time.Unix(1_700_000_000, 0), time.Time{}, "")
			require.NoError(t, err)
			require.Len(t, list, 2)

			assert.Equal(t, "odd", list[0].InvoiceID)
			if name == "mixed string value" {
				assert.Equal(t, map[string]string{"a": "x"}, list[0].Metadata)
			} else {
				assert.Nil(t, list[0].Metadata)
			}
			assert.Equal(t, int64(100), list[0].Amount.Minor)

			assert.Equal(t, "ok", list[1].InvoiceID)
			assert.Equal(t, map[string]string{"orderId": "42"}, list[1].Metadata)
			assert.Equal(t, int64(200), list[1].Amount.Minor)
		})
	}
}

func TestStatementInvoice_metadataObjectOfStrings(t *testing.T) {
	var s acquiring.StatementInvoice
	require.NoError(t, json.Unmarshal([]byte(`{"invoiceId":"i","ccy":980,"metadata":{"a":"1","b":""}}`), &s))
	assert.Equal(t, map[string]string{"a": "1", "b": ""}, s.Metadata)

	var empty acquiring.StatementInvoice
	require.NoError(t, json.Unmarshal([]byte(`{"invoiceId":"i","metadata":{}}`), &empty))
	assert.Equal(t, map[string]string{}, empty.Metadata)

	var absent acquiring.StatementInvoice
	require.NoError(t, json.Unmarshal([]byte(`{"invoiceId":"i"}`), &absent))
	assert.Nil(t, absent.Metadata)
}

func TestStatementInvoice_otherFieldErrorsStillFail(t *testing.T) {
	var s acquiring.StatementInvoice
	err := json.Unmarshal([]byte(`{"invoiceId":"i","amount":"not a number","metadata":{"a":"b"}}`), &s)
	require.Error(t, err)
}
