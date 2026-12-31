package undoc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// The bodies have SECRET in every text that belongs to a client of the bank.
// ENUM(x) is the value x of an enum.
const (
	accountJSON     = `{"id":"SECRET","sendId":"SECRET","balance":10,"creditLimit":0,"currencyCode":980,"type":"ENUM(black)","maskedPan":["SECRET"],"iban":"SECRET"}`
	clientInfoJSON  = `{"clientId":"SECRET","name":"SECRET","permissions":"psfj","accounts":[` + accountJSON + `],"jars":[]}`
	statementJSON   = `[{"id":"SECRET","time":1700000000,"description":"SECRET","mcc":"5411","amount":-100,"operationAmount":-100,"currencyCode":980,"counterEdrpou":123}]`
	paymentJSON     = `{"paymentId":"SECRET","externalId":"SECRET","status":"ENUM(success)","amount":10000,"ccy":980,"legs":[{"maskedPan":"SECRET","amount":1,"status":"success"}]}`
	providerJSON    = `{"contactPerson":"SECRET","email":"SECRET","status":"ENUM(Approved)","renameRequest":{"id":"SECRET","status":"review"}}`
	signatureJSON   = `{"requestId":"SECRET","documents":[{"name":"SECRET","hash":"SECRET","status":"ENUM(pending)","signers":[{"name":"SECRET","tin":123}]}]}`
	businessAccJSON = `{"iban":"SECRET","currency":980,"balance":12.5}`
	businessRowJSON = `{"id":"SECRET","time":1700000000,"amount":100,"currencyCode":"980","status":"ENUM(DONE)","counterName":"SECRET"}`
	contactJSON     = `{"id":"SECRET","leClientID":5,"fullName":"SECRET","inn":"SECRET","documentType":"ENUM(ID_CARD)","iban":"SECRET"}`
	contactsJSON    = `{"hasMore":false,"contacts":[` + contactJSON + `]}`
	balancesJSON    = `[{"balanceAmount":{"currency":"UAH","amount":"1"},"balanceType":"ENUM(interimAvailable)"}]`
	authorisedJSON  = `{"authorisationId":"SECRET","scaStatus":"ENUM(started)"}`
	invoiceJSON     = `{"invoiceId":"SECRET","status":"ENUM(success)","amount":4200,"ccy":980,"cancelList":[{"status":"success","amount":1,"ccy":980,"extRef":"SECRET"}]}`
	directJSON      = `{"invoiceId":"SECRET","status":"ENUM(success)","amount":4200,"ccy":980}`
	// The answer has to be about the order of the call.
	orderJSON     = `{"order_id":"` + callID + `","state":"ENUM(SUCCESS)","order_sub_state":"ACTIVE","message":"SECRET"}`
	orderInfoJSON = `{"total_sum":10.5,"source":"ENUM(INTERNET)","store_order_id":"SECRET","maskedCard":"SECRET","iban":"SECRET"}`
	letterJSON    = `{"header":{"request_id":"SECRET"},"expansion":{"customer":{"inn":123},"invoice":{"invoice_number":5,"invoice_amount":"10.5"},"bank":{"available_parts_count":"3"}}}`
	obPaymentJSON = `{"paymentId":"SECRET","transactionStatus":"ENUM(RCVD)"}`
)

// bankKey is a public key of the form that monobank publishes, as in the tests
// of package bank.
const bankKey = "BNDZP+AGoRC+ER1plDSUCHOw2/aBNIocmD2gS/v34/b0iQ1HBo+oS3/f402e3OXA5uCxakSjuxGMP6X0XP9VIUk="

