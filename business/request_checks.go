package business

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// The checks below are shared by several calls. Their errors name the field
// and, for a row of a list, its position counting from 1, never a value: the
// requests carry names, tax numbers and IBANs.

// ibanPattern is the form of an IBAN, as package openbanking has it from its
// spec; the corp-api spec only says "IBAN".
var ibanPattern = regexp.MustCompile(`^[A-Z]{2}[0-9]{2}[a-zA-Z0-9]{1,30}$`)

// ukrainianIBANLength is the length of every IBAN of Ukraine.
const ukrainianIBANLength = 29

// checkIBAN checks the form only: whether the check digits are right is left
// to the bank.
func checkIBAN(field, value string) error {
	if err := checkNotBlank(field, value); err != nil {
		return err
	}
	if !ibanPattern.MatchString(value) || strings.HasPrefix(value, "UA") && len(value) != ukrainianIBANLength {
		return fmt.Errorf("%w: %s must be an IBAN: 2 capital letters, 2 digits and up to 30 Latin letters or digits, "+
			"without spaces; %d characters for UA", ErrInvalidRequest, field, ukrainianIBANLength)
	}

	return nil
}

// innLength is from the spec's recipient search: "РНОКПП (ІПН) одержувача, 10
// цифр".
const innLength = 10

func onlyDigits(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
}

// checkNoControl refuses control characters in a name, a code or an id. The
// spec does not speak of them, and none has one.
func checkNoControl(field, value string) error {
	if strings.ContainsFunc(value, unicode.IsControl) {
		return fmt.Errorf("%w: %s must not have control characters", ErrInvalidRequest, field)
	}

	return nil
}

// checkText is checkNoControl for a text that may have lines and tabs.
func checkText(field, value string) error {
	return checkNoControl(field, strings.NewReplacer("\n", "", "\r", "", "\t", "").Replace(value))
}

// checkReceiver catches a code and a name that are swapped: both are plain
// text, so nothing else tells. The spec gives neither a form. A passport
// number may be Latin letters only (ICAO Doc 9303), and a name may be a number.
func checkReceiver(code, name string) error {
	code, name = strings.TrimSpace(code), strings.TrimSpace(name)
	notLatin := func(r rune) bool { return (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') }
	if !strings.ContainsAny(code, "0123456789") && strings.ContainsFunc(code, notLatin) {
		return fmt.Errorf("%w: receiver.edrpou has no digit: is it the name?", ErrInvalidRequest)
	}
	if len(name) >= 8 && len(name) <= 10 && onlyDigits(name) {
		return fmt.Errorf("%w: receiver.name is only a number of 8 to 10 digits: is it the code?", ErrInvalidRequest)
	}

	return nil
}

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

// documentInstead is the innHint of the calls that name a new person.
const documentInstead = "; for a person without one give documentType and documentNumber instead"

// checkPerson checks that a person is given by a tax number or by a
// document, and not by both. The spec asks for it in two calls: a recipient
// of [Client.SubmitSalaryRegistryBatch] with both is stored with an error and
// not paid, and [Client.SearchSalaryRegistryRecipients] answers 400 to both,
// to neither and to half a document. An empty string counts as not given.
// row is the start of the field name for a row of a list, and empty
// otherwise. innHint ends the error of a tax number that is not one.
func checkPerson(row, inn string, docType DocumentType, number, series, innHint string) error {
	if err := checkOnePerson(row, inn, docType, number, series); err != nil {
		return err
	}

	return checkPersonValues(row, inn, docType, number, series, innHint)
}

// checkOnePerson is the part of checkPerson that both and neither are for.
func checkOnePerson(row, inn string, docType DocumentType, number, series string) error {
	hasDocument := docType != "" || number != "" || series != ""
	switch {
	case inn != "" && hasDocument:
		return fmt.Errorf("%w: %sinn and a document must not be given together", ErrInvalidRequest, row)
	case inn == "" && !hasDocument:
		return fmt.Errorf("%w: %sinn or documentType and documentNumber is required", ErrInvalidRequest, row)
	}

	return nil
}

// checkPersonValues is the check for [Client.CreateContact] and
// [Client.CreateSalaryRegistry], where the spec has no rule for both or
// neither. It refuses only what names nobody: a blank value, a tax number that
// is not 10 digits, a control character, and a document without its type or
// number when there is no tax number.
func checkPersonValues(row, inn string, docType DocumentType, number, series, innHint string) error {
	if err := checkPersonNamed(row, inn, docType, number, series, innHint); err != nil {
		return err
	}
	if err := checkNoControl(row+"documentNumber", number); err != nil {
		return err
	}

	return checkNoControl(row+"documentSeries", series)
}

// checkPersonNamed is checkPersonValues without the control characters of a
// document's number and series: the search only reads, and the spec says nothing
// of them.
func checkPersonNamed(row, inn string, docType DocumentType, number, series, innHint string) error {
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
		if f.name == "documentNumber" {
			continue
		}
		if err := checkNoControl(row+f.name, f.value); err != nil {
			return err
		}
	}
	if inn != "" && (len(inn) != innLength || !onlyDigits(inn)) {
		return fmt.Errorf("%w: %sinn must be %d digits%s", ErrInvalidRequest, row, innLength, innHint)
	}

	return nil
}

// checkRegistry checks what both registry calls require of the registry
// itself.
func checkRegistry(name, senderIBAN, registryType, from, to string) error {
	if err := checkNoControl("registryName", name); err != nil {
		return err
	}
	if err := checkIBAN("senderIban", senderIBAN); err != nil {
		return err
	}
	if err := checkNotBlank("salaryRegistryType", registryType); err != nil {
		return err
	}
	if err := checkNoControl("salaryRegistryType", registryType); err != nil {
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
		if err := checkIBAN(prefix+"iban", r.IBAN); err != nil {
			return err
		}
		check := checkPerson
		if !batch {
			if err := checkNotBlank(prefix+"fullName", r.FullName); err != nil {
				return err
			}
			check = checkPersonValues
		}
		if err := checkNoControl(prefix+"fullName", r.FullName); err != nil {
			return err
		}
		if err := checkNoControl(prefix+"additionalPurpose", r.AdditionalPurpose); err != nil {
			return err
		}
		if err := check(prefix, r.INN, r.DocumentType, r.DocumentNumber, r.DocumentSeries, documentInstead); err != nil {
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

	return checkNoControl(field, value)
}
