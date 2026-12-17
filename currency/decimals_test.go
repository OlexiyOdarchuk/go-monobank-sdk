package currency_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// Every numeric code of ISO 4217 List One (published 2026-09-17) that
// has a minor unit, by its number of decimal places. The codes with 2
// are listed too, so that a wrong entry in the package's table of
// exceptions cannot hide behind the default.
var iso4217MinorUnits = map[int][]currency.Code{
	0: {108, 152, 174, 262, 324, 352, 392, 410, 548, 600, 646, 704, 800, 940, 950, 952, 953},
	2: {
		8, 12, 32, 36, 44, 50, 51, 52, 60, 64, 68, 72, 84, 90, 96, 104, 116, 124, 132, 136,
		144, 156, 170, 188, 192, 203, 208, 214, 222, 230, 232, 238, 242, 270, 292, 320, 328, 332, 340, 344,
		348, 356, 360, 364, 376, 388, 396, 398, 404, 408, 417, 418, 422, 426, 430, 446, 454, 458, 462, 480,
		484, 496, 498, 504, 516, 524, 532, 533, 554, 558, 566, 578, 586, 590, 598, 604, 608, 634, 643, 654,
		682, 690, 702, 706, 710, 728, 748, 752, 756, 760, 764, 776, 780, 784, 807, 818, 826, 834, 840, 858,
		860, 882, 886, 901, 924, 925, 926, 928, 929, 930, 933, 934, 936, 938, 941, 943, 944, 946, 947, 948,
		949, 951, 967, 968, 969, 970, 971, 972, 973, 976, 977, 978, 979, 980, 981, 984, 985, 986, 997,
	},
	3: {48, 368, 400, 414, 434, 512, 788},
	4: {927, 990},
}

func TestCode_Decimals_ISO4217(t *testing.T) {
	for want, codes := range iso4217MinorUnits {
		for _, c := range codes {
			assert.Equalf(t, want, c.Decimals(), "Decimals() for %d", int(c))
		}
	}
}

func TestCode_Decimals_default(t *testing.T) {
	codes := []currency.Code{
		// No minor unit in ISO 4217.
		955, 956, 957, 958, 959, 960, 961, 962, 963, 964, 965, 994, 999,
		// Not ISO 4217 codes.
		0, -980, 7777,
	}
	for _, c := range codes {
		assert.Equalf(t, 2, c.Decimals(), "Decimals() for %d", int(c))
	}
}

func TestCode_MinorPerMajor_ISO4217(t *testing.T) {
	factors := map[int]int64{0: 1, 2: 100, 3: 1000, 4: 10000}
	for decimals, codes := range iso4217MinorUnits {
		for _, c := range codes {
			assert.Equalf(t, factors[decimals], c.MinorPerMajor(), "MinorPerMajor() for %d", int(c))
		}
	}
}