// answers are the bodies of the good answers, by endpoint, or by method where
// one endpoint has two. An endpoint that is not here answers without a model.
var answers = map[string]string{
	"GET /bank/currency": `[{"currencyCodeA":840,"currencyCodeB":980,"date":1700000000,"rateSell":41.5}]`,
	"GET /bank/sync":     `{"serverKeyId":"SECRET","serverPubKey":"` + bankKey + `","serverTimeMsec":1700000000000}`,

	"GET /personal/client-info":                     clientInfoJSON,
	"GET /personal/statement/{account}/{from}/{to}": statementJSON,
	"POST /personal/payment/create":                 `{"paymentId":"SECRET","status":"ENUM(processing)","payer":{"maskedPan":"SECRET","type":"iron"}}`,
	"POST /personal/payment/status":                 paymentJSON,
	"POST /personal/payment/cancel":                 paymentJSON,

	// The answer has to be about the payment or the request that was asked for.
	"personal.Client.PaymentStatus":           strings.Replace(paymentJSON, "SECRET", callID, 1),
	"personal.Client.CancelPayment":           strings.Replace(paymentJSON, "SECRET", callID, 1),
	"corporate.Client.SignatureStatus":        strings.Replace(signatureJSON, "SECRET", callID, 1),
	"corporate.Client.MonoID":                 `{"clientId":"SECRET","fName":"SECRET","gender":"ENUM(man)","inn":123}`,
	"POST /personal/auth/request":             `{"tokenRequestId":"SECRET","acceptUrl":"https://mbnk.app/SECRET"}`,
	"GET /personal/auth/request":              `{"validUntil":"2026-01-02T15:04:05Z","prolongStatus":"ENUM(waitDecision)"}`,
	"GET /personal/corp/grants":               `{"grants":[{"requestIdMask":"SECRET","name":"SECRET","grantedAt":"2026-01-02T15:04:05Z"}]}`,
	"POST /personal/corp/grants/revoke":       `{"requestId":"` + callID + `","expiresAt":"SECRET"}`,
	"POST /personal/auth/registration":        `{"status":"ENUM(New)"}`,
	"POST /personal/auth/registration/status": `{"status":"ENUM(Approved)","keyId":"SECRET"}`,
	"POST /personal/auth/registration/cancel": `{"status":"ENUM(Canceled)"}`,
	"GET /personal/corp/settings":             `{"id":"SECRET","pubkey":"SECRET","name":"SECRET","status":"ENUM(Approved)"}`,
	"POST /personal/corp/rename":              strings.Replace(providerJSON, `"review"`, `"review","name":"`+callID+`"`, 1),
	"POST /personal/corp/rename/cancel":       strings.Replace(providerJSON, `"review"`, `"canceled"`, 1),
	"POST /personal/corp/update":              providerJSON,
	"POST /personal/signature/create":         `{"requestId":"SECRET","deeplink":"https://mbnk.app/SECRET"}`,
	"GET /personal/signature/status":          signatureJSON,

	"GET /ext/v1/accounts":                               `[` + businessAccJSON + `]`,
	"GET /ext/v1/accounts/{IBAN}":                        businessAccJSON,
	"GET /ext/v1/accounts/{iban}/balances":               `[{"date":"2026-01-02","balance":"12.5"}]`,
	"GET /ext/v1/statement":                              businessRowJSON,
	"GET /ext/v1/statement/{account}/{from}/{to}":        `[` + businessRowJSON + `]`,
	"GET /ext/v1/salary-contacts":                        contactsJSON,
	"GET /ext/v1/salary-contacts/search":                 contactsJSON,
	"GET /ext/v1/salary-contacts/{id}":                   contactJSON,
	"POST /ext/v1/payment/prepare":                       `{"id":"SECRET"}`,
	"GET /ext/v1/payment/{id}/state":                     `{"id":"SECRET","state":"ENUM(DRAFT)"}`,
	"GET /ext/v1/payment/state":                          `{"id":"SECRET","state":"ENUM(DRAFT)"}`,
	"POST /ext/v1/payments/salary/registries":            `{"id":"SECRET","state":"SECRET"}`,
	"GET /ext/v1/payments/salary/registries/types":       `[{"alias":"SECRET","description":"SECRET"}]`,
	"GET /ext/v1/payments/salary/registries/{id}/status": `{"status":"ENUM(SAVED)"}`,
	"POST /ext/v2/payments/salary/registries":            `{"id":"SECRET","registryReference":"SECRET"}`,
	"POST /ext/v2/payments/salary/registries/recipients/search": `{"registryId":"SECRET","registryState":"DONE",` +
		`"recipients":[{"id":"SECRET","status":"ENUM(DONE)"}]}`,
	"POST /ext/v1/payslips/batch": `{"result":{"status":"SECRET","period":"2026-01",` +
		`"batchStats":{"employeesInBatch":1,"successInBatch":0,"failedInBatch":1},` +
		`"overallStats":{"totalEmployees":1,"totalSuccessEmployees":0,"totalFailedEmployees":1},` +
		`"failedEmployees":[{"identification":"SECRET","reason":"ENUM(CONTACT_NOT_FOUND)"}]}}`,
	"GET /ext/v1/payslip-imports/status": `{"result":{"period":"2026-01","status":"ENUM(LOADED)","totalEmployees":1,` +
		`"totalSuccessEmployees":0,"totalFailedEmployees":1}}`,
	"POST /ext/v1/payslip-imports/send": `{"result":{"period":"2026-01","status":"SECRET","employeesSent":1}}`,

	"GET /api/merchant/details":                              `{"merchantId":"SECRET","merchantName":"SECRET","edrpou":"SECRET"}`,
	"GET /api/merchant/employee/list":                        `{"list":[{"id":"SECRET","name":"SECRET","extRef":"SECRET"}]}`,
	"GET /api/merchant/invoice/fiscal-checks":                `{"checks":[{"id":"SECRET","type":"ENUM(sale)","status":"done","fiscalizationSource":"checkbox"}]}`,
	"GET /api/merchant/invoice/receipt":                      `{"file":"SECRET"}`,
	"GET /api/merchant/invoice/status":                       invoiceJSON,
	"GET /api/merchant/monopay/pubkey-list":                  `{"result":[{"keyId":"SECRET","keyName":"SECRET"}]}`,
	"GET /api/merchant/pos-transaction-cancel/status":        `{"status":"ENUM(new)"}`,
	"GET /api/merchant/pubkey":                               `{"key":"SECRET"}`,
	"GET /api/merchant/qr/details":                           `{"shortQrId":"SECRET","invoiceId":"SECRET","amount":1,"ccy":980}`,
	"GET /api/merchant/qr/list":                              `{"list":[{"shortQrId":"SECRET","qrId":"SECRET","amountType":"fix","pageUrl":"SECRET"}]}`,
	"GET /api/merchant/split-receiver/get-by-id":             `{"id":"SECRET","edrpou":"SECRET","status":"ENUM(active)","iban":"SECRET"}`,
	"GET /api/merchant/split-receiver/list":                  `{"list":[{"id":"SECRET","edrpou":"SECRET","name":"SECRET"}]}`,
	"GET /api/merchant/statement":                            `{"list":[{"invoiceId":"SECRET","status":"ENUM(success)","amount":1,"ccy":980,"cancelList":[{"amount":1,"ccy":980}]}]}`,
	"GET /api/merchant/submerchant/list":                     `{"list":[{"code":"SECRET","iban":"SECRET"}]}`,
	"GET /api/merchant/subscription/list":                    `{"list":[{"subscriptionId":"SECRET","amount":1,"status":"ENUM(active)"}],"pagination":{"totalPages":1}}`,
	"GET /api/merchant/subscription/payments":                `{"payments":[{"amount":1,"ccy":980,"status":"ENUM(success)"}],"pagination":{"totalPages":1}}`,
	"GET /api/merchant/subscription/status":                  `{"subscriptionId":"SECRET","status":"ENUM(active)","amount":1,"ccy":980}`,
	"GET /api/merchant/t2p/terminal/list":                    `{"list":[{"code":"SECRET","name":"SECRET","terminal":"SECRET"}]}`,
	"GET /api/merchant/t2p/terminal/payment/external/status": `{"status":"ENUM(success)"}`,
	"GET /api/merchant/wallet":                               `{"wallet":[{"cardToken":"SECRET","maskedPan":"SECRET","country":"804"}]}`,
	"POST /api/merchant/invoice/cancel":                      `{"status":"ENUM(processing)","createdDate":"SECRET"}`,
	"POST /api/merchant/invoice/create":                      `{"invoiceId":"SECRET","pageUrl":"SECRET"}`,
	"POST /api/merchant/invoice/finalize":                    `{"status":"ENUM(success)"}`,
	"POST /api/merchant/invoice/payment-direct":              directJSON,
	"POST /api/merchant/invoice/sync-payment":                invoiceJSON,
	"POST /api/merchant/monopay/pubkey-import":               `{"result":{"keyId":"SECRET"}}`,
	"POST /api/merchant/subscription/create":                 `{"subscriptionId":"SECRET","pageUrl":"SECRET"}`,
	"POST /api/merchant/wallet/payment":                      directJSON,
	// The other method of the endpoint does not read the answer.
	"acquiring.Client.POSTransactionCancelWithResponse": `{"status":"SECRET","tranId":"SECRET"}`,

	"GET /v2/accounts":                      `{"accounts":[{"resourceId":"SECRET","iban":"SECRET","currency":"UAH","balances":` + balancesJSON + `}]}`,
	"GET /v2/accounts/{accountId}/balances": `{"account":{"iban":"SECRET"},"balances":` + balancesJSON + `}`,
	"GET /v2/accounts/{accountId}/transactions": `{"account":{"iban":"SECRET"},"transactions":{"booked":[{"transactionId":"SECRET",` +
		`"transactionAmount":{"currency":"UAH","amount":1}}]}}`,
	"POST /v2/consents/account-access":                            `{"consentId":"SECRET","consentStatus":"ENUM(received)"}`,
	"POST /v2/consents/account-access/{consentId}/authorisations": authorisedJSON,
	"GET /v2/consents/account-access/{consentId}": `{"access":{},"consentType":"detailed","recurringIndicator":true,` +
		`"validTo":"2026-01-02","frequencyPerDay":4,"consentStatus":"ENUM(valid)"}`,
	"GET /v2/consents/account-access/{consentId}/status":                             `{"consentStatus":"ENUM(valid)"}`,
	"POST /v2/payments/{paymentProduct}":                                             obPaymentJSON,
	"GET /v2/payments/{paymentProduct}/{paymentId}":                                  obPaymentJSON,
	"GET /v2/payments/{paymentProduct}/{paymentId}/status":                           `{"transactionStatus":"ENUM(RCVD)"}`,
	"POST /v2/payments/{paymentProduct}/{paymentId}/authorisations":                  authorisedJSON,
	"GET /v2/payments/{paymentProduct}/{paymentId}/authorisations":                   `{"authorisationIds":["SECRET"]}`,
	"GET /v2/payments/{paymentProduct}/{paymentId}/authorisations/{authorisationId}": `{"scaStatus":"ENUM(started)"}`,
	"POST /test-integration/cert-request":                                            `{"status":"ENUM(pending)"}`,
	"POST /test-integration/cert-request/status":                                     `{"status":"ENUM(pending)"}`,

	"POST /api/order/create":                       `{"order_id":"SECRET"}`,
	"POST /api/order/state":                        orderJSON,
	"POST /api/order/confirm":                      orderJSON,
	"POST /api/order/reject":                       orderJSON,
	"POST /api/order/return":                       `{"status":"OK"}`,
	"POST /api/order/info":                         orderInfoJSON,
	"POST /api/order/data":                         orderInfoJSON,
	"POST /api/order/check/paid":                   `{"fully_paid":true,"bank_can_return_money_to_card":true}`,
	"POST /api/store/report":                       `{"orders":[{"order_id":"SECRET","total_sum":10.5,"transferred_sum":10,"commission":"0.5","commission_percent":"1.5","pay_parts":3}]}`,
	"POST /api/client/validate":                    `{"found":true,"client":{"first_name":"SECRET","inn":"SECRET"}}`,
	"POST /api/v2/client/validate":                 `{"found":true}`,
	"POST /api/order/data/for/guarantee/letter":    letterJSON,
	"POST /api/v2/order/data/for/guarantee/letter": letterJSON,
	"POST /api/order/guarantee/letter":             "", // it answers with a file
	"POST /api/v1/qr/cart":                         `{"id":"SECRET"}`,
	"installment.Client.CreateQRCart":              "", // it does not look at the body

	"GET /bank/jar/{longJarId}": `{"jarId":"SECRET","title":"SECRET","ownerName":"SECRET","ownerIcon":"SECRET","amount":10,"goal":20,"currency":980}`,
	"POST /api/handler":         `{"extJarId":"SECRET","jarAmount":10,"jarGoal":20,"name":"SECRET","currency":"980","isTrusted":true}`,
}

