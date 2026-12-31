// Package sameid compares an id of the bank's answer with the one asked for.
package sameid

import "strings"

// Equal reports whether a and b are the same id. Two UUIDs are compared without
// regard to the case of their digits, any other text exactly.
func Equal(a, b string) bool {
	return a == b || IsUUID(a) && IsUUID(b) && strings.EqualFold(a, b)
}

// IsUUID reports whether s has the form of a UUID: 8-4-4-4-12 hexadecimal
// digits with hyphens, in either case.
func IsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
				return false
			}
		}
	}

	return true
}
