// Package pathidtest holds the identifiers used by the clients' path tests.
package pathidtest

// Refused is [Blank] plus the two dot segments, which a path cannot carry.
func Refused() []string {
	return append(Blank(), ".", "..")
}

// Blank is the empty string and each Unicode White_Space character,
// separately and in a mix. It is what a query or body id refuses.
func Blank() []string {
	const spaces = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006" +
		"\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"
	ids := []string{"", spaces}
	for _, r := range spaces {
		ids = append(ids, string(r))
	}
	return ids
}

// Accepted pairs ids with the raw path segment sent to the bank.
func Accepted() map[string]string {
	return map[string]string{
		"0": "0", "acc-1": "acc-1", " a/b%?# ": "%20a%2Fb%25%3F%23%20", "ї": "%D1%97", "%2F": "%252F", "a..b": "a..b",
	}
}
