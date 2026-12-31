package corporate

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/statement"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
)

// checkRequestID refuses a request id that cannot be one: empty, blank, with
// spaces at its ends, with a control character or not UTF-8. In X-Request-Id an empty
// one would make the call a company one, and HTTP trims the spaces that the
// signature covers.
func checkRequestID(id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: requestID", ErrEmptyID)
	}
	if strings.TrimSpace(id) != id || strings.ContainsFunc(id, unicode.IsControl) {
		return fmt.Errorf("%w: requestID has spaces at its ends or control characters", ErrEmptyID)
	}

	return reqtext.String(id, "requestID", "corporate", ErrEmptyID)
}

// checkAddress checks an address that the bank will call, by the rules of a
// webhook address. It also refuses characters outside ASCII, which a URL has
// only escaped and an HTTP header cannot carry.
func checkAddress(raw string, invalid, insecure error) error {
	if strings.ContainsFunc(raw, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return fmt.Errorf("%w: it has characters outside ASCII", invalid)
	}

	return webhookurl.Check(raw, invalid, insecure)
}

// checkCallback is checkAddress with the opt-out of
// [Client.AllowInsecureCallback], which lifts only insecure.
func checkCallback(raw string, allowInsecure bool, invalid, insecure error) error {
	err := checkAddress(raw, invalid, insecure)
	if allowInsecure && errors.Is(err, insecure) {
		return nil
	}

	return err
}

// maxStatementPeriod is the longest period of one statement call: "31 доба +
// 1 година (2682000 секунд)".
const maxStatementPeriod = 2_682_000

// checkPeriod refuses a period that the bank does not serve in one call, in
// the whole seconds that are sent, and a from that was not set (see
// [statement.CheckFrom]). A zero to is
// the bank's clock, so only the bank can check that one.
func checkPeriod(from, to time.Time) error {
	if err := statement.CheckFrom(from); err != nil {
		return err
	}
	if to.IsZero() {
		return nil
	}
	lo, hi := from.Unix(), to.Unix()
	if hi <= lo {
		return fmt.Errorf("%w: to (%d) is not after from (%d)", bank.ErrInvalidTimeRange, hi, lo)
	}
	// Unsigned, because the difference may not fit int64.
	if uint64(hi)-uint64(lo) > maxStatementPeriod { //nolint:gosec // G115: the wraparound is intended
		return fmt.Errorf("%w: %d..%d is longer than %d s, the most one call covers; TransactionsRange reads longer periods",
			bank.ErrInvalidTimeRange, lo, hi, maxStatementPeriod)
	}

	return nil
}

// ErrInvalidSignatureRequest is returned by [Client.SignatureCreate] for a
// request that the spec does not allow, and for one without
// [Document.HashType]. Nothing is sent. The error text names the field,
// never its value.
var ErrInvalidSignatureRequest = errors.New("corporate: invalid monoKEP request")

const (
	// maxSignatureDocuments is maxItems of documents in KepSignRequest.
	maxSignatureDocuments = 10
	// documentHashLen is the length in hex of a hash of 32 bytes, the size
	// of both algorithms of the spec.
	documentHashLen = 64
)

func checkSignatureRequest(in *SignatureCreateRequest, allowInsecure bool) error {
	if n := len(in.Documents); n == 0 || n > maxSignatureDocuments {
		return fmt.Errorf("%w: documents must have 1 to %d elements, not %d", ErrInvalidSignatureRequest, maxSignatureDocuments, n)
	}
	for i := range in.Documents {
		if problem := documentProblem(&in.Documents[i]); problem != "" {
			return fmt.Errorf("%w: documents[%d].%s", ErrInvalidSignatureRequest, i, problem)
		}
	}

	return checkCallback(in.CallbackURL, allowInsecure,
		fmt.Errorf("%w: callbackUrl", ErrInvalidSignatureRequest),
		fmt.Errorf("%w: callbackUrl must be https for non-loopback hosts", ErrInvalidSignatureRequest))
}

// documentProblem names the first field of d that cannot be sent and what is
// wrong with it, or returns "". The bank may add types and algorithms, so
// their values are left to it.
func documentProblem(d *Document) string {
	switch {
	case strings.TrimSpace(d.Name) == "":
		return "name is empty"
	case strings.TrimSpace(d.Type) == "":
		return "type is empty"
	case strings.TrimSpace(string(d.HashType)) == "":
		return "hashType is empty, which the bank reads as the outdated Gost; set HashDstu256"
	case (d.HashType == HashDstu256 || d.HashType == HashGost) && len(d.Hash) != documentHashLen:
		return fmt.Sprintf("hash must be %d hex digits", documentHashLen)
	case d.Hash == "" || strings.Trim(d.Hash, "0123456789abcdefABCDEF") != "":
		return "hash must be hex digits"
	}

	return ""
}

// ErrInvalidCompanyName is returned by [Client.Rename] for a name that is
// empty, blank, longer than 200 characters or not UTF-8. Nothing is sent.
var ErrInvalidCompanyName = errors.New("corporate: the company name must have 1 to 200 characters")

// maxCompanyNameLength is maxLength of name in RenameCompanyRequest.
const maxCompanyNameLength = 200

func checkCompanyName(name string) error {
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > maxCompanyNameLength {
		return ErrInvalidCompanyName
	}

	return nil
}

// ErrInvalidSendID is returned by [Client.AuthWithOptions] when an element
// of [AuthOptions.SendIDs] is not of the form jar/XXXXXXXXXX. Nothing is
// sent. The error text has its position, not its value.
var ErrInvalidSendID = errors.New("corporate: a sendId must be of the form jar/XXXXXXXXXX")

func checkSendIDs(ids []string) error {
	for i, id := range ids {
		jar, ok := strings.CutPrefix(id, "jar/")
		if !ok || jar == "" || strings.ContainsFunc(jar, func(r rune) bool {
			return r == '/' || unicode.IsSpace(r) || unicode.IsControl(r)
		}) {
			return fmt.Errorf("%w: SendIDs[%d]", ErrInvalidSendID, i)
		}
	}

	return nil
}
