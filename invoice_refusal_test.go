package monobank_test

import (
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// In five calls the errCode is data beside the invoice. It is the bank's
// refusal if the invoiceId did not come, or if nothing else did but what
// describes an error (#711, decision of 2026-12-31, as in monobank-rs).
func TestInvoiceAnswers_errCodeWithoutAnInvoice(t *testing.T) {
	const (
		refusal  = "" // of the bank, with the code Q7
		repeated = `field "errCode" is repeated`
	)
	for body, want := range map[string]string{
		`{"errCode":"Q7"}`:                       refusal,
		`{"errCode":"Q7","errText":"t"}`:         refusal,
		`{"errCode":"Q7","message":"m"}`:         refusal,
		`{"MESSAGE":{"uk":"m"},"errCode":"Q7"}`:  refusal,
		`{"errCode":"Q7","errorDescription":""}`: refusal,
		`{"errCode":"Q7","errText":"t","message":"m","traceId":"t","trace_id":"t","Trace-Id":"t","list":[]}`: refusal,

		`{"errCode":"Q7","errorDescription":"d"}`: refusal,
		`{"errCode":"Q7","errorCode":"Q7"}`:       refusal,
		`{"errCode":"Q6","errorCode":"Q7","errorDescription":"d","message":"m","TraceID":"t","errCode":"Q7"}`: refusal,

		// One code, and whatever else.
		`{"errCode":"Q7","failureReason":"r"}`:                                  refusal,
		`{"errCode":"Q7","other":1}`:                                            refusal,
		`{"errCode":"Q7","status":"failure","amount":100,"ccy":980}`:            refusal,
		`{"errCode":"Q7","invoiceId":null,"status":"failure"}`:                  refusal,
		`{"errCode":"Q7","invoiceId":" ","status":"failure"}`:                   refusal,
		`{"errCode":"Q7","status":"failure","status":"success"}`:                refusal,
		`{"errCode":"Q7","cancelList":[{"invoiceId":"a1"}],"status":"failure"}`: refusal,

		// The invoice came.
		`{"errCode":"Q7","invoiceId":"a1"}`:                                   "the answer has no status, but errCode Q7",
		`{"errCode":"Q7","INVOICEID":"a1","failureReason":"r"}`:               "the answer has no status, but errCode Q7",
		`{"errCode":"Q7","invoiceId":["a1"],"status":"failure"}`:              "invoiceId",
		`{"errCode":"Q7","invoiceId":"a1","invoiceId":"","status":"failure"}`: `field "invoiceId" is repeated`,

		// Two codes.
		`{"errCode":"Q6","errCode":"Q7"}`:                                            refusal,
		`{"errCode":"Q7","errcode":""}`:                                              refusal,
		`{"errCode":"Q6","message":"m","errText":"t","trace-id":"t","errCode":"Q7"}`: refusal,
		`{"errCode":"Q7","errCode":null,"a":{"b":[]}}`:                               refusal,
		`{"errCode":"Q7","errCode":"Q7","failureReason":"r"}`:                        repeated,
		`{"errCode":"Q7","errCode":"","other":1}`:                                    repeated,
		`{"errCode":"Q6","errCode":"Q7","invoiceId":"a1","status":"failure"}`:        repeated,

		// No code.
		`{"errCode":"","message":"m"}`:                      "the answer has no invoiceId",
		`{"errCode":null,"status":"failure"}`:               "the answer has no invoiceId",
		`{"errCode":"Q7","status":"failure"`:                "decode response",
		`{"errCode":"Q7","status":"failure"} {"errCode":1}`: "decode response",
	} {
		synctest.Test(t, func(t *testing.T) {
			// The walk asks for statements of 2026.
			time.Sleep(time.Until(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)))
			bank := &replies{}
			writes, reads := allCalls(t, bank)
			for name := range errCodeIsData {
				w, isWrite := writes[name]
				if !isWrite {
					w = reads[name]
				}
				bank.sent, bank.list = 0, []reply{{http.StatusOK, body, false}}
				err := w.call()
				require.Error(t, err, "%s: %s", name, body)
				assert.Equal(t, 1, bank.sent, "%s: %s", name, body) // a poll ends too
				assert.Equal(t, isWrite, monobank.MayHaveBeenDone(err), "%s: %s", name, body)
				var refused *monobank.APIError
				if want != refusal {
					require.ErrorContains(t, err, want, "%s: %s", name, body)
					assert.False(t, errors.As(err, &refused), "%s: %s", name, body)

					continue
				}
				if assert.ErrorAs(t, err, &refused, "%s: %s", name, body) {
					assert.Equal(t, http.StatusOK, refused.StatusCode)
					assert.Equal(t, acquiring.ErrCode("Q7"), acquiring.Code(err), "%s: %s", name, body)
				}
			}
		})
	}
}