// answerer is the transport of a client: it answers as the test says and
// writes down what the client, its hooks and its log do, in order.
type answerer struct {
	// broken is how the connection fails after a whole answer, if it does.
	broken error
	client undoc.Client
	by     string
	answer answerFunc
	change func(by, body string) string // of the answer to the method by, if not nil
	left   int
	cancel context.CancelFunc

	where string
	trace []string
	warns []string
	sent  bool // the last request had a JSON body
}

// answerFunc makes the answer of attempt out of a good one.
type answerFunc func(attempt int, body string, status int) (int, string)

func (a *answerer) note(format string, args ...any) {
	a.trace = append(a.trace, fmt.Sprintf(format, args...))
}

func (a *answerer) RoundTrip(req *http.Request) (*http.Response, error) {
	a.note("send %s %s", req.Method, req.URL)
	path := req.URL.EscapedPath()
	a.where = undoc.EndpointOf(a.client, req.Method, path).Where().String()
	a.sent = false
	if req.Body != nil {
		sent, _ := io.ReadAll(req.Body)
		a.sent = json.Valid(sent)
	}
	body, status := goodBody(a.by, a.where), http.StatusOK
	switch openBanking := a.client == undoc.ClientOpenBanking; {
	case openBanking && req.Method == http.MethodPost && !strings.HasSuffix(path, "/status"):
		status = http.StatusCreated
	case a.where == "POST /api/v1/qr/cart":
		status = http.StatusCreated
	case req.Method == http.MethodDelete && (openBanking || strings.Contains(path, "payslip")):
		status = http.StatusNoContent
	}
	a.left--
	status, body = a.answer(maxRequests-a.left, body, status)
	if a.change != nil {
		body = a.change(a.by, body)
	}
	if a.left <= 0 {
		a.cancel() // ends a poll and an iteration over pages
	}

	var sent io.Reader = strings.NewReader(body)
	if a.broken != nil {
		sent = io.MultiReader(sent, iotest.ErrReader(a.broken))
	}

	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "X-Secret": {"SECRET"}},
		Body: io.NopCloser(sent), Request: req,
	}, nil
}

const maxRequests = 4

func goodBody(method, where string) string {
	if body, ok := answers[method]; ok {
		return body
	}

	return answers[where]
}

func (*answerer) Enabled(context.Context, slog.Level) bool { return true }

func (a *answerer) Handle(_ context.Context, r slog.Record) error {
	line := r.Message
	r.Attrs(func(at slog.Attr) bool {
		line += " " + at.String()

		return true
	})
	if strings.Contains(r.Message, "undocumented API behaviour") {
		a.warns = append(a.warns, line)
	} else {
		a.note("log %s %s", r.Level, line)
	}

	return nil
}

func (a *answerer) WithAttrs([]slog.Attr) slog.Handler { return a }
func (a *answerer) WithGroup(string) slog.Handler      { return a }

