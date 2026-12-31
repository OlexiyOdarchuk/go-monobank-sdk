package sameid_test

import (
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/sameid"
)

// RFC 9562, section 4: 8-4-4-4-12 hexadecimal digits, read in either case.
func TestEqual(t *testing.T) {
	const lower, upper = "fa4a8249-336e-4e6d-9b85-79bc8be62377", "FA4A8249-336E-4E6D-9B85-79BC8BE62377"
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{lower, lower, true},
		{lower, upper, true},
		{lower, "Fa4a8249-336E-4e6d-9B85-79bc8be62377", true},
		{lower, "fa4a8249-336e-4e6d-9b85-79bc8be62378", false},
		{"", "", true},
		{"ORD-1", "ORD-1", true},
		{"ORD-1", "ord-1", false},
		{"ORD-1", " ORD-1", false},
		{lower, lower + " ", false},
		{upper, " " + lower, false},
		// Not the form of a UUID: the case counts.
		{"fa4a8249336e4e6d9b8579bc8be62377", "FA4A8249336E4E6D9B8579BC8BE62377", false},
		{"{" + lower + "}", "{" + upper + "}", false},
		{"ga4a8249-336e-4e6d-9b85-79bc8be62377", "GA4A8249-336E-4E6D-9B85-79BC8BE62377", false},
		{"fa4a8249-336e-4e6d-9b8-579bc8be62377", "FA4A8249-336E-4E6D-9B8-579BC8BE62377", false},
		{"fa4a8249x336e-4e6d-9b85-79bc8be62377", "FA4A8249X336E-4E6D-9B85-79BC8BE62377", false},
		{"fa4a8249-336e-4e6d-9b85-79bc8be6237", "FA4A8249-336E-4E6D-9B85-79BC8BE6237", false},
		{"\u212a", "k", false}, // the Kelvin sign, which case folding makes a k
	} {
		if got := sameid.Equal(tc.a, tc.b); got != tc.want {
			t.Errorf("Equal(%q, %q) = %t", tc.a, tc.b, got)
		}
		if got := sameid.Equal(tc.b, tc.a); got != tc.want {
			t.Errorf("Equal(%q, %q) = %t", tc.b, tc.a, got)
		}
	}
}
