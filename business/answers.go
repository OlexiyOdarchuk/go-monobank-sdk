package business

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/vtopc/epoch"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/ccy"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// The types below read answers for the client's methods. Unlike the
// exported types, they tell a field that is missing or null from a zero,
// so that a balance or a count nobody sent is not returned as 0.

// noFieldError reports a missing or blank field in a 200 response.
// It wraps [monobank.ErrEmptyResponse] but gives its own message
// because the response may have a body.
type noFieldError string

func (field noFieldError) Error() string { return "business: the response has no " + string(field) }

func (noFieldError) Unwrap() error { return monobank.ErrEmptyResponse }

// inRow names a field of row i of a list, counting from 1.
func inRow(field string, i int) string { return fmt.Sprintf("%s in row %d", field, i+1) }

// lostRows is the error for the rows of an answer's list that cannot be read,
// nil if there are none. The others are returned beside it.
func lostRows(list string, lost []rowerr.Lost) error {
	return rowerr.New(list, lost, "business: ", func(l rowerr.Lost) error {
		if l.Missing {
			return noFieldError(inRow(l.Field, l.Index))
		}

		return fmt.Errorf("business: row %d: %w", l.Index+1, l.Err)
	})
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

// textOrNumber is a field the spec gives the type string and, for
// counterEdrpou, a number as the example. A number is kept as it is
// written; null leaves the text empty.
type textOrNumber string

func (t *textOrNumber) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && (data[0] == '-' || data[0] >= '0' && data[0] <= '9') {
		*t = textOrNumber(data)

		return nil
	}

	return json.Unmarshal(data, (*string)(t))
}

// balanceValue is a balance: a JSON number, as the spec says, or a string
// that holds one. A missing or null balance is not set.
type balanceValue struct {
	value float64
	set   bool
}

var errBalanceText = errors.New("business: balance is not a number")

func (b *balanceValue) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '"' {
		var v *float64
		if err := json.Unmarshal(data, &v); err != nil {
			return err
		}
		if b.set = v != nil; b.set {
			b.value = *v
		}

		return nil
	}
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	// The text goes through encoding/json, not strconv, which also reads
	// "NaN" and hexadecimal. The error does not repeat the text.
	var v *float64
	if err := json.Unmarshal([]byte(text), &v); err != nil || v == nil {
		return errBalanceText
	}
	b.value, b.set = *v, true

	return nil
}

type accountAnswer struct {
	Account
	// These hide the fields of Account.
	Balance  balanceValue `json:"balance"`
	Currency ccy.Code     `json:"currency"`
}

// account returns the account or the name of the field it lacks.
func (a accountAnswer) account() (out Account, missing string) {
	switch {
	case blank(a.IBAN):
		return Account{}, "iban"
	case a.Currency == 0:
		return Account{}, "currency"
	case !a.Balance.set:
		return Account{}, "balance"
	}
	out = a.Account
	out.Balance, out.Currency = a.Balance.value, int(a.Currency)

	return out, ""
}

// Lacks implements [rowerr.Lacker].
func (a accountAnswer) Lacks() string {
	_, missing := a.account()

	return missing
}

// keepID takes the id from the start of body, an answer that broke off. Without
// one it leaves what an earlier attempt of the same call brought: the
// Idempotency-Key is the same, so the id is too.
func keepID(id *string, body []byte) {
	if came := jsonfield.TextBefore(body, "id"); !blank(came) {
		*id = came
	}
}

type paymentPreparedAnswer struct{ PaymentPrepared }

// ReadPart takes the id from an answer that broke off or is no JSON as a whole:
// the client calls it.
func (a *paymentPreparedAnswer) ReadPart(body []byte) { keepID(&a.ID, body) }

// The timestamps of a salary registry are for information, so one of another
// type than the spec's string does not cost the rest of the answer: a number is
// kept as text, anything else is left out.

type registryCreatedAnswer struct {
	SalaryRegistryCreated
	CreateTimestamp lenient.Text `json:"createTimestamp"` // hides that of SalaryRegistryCreated
}

// ReadPart takes the id from an answer that broke off or is no JSON as a whole:
// the client calls it.
func (a *registryCreatedAnswer) ReadPart(body []byte) { keepID(&a.ID, body) }

func (a registryCreatedAnswer) result() *SalaryRegistryCreated {
	out := a.SalaryRegistryCreated
	out.CreateTimestamp = string(a.CreateTimestamp)

	return &out
}