func reportingClients(t *testing.T, a *answerer) map[undoc.Client]any {
	t.Helper()
	o := []monobank.Option{
		monobank.WithHTTPClient(&http.Client{Transport: a}), monobank.WithLogger(slog.New(a)),
		monobank.WithRequestHook(func(r *http.Request) { a.note("request hook %s", r.URL) }),
		monobank.WithResponseHook(func(r *http.Response, err error) {
			if r != nil {
				a.note("response hook %d", r.StatusCode)
			}
			a.note("response hook %v", err)
		}),
	}
	corp, err := corporate.New(corpAuth{}, o...)
	require.NoError(t, err)

	// These two have no logger of their own, nor hooks.
	inst, err := installment.New("SECRET", "SECRET", installment.WithHTTPClient(&http.Client{Transport: a}))
	require.NoError(t, err)
	jars, err := jar.New(jar.WithHTTPClient(&http.Client{Transport: a}))
	require.NoError(t, err)

	return map[undoc.Client]any{
		undoc.ClientInstallment: inst, undoc.ClientJar: jars,
		undoc.ClientBank: bank.New(o...), undoc.ClientPersonal: personal.New("SECRET", o...), undoc.ClientCorporate: corp,
		undoc.ClientAcquiring: acquiring.New("SECRET", o...),
		undoc.ClientBusiness:  business.New("SECRET", o...), undoc.ClientOpenBanking: openbanking.NewSandbox(o...),
	}
}

// outcome is all that a call did.
type outcome struct {
	where   string
	trace   []string
	sent    bool // a JSON body, with the last request
	results []any
	err     string
	failed  error
	causes  []error
	warns   []string
	reports []*undoc.Report
	// looked are the models looked at for new fields; each func gives those of
	// the paths that its model lacks.
	looked map[string]func(paths []string) []string
}

// callAll calls each method of the clients once.
func callAll(t *testing.T, csr string, reporting bool, answer answerFunc) map[string]outcome {
	t.Helper()

	return callAllBut(t, csr, reporting, nil, answer)
}

// callAllBut is callAll without the methods in skip.
func callAllBut(t *testing.T, csr string, reporting bool, skip map[string]bool, answer answerFunc) map[string]outcome {
	t.Helper()

	return callWithEach(t, csr, reporting, skip, &answerer{answer: answer})
}

// callWithEach is callAllBut with the transport a.
func callWithEach(t *testing.T, csr string, reporting bool, skip map[string]bool, a *answerer) map[string]outcome {
	t.Helper()
	installed := undocopt.Of
	defer func() { undocopt.Of = installed }()
	if !reporting {
		undocopt.Of = func(any) *func() *undocopt.Package { return new(func() *undocopt.Package) }
	}
	all := map[string]outcome{}
	synctest.Test(t, func(t *testing.T) {
		own := calls(csr)
		// These answers have to be about what was asked for.
		own["acquiring.Client.InvoiceStatus"] = on(func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.InvoiceStatus(ctx, "SECRET"))
		})
		own["acquiring.Client.PollInvoice"] = on(func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.PollInvoice(ctx, "SECRET", acquiring.PollOptions{Timeout: 1}))
		})
		own["acquiring.Client.SplitReceiverByID"] = on(func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SplitReceiverByID(ctx, "SECRET"))
		})
		own["acquiring.Client.SubscriptionStatus"] = on(func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SubscriptionStatus(ctx, "SECRET"))
		})
		for client, c := range reportingClients(t, a) {
			v := reflect.ValueOf(c)
			for i := range v.NumMethod() {
				m := v.Method(i)
				if m.Type().NumIn() == 0 || m.Type().In(0) != reflect.TypeFor[context.Context]() {
					continue
				}
				name := strings.TrimPrefix(v.Type().String(), "*") + "." + v.Type().Method(i).Name
				if skip[name] {
					continue
				}
				undoc.ResetForTests()
				var got outcome
				stop, ok := undoc.Capture(func(r *undoc.Report) { got.reports = append(got.reports, r) })
				require.True(t, ok)
				undoc.Configure(&undoc.Settings{Logger: slog.New(a)})
				undoc.StopForTests(!reporting)
				ctx, cancel := context.WithCancel(t.Context())
				a.client, a.by, a.left, a.cancel, a.trace, a.warns, results = client, name, maxRequests, cancel, nil, nil, nil
				var err error
				if call := own[name]; call != nil {
					err = call(ctx, c)
				} else {
					err = callWith(ctx, m)
				}
				cancel()
				synctest.Wait()
				got.looked = map[string]func([]string) []string{}
				undoc.Looked(func(_ string, models *undoc.Registry, model reflect.Type) {
					got.looked[model.String()] = func(paths []string) []string { return models.Lacks(model, paths) }
				})
				stop()
				got.where, got.trace, got.sent, got.results, got.warns = a.where, a.trace, a.sent, results, a.warns
				if err != nil {
					got.err, got.failed = err.Error(), err
				}
				for _, cause := range []error{monobank.ErrEmptyResponse, context.Canceled, monobank.ErrNotFound} {
					if errors.Is(err, cause) {
						got.causes = append(got.causes, cause)
					}
				}
				all[name] = got
			}
		}
	})
	undoc.ResetForTests()

	return all
}

var (
	enumValue = regexp.MustCompile(`ENUM\((\w*)\)`)
	// requestPart is the request of a report.
	requestPart = regexp.MustCompile(`"request":.*?"attempt"`)
	envField    = regexp.MustCompile(`"sdk":"[^"]*"(.*?"date":")[^"]*"`)
)

// hasNoSpec says that nobody lists the statuses of the endpoint.
func hasNoSpec(where string) bool {
	return where == "POST /api/handler" || where == "GET /bank/jar/{longJarId}"
}

