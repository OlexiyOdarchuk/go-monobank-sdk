package monobank_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// A whole answer with an errCode and nothing else is a refusal, whatever the
// method was to return. With something beside it the model reads the answer.
// The rule is the one of #633.
func TestEveryCall_errCodeInSuccess(t *testing.T) {
	// GrantsIter paces its requests: 10 a minute.
	synctest.Test(t, checkErrCodeInSuccess)
}

func checkErrCodeInSuccess(t *testing.T) {
	t.Helper()
	// The clock starts in 2000, and the walk asks for statements of 2026.
	time.Sleep(time.Until(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)))
	bank := &replies{}
	writes := writeCalls(t, bank)
	delete(writes, "openbanking.RequestTestCertificate")
	reads := clientCalls(t, bank, func(full string) bool {
		why := writesSentOnce[full] + writesRepeatable[full]

		return full != "openbanking.RequestTestCertificate" && (why == "" || strings.Contains(why, "a read"))
	})
	hc := &http.Client{Transport: bank}
	parts, err := installment.New("store", "secret", installment.WithBaseURL("https://bank.example"), installment.WithHTTPClient(hc))
	require.NoError(t, err)
	jars, err := jar.New(jar.WithHTTPClient(hc))
	require.NoError(t, err)
	ctx := t.Context()
	order := &installment.OrderDataRequest{OrderID: "o"}
	for name, call := range map[string]func() error{
		"installment.GuaranteeLetterPDF":    func() error { return fails(parts.GuaranteeLetterPDF(ctx, order)) },
		"installment.GuaranteeLetterData":   func() error { return fails(parts.GuaranteeLetterData(ctx, order)) },
		"installment.GuaranteeLetterDataV2": func() error { return fails(parts.GuaranteeLetterDataV2(ctx, order)) },
		"installment.OrderState":            func() error { return fails(parts.OrderState(ctx, "o")) },
		"installment.OrderInfo":             func() error { return fails(parts.OrderInfo(ctx, "o")) },
		"installment.OrderData":             func() error { return fails(parts.OrderData(ctx, "o")) },
		"installment.CheckPaid":             func() error { return fails(parts.CheckPaid(ctx, "o")) },
		"installment.DailyReport":           func() error { return fails(parts.DailyReport(ctx, "2026-01-02")) },
		"installment.ValidateClientLegacy":  func() error { return fails(parts.ValidateClientLegacy(ctx, "+380501234561")) },
		"installment.ValidateClient":        func() error { return fails(parts.ValidateClient(ctx, "+380501234561")) },
		"jar.ByLongID":                      func() error { return fails(jars.ByLongID(ctx, "a1")) },
		"jar.ByShortID":                     func() error { return fails(jars.ByShortID(ctx, "a1")) },
	} {
		reads[name] = writeCall{call: call, expected: []int{http.StatusOK}}
	}
	require.Greater(t, len(reads), 60)

	check := func(name string, w writeCall, write bool) {
		status := http.StatusOK
		if !slices.Contains(w.expected, http.StatusOK) {
			status = w.expected[0]
		}
		if status == http.StatusNoContent {
			return // it has no body
		}
		ask := func(body string) (err error, code string) { //nolint:revive // the code is a detail of the error
			bank.sent, bank.list = 0, []reply{{status, body, false}}
			err = w.call()
			assert.Equal(t, 1, bank.sent, "%s, %s", name, body)
			var answer *monobank.APIError
			var ofJar *jar.APIError
			switch {
			case errors.As(err, &answer) && answer.StatusCode == status:
				code = answer.ErrorCode
				if strings.HasPrefix(name, "acquiring.") {
					code = string(acquiring.Code(err))
				}
			case errors.As(err, &ofJar) && ofJar.StatusCode == status:
				code = string(ofJar.ErrCode)
			case errors.Is(err, installment.ErrIncompleteResponse) && strings.Contains(err.Error(), "errCode Q7"):
				code = "Q7"
			}

			return err, code
		}
		for _, body := range []string{
			`{"errCode":"Q7"}`, `{"errCode":"Q7","errText":"no"}`, `{"errCode":"Q7","list":[]}`,
			`{"errText":"no","traceId":"tr","result":null,"data":{},"id":"","errCode":"Q7"}`,
		} {
			err, code := ask(body)
			if !assert.Error(t, err, "%s, %s", name, body) {
				continue
			}
			assert.Equal(t, "Q7", code, "%s, %s: %v", name, body, err)
			said := 0
			for _, note := range notes {
				said += strings.Count(err.Error(), note)
			}
			if name == "acquiring.Receipt" {
				said = strings.Count(err.Error(), "the letter may have been sent")
			}
			want := 0
			if write {
				want = 1
			}
			assert.Equal(t, want, said, "%s, %s: %v", name, body, err)
		}

		if !strings.HasPrefix(name, "jar.") { // a stricter rule of its own
			err, code := ask(`{"errCode":"Q7","other":1}`)
			if w.noData {
				assert.Error(t, err, name)
			} else if !strings.HasPrefix(name, "installment.") {
				assert.Empty(t, code, "%s: %v", name, err)
			}
			_, code = ask(`{"errCode":" ","list":[]}`)
			assert.Empty(t, code, name)
		}
	}
	for name, w := range writes {
		check(name, w, true)
	}
	for name, w := range reads {
		// Auth is a short form of AuthWithOptions; the receipt is sent by e-mail.
		check(name, w, name == "corporate.Auth" || name == "acquiring.Receipt")
	}
}
