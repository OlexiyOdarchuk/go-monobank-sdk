package business

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// Limits of the payslip schemas in the spec: BatchPayslipRequest.employees
// is minItems 1 and maxItems 1000 per batch; BatchEmployee.identification is
// minLength 1 and maxLength 50.
const (
	minPayslipEmployees      = 1
	maxPayslipEmployees      = 1000
	minPayslipIdentification = 1
	maxPayslipIdentification = 50
)

// checkPayslipPeriod checks the YearMonth format of the spec, YYYY-MM: four
// ASCII digits, a hyphen and a month from 01 to 12. Any year but
// 0000 is accepted, since the spec names no range for it. The error does not
// repeat the text.
func checkPayslipPeriod(period string) error {
	ok := len(period) == len("YYYY-MM") && period[4] == '-'
	for i := 0; ok && i < len(period); i++ {
		if i != 4 && (period[i] < '0' || period[i] > '9') {
			ok = false
		}
	}
	if ok {
		month := int(period[5]-'0')*10 + int(period[6]-'0')
		ok = month >= 1 && month <= 12 && period[:4] != "0000"
	}
	if !ok {
		return fmt.Errorf("%w: period must be YYYY-MM", ErrInvalidRequest)
	}

	return nil
}

// checkPayslipEmployees checks the rows of a batch against the limits of the
// spec's BatchEmployee and BatchAttribute schemas. The error names the
// employee, and the attribute, by position counting from 1, and never a value
// of the row: an identification is a tax id or a passport number, and the
// attributes are the lines of someone's pay.
func checkPayslipEmployees(employees BatchEmployees) error {
	for i := range employees {
		e := &employees[i]
		// Characters, not bytes, as minLength and maxLength count.
		if n := utf8.RuneCountInString(e.Identification); n < minPayslipIdentification || n > maxPayslipIdentification {
			return fmt.Errorf("%w: employee %d: identification must be %d to %d characters",
				ErrInvalidRequest, i+1, minPayslipIdentification, maxPayslipIdentification)
		}
		if strings.TrimSpace(e.Identification) == "" {
			return fmt.Errorf("%w: employee %d: identification is empty or blank", ErrInvalidRequest, i+1)
		}
		if err := checkNoControl(fmt.Sprintf("employee %d: identification", i+1), e.Identification); err != nil {
			return err
		}
		if len(e.Attributes) == 0 {
			return fmt.Errorf("%w: employee %d: attributes must not be empty", ErrInvalidRequest, i+1)
		}
		for j := range e.Attributes {
			a := &e.Attributes[j]
			if a.AttributeName == "" {
				return fmt.Errorf("%w: employee %d, attribute %d: attributeName must not be empty",
					ErrInvalidRequest, i+1, j+1)
			}
			if a.SortOrder < 0 {
				return fmt.Errorf("%w: employee %d, attribute %d: sortOrder must not be negative",
					ErrInvalidRequest, i+1, j+1)
			}
			for _, f := range []struct{ name, value string }{
				{"attributeName", a.AttributeName}, {"value", a.Value}, {"attributeSuffix", a.AttributeSuffix},
			} {
				if err := checkText(fmt.Sprintf("employee %d, attribute %d: %s", i+1, j+1, f.name), f.value); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// UploadPayslips uploads a batch of payslips for a period (YYYY-MM).
// Up to 1000 employees per batch; you can call it multiple times for
// the same period — the statistics accumulate in OverallStats.
// FailedEmployees lists those that could not be found in the contacts
// directory (a prior [Client.CreateContact] is required).
//
// The limits of the spec are checked first, and one that is not met is
// [ErrInvalidRequest] with no request made:
//
//   - Period: YYYY-MM
//   - Employees: 1 to 1000
//   - Identification of an employee: 1 to 50 characters, not bytes, and
//     not blank
//   - Attributes of an employee: at least 1
//   - AttributeName of an attribute: at least 1 character
//   - SortOrder of an attribute: 0 or more
//   - no control characters; AttributeName, Value and AttributeSuffix may have
//     line breaks and tabs
//
// The error names the field and, for a row, its position in the list
// counting from 1 (the employee, and the attribute); it never repeats a
// value, nor the number of employees. The first row that breaks a limit,
// in the order of the request, is the one named.
//
// The request takes no idempotency key and is sent once, unless
// [monobank.WithUnsafeRetries] is set. A 200 whose body cannot be read to
// the end (it breaks off, the deadline passes, it is longer than
// [monobank.WithMaxResponseSize] allows) or decoded, or lacks the result,
// its status or one of the counts, is an error wrapping
// [ErrOutcomeUnknown]: the payslips may have been loaded, so read
// [Client.ImportStatus] before sending them again. A missing part also
// wraps [monobank.ErrEmptyResponse].
// https://corp-api.monobank.ua/docs/#operation/batchUploadPayslips
func (c *Client) UploadPayslips(ctx context.Context, in *BatchPayslipRequest) (*BatchPayslipResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if n := len(in.Employees); n < minPayslipEmployees || n > maxPayslipEmployees {
		return nil, fmt.Errorf("%w: employees must be %d to %d",
			ErrInvalidRequest, minPayslipEmployees, maxPayslipEmployees)
	}
	if err := checkPayslipPeriod(in.Period); err != nil {
		return nil, err
	}
	if err := checkPayslipEmployees(in.Employees); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "business", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/ext/v1/payslips/batch", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	seen, answer, err := c.writePayslips(req)
	defer seen.Done()
	if err != nil {
		return nil, err
	}
	out, err := readPayslipAnswer[uploadAnswer](seen, answer)
	if err != nil {
		return nil, payslipOutcomeError{err}
	}

	return out.response(), nil
}

// DeletePayslips removes uploaded payslips for a period for specific
// employees (by INN or passport number). For full removal of the
// period's import use [Client.DeleteImport]. The spec says
// identifications that are not in the import are ignored.
//
// A period that is not YYYY-MM, and a list without identifications (the
// spec says at least 1), is [ErrInvalidRequest], checked before any
// request is made, and so is an empty or blank identification. The spec
// sets no limit on the identifications, so their length is not checked.
// The error never repeats a value.
//
// By default the request is repeated after a 5xx but 501 and 505, and after
// an attempt that got no answer ([monobank.WithRetry]). A 404 on the repeat is success: the
// payslips are not in the import either way. The 404 has to have an empty body
// or a JSON object; another 4xx on the repeat, or a 404 with another body,
// gives an error that wraps [ErrOutcomeUnknown]. An attempt refused with 429
// does not count. A 404 on the first attempt is returned as an error.
// https://corp-api.monobank.ua/docs/#operation/batchDeletePayslips
func (c *Client) DeletePayslips(ctx context.Context, in *DeletePayslipsRequest) error {
	if in == nil {
		return ErrNilRequest
	}
	if err := checkPayslipPeriod(in.Period); err != nil {
		return err
	}
	if len(in.Identifications) == 0 {
		return fmt.Errorf("%w: identifications must not be empty", ErrInvalidRequest)
	}
	for i, id := range in.Identifications {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("%w: identifications: item %d is empty or blank", ErrInvalidRequest, i+1)
		}
	}
	body, err := reqtext.Marshal(in, "business", ErrInvalidRequest)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		"/ext/v1/payslips/batch", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	// The spec documents 204 here, not 200. StatusOK is accepted too:
	// this endpoint returns no body either way, so a server that
	// answers 200 is still a success and there is nothing to decode.
	return c.doDelete(req, http.StatusNoContent, http.StatusOK)
}

// ImportStatus returns the cumulative state of the payslip import
// for a period (YYYY-MM): number of employees, number of errors, and
// status LOADING/LOADED/FAILED/SENT/DELETED.
//
// A period that is not YYYY-MM is [ErrInvalidRequest], with no
// request made.
//
// An answer without the result, its status or one of the counts is an
// error wrapping [monobank.ErrEmptyResponse].
// https://corp-api.monobank.ua/docs/#operation/getImportStatus
func (c *Client) ImportStatus(ctx context.Context, period string) (*ImportStatusResponse, error) {
	if err := checkPayslipPeriod(period); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("period", period)
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/ext/v1/payslip-imports/status?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var answer []byte
	if err := c.do(req, &answer, http.StatusOK); err != nil {
		return nil, err
	}
	out, err := readPayslipAnswer[importStatusAnswer](seen, answer)
	if err != nil {
		return nil, err
	}

	return out.response(), nil
}

// DeleteImport fully removes the payslip import for a period. Unlike
// [Client.DeletePayslips], it wipes everything for the given YYYY-MM,
// not just individual employees.
//
// A period that is not YYYY-MM is [ErrInvalidRequest], with no
// request made.
//
// By default the request is repeated after a 5xx but 501 and 505, and after
// an attempt that got no answer ([monobank.WithRetry]). A 404 on the repeat is success: the
// earlier attempt deleted the import. The 404 has to have an empty body or a
// JSON object; another 4xx on the repeat, or a 404 with another body, gives an
// error that wraps [ErrOutcomeUnknown]. An attempt refused with 429 does not
// count. A 404 on the first attempt is returned as an
// error.
// https://corp-api.monobank.ua/docs/#operation/deleteImport
func (c *Client) DeleteImport(ctx context.Context, period string) error {
	if err := checkPayslipPeriod(period); err != nil {
		return err
	}
	q := url.Values{}
	q.Set("period", period)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		"/ext/v1/payslip-imports?"+q.Encode(), http.NoBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	// 204 per the spec; see [Client.DeletePayslips] on why 200 is
	// accepted as well.
	return c.doDelete(req, http.StatusNoContent, http.StatusOK)
}

// SendPayslipsToMobile makes the period's payslips available to
// employees in the mobile app; the import status then becomes SENT.
// Call after a successful [Client.UploadPayslips]. EmployeesSent is the
// number of employees the payslips were sent to — the spec does not
// describe it as a delivery or read confirmation.
//
// A period that is not YYYY-MM is [ErrInvalidRequest], with no
// request made.
//
// The request takes no idempotency key and is sent once, unless
// [monobank.WithUnsafeRetries] is set. A 200 whose body cannot be read to
// the end (it breaks off, the deadline passes, it is longer than
// [monobank.WithMaxResponseSize] allows) or decoded, or lacks the result,
// its status or employeesSent, is an error wrapping [ErrOutcomeUnknown]:
// the payslips may have been sent, so read [Client.ImportStatus] before
// sending again. A missing part also wraps [monobank.ErrEmptyResponse].
// https://corp-api.monobank.ua/docs/#operation/sendToMobile
func (c *Client) SendPayslipsToMobile(ctx context.Context, period string) (*SendResult, error) {
	if err := checkPayslipPeriod(period); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("period", period)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/ext/v1/payslip-imports/send?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	seen, answer, err := c.writePayslips(req)
	defer seen.Done()
	if err != nil {
		return nil, err
	}
	out, err := readPayslipAnswer[sendAnswer](seen, answer)
	if err != nil {
		return nil, payslipOutcomeError{err}
	}
	out.SendResult.EmployeesSent = *out.EmployeesSent

	return &out.SendResult, nil
}

// PayslipPDF returns the PDF bytes of a specific employee's payslip
// for a period. The caller is responsible for storing them as needed
// (file, blob storage, response.Write).
//
// A period that is not YYYY-MM is [ErrInvalidRequest], with no
// request made, and so is an empty or blank identification. The spec sets
// no limit on its length here.
//
// An answer that does not start as a PDF (%PDF-), such as JSON or an HTML page,
// is an error, and an empty one wraps [monobank.ErrEmptyResponse].
// https://corp-api.monobank.ua/docs/#operation/generatePayslipPdfByIdentification
func (c *Client) PayslipPDF(ctx context.Context, identification, period string) ([]byte, error) {
	if err := checkPayslipPeriod(period); err != nil {
		return nil, err
	}
	if strings.TrimSpace(identification) == "" {
		return nil, fmt.Errorf("%w: identification is empty or blank", ErrInvalidRequest)
	}
	q := url.Values{}
	q.Set("identification", identification)
	q.Set("period", period)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/ext/v1/payslips/pdf?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Accept", "application/pdf")

	var body []byte
	if err := c.do(req, &body, http.StatusOK); err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, noFieldError("PDF")
	}
	if !bytes.HasPrefix(body, []byte("%PDF-")) {
		return nil, notPDFError{}
	}

	return body, nil
}

// notPDFError does not repeat the body: it can hold personal data.
type notPDFError struct{}

func (notPDFError) Error() string { return "business: the answer is not a PDF" }

// UnusableAnswer marks the error as one of an answer that came, for
// laravelmonobank.
func (notPDFError) UnusableAnswer() {}