type batchAcceptedAnswer struct {
	SalaryRegistryBatchAccepted
	CreateTimestamp lenient.Text `json:"createTimestamp"` // hides that of SalaryRegistryBatchAccepted
}

// ReadPart takes the id from an answer that broke off or is no JSON as a whole:
// the client calls it.
func (a *batchAcceptedAnswer) ReadPart(body []byte) { keepID(&a.ID, body) }

func (a batchAcceptedAnswer) result() *SalaryRegistryBatchAccepted {
	out := a.SalaryRegistryBatchAccepted
	out.CreateTimestamp = string(a.CreateTimestamp)

	return &out
}

type registryStatusAnswer struct {
	SalaryRegistryStatus
	UpdatedAt lenient.Text `json:"updatedAt"` // hides that of SalaryRegistryStatus
}

func (a registryStatusAnswer) result() *SalaryRegistryStatus {
	out := a.SalaryRegistryStatus
	out.UpdatedAt = string(a.UpdatedAt)

	return &out
}

type balancePointAnswer struct {
	BalancePoint
	Balance balanceValue `json:"balance"` // hides BalancePoint.Balance
}

// Lacks implements [rowerr.Lacker].
func (b balancePointAnswer) Lacks() string {
	if !b.Balance.set {
		return "balance"
	}

	return ""
}

// statementRow is a [StatementItem] that knows whether the amount came.
type statementRow struct {
	StatementItem

	hasAmount bool
}

func (r *statementRow) UnmarshalJSON(data []byte) (err error) {
	r.StatementItem, r.hasAmount, err = decodeStatementItem(data)

	return err
}

// Lacks implements [rowerr.Lacker].
func (r statementRow) Lacks() string {
	if !r.hasAmount {
		return "amount"
	}

	return ""
}

// contactsAnswer is a [ContactsPage] that knows whether hasMore came and which
// contacts cannot be read.
type contactsAnswer struct {
	HasMore  *bool                `json:"hasMore"`
	Contacts rowerr.List[Contact] `json:"contacts"`
}

func (a *contactsAnswer) page() *ContactsPage {
	return &ContactsPage{HasMore: a.HasMore != nil && *a.HasMore, Contacts: a.Contacts.Rows}
}

// Model and Dropped are for the reports of undocumented behaviour, see package
// undocopt.
func (a *contactsAnswer) Model() any { return a.page() }

func (*contactsAnswer) Dropped() []lenient.Left { return nil }

// recipientsAnswer is a [SalaryRegistryRecipientSearchResponse] that knows which
// recipients cannot be read.
type recipientsAnswer struct {
	SalaryRegistryRecipientSearchResponse
	Recipients rowerr.List[SalaryRegistryRecipient] `json:"recipients"` // hides that of the response
}

func (a *recipientsAnswer) result() *SalaryRegistryRecipientSearchResponse {
	out := a.SalaryRegistryRecipientSearchResponse
	out.Recipients = a.Recipients.Rows

	return &out
}

// Model and Dropped are for the reports of undocumented behaviour, see package
// undocopt.
func (a *recipientsAnswer) Model() any { return a.result() }

func (*recipientsAnswer) Dropped() []lenient.Left { return nil }

// payslipResult is the inner object of a payslip answer. missing returns
// the path of the first field without which the answer says nothing or
// would report a count that nobody sent.
type payslipResult[T any] interface {
	*T
	missing() string
}

// payslipAnswer is the envelope of a payslip answer.
type payslipAnswer[T any] struct {
	Result *T `json:"result"`
}

// readPayslipAnswer unwraps mono's `{"result": ...}` envelope used by
// /ext/v1/payslips/* and /ext/v1/payslip-imports/* responses.
func readPayslipAnswer[T any, P payslipResult[T]](seen *undocopt.Answer, body []byte) (*T, error) {
	var wrap payslipAnswer[T]
	// A Decoder, as in monobank.Client.Do.
	var answer json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(jsonfield.WithoutMark(body))).Decode(&answer); err != nil {
		if errors.Is(err, io.EOF) {
			err = monobank.ErrEmptyResponse
		} else {
			seen.Decoded(&wrap, nil, err)
		}

		return nil, fmt.Errorf("decode response: %w", jsonfield.NotJSON(err))
	}
	err := lenient.Unmarshal(answer, &wrap)
	seen.Decoded(&wrap, answer, err)
	if err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if wrap.Result == nil {
		return nil, seen.Missing("result", noFieldError("result"))
	}
	if field := P(wrap.Result).missing(); field != "" {
		return nil, seen.Missing("result."+field, noFieldError("result."+field))
	}

	return wrap.Result, nil
}