// Each method of the clients does the same with and without reports, whatever
// the answer, and shows what is undocumented in it once.
func TestClientCalls(t *testing.T) {
	csr := certificateRequest(t)
	good := func(body string) string { return enumValue.ReplaceAllString(body, "$1") }
	hasBody := func(_, body string) bool { return body != "" }
	// with gives a model's answers another body.
	with := func(another string) answerFunc {
		return func(_ int, body string, status int) (int, string) {
			if body == "" {
				return status, ""
			}

			return status, another
		}
	}
	for name, tc := range map[string]struct {
		answer answerFunc
		// kind is what a call reports if reports says so of its endpoint and
		// its good answer.
		kind    string
		reports func(where, body string) bool
		// local is a report that the server has no form for.
		local bool
		// anyWarn is an answer that some calls take, some call unparsed and
		// some say has no field: one that fails gives one warn.
		anyWarn bool
		// onlyMissing is an answer whose warns are all of a missing field.
		onlyMissing bool
	}{
		"ordinary": {answer: func(_ int, body string, status int) (int, string) { return status, good(body) }},
		"unknown value": {
			answer: func(_ int, body string, status int) (int, string) {
				return status, enumValue.ReplaceAllString(body, "SECRET value")
			},
			kind: "unknown-value", reports: func(_, body string) bool { return strings.Contains(body, "ENUM") },
		},
		"a new field": {
			answer: func(_ int, body string, status int) (int, string) { return status, withNewField(good(body)) },
			kind:   "new-field", reports: hasBody,
		},
		// A blank value says no more than an absent field. A call that needs it
		// gives the warn for that one.
		"blank value": {
			answer: func(_ int, body string, status int) (int, string) {
				return status, enumValue.ReplaceAllString(body, "  ")
			},
			anyWarn: true, onlyMissing: true,
		},
		"another type": {answer: with(`"SECRET"`), kind: "unparsed", reports: hasBody},
		"not JSON":     {answer: with(`<html>SECRET</html>`), kind: "unparsed", reports: hasBody, local: true},
		"null":         {answer: with(`null`), anyWarn: true},
		"two values":   {answer: with(`{"SECRET":1} {"SECRET":1}`), anyWarn: true},
		"cut":          {answer: with(`{"SECRET":`)},
		"undocumented status": {
			answer: func(int, string, int) (int, string) { return http.StatusTeapot, `{"SECRET":"SECRET"}` },
			kind:   "unexpected-status", reports: func(where, _ string) bool { return !hasNoSpec(where) },
		},
		"documented error": {
			answer: func(int, string, int) (int, string) {
				return http.StatusBadRequest, `{"errorDescription":"SECRET","errCode":"SECRET","message":"SECRET","tppMessages":[{"code":"SECRET","text":"SECRET"}]}`
			},
			// The specs list other errors for these two.
			kind: "unexpected-status", reports: func(where, _ string) bool {
				return where == "GET /bank/currency" || where == "DELETE /ext/v1/payslip-imports"
			},
		},
		"an object that is no error": {
			answer: func(int, string, int) (int, string) { return http.StatusBadRequest, `{"x":1}` },
			kind:   "unexpected-status", reports: func(where, _ string) bool { return !hasNoSpec(where) },
		},
		// Open Banking gives its errors in tppMessages.
		"another API's error": {
			answer: func(int, string, int) (int, string) {
				return http.StatusBadRequest, `{"errorDescription":"SECRET"}`
			},
			kind: "unexpected-status", reports: func(where, _ string) bool {
				return strings.Contains(where, " /v2/") || strings.Contains(where, "/order/") ||
					strings.Contains(where, "/qr/cart") || strings.Contains(where, "/client/validate") || where == "POST /api/store/report" || strings.Contains(where, " /test-integration/") ||
					where == "GET /bank/currency" || where == "DELETE /ext/v1/payslip-imports"
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			reporting, plain := callAll(t, csr, true, tc.answer), callAll(t, csr, false, tc.answer)
			require.Len(t, reporting, len(plain))
			for name, got := range reporting {
				want := plain[name]
				require.NotEmpty(t, got.trace, name)
				assert.Equal(t, want.trace, got.trace, name)
				assert.Equal(t, want.results, got.results, name)
				assert.Equal(t, want.err, got.err, name)
				assert.Equal(t, want.causes, got.causes, name)
				assert.Empty(t, want.warns, name)

				assertNoNewField(t, name, got)
				for _, said := range slices.Concat(got.warns, texts(got.reports)) {
					assert.NotContains(t, said, "SECRET", name)
					assert.NotContains(t, said, callID, name)
				}
				if tc.anyWarn && goodBody(name, got.where) == "" {
					assert.Empty(t, got.warns, name)

					continue
				}
				if tc.anyWarn {
					switch {
					case got.err == "" && len(got.warns) > 0 && !tc.onlyMissing: // the call takes the first of the values
						assert.Contains(t, got.warns[0], "kind=new-field", name)
					case !strings.Contains(got.err, "outside the period"): // the error of the iterator over pages
						assert.Equal(t, got.err != "", len(got.warns) == 1, "%s: %s", name, got.err)
					}
					assert.LessOrEqual(t, len(got.warns), 1, name)
					if tc.onlyMissing {
						assert.Empty(t, got.reports, name)
						for _, warn := range got.warns {
							assert.Contains(t, warn, " was missing", name)
						}
					}

					continue
				}
				if tc.reports == nil || !tc.reports(got.where, goodBody(name, got.where)) {
					assert.Empty(t, got.warns, name)

					continue
				}
				if assert.Len(t, got.reports, 1, "%s: %s", name, got.err) {
					report := string(got.reports[0].JSON())
					assert.Contains(t, report, `"kind":"`+tc.kind+`"`, name)
					assert.Contains(t, report, `"where":"`+got.where+`"`, name)
					if request := requestPart.FindString(report); name != "personal.Client.SetWebHookWithFilter" {
						assert.NotContains(t, request, `"?"`, "%s: a name that the request's type lacks", name)
					}
					assert.Equal(t, got.sent, !strings.Contains(requestPart.FindString(report), `"body":null`), "%s: %s needs its type in Requests", name, got.where)
					if tc.local {
						assert.Error(t, got.reports[0].Validate(undoc.SharedVocab()), name)

						continue
					}
					// The version of a test binary and the date of the bubble are not the server's.
					report = envField.ReplaceAllString(report, `"sdk":"go-monobank-sdk 2.4.0"${1}2026-12-31"`)
					assert.NoError(t, undoc.Validate([]byte(report), undoc.SharedVocab()), name)
				}
			}
		})
	}
}

// withNewField is body with a key that no model has in its outermost object, or
// in each one of its outermost list.
func withNewField(body string) string {
	var v any
	if json.Unmarshal([]byte(body), &v) != nil {
		return body
	}
	add := func(v any) {
		if fields, ok := v.(map[string]any); ok {
			fields["SECRET"] = []any{map[string]any{"SECRET": 1}}
		}
	}
	add(v)
	if rows, ok := v.([]any); ok {
		for _, row := range rows {
			add(row)
		}
	}
	out, _ := json.Marshal(v)

	return string(out)
}

// assertNoNewField checks that an answer the call did not take was not looked at
// for new fields. The end of a poll or of an iteration is no such answer.
func assertNoNewField(t *testing.T, name string, got outcome) {
	t.Helper()
	// A pager may stop at a page that the call for one takes.
	if _, pager := pagers[name]; pager || got.err == "" || slices.Contains(got.causes, context.Canceled) {
		return
	}
	for _, rep := range got.reports {
		assert.NotEqual(t, "new-field", rep.Kind().String(), "%s: %s", name, got.err)
	}
}

