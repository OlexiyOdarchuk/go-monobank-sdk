package business

import (
	"fmt"
	"strings"
	"time"
	"unicode"
)

// The checks below are shared by several calls. Their errors name the field
// and, for a row of a list, its position counting from 1, never a value: the
// requests carry names, tax numbers and IBANs.

// checkDate checks "format: date" of the spec: YYYY-MM-DD, a day that
// exists. The layout takes exactly four, two and two ASCII digits. The year
// 0000 is refused, as in checkPayslipPeriod.
func checkDate(field, value string) (time.Time, error) {
	day, err := time.Parse(time.DateOnly, value)
	if err != nil || day.Year() == 0 {
		return time.Time{}, fmt.Errorf("%w: %s must be a date, YYYY-MM-DD", ErrInvalidRequest, field)
	}

	return day, nil
}

// checkPeriod checks two dates and their order. One day is a period.
func checkPeriod(fromField, from, toField, to string) error {
	first, err := checkDate(fromField, from)
	if err != nil {
		return err
	}
	last, err := checkDate(toField, to)
	if err != nil {
		return err
	}
	if last.Before(first) {
		return fmt.Errorf("%w: %s is before %s", ErrInvalidRequest, toField, fromField)
	}

	return nil
}

// checkPerson checks that a person is given by a tax number or by a
// document, and not by both. The spec asks for it in two calls: a recipient
// of [Client.SubmitSalaryRegistryBatch] with both is stored with an error and
// not paid, and [Client.SearchSalaryRegistryRecipients] answers 400 to both,
// to neither and to half a document. An empty string counts as not given.
// row is the start of the field name for a row of a list, and empty
// otherwise.
func checkPerson(row, inn string, docType DocumentType, number, series string) error {
	hasDocument := docType != "" || number != "" || series != ""
	switch {
	case inn != "" && hasDocument:
		return fmt.Errorf("%w: %sinn and a document must not be given together", ErrInvalidRequest, row)
	case inn == "" && !hasDocument:
		return fmt.Errorf("%w: %sinn or documentType and documentNumber is required", ErrInvalidRequest, row)
	}

	return checkPersonValues(row, inn, docType, number, series)
}

// checkPersonValues is the check for [Client.CreateContact] and
// [Client.CreateSalaryRegistry], where the spec has no rule for both or
// neither. It refuses only what names nobody: a blank value, and a document
// without its type or number when there is no tax number.
func checkPersonValues(row, inn string, docType DocumentType, number, series string) error {
	documentOnly := inn == "" && (docType != "" || number != "" || series != "")
	for _, f := range []struct {
		name, value string
		required    bool
	}{
		{"inn", inn, false},
		{"documentType", string(docType), documentOnly},
		{"documentNumber", number, documentOnly},
	} {
		if f.value == "" && !f.required {
			continue
		}
		if err := checkNotBlank(row+f.name, f.value); err != nil {
			return err
		}
	}

	return nil
}

// checkRegistry checks what both registry calls require of the registry
// itself.
func checkRegistry(senderIBAN, registryType, from, to string) error {
	if err := checkNotBlank("senderIban", senderIBAN); err != nil {
		return err
	}
	if err := checkNotBlank("salaryRegistryType", registryType); err != nil {
		return err
	}

	return checkPeriod("from", from, "to", to)
}

// checkRecipients checks the fields of each recipient but the amount, which
// checkSalaryAmounts does. batch is set for [Client.SubmitSalaryRegistryBatch],
// whose schema does not require fullName and has a rule for the person.
func checkRecipients(recipients SalaryRecipients, batch bool) error {
	for i := range recipients {
		r := &recipients[i]
		prefix := fmt.Sprintf("recipient %d: ", i+1)
		if err := checkNotBlank(prefix+"iban", r.IBAN); err != nil {
			return err
		}
		check := checkPerson
		if !batch {
			if err := checkNotBlank(prefix+"fullName", r.FullName); err != nil {
				return err
			}
			check = checkPersonValues
		}
		if err := check(prefix, r.INN, r.DocumentType, r.DocumentNumber, r.DocumentSeries); err != nil {
			return err
		}
	}

	return nil
}

// checkHeaderValue refuses what a header cannot carry unchanged: whitespace
// at the ends is trimmed on the way, so two keys could become one, and
// control characters are not allowed in it. The rest is the caller's choice.
func checkHeaderValue(field, value string) error {
	if strings.TrimSpace(value) != value {
		return fmt.Errorf("%w: %s must not have whitespace at its ends", ErrInvalidRequest, field)
	}
	if strings.ContainsFunc(value, unicode.IsControl) {
		return fmt.Errorf("%w: %s must not have control characters", ErrInvalidRequest, field)
	}

	return nil
}
