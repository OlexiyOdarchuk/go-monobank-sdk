package jar

import (
	"errors"
	"strings"
)

// ErrInvalidShareLink is returned by [ParseShareLink] for text that is not
// the share link of a jar. The error text does not repeat the link.
var ErrInvalidShareLink = errors.New("jar: not a share link of a jar")

const shareHost = "send.monobank.ua"

// isOldShareID reports whether the path of a link without /jar/ is as long
// as the ids of jars seen so far, 9 or 10 characters. That leaves out most
// other pages of the site, not all.
func isOldShareID(path string) bool { return len(path) == 9 || len(path) == 10 }

// ParseShareLink returns the short id in the share link of a jar, the
// clientID of [Client.ByShortID] and the jarID of [PayLink]:
//
//	https://send.monobank.ua/jar/<id>
//	https://send.monobank.ua/<id>
//
// The second form is that of older links; it is read only when the id has 9
// or 10 characters, as the ids of jars seen so far. The link may come without the scheme
// or with http, with a slash after the id, a query (the links of [PayLink]
// have one) or a fragment, and with white space around it. The scheme and
// the host may be in any letter case, the default port may be written out.
//
// Anything else is [ErrInvalidShareLink]: another host or page, an id that
// is not ASCII letters and digits, text or punctuation around the link, or
// an id alone, which [Client.ByShortID] takes as it is.
//
// Nothing is sent to the bank, so a link that is read may still lead to no
// jar: the link for a transfer to a person has the second form too, and so
// does another page of the site whose name is as long as an id
// (/statistics).
func ParseShareLink(link string) (clientID string, err error) {
	rest, port := strings.TrimSpace(link), ":443"
	if r, ok := cutPrefixFold(rest, "https://"); ok {
		rest = r
	} else if r, ok := cutPrefixFold(rest, "http://"); ok {
		rest, port = r, ":80"
	}
	host, path, _ := strings.Cut(rest, "/")
	host = strings.TrimSuffix(host, port)
	if !equalFoldASCII(host, shareHost) {
		return "", ErrInvalidShareLink
	}
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	path = strings.TrimSuffix(path, "/")
	id, isJar := strings.CutPrefix(path, "jar/")
	if !isJar && !isOldShareID(id) || !isShareID(id) {
		return "", ErrInvalidShareLink
	}

	return id, nil
}

// cutPrefixFold is [strings.CutPrefix] without regard to the case of ASCII
// letters.
func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !equalFoldASCII(s[:len(prefix)], prefix) {
		return s, false
	}

	return s[len(prefix):], true
}

// equalFoldASCII compares without regard to the case of ASCII letters only.
// [strings.EqualFold] also takes a long s for an s, which makes another host.
func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		if lowerASCII(a[i]) != lowerASCII(b[i]) {
			return false
		}
	}

	return true
}

func lowerASCII(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		c += 'a' - 'A'
	}

	return c
}