// Every field that the specs give for an answer is one of the model that a call
// decodes it into, or one the SDK leaves out on purpose.
func TestClientCalls_DocumentedFields(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/undocumented/answers.json")
	require.NoError(t, err)
	var documented map[string][]string
	require.NoError(t, json.Unmarshal(raw, &documented))
	seen := map[string]bool{}
	for name, got := range callAll(t, certificateRequest(t), true, func(_ int, body string, status int) (int, string) {
		return status, enumValue.ReplaceAllString(body, "$1")
	}) {
		for model, lacks := range got.looked {
			seen[got.where] = true
			assert.Empty(t, lacks(documented[got.where]), "%s, %s, %s", name, got.where, model)
		}
	}
	for where := range documented {
		assert.True(t, seen[where], "no answer of %s was looked at", where)
	}
}

// withoutKey is body without its nth key, counted through all its levels, and
// the path of that key; "" when there are fewer.
func withoutKey(body string, n int) (without, path string) {
	var v any
	_ = json.Unmarshal([]byte(body), &v)
	var walk func(v any, at string)
	walk = func(v any, at string) {
		switch v := v.(type) {
		case []any:
			if len(v) > 0 {
				walk(v[0], at+"[]")
			}
		case map[string]any:
			for _, key := range slices.Sorted(maps.Keys(v)) {
				if n--; n == 0 {
					delete(v, key)
					path = strings.TrimPrefix(at+"."+key, ".")
				} else {
					walk(v[key], at+"."+key)
				}
			}
		}
	}
	walk(v, "")
	out, _ := json.Marshal(v)

	return string(out), path
}

// pagers are the methods that need a field, for the next page, that the answer
// itself may lack.
var pagers = map[string]string{
	"business.Client.StatementAll":      "[].time",
	"business.Client.ContactsAll":       "hasMore",
	"business.Client.SearchContactsAll": "hasMore",

	"acquiring.Client.SubscriptionListAll":     "pagination.totalPages",
	"acquiring.Client.SubscriptionPaymentsAll": "pagination.totalPages",
}

// A call that fails because a field did not come gives one warn, which names
// the field, and no report.
func TestClientCalls_MissingField(t *testing.T) {
	csr := certificateRequest(t)
	whole := callAll(t, csr, true, func(_ int, body string, status int) (int, string) {
		return status, enumValue.ReplaceAllString(body, "$1")
	})
	// done are the methods whose answer has no n-th field any more: it would be whole again.
	done := map[string]bool{}
	for n, more := 1, true; more; n++ {
		more = false
		answer := func(_ int, body string, status int) (int, string) {
			if body == "" {
				return status, ""
			}
			without, _ := withoutKey(enumValue.ReplaceAllString(body, "$1"), n)

			return status, without
		}
		reporting, plain := callAllBut(t, csr, true, done, answer), callAllBut(t, csr, false, done, answer)
		for name, got := range reporting {
			want := plain[name]
			assert.Equal(t, want.trace, got.trace, name)
			assert.Equal(t, want.results, got.results, name)
			assert.Equal(t, want.err, got.err, name)
			path := ""
			if body := goodBody(name, got.where); body != "" {
				_, path = withoutKey(body, n)
			}
			if path == "" {
				done[name] = true

				continue
			}
			more = true
			assert.Empty(t, got.reports, "%s without %s", name, path)
			if got.err == whole[name].err || strings.HasPrefix(pagers[name], path) {
				assert.Empty(t, got.warns, "%s without %s", name, path)

				continue
			}
			if assert.Len(t, got.warns, 1, "%s without %s: %s", name, path, got.err) {
				assert.Contains(t, got.warns[0], ", and "+path+" was missing", name)
				assert.NotContains(t, got.warns[0], "SECRET", name)
			}
		}
	}
}

// spoilt is a good answer that cannot be used, with code in it if that is not
// empty. ok is false for one that is no object or has nothing to spoil.
func spoilt(body, code string, spoil func(fields map[string]any)) (out string, ok bool) {
	var fields map[string]any
	if json.Unmarshal([]byte(enumValue.ReplaceAllString(body, "$1")), &fields) != nil {
		return "", false
	}
	spoil(fields)
	if code != "" {
		fields["errCode"] = code
	}
	b, _ := json.Marshal(fields)

	return string(b), true
}

// An errCode explains why an answer lacks a field or has one that cannot be
// read, so there is nothing to report of it. The error names the code.
func TestClientCalls_ErrCode(t *testing.T) {
	csr := certificateRequest(t)
	for what, spoil := range map[string]func(map[string]any){
		"without the fields": func(fields map[string]any) {
			clear(fields)
			fields["extra"] = "data"
		},
		"unreadable": func(fields map[string]any) {
			for name := range fields {
				fields[name] = []any{map[string]any{"a": 1}, 7}
			}
		},
	} {
		with := func(code string) map[string]outcome {
			return callAll(t, csr, true, func(_ int, body string, status int) (int, string) {
				out, _ := spoilt(body, code, spoil)

				return status, out
			})
		}
		coded, plain := with("Q7"), with("")
		seen := map[string]int{}
		for name, want := range plain {
			if _, ok := spoilt(goodBody(name, want.where), "", spoil); !ok || want.err == "" || len(want.warns) == 0 {
				continue
			}
			pkg, _, _ := strings.Cut(name, ".")
			seen[pkg]++
			assert.Len(t, want.warns, 1, "%s %s", name, what)
			got := coded[name]
			assert.Equal(t, 1, strings.Count(got.err, "Q7"), "%s %s: %s", name, what, got.err)
			assert.Empty(t, got.warns, "%s %s", name, what)
			assert.Empty(t, got.reports, "%s %s", name, what)
		}
		for _, pkg := range []string{"bank", "personal", "corporate", "business", "acquiring", "openbanking", "installment"} {
			assert.NotZero(t, seen[pkg], "%s %s", pkg, what)
		}
		t.Log(what, seen)
	}
}

func texts(reports []*undoc.Report) (out []string) {
	for _, r := range reports {
		out = append(out, string(r.JSON()), r.Warn(), r.IssueURL())
	}

	return out
}

// transport answers with what f gives.
type transportFunc func(*http.Request) (status int, body string)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	status, body := f(req)

	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func capture(t *testing.T) *[]*undoc.Report {
	t.Helper()
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
	var mu sync.Mutex
	got := new([]*undoc.Report)
	stop, ok := undoc.Capture(func(r *undoc.Report) {
		mu.Lock()
		defer mu.Unlock()
		*got = append(*got, r)
	})
	require.True(t, ok)
	t.Cleanup(stop)

	return got
}

