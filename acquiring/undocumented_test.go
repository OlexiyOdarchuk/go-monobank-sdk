package acquiring

import (
	"reflect"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
)

// responseModels are the bodies of the 200 answers. The answers without a
// model in the spec are left out.
var responseModels = []reflect.Type{
	reflect.TypeFor[CreateInvoiceResponse](), reflect.TypeFor[InvoiceStatusResponse](), reflect.TypeFor[CancelResponse](),
	reflect.TypeFor[FinalizeResponse](), reflect.TypeFor[FiscalChecksResponse](), reflect.TypeFor[ReceiptResponse](),
	reflect.TypeFor[PaymentDirectResponse](), reflect.TypeFor[SyncPaymentResponse](), reflect.TypeFor[MerchantDetails](),
	reflect.TypeFor[EmployeeList](), reflect.TypeFor[ServerKey](), reflect.TypeFor[SubmerchantList](),
	reflect.TypeFor[StatementResponse](), reflect.TypeFor[MonoPayKeyImportResponse](), reflect.TypeFor[MonoPayKeyListResponse](),
	reflect.TypeFor[POSTransactionCancelResponse](), reflect.TypeFor[POSTransactionCancelStatusResponse](),
	reflect.TypeFor[QRList](), reflect.TypeFor[QRDetails](), reflect.TypeFor[SplitReceiverListResponse](),
	reflect.TypeFor[SplitReceiverDetails](), reflect.TypeFor[SubscriptionCreateResponse](),
	reflect.TypeFor[SubscriptionStatusResponse](), reflect.TypeFor[SubscriptionsListResponse](),
	reflect.TypeFor[SubscriptionPaymentsResponse](), reflect.TypeFor[TerminalListResponse](),
	reflect.TypeFor[T2PPaymentStatusResponse](), reflect.TypeFor[WalletResponse](), reflect.TypeFor[WalletPaymentResponse](),
}

func TestUndocumented_ModelsAreDescribed(t *testing.T) {
	models := undocumented().Models
	assert.Empty(t, models.Undescribed(responseModels...))

	missing, err := undoctest.MissingEnums(".", reflect.TypeFor[Client]().PkgPath(), models)
	require.NoError(t, err)
	assert.Empty(t, missing)
	assert.Equal(t, undoc.ClientAcquiring, undocumented().Client)
}

// The enums of a report's paths have to be found by the walk, also behind the
// decoders of the package.
func TestUndocumented_UnknownValues(t *testing.T) {
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
	var got []*undoc.Report
	stop, ok := undoc.Capture(func(r *undoc.Report) { got = append(got, r) })
	require.True(t, ok)
	defer stop()
	body := `{"list":[{"invoiceId":"a","status":"success","amount":1,"ccy":980},` +
		`{"invoiceId":"b","status":"frozen","amount":1,"ccy":"UAH","paymentScheme":"bnpl_parts_4","splitReceiverList":[]}]}`
	o, err := parseAnswer([]byte(body), nil)
	require.NoError(t, err)
	rows, err := o.list(fieldList, true)
	require.NoError(t, err)
	list, err := readRows(fieldList, fieldInvoiceID, rows, readStatementRow)
	require.NoError(t, err)

	undoc.Answer{
		Where: undoc.EndpointOf(undoc.ClientAcquiring, "GET", "/api/merchant/statement").Where(), Action: undoc.DecodedAsUnknown,
		Models: undocumented().Models,
		Seen: func() undoc.SeenParts {
			return undoc.SeenParts{
				Client: undoc.ClientAcquiring, Attempt: 1, Status: 200,
				BodyType: reflect.TypeFor[StatementResponse](), Body: []byte(body),
			}
		},
	}.Values(StatementResponse{List: list})
	require.Len(t, got, 1)
	assert.Contains(t, string(got[0].JSON()), `"expected":{"enum":true,"path":"list[].status","type":"string"},`+
		`"got":{"class":"lowercase","length":6,"type":"string"}`)
	// All but the version of a test binary is in the report server's lists.
	payload := regexp.MustCompile(`"sdk":"[^"]*"`).ReplaceAll(got[0].JSON(), []byte(`"sdk":"go-monobank-sdk 2.4.0"`))
	assert.NoError(t, undoc.Validate(payload, undoc.SharedVocab()))
}

func TestUndocumented_KnownError(t *testing.T) {
	for body, want := range map[string]bool{
		// The spec's form, and what AsAPIError reads besides it.
		`{"errCode":"BAD_REQUEST","errText":"empty 'invoiceId'"}`: true,
		`{"errCode":"NEW_CODE"}`:                                  true,
		`{"errCode":1001}`:                                        true,
		`{"errText":"x"}`:                                         true,
		`{"errText":"x","errCode":[]}`:                            true,
		`{"errText":{},"errCode":"x"}`:                            true,
		`{"ERRCODE":"x"}`:                                         true,
		`{"errorDescription":"x"}`:                                true,
		`{"errCode":"","errText":""}`:                             false,
		`{"errCode":null}`:                                        false,
		`{"errCode":{"code":"x"}}`:                                false,
		`{"message":"x"}`:                                         false,
		`{}`:                                                      false,
		`["errCode"]`:                                             false,
		`"errCode"`:                                               false,
		`null`:                                                    false,
		``:                                                        false,
		`<html>`:                                                  false,
		`{"errCode":"x"`:                                          false,
	} {
		assert.Equal(t, want, undocumented().KnownError([]byte(body)), body)
	}
}
