// Package webhookurl checks the address that personal and corporate
// SetWebHook send to the bank. business.SaveWebhook builds on it and
// tightens it (an address is required, https only).
// personal.CreatePayment checks its callback address with it too, and
// installment its result_callback, where an option allows http.
package webhookurl

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Check reports whether raw may be sent as a webhook address. An empty
// raw passes, as an optional callback address does; SetWebHook refuses it
// itself. Otherwise raw must be an absolute https URL with a host
// (http only on a loopback host), without userinfo and without a
// fragment. It must have no whitespace, a port, if any, from 1 to 65535 and
// a host that can exist. A refusal wraps insecure for http on another host
// and invalid for everything else.
//
// An address that may be read as another address is refused too, never
// rewritten: raw is sent as it was written. Anywhere these are a backslash,
// which some clients read as a slash, and text that is not UTF-8, which JSON
// cannot carry. Of the host they are those of misreadHost and a number that
// is not a whole IPv4 address; of the path, a segment "." or "..", escaped or
// not.
//
// The error never contains raw or a part of it, because the path of a
// webhook address is often a secret. That is also why the error of
// url.Parse is dropped instead of wrapped: it quotes its input.
func Check(raw string, invalid, insecure error) error {
	if raw == "" {
		return nil
	}
	// url.Parse takes a space in the path or the query as it is.
	if strings.ContainsFunc(raw, unicode.IsSpace) {
		return fmt.Errorf("%w: it contains whitespace", invalid)
	}
	if !utf8.ValidString(raw) {
		return fmt.Errorf("%w: it is not valid UTF-8", invalid)
	}
	if strings.Contains(raw, `\`) {
		return fmt.Errorf("%w: it contains a backslash", invalid)
	}
	host, path := split(raw)
	// Before url.Parse, which decodes some escapes in the host and refuses
	// the others without saying why.
	if rule := misreadHost(host); rule != "" {
		return fmt.Errorf("%w: %s", invalid, rule)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: it cannot be parsed", invalid)
	}
	secure := u.Scheme == "https"
	if !secure && u.Scheme != "http" {
		return fmt.Errorf("%w: the scheme must be https", invalid)
	}
	host = u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: it has no host", invalid)
	}
	// url.Parse has checked an IPv6 address in brackets.
	if !strings.HasPrefix(u.Host, "[") && !validHost(host) {
		return fmt.Errorf("%w: the host is not valid", invalid)
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return fmt.Errorf("%w: the port is not between 1 and 65535", invalid)
		}
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo is not allowed", invalid)
	}
	// Looked up in raw: after a trailing "#" u.Fragment is empty.
	if strings.Contains(raw, "#") {
		return fmt.Errorf("%w: a fragment is not allowed", invalid)
	}
	if hasDotSegment(path) {
		return fmt.Errorf("%w: the path has a segment \".\" or \"..\"", invalid)
	}
	if !secure && !isLoopback(host) {
		return insecure
	}

	return nil
}

// split returns the host of raw with its port, and the path, both as they
// are written. Without "//" there is no host, which Check refuses.
func split(raw string) (host, path string) {
	_, rest, _ := strings.Cut(raw, "//")
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	host, path, _ = strings.Cut(rest, "/")
	// Userinfo has a rule of its own.
	host = host[strings.LastIndexByte(host, '@')+1:]

	return host, path
}

// inNames are the middle dot of Catalan, the middle dot of Japanese and the
// Chinese zero. They are no letters, digits or marks to Unicode, but names
// have them (RFC 5892, appendix A.3 and A.7, and section 2.6).
const inNames = "\u00b7\u30fb\u3007"

// misreadHost returns the rule by which host may be read as another one, or
// "". Before a lookup, clients map a name (UTS #46): they drop invisible
// characters, turn full-width ones into ASCII and take three more characters
// for a dot. Some decode escapes too. Outside ASCII only letters, decimal
// digits, marks and the characters of inNames pass, which names of every
// script are written with; the mapping turns many of the others, circled
// letters for example, into ASCII. It does so with the digits of two blocks
// too, so they are refused: with them a name becomes an IPv4 address. A label
// that mixes writing directions is refused by clients, see mixesDirections.
//
// Letters that only the mapping table tells from the others still pass,
// U+2102 (a double-struck C) for example: the standard library has no such
// table. Marks are not composed either, so a decomposed letter passes.
func misreadHost(host string) string {
	for _, r := range host {
		switch {
		case r == '%':
			return "the host has a %"
		case unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point):
			return "the host has an invisible character"
		case r >= '\uff01' && r <= '\uff5e', r == '\u3002', r == '\uff61',
			r >= '\U0001d7ce' && r <= '\U0001d7ff', r >= '\U0001fbf0' && r <= '\U0001fbf9':
			return "the host has a full-width or styled character, or a dot that is not ASCII"
		case r >= utf8.RuneSelf && !unicode.In(r, unicode.L, unicode.Nd, unicode.M) &&
			!strings.ContainsRune(inNames, r):
			return "the host has a character that is not a letter, a digit or a mark"
		}
	}
	host, _, _ = strings.Cut(host, ":") // the port
	if slices.ContainsFunc(strings.Split(host, "."), mixesDirections) {
		return "a label of the host mixes writing directions"
	}

	return ""
}

// rightToLeft are the scripts whose letters are written from right to left,
// those of Unicode 15 (Go 1.26). Later ones are not named.
var rightToLeft = []*unicode.RangeTable{
	unicode.Adlam, unicode.Arabic, unicode.Avestan, unicode.Chorasmian, unicode.Cypriot,
	unicode.Elymaic, unicode.Hanifi_Rohingya, unicode.Hatran, unicode.Hebrew,
	unicode.Imperial_Aramaic, unicode.Inscriptional_Pahlavi, unicode.Inscriptional_Parthian,
	unicode.Kharoshthi, unicode.Lydian, unicode.Mandaic, unicode.Manichaean,
	unicode.Mende_Kikakui, unicode.Meroitic_Cursive, unicode.Meroitic_Hieroglyphs,
	unicode.Nabataean, unicode.Nko, unicode.Old_Hungarian, unicode.Old_North_Arabian,
	unicode.Old_Sogdian, unicode.Old_South_Arabian, unicode.Old_Turkic, unicode.Old_Uyghur,
	unicode.Palmyrene, unicode.Phoenician, unicode.Psalter_Pahlavi, unicode.Samaritan,
	unicode.Sogdian, unicode.Syriac, unicode.Thaana, unicode.Yezidi,
}

// isRightToLeft reports whether r is a letter of a right-to-left script. The
// digits of N'Ko and Adlam are written so too, and U+0640, which lengthens an
// Arabic letter, is of no script to Unicode.
func isRightToLeft(r rune) bool {
	return r == '\u0640' || unicode.IsLetter(r) && unicode.In(r, rightToLeft...) ||
		unicode.IsDigit(r) && unicode.In(r, unicode.Nko, unicode.Adlam)
}

// isArabicNumber reports whether r is a digit that stands only among
// right-to-left letters: the Arabic-Indic ones and those of Hanifi Rohingya.
// U+06F0 to U+06F9 are like the ASCII digits.
func isArabicNumber(r rune) bool {
	return r >= '\u0660' && r <= '\u0669' || unicode.IsDigit(r) && unicode.Is(unicode.Hanifi_Rohingya, r)
}

// mixesDirections reports whether label breaks the rule for right-to-left
// names (RFC 5893, section 2), so that no client looks it up: a label with
// right-to-left letters or Arabic numbers begins with such a letter and has
// no letter of another script. The rest of the rule is not checked, because
// the standard library has no table of the bidirectional classes.
func mixesDirections(label string) bool {
	var rightToLeft, leftToRight bool
	for _, r := range label {
		switch {
		case isRightToLeft(r), isArabicNumber(r):
			rightToLeft = true
		case unicode.IsLetter(r):
			leftToRight = true
		}
	}
	first, _ := utf8.DecodeRuneInString(label)

	return rightToLeft && (leftToRight || !isRightToLeft(first))
}

// hasDotSegment reports whether path has a segment "." or "..". Clients
// remove these before the request, and "%2e" is a dot to them (WHATWG URL).
func hasDotSegment(path string) bool {
	path = strings.NewReplacer("%2e", ".", "%2E", ".").Replace(path)

	return slices.ContainsFunc(strings.Split(path, "/"), func(s string) bool { return s == "." || s == ".." })
}

// Limits of a DNS name (RFC 1035, section 2.3.4) without the root dot.
const (
	maxHostLength  = 253
	maxLabelLength = 63
)

// validHost reports whether host can be an IPv4 address or a DNS name. A
// name whose last label is a number, "0x" and hexadecimal digits included, is
// read as an IPv4 address (WHATWG URL), so it must be a whole one. The
// underscore is not of a host name but occurs in the names of containers.
// Characters outside ASCII are for misreadHost.
func validHost(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if utf8.RuneCountInString(host) > maxHostLength {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || utf8.RuneCountInString(label) > maxLabelLength || strings.ContainsFunc(label, notInHost) {
			return false
		}
	}
	if !isNumber(labels[len(labels)-1]) {
		return true
	}
	addr, err := netip.ParseAddr(host)

	return err == nil && addr.Is4()
}

func isNumber(label string) bool {
	digits := "0123456789"
	if hex, ok := strings.CutPrefix(strings.ToLower(label), "0x"); ok {
		label, digits = hex, digits+"abcdef"
	}

	return strings.Trim(label, digits) == ""
}

func notInHost(r rune) bool {
	return r < utf8.RuneSelf && r != '-' && r != '_' &&
		(r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
}

// isLoopback uses the same definition as monobank.WithBaseURL.
func isLoopback(host string) bool {
	if strings.ToLower(host) == "localhost" { // EqualFold also takes letters outside ASCII
		return true
	}
	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}
