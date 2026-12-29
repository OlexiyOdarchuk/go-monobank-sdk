// Package redact holds the masking rules shared by the SDK's packages,
// renders a masked [slog.Value] as text and scrubs request values from
// an error chain ([Error]).
//
// A type that holds a secret or personal data implements
// [slog.LogValuer]. fmt does not consult LogValue, so such a type also
// implements [fmt.Formatter] by calling [Format] with its LogValue:
// every verb (%v, %+v, %#v, %s, …) then prints the same masked view
// slog does.
package redact

import (
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Mask is what a hidden value is replaced with.
const Mask = "***"

// Format writes the text form of v to f, whatever the verb and flags.
// It is meant to be the body of a Format method.
func Format(f fmt.State, _ rune, v slog.Value) {
	_, _ = io.WriteString(f, String(v))
}

// FormatList writes the masked views of a list's elements to f, as fmt
// prints a slice: [a b]. It is meant to be the body of the Format method of
// a named list type. The list needs one although every element has its own
// Format: for a verb that does not fit a pointer, such as %s, fmt prints a
// pointer to a slice inside a struct, a slice or a map without calling any
// method of the elements.
func FormatList[T slog.LogValuer](f fmt.State, _ rune, list []T) {
	views := make([]slog.Value, len(list))
	for i := range list {
		views[i] = list[i].LogValue()
	}
	_, _ = io.WriteString(f, String(slog.AnyValue(views)))
}

// String renders v the way %+v renders a struct: a group as
// {key:value key:value}, a list as [a b].
func String(v slog.Value) string {
	var b strings.Builder
	write(&b, v)

	return b.String()
}

func write(b *strings.Builder, v slog.Value) {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		b.WriteByte('{')
		for i, a := range v.Group() {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(a.Key)
			b.WriteByte(':')
			write(b, a.Value)
		}
		b.WriteByte('}')
	case slog.KindAny:
		if vs, ok := v.Any().([]slog.Value); ok {
			b.WriteByte('[')
			for i, e := range vs {
				if i > 0 {
					b.WriteByte(' ')
				}
				write(b, e)
			}
			b.WriteByte(']')

			return
		}
		fmt.Fprint(b, v.Any())
	default:
		b.WriteString(v.String())
	}
}

// Secret hides s entirely. An empty value stays empty, so a missing
// setting is still visible.
func Secret(s string) string {
	if s == "" {
		return ""
	}

	return Mask
}

// Name keeps the first letter only, and nothing of a name of one letter.
// The mask has the same length for every name, as in monobank-rs.
func Name(name string) string {
	if name == "" {
		return ""
	}
	r, size := utf8.DecodeRuneInString(name)
	if size == len(name) {
		return Mask
	}

	return string(r) + Mask
}

// ID hides a taxpayer number (РНОКПП), a company code (ЄДРПОУ) or a
// document number entirely: these are bare identifiers, and any digits
// kept would narrow the search enough to identify the holder.
func ID(id string) string { return Secret(id) }

// IBAN keeps the country code and the last four characters. A value too
// short to hide anything, or with a non-ASCII character, is hidden.
func IBAN(iban string) string {
	if iban == "" {
		return ""
	}
	if len(iban) <= 8 || !ASCII(iban) {
		return Mask
	}

	return iban[:2] + Mask + iban[len(iban)-4:]
}

// PAN keeps the last four digits of a card number. PCI DSS allows the
// first six too, but they only name the issuer, and the SDK's other card
// masks show the last four. A value with a non-ASCII character is no
// card number and is hidden, so a character is never cut in half.
func PAN(pan string) string {
	if pan == "" {
		return ""
	}
	if len(pan) < 13 || !ASCII(pan) {
		return Mask
	}

	return Mask + pan[len(pan)-4:]
}

// CardMask keeps the last four characters of a card mask: the bank's mask
// still shows the first six digits, which name the issuer. A value too
// short to hide anything, or with a non-ASCII character, is hidden.
func CardMask(m string) string {
	if m == "" {
		return ""
	}
	if len(m) <= 6 || !ASCII(m) {
		return "****"
	}

	return "****" + m[len(m)-4:]
}

// ASCII reports whether every byte of s is an ASCII character, so that s
// can be cut anywhere without splitting a character.
func ASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}

	return true
}

// Phone hides a phone number entirely: it points at one person. The mask
// is the same in monobank-rs.
func Phone(phone string) string { return Secret(phone) }

// Email hides an e-mail address entirely: the domain can name the person
// too. The mask is the same in monobank-rs.
func Email(email string) string { return Secret(email) }

// URL keeps the scheme, host and port of an http, https, ws, wss or ftp
// URL and hides the rest, which can carry a per-tenant secret or an
// identifier: a path, query or fragment becomes "/***", and user
// information is left out. Of any other scheme, such as an app's own, it
// keeps the scheme only ("myapp://***"): what follows it is free-form,
// so even the part in the place of a host can be a code or an
// identifier. Without "//" after the colon nothing is shown, because the
// text before it can be a user name or a host ("user:password@host",
// "localhost:8080"). A URL that does not parse, has no scheme, or lacks
// the host its scheme needs is [Mask] too, and so is one whose host does
// not print as it reads (see readable); an empty one stays empty.
func URL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return Mask
	}
	switch u.Scheme { // in lower case, as url.Parse returns it
	case "http", "https", "ws", "wss", "ftp":
	default:
		// url.Parse lowers the case of the scheme, not its length.
		if !strings.HasPrefix(raw[len(u.Scheme):], "://") {
			return Mask
		}

		return u.Scheme + "://" + Mask
	}
	if u.Host == "" || !readable(u.Host) {
		return Mask
	}
	out := u.Scheme + "://" + u.Host
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		out += "/" + Mask
	}

	return out
}

// readable reports whether host prints as it reads: it is valid UTF-8 and
// has no control or format character, such as a bidirectional control,
// which reorders the text around it in a log.
func readable(host string) bool {
	return utf8.ValidString(host) && !strings.ContainsFunc(host, func(r rune) bool {
		// Some default-ignorable characters are marks or letters, so
		// IsPrint alone accepts them even when they render no glyph.
		return !unicode.IsPrint(r) || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
	})
}

// Snippet returns at most n bytes of b as valid UTF-8 on one line,
// marking a cut with an ellipsis.
func Snippet(b []byte, n int) string {
	cut := len(b) > n
	if cut {
		b = b[:n]
	}
	// ToValidUTF8 also drops a rune the cut split in half.
	s := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}

		return r
	}, strings.ToValidUTF8(string(b), ""))
	if cut {
		s += "…"
	}

	return s
}
