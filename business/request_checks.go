package business

import (
	"fmt"
	"time"
)

// The checks below are shared by several calls. Their errors name the field
// and, for a row of a list, its position counting from 1, never a value: the
// requests carry names, tax numbers and IBANs.

// checkDate checks "format: date" of the spec: YYYY-MM-DD, a day that
// exists. The layout takes exactly four, two and two ASCII digits.
func checkDate(field, value string) (time.Time, error) {
	day, err := time.Parse(time.DateOnly, value)
	if err != nil {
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

// checkPerson checks that a person is identified by a tax number or by a
// document, and not by both. The bank stores a salary row with both with an
// error and does not pay it, and the recipient search refuses it. A
// document is a type and a number; the series is optional. An empty string
// counts as not given, as the spec says. row is the start of the field name
// for a row of a list, and empty otherwise.
func checkPerson(row, inn string, docType DocumentType, number, series string) error {
	hasDocument := docType != "" || number != "" || series != ""
	switch {
	case inn != "" && hasDocument:
		return fmt.Errorf("%w: %sinn and a document must not be given together", ErrInvalidRequest, row)
	case inn != "":
		return checkNotBlank(row+"inn", inn)
	case !hasDocument:
		return fmt.Errorf("%w: %sinn or documentType and documentNumber is required", ErrInvalidRequest, row)
	}
	if err := checkNotBlank(row+"documentType", string(docType)); err != nil {
		return err
	}

	return checkNotBlank(row+"documentNumber", number)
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
// checkSalaryAmounts does. needName is set for the call whose schema
// requires fullName.
func checkRecipients(recipients SalaryRecipients, needName bool) error {
	for i := range recipients {
		r := &recipients[i]
		prefix := fmt.Sprintf("recipient %d: ", i+1)
		if err := checkNotBlank(prefix+"iban", r.IBAN); err != nil {
			return err
		}
		if needName {
			if err := checkNotBlank(prefix+"fullName", r.FullName); err != nil {
				return err
			}
		}
		if err := checkPerson(prefix, r.INN, r.DocumentType, r.DocumentNumber, r.DocumentSeries); err != nil {
			return err
		}
	}

	return nil
}

// checkVisibleASCII refuses what a header value cannot carry unchanged:
// spaces at its ends are trimmed on the way, so two keys could become one.
func checkVisibleASCII(field, value string) error {
	for i := range len(value) {
		if value[i] < '!' || value[i] > '~' {
			return fmt.Errorf("%w: %s must have only visible ASCII characters", ErrInvalidRequest, field)
		}
	}

	return nil
}