// answerBody is the body of an answer with the expected status. The
// client copies into it only once that status has come, so received tells an
// error in the body from one before the answer.
type answerBody struct {
	bytes.Buffer
	received bool
}

// ReadFrom is what [io.Copy] calls, also for an empty body.
func (b *answerBody) ReadFrom(r io.Reader) (int64, error) {
	b.received = true

	return b.Buffer.ReadFrom(r)
}

// writePayslips sends a payslip write and returns the body of its answer. Any
// error after a 200 has come is a payslipOutcomeError.
func (c *Client) writePayslips(req *http.Request) (*undocopt.Answer, []byte, error) {
	ctx, seen := undocopt.Watch(req.Context())
	*req = *req.WithContext(ctx)
	var body answerBody
	if err := c.do(req, &body, http.StatusOK); err != nil {
		var refused *monobank.APIError
		switch {
		case !body.received:
			return nil, nil, err
		case errors.As(err, &refused): // a 200 with an error code
			return nil, nil, payslipOutcomeError{refused}
		case !jsonfield.Whole(jsonfield.WithoutMark(body.Bytes())): // whole JSON is enough
			return nil, nil, payslipOutcomeError{err}
		}
	}

	return seen, body.Bytes(), nil
}

// payslipOutcomeError is the error of a payslip write that the bank
// answered with 200 and a body that cannot be used. The endpoint takes no
// idempotency key, so the error says not to repeat the call blindly. It
// wraps [ErrOutcomeUnknown], whose text speaks of an earlier attempt, and
// gives its own message.
type payslipOutcomeError struct{ cause error }

func (e payslipOutcomeError) Error() string {
	return "business: the outcome is unknown: the bank answered 200, but the answer cannot be used; " +
		"do not just repeat the call, read ImportStatus first: " + e.cause.Error()
}

func (e payslipOutcomeError) Unwrap() []error { return []error{ErrOutcomeUnknown, e.cause} }

// countField is a count of an answer, nil when it did not come.
type countField struct {
	name  string
	value *int
}

func missingCount(prefix string, counts ...countField) string {
	for _, c := range counts {
		if c.value == nil {
			return prefix + c.name
		}
	}

	return ""
}

type batchStatsAnswer struct {
	EmployeesInBatch *int `json:"employeesInBatch"`
	SuccessInBatch   *int `json:"successInBatch"`
	FailedInBatch    *int `json:"failedInBatch"`
}

type overallStatsAnswer struct {
	TotalEmployees        *int `json:"totalEmployees"`
	TotalSuccessEmployees *int `json:"totalSuccessEmployees"`
	TotalFailedEmployees  *int `json:"totalFailedEmployees"`
}

type uploadAnswer struct {
	BatchPayslipResponse
	BatchStats   *batchStatsAnswer   `json:"batchStats"`
	OverallStats *overallStatsAnswer `json:"overallStats"`
}

func (a *uploadAnswer) missing() string {
	switch {
	case blank(a.Status):
		return "status"
	case a.BatchStats == nil:
		return "batchStats"
	case a.OverallStats == nil:
		return "overallStats"
	}
	if field := missingCount("batchStats.", countField{"employeesInBatch", a.BatchStats.EmployeesInBatch},
		countField{"successInBatch", a.BatchStats.SuccessInBatch},
		countField{"failedInBatch", a.BatchStats.FailedInBatch}); field != "" {
		return field
	}

	return missingCount("overallStats.", countField{"totalEmployees", a.OverallStats.TotalEmployees},
		countField{"totalSuccessEmployees", a.OverallStats.TotalSuccessEmployees},
		countField{"totalFailedEmployees", a.OverallStats.TotalFailedEmployees})
}

