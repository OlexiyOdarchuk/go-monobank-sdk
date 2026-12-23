package jar

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// ErrInvalidPayLink indicates that [PayLink] refused its arguments and
// made no link. The error text says which one and why, and never holds
// the jar id, the comment or the amount.
var ErrInvalidPayLink = errors.New("jar: invalid pay link")

// maxPayLinkCommentUnits is the longest comment the page's field takes,
// counted in UTF-16 units, as the field counts what it shows. It is the
// maxlength of the field in the page's HTML (2026-12-17), not a limit the
// bank publishes. A longer value may be cut without a word, which could
// remove the very code the comment is there to carry, so [PayLink]
// refuses it instead.
const maxPayLinkCommentUnits = 160

// invisibleRunes show nothing and are not white space to the unicode
// package: a comment of only these is as empty as "".
var invisibleRunes = [...]rune{
	'\u200B', // zero width space
	'\u200C', // zero width non-joiner
	'\u200D', // zero width joiner
	'\u2060', // word joiner
	'\uFEFF', // zero width no-break space
}

// PayLink returns the link that opens the top-up page of a jar with the
// amount and a comment already filled in:
//
//	https://send.monobank.ua/jar/<jarID>?a=<amount>&t=<comment>
//
// jarID is the short id of the jar's share link, the clientId of
// [Client.ByShortID]: letters and digits only. The amount must be in UAH
// and above zero; it is written as 250 or 250.50, from kopiykas, in
// integer arithmetic. The comment must have a visible character, no
// control characters (the page's field is one line) and at most 160
// UTF-16 units (an emoji is 2), and be valid UTF-8. Nothing is sent to
// the bank: the link is built from its parts. On a refused argument the
// result is empty and the error wraps [ErrInvalidPayLink].
//
// # Unofficial
//
// The bank does not document the a (amount) and t (comment) parameters.
// They are known from a service that has used them in production and
// from the page's own script and a run of the page in a browser
// (2026-12-17); the page can change without notice. Two things about it
// shape the link:
//
//   - The page lowercases the whole address before it reads a and t, and
//     reads + as a space. A comment written as it is would reach the
//     payer's form with its capitals lost. So every byte of the comment is
//     written as %XX, letters and digits included (a space is %20): a
//     letter written as %4B keeps its case through the lowercasing and is
//     read as K. The payer can still retype the comment in any case, so
//     match it without regard to case.
//   - The page ignores an amount outside the jar's limits: the field stays
//     empty and the payer types one. On the jars checked on 2026-12-17 the
//     limits were 10 to 29 999 UAH; the page's data names them per jar
//     (config.minAmount and config.maxAmount). PayLink does not check
//     this, because the limits belong to the jar, so an amount of 5
//     kopiykas still gives a link, which opens the page without an amount.
//
// The payer can edit both fields on the page, and a jar can be topped up
// without the link at all. So the link is a convenience for an honest
// payer: confirm a payment by the transaction the jar's webhook or
// statement reports (its amount and comment), not by the link.
//
// # Intended use
//
// A jar is for fundraising, such as a charity event where a donation gets
// you a ticket: put the participant's code in the comment, as a random
// lowercase code from an alphabet without lookalikes, and find it in the
// comment of the donation without regard to case. Taking payment for goods
// or services on a jar is not an official way to accept payments, and
// accepting payments is regulated by the National Bank of Ukraine. To
// sell, use the acquiring package.
func PayLink(jarID string, amount money.Money, comment string) (string, error) {
	if !isShareID(jarID) {
		return "", payLinkError("the jar id is empty or has characters other than ASCII letters and digits")
	}
	a, err := payLinkAmount(amount)
	if err != nil {
		return "", err
	}
	if err := checkPayLinkComment(comment); err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString(defaultSendBaseURL)
	b.WriteString("/jar/")
	b.WriteString(jarID)
	b.WriteString("?a=")
	b.WriteString(a)
	b.WriteString("&t=")
	percentEncodeAll(&b, comment)

	return b.String(), nil
}

// payLinkError is an [ErrInvalidPayLink] with a reason that holds no
// value from the caller.
func payLinkError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidPayLink, fmt.Sprintf(format, args...))
}

// isShareID reports whether id can be the last part of a share link:
// ASCII letters and digits, at least one. A link made from such an id
// cannot end the path early or start the query.
func isShareID(id string) bool {
	if id == "" {
		return false
	}
	for i := range len(id) {
		if !isASCIIAlnum(id[i]) {
			return false
		}
	}

	return true
}

func isASCIIAlnum(c byte) bool {
	switch {
	case '0' <= c && c <= '9', 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z':
		return true
	}

	return false
}

// payLinkAmount writes amount as the page reads it: 250 for 250.00 UAH,
// 250.50 for 250.50 UAH. The currency is checked first, so a zero in
// dollars is reported as the wrong currency, not as zero.
func payLinkAmount(amount money.Money) (string, error) {
	if amount.Code != currency.UAH {
		return "", payLinkError("the amount must be in UAH, not %s", amount.Code)
	}
	if amount.Minor <= 0 {
		return "", payLinkError("the amount must be above zero")
	}
	whole, kopiykas := amount.Minor/100, amount.Minor%100
	if kopiykas == 0 {
		return strconv.FormatInt(whole, 10), nil
	}

	return fmt.Sprintf("%d.%02d", whole, kopiykas), nil
}

// checkPayLinkComment refuses a comment the page's one-line field cannot
// carry as it is. The checks run in the order of the messages: a comment
// of only a line break is "empty", not "control".
func checkPayLinkComment(comment string) error {
	if !utf8.ValidString(comment) {
		// The page decodes the value as UTF-8 and fails on anything else.
		return payLinkError("the comment is not valid UTF-8")
	}
	if isBlank(comment) {
		return payLinkError("the comment is empty or has no visible character")
	}
	for _, r := range comment {
		if unicode.IsControl(r) {
			// A text field drops line breaks from a value, so a code that has
			// one would reach the payer's page changed and not match.
			return payLinkError("the comment has a control character, a line break for example")
		}
	}
	units := 0
	for _, r := range comment {
		units += utf16.RuneLen(r)
	}
	if units > maxPayLinkCommentUnits {
		return payLinkError("the comment is longer than %d UTF-16 units, which the page's field takes", maxPayLinkCommentUnits)
	}

	return nil
}

// isBlank reports whether s has nothing a person can see: it is empty or
// made of white space and the invisible runes only.
func isBlank(s string) bool {
	for _, r := range s {
		if !unicode.IsSpace(r) && !isInvisible(r) {
			return false
		}
	}

	return true
}

func isInvisible(r rune) bool {
	for _, v := range invisibleRunes {
		if r == v {
			return true
		}
	}

	return false
}

// percentEncodeAll writes every byte of s as %XX in upper case, with no
// exception for letters, digits or the characters a URL leaves alone.
// The page lowercases the address before it reads the query, and a
// letter written as %4B keeps its case (%4b still decodes to K), where a
// bare K would turn into k. A space is %20 because that is the one form
// every decoder reads as a space; + would need the form decoder's rule.
func percentEncodeAll(b *strings.Builder, s string) {
	const upperHex = "0123456789ABCDEF"
	for i := range len(s) {
		c := s[i]
		b.WriteByte('%')
		b.WriteByte(upperHex[c>>4])
		b.WriteByte(upperHex[c&0x0F])
	}
}