// Only the last attempt of a call is looked at, after all that the call does.
func TestClientCalls_LastAttempt(t *testing.T) {
	const unknown = `{"clientId":"a","accounts":[{"id":"b","type":"zz","currencyCode":980}]}`
	for name, tc := range map[string]struct {
		bodies []string // "" is a 500, which is tried again
		want   []string
	}{
		"fails to the end":   {[]string{"", "", ""}, nil},
		"then a new status":  {[]string{"", "", "418"}, []string{`"kind":"unexpected-status"`, `"attempt":3`}},
		"then a new value":   {[]string{"", unknown}, []string{`"kind":"unknown-value"`, `"attempt":2`}},
		"then a good answer": {[]string{"", "", `{"clientId":"a"}`}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				got := capture(t)
				sent, answered := 0, 0
				c := personal.New("t", monobank.WithLogger(slog.New(slog.DiscardHandler)),
					monobank.WithHTTPClient(&http.Client{Transport: transportFunc(func(*http.Request) (int, string) {
						body := tc.bodies[sent]
						sent++
						switch body {
						case "":
							return http.StatusInternalServerError, `{"x":1}`
						case "418":
							return http.StatusTeapot, `{"x":1}`
						default:
							return http.StatusOK, body
						}
					})}),
					monobank.WithResponseHook(func(*http.Response, error) {
						answered++
						assert.Empty(t, *got)
					}))
				_, _ = c.ClientInfo(t.Context())
				assert.Equal(t, len(tc.bodies), sent)
				assert.Equal(t, len(tc.bodies), answered)
				if tc.want == nil {
					assert.Empty(t, *got)

					return
				}
				require.Len(t, *got, 1)
				for _, want := range tc.want {
					assert.Contains(t, string((*got)[0].JSON()), want)
				}
			})
		})
	}
}

// Calls at once do not take each other's answers.
func TestClientCalls_AtOnce(t *testing.T) {
	got := capture(t)
	c := personal.New("t", monobank.WithLogger(slog.New(slog.DiscardHandler)),
		monobank.WithHTTPClient(&http.Client{Transport: transportFunc(func(r *http.Request) (int, string) {
			if r.Method == http.MethodGet {
				return http.StatusOK, `{"clientId":"a","accounts":[{"id":"b","type":"zz","currencyCode":980}]}`
			}

			return http.StatusTeapot, "{}"
		})}))
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() { _, _ = c.ClientInfo(t.Context()) })
		wg.Go(func() { _, _ = c.PaymentStatus(t.Context(), "p") })
	}
	wg.Wait()
	kinds := map[string]bool{}
	for _, r := range *got {
		kinds[r.Kind().String()+" "+r.Where().String()] = true
	}
	assert.Equal(t, map[string]bool{
		"unknown-value GET /personal/client-info":         true,
		"unexpected-status POST /personal/payment/status": true,
	}, kinds)
	assert.Len(t, *got, 2)
}

// brokenBody fails after its text.
type brokenBody struct{ io.Reader }

func (b brokenBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		err = errors.New("the connection broke")
	}

	return n, err
}

func (brokenBody) Close() error { return nil }

// An answer that was not read to its end is not looked at.
func TestClientCalls_BrokenBody(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		sent   int
	}{
		{http.StatusOK, `{"clientId":`, 3},
		{http.StatusOK, `<html>`, 1}, // no JSON, whole or not
		{http.StatusTeapot, `{"clientId":7}`, 1},
	} {
		var h answerer
		sent := 0
		undoc.ResetForTests()
		c := personal.New("t", monobank.WithRetry(3, 1, 1), monobank.WithLogger(slog.New(&h)),
			monobank.WithRoundTripper(doFunc(func(r *http.Request) (*http.Response, error) {
				sent++

				return &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: brokenBody{strings.NewReader(tc.body)}, Request: r}, nil
			})))
		_, err := c.ClientInfo(t.Context())
		assert.Error(t, err)
		assert.Empty(t, h.warns, "%d %s", tc.status, tc.body)
		assert.Equal(t, tc.sent, sent, "%d %s", tc.status, tc.body)
	}
}

type doFunc func(*http.Request) (*http.Response, error)

func (f doFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// readFunc is a body that calls a function before it is read.
type readFunc struct {
	io.Reader
	before func()
}

func (r readFunc) Read(p []byte) (int, error) {
	r.before()

	return r.Reader.Read(p)
}

func (readFunc) Close() error { return nil }

// A call that the transport makes with the context of the request, also after
// the answer came, has an answer of its own.
func TestClientCalls_FromTheTransport(t *testing.T) {
	got := capture(t)
	other := monobank.New(monobank.WithHTTPClient(&http.Client{
		Transport: transportFunc(func(*http.Request) (int, string) { return http.StatusOK, `[]` }),
	}))
	c := personal.New("t", monobank.WithLogger(slog.New(slog.DiscardHandler)),
		monobank.WithRoundTripper(doFunc(func(r *http.Request) (*http.Response, error) {
			body := readFunc{strings.NewReader(`{"clientId":"a","accounts":[{"id":"b","type":"zz"}]}`), func() {
				req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "/bank/currency", http.NoBody)
				require.NoError(t, err)
				var out any
				assert.NoError(t, other.Do(req, &out, http.StatusOK))
			}}

			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: body, Request: r}, nil
		})))
	_, err := c.ClientInfo(t.Context())
	require.NoError(t, err)
	require.Len(t, *got, 1)
	assert.Equal(t, "GET /personal/client-info", (*got)[0].Where().String())
}