func (a *uploadAnswer) response() *BatchPayslipResponse {
	out := a.BatchPayslipResponse
	out.BatchStats = BatchStats{
		EmployeesInBatch: *a.BatchStats.EmployeesInBatch,
		SuccessInBatch:   *a.BatchStats.SuccessInBatch,
		FailedInBatch:    *a.BatchStats.FailedInBatch,
	}
	out.OverallStats = OverallStats{
		TotalEmployees:        *a.OverallStats.TotalEmployees,
		TotalSuccessEmployees: *a.OverallStats.TotalSuccessEmployees,
		TotalFailedEmployees:  *a.OverallStats.TotalFailedEmployees,
	}

	return &out
}

type importStatusAnswer struct {
	ImportStatusResponse
	// These hide the counts of ImportStatusResponse.
	TotalEmployees        *int `json:"totalEmployees"`
	TotalSuccessEmployees *int `json:"totalSuccessEmployees"`
	TotalFailedEmployees  *int `json:"totalFailedEmployees"`
}

func (a *importStatusAnswer) missing() string {
	if blank(string(a.Status)) {
		return "status"
	}

	return missingCount("", countField{"totalEmployees", a.TotalEmployees},
		countField{"totalSuccessEmployees", a.TotalSuccessEmployees},
		countField{"totalFailedEmployees", a.TotalFailedEmployees})
}

func (a *importStatusAnswer) response() *ImportStatusResponse {
	out := a.ImportStatusResponse
	out.TotalEmployees = *a.TotalEmployees
	out.TotalSuccessEmployees = *a.TotalSuccessEmployees
	out.TotalFailedEmployees = *a.TotalFailedEmployees

	return &out
}

type sendAnswer struct {
	SendResult
	EmployeesSent *int `json:"employeesSent"`
}

func (a *sendAnswer) missing() string {
	if blank(a.Status) {
		return "status"
	}

	return missingCount("", countField{"employeesSent", a.EmployeesSent})
}

type statementItemFields StatementItem

// statementItemWire is the JSON of a [StatementItem].
type statementItemWire struct {
	statementItemFields
	// Shallower than the same-named fields of [StatementItem], so encoding/json
	// fills these. For the times and the amount null leaves a pointer
	// nil; epoch.Seconds would fail on it.
	Time          *epoch.Seconds `json:"time"`
	CompletedTime *epoch.Seconds `json:"completedTime"`
	Amount        *money.Money   `json:"amount"`
	CurrencyCode  textOrNumber   `json:"currencyCode"`
	CounterEdrpou textOrNumber   `json:"counterEdrpou"`
}

// decodeStatementItem reads one operation of a statement; see
// [StatementItem.UnmarshalJSON]. hasAmount is false for a missing or null
// amount.
func decodeStatementItem(data []byte) (item StatementItem, hasAmount bool, err error) {
	var r statementItemWire
	if err := json.Unmarshal(data, &r); err != nil {
		return StatementItem{}, false, err
	}
	item = StatementItem(r.statementItemFields)
	if r.Time != nil {
		item.Time = *r.Time
	}
	if r.CompletedTime != nil {
		item.CompletedTime = *r.CompletedTime
	}
	if r.Amount != nil {
		item.Amount = *r.Amount
	}
	item.CurrencyCode, item.CounterEdrpou = string(r.CurrencyCode), string(r.CounterEdrpou)
	if c, ok := currency.Parse(item.CurrencyCode); ok {
		item.Amount.Code = c
	}

	return item, r.Amount != nil, nil
}

// noIDOfWrite is the error of a call with an Idempotency-Key that the bank
// answered with a success and without the id of what it made.
func noIDOfWrite(seen *undocopt.Answer) error {
	return notsent.Openf("%w; the operation may have been done: repeat it only with the same Idempotency-Key",
		seen.Missing("id", noFieldError("id")))
}

// do is [monobank.Client.Do] of this package: an errCode, an errorCode or an
// errorDescription in the answer is an error whatever stands beside it, see
// package errcode.
//
// v is nil for a write that needs nothing from its answer. An empty body or any
// whole JSON value is a success then, and anything else, such as a page of a
// proxy, an error that says that the operation may have been done (decision of
// 2026-12-31, as in monobank-rs).
func (c *Client) do(req *http.Request, v any, statuses ...int) error {
	if err := reqtext.URL(req.URL, "business", ErrInvalidRequest); err != nil {
		return err
	}
	*req = *req.WithContext(errcode.Strict(req.Context()))
	if v != nil {
		return c.c.Do(req, v, statuses...)
	}

	return c.c.Do(req, new(errcode.Unneeded), statuses...)
}
