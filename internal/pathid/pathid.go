// Package pathid checks identifiers before they are escaped into URLs.
package pathid

import "strings"

// Invalid reports whether an identifier is empty or blank.
// Keep the original string for the request, including any surrounding spaces.
func Invalid(id string) bool {
	return InvalidSegment(id) || strings.TrimSpace(id) == ""
}

// InvalidSegment checks the segment alone. Open Banking validates the
// payment product against its enum separately.
func InvalidSegment(s string) bool {
	return s == "" || s == "." || s == ".."
}