// FuzzClientCall gives the calls of a client any answer. They end as without
// reports, and what is said of the answer has only the words of the SDK.
func FuzzClientCall(f *testing.F) {
	type client struct {
		personal  *personal.Client
		acquiring *acquiring.Client
		inst      *installment.Client
		jar       *jar.Client
	}
	calls := []func(context.Context, client) (any, error){
		func(ctx context.Context, c client) (any, error) { return c.personal.ClientInfo(ctx) },
		func(ctx context.Context, c client) (any, error) { return c.personal.PaymentStatus(ctx, callID) },
		func(ctx context.Context, c client) (any, error) {
			return c.personal.Transactions(ctx, callID, time.Unix(1, 0), time.Unix(2, 0))
		},
		func(ctx context.Context, c client) (any, error) {
			return c.acquiring.Statement(ctx, time.Unix(1, 0), time.Unix(2, 0), "")
		},
		func(ctx context.Context, c client) (any, error) { return c.acquiring.InvoiceStatus(ctx, callID) },
		func(ctx context.Context, c client) (any, error) {
			return c.acquiring.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 1})
		},
		func(ctx context.Context, c client) (any, error) { return c.inst.OrderState(ctx, callID) },
		func(ctx context.Context, c client) (any, error) { return c.inst.DailyReport(ctx, "2026-01-02") },
		func(ctx context.Context, c client) (any, error) { return c.jar.ByLongID(ctx, callID) },
	}
	for i, body := range []string{
		clientInfoJSON, paymentJSON, statementJSON,
		answers["GET /api/merchant/statement"], invoiceJSON, answers["POST /api/merchant/invoice/create"],
		orderJSON, answers["POST /api/store/report"], answers["GET /bank/jar/{longJarId}"],
	} {
		f.Add(uint8(i), uint16(http.StatusOK), enumValue.ReplaceAllString(body, "newKind"))
		f.Add(uint8(i), uint16(http.StatusTeapot), body)
		f.Add(uint8(i), uint16(http.StatusOK), body[1:])
	}
	f.Add(uint8(3), uint16(http.StatusOK), `{"list":[{"invoiceId":"IvanPetrenko","status":"x","amount":1,"ccy":"IvanPetrenko"}]}`)
	f.Add(uint8(3), uint16(http.StatusOK), `{"list":[{"invoiceId":"a","status":"x","amount":1,"ccy":1,"cancelList":[null]},5]}`)
	f.Add(uint8(0), uint16(http.StatusOK), `{"clientId":7,"x":"IvanPetrenko"}`)
	// Two unknown values and a field that is left out give a report each.
	odd := strings.Replace(enumValue.ReplaceAllString(clientInfoJSON, "newKind"), `"iban":"SECRET"`, `"iban":[7]`, 1)
	f.Add(uint8(0), uint16(http.StatusOK), odd)

	vocab, words := undoc.SharedVocab(), undoc.Vocabulary()
	f.Fuzz(func(t *testing.T, call uint8, status uint16, body string) {
		reports := capture(t)
		status = 200 + (status-200)%400 // 200 to 599 stay
		do := func(reporting bool) (any, string) {
			installed := undocopt.Of
			defer func() { undocopt.Of = installed }()
			if !reporting {
				undocopt.Of = func(any) *func() *undocopt.Package { return new(func() *undocopt.Package) }
			}
			h := &http.Client{Transport: transportFunc(func(*http.Request) (int, string) { return int(status), body })}
			o := []monobank.Option{
				monobank.WithRetry(1, 0, 0), monobank.WithLogger(slog.New(slog.DiscardHandler)), monobank.WithHTTPClient(h),
			}
			undoc.Configure(&undoc.Settings{Logger: slog.New(slog.DiscardHandler)})
			undoc.StopForTests(!reporting) // the clients with an HTTP layer of their own do not ask undocopt.Of
			inst, err := installment.New("t", "t", installment.WithHTTPClient(h), installment.WithRetry(1, 0, 0))
			require.NoError(t, err)
			jars, err := jar.New(jar.WithHTTPClient(h), jar.WithRetry(1, 0, 0))
			require.NoError(t, err)
			c := client{personal.New("t", o...), acquiring.New("t", o...), inst, jars}
			got, err := calls[int(call)%len(calls)](t.Context(), c)

			return got, fmt.Sprint(err)
		}
		want, wantErr := do(false)
		if len(*reports) > 0 {
			t.Fatal("a client without reports made one")
		}
		got, gotErr := do(true)
		if !reflect.DeepEqual(got, want) || gotErr != wantErr {
			t.Fatalf("with reports %v, %s; without %v, %s", got, gotErr, want, wantErr)
		}
		// Four unknown values, four fields that were left out, and four new ones.
		kinds := map[undoc.Kind]int{}
		for _, r := range *reports {
			kinds[r.Kind()]++
		}
		news, unknown := kinds[undoc.NewField], kinds[undoc.UnknownValue]
		if len(*reports)-news-unknown > 1 || unknown > 8 || news > 4 || news > 0 && gotErr != "<nil>" {
			t.Fatalf("%v, %s", kinds, gotErr)
		}
		for _, r := range *reports {
			var parts map[string]json.RawMessage
			if err := json.Unmarshal(r.JSON(), &parts); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"sdk", "platform", "date"} {
				delete(parts, name)
			}
			rest, _ := json.Marshal(parts)
			if bad := strangers(t, rest, func(s string, _ bool) bool {
				_, isType := undoc.ParseTypes(s)

				return isType || slices.Contains(words, s) || vocab.HasWhere(s) || pathInVocab(s, vocab)
			}); len(bad) > 0 {
				t.Fatalf("the report has %q: %s", bad, rest)
			}
		}
	})
}

func pathInVocab(path string, vocab undoc.Vocab) bool {
	for name := range strings.SplitSeq(strings.ReplaceAll(path, "[]", ""), ".") {
		if name != "" && name != "?" && !vocab.HasName(name) {
			return false
		}
	}

	return true
}

// An answer that decoded and lacks nothing, but that the call does not take,
// is not looked at for new fields.
func TestClientCalls_NoNewFieldsOfARefusedAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		call func(context.Context, ...monobank.Option) error
	}{
		"ServerKey": {`{"serverKeyId":"a","serverPubKey":"no key","new":1}`, func(ctx context.Context, o ...monobank.Option) error {
			_, err := bank.New(o...).ServerKey(ctx)

			return err
		}},
		"MonoID": {`{"clientId":"a","new":1}`, func(ctx context.Context, o ...monobank.Option) error {
			c, err := corporate.New(corpAuth{}, o...)
			require.NoError(t, err)
			_, err = c.MonoID(ctx, "a")
			require.ErrorIs(t, err, corporate.ErrNoMonoIDData)

			return err
		}},
		"Grants": {`{"grants":[],"nextCursor":{},"new":1}`, func(ctx context.Context, o ...monobank.Option) error {
			c, err := corporate.New(corpAuth{}, o...)
			require.NoError(t, err)
			_, err = c.Grants(ctx, 1, "")
			require.ErrorIs(t, err, corporate.ErrGrantsUnreadable)

			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			got := capture(t)
			require.Error(t, tc.call(t.Context(), monobank.WithLogger(slog.New(slog.DiscardHandler)),
				monobank.WithHTTPClient(&http.Client{Transport: transportFunc(func(*http.Request) (int, string) { return http.StatusOK, tc.body })})))
			assert.Empty(t, *got)
			undoc.Looked(func(where string, _ *undoc.Registry, _ reflect.Type) { t.Error("looked at", where) })
		})
	}
}
