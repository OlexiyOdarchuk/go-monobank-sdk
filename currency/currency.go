// Package currency provides typed ISO 4217 numeric currency codes
// that arrive in Mono payloads. The bank ships the currency as a
// plain int (Account.CurrencyCode, Transaction.CurrencyCode etc.) —
// wrap it in [Code] for typed comparisons and to obtain the alpha-3
// name via [Code.String].
package currency

import "strconv"

// Code is an ISO 4217 numeric currency code, 1 to 999. The zero value is no
// currency.
type Code int

// Currency codes seen in Mono payloads. The list is non-exhaustive —
// extend as needed.
const (
	UAH Code = 980 // Ukrainian hryvnia (account default)
	USD Code = 840 // US dollar
	EUR Code = 978 // Euro
	GBP Code = 826 // Pound sterling
	PLN Code = 985 // Polish złoty
	CHF Code = 756 // Swiss franc
	JPY Code = 392 // Japanese yen (0 decimals)
	CZK Code = 203 // Czech koruna
	CAD Code = 124 // Canadian dollar
	AUD Code = 36  // Australian dollar
	CNY Code = 156 // Chinese yuan
	// 3-decimal currencies — uncommon in Mono payloads but well-defined
	// by ISO 4217. Kept here for [Code.Decimals] correctness on
	// cross-currency conversions.
	BHD Code = 48  // Bahraini dinar (3 decimals)
	JOD Code = 400 // Jordanian dinar (3 decimals)
	KWD Code = 414 // Kuwaiti dinar (3 decimals)
	OMR Code = 512 // Omani rial (3 decimals)
	TND Code = 788 // Tunisian dinar (3 decimals)
	// 0-decimal currencies.
	KRW Code = 410 // South Korean won (0 decimals)
)

// alpha3 maps every numeric code of ISO 4217 List One, and the codes
// withdrawn since 2017, to its alpha-3 name.
// Kept package-private; access through [Code.String]. The map is
// effectively read-only at runtime — do not mutate.
var alpha3 = map[Code]string{
	UAH: "UAH",
	USD: "USD",
	EUR: "EUR",
	GBP: "GBP",
	PLN: "PLN",
	CHF: "CHF",
	JPY: "JPY",
	CZK: "CZK",
	CAD: "CAD",
	AUD: "AUD",
	CNY: "CNY",
	BHD: "BHD",
	JOD: "JOD",
	KWD: "KWD",
	OMR: "OMR",
	TND: "TND",
	KRW: "KRW",

	// The rest of List One as published on 2026-09-17 (the three r in the
	// addresses of these lists are SIX's own spelling):
	// https://www.six-group.com/dam/download/financial-information/data-center/iso-currrency/lists/list-one.xml
	784: "AED",
	971: "AFN",
	8:   "ALL",
	51:  "AMD",
	973: "AOA",
	32:  "ARS",
	533: "AWG",
	944: "AZN",
	977: "BAM",
	52:  "BBD",
	50:  "BDT",
	108: "BIF",
	60:  "BMD",
	96:  "BND",
	68:  "BOB",
	984: "BOV",
	986: "BRL",
	44:  "BSD",
	64:  "BTN",
	72:  "BWP",
	933: "BYN",
	84:  "BZD",
	976: "CDF",
	947: "CHE",
	948: "CHW",
	990: "CLF",
	152: "CLP",
	170: "COP",
	970: "COU",
	188: "CRC",
	192: "CUP",
	132: "CVE",
	262: "DJF",
	208: "DKK",
	214: "DOP",
	12:  "DZD",
	818: "EGP",
	232: "ERN",
	230: "ETB",
	242: "FJD",
	238: "FKP",
	981: "GEL",
	936: "GHS",
	292: "GIP",
	270: "GMD",
	324: "GNF",
	320: "GTQ",
	328: "GYD",
	344: "HKD",
	340: "HNL",
	332: "HTG",
	348: "HUF",
	360: "IDR",
	376: "ILS",
	356: "INR",
	368: "IQD",
	364: "IRR",
	352: "ISK",
	388: "JMD",
	404: "KES",
	417: "KGS",
	116: "KHR",
	174: "KMF",
	408: "KPW",
	136: "KYD",
	398: "KZT",
	418: "LAK",
	422: "LBP",
	144: "LKR",
	430: "LRD",
	426: "LSL",
	434: "LYD",
	504: "MAD",
	498: "MDL",
	969: "MGA",
	807: "MKD",
	104: "MMK",
	496: "MNT",
	446: "MOP",
	929: "MRU",
	480: "MUR",
	462: "MVR",
	454: "MWK",
	484: "MXN",
	979: "MXV",
	458: "MYR",
	943: "MZN",
	516: "NAD",
	566: "NGN",
	558: "NIO",
	578: "NOK",
	524: "NPR",
	554: "NZD",
	590: "PAB",
	604: "PEN",
	598: "PGK",
	608: "PHP",
	586: "PKR",
	600: "PYG",
	634: "QAR",
	946: "RON",
	941: "RSD",
	643: "RUB",
	646: "RWF",
	682: "SAR",
	90:  "SBD",
	690: "SCR",
	938: "SDG",
	752: "SEK",
	702: "SGD",
	654: "SHP",
	925: "SLE",
	706: "SOS",
	968: "SRD",
	728: "SSP",
	930: "STN",
	222: "SVC",
	760: "SYP",
	748: "SZL",
	764: "THB",
	972: "TJS",
	934: "TMT",
	776: "TOP",
	949: "TRY",
	780: "TTD",
	901: "TWD",
	834: "TZS",
	800: "UGX",
	997: "USN",
	940: "UYI",
	858: "UYU",
	927: "UYW",
	860: "UZS",
	926: "VED",
	928: "VES",
	704: "VND",
	548: "VUV",
	882: "WST",
	396: "XAD",
	950: "XAF",
	961: "XAG",
	959: "XAU",
	955: "XBA",
	956: "XBB",
	957: "XBC",
	958: "XBD",
	951: "XCD",
	532: "XCG",
	960: "XDR",
	952: "XOF",
	964: "XPD",
	953: "XPF",
	962: "XPT",
	994: "XSU",
	963: "XTS",
	965: "XUA",
	999: "XXX",
	886: "YER",
	710: "ZAR",
	967: "ZMW",
	924: "ZWG",

	// Withdrawn from ISO 4217 since 2017-01, but still in old statements;
	// List One has none of their numbers. From List Three as published on
	// 2026-01-01:
	// https://www.six-group.com/dam/download/financial-information/data-center/iso-currrency/lists/list-three.xml
	974: "BYR", // Belarusian ruble, 2017-01; now BYN
	478: "MRO", // Mauritanian ouguiya, 2017-12; now MRU
	678: "STD", // São Tomé and Príncipe dobra, 2017-12; now STN
	937: "VEF", // Venezuelan bolívar, 2018-08; now VES
	931: "CUC", // Cuban convertible peso, 2021-06
	191: "HRK", // Croatian kuna, 2023-01; now EUR
	694: "SLL", // Sierra Leonean leone, 2023-12; now SLE
	932: "ZWL", // Zimbabwe dollar, 2024-09; now ZWG
	975: "BGN", // Bulgarian lev, 2026-01; now EUR
}

// fromAlpha3 is the reverse map of [alpha3]: "UAH" → 980. It is
// populated in init() from alpha3 to keep a single source of truth; only
// ANG, whose number has another name now, is added there.
// Kept package-private; access through [FromAlpha3].
var fromAlpha3 map[string]Code

func init() {
	fromAlpha3 = make(map[string]Code, len(alpha3))
	for code, name := range alpha3 {
		fromAlpha3[name] = code
	}
	// Withdrawn in 2025-03 (List Three). XCG replaced ANG at par and has its
	// number, so 532 prints as XCG.
	fromAlpha3["ANG"] = 532
}

// FromAlpha3 returns the numeric code for an alpha-3 name (for
// example "UAH" → 980). It knows the names of ISO 4217 List One and those
// withdrawn since 2017, which old statements still have: BYR, MRO, STD,
// VEF, CUC, HRK, SLL, ZWL and BGN. ANG, withdrawn too, gives 532, the number
// it left to its successor XCG at par, so the code prints as "XCG". ok=false
// for any other name.
//
// Used by APIs that ship the currency as a string (for example
// corp-api /ext/v1/statement: `"currencyCode": "UAH"`).
func FromAlpha3(s string) (Code, bool) {
	c, ok := fromAlpha3[s]
	return c, ok
}

// Parse resolves a currency shipped as a string, accepting either the
// alpha-3 name ("UAH") or the ISO 4217 numeric code as a string
// ("980"). It exists because monobank is inconsistent about the wire
// format of the corp-api statement's `currencyCode`: the code has
// observed "UAH" in the wild while the published spec documents "980".
// Parse copes with both so callers get a typed [Code] regardless.
//
// ok=false when the string is neither a known alpha-3 name nor a number
// from 1 to 999: a code of ISO 4217 has three digits, and "000" is none. A
// number in that range that the SDK does not know still returns ok=true —
// the [Code] round-trips even if the SDK carries no alpha-3 for it. The
// rest of the SDK follows the same rule for the codes it reads and sends.
func Parse(s string) (Code, bool) {
	if c, ok := fromAlpha3[s]; ok {
		return c, true
	}
	// Atoi would accept a leading sign ("+980"), which an ISO 4217 numeric
	// code never has, so the digits are checked first.
	if !isDigits(s) {
		return 0, false
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= maxCode {
		return Code(n), true
	}
	return 0, false
}

// maxCode is the largest number of three digits.
const maxCode = 999

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// String returns the alpha-3 code (for example "UAH") when the
// currency is known, or the decimal form of the numeric code as a
// fallback for unknown currencies. That makes the type fmt-printable
// directly:
//
//	fmt.Println(currency.Code(t.CurrencyCode)) // "UAH" or "7"
func (c Code) String() string {
	if s, ok := alpha3[c]; ok {
		return s
	}
	return strconv.Itoa(int(c))
}

// decimals lists every currency of the alpha3 table whose minor unit is not 2
// decimal places, from List One as published on 2026-09-17:
// https://www.six-group.com/dam/download/financial-information/data-center/iso-currrency/lists/list-one.xml
// Kept package-private; access through [Code.Decimals].
var decimals = map[Code]int{
	// 0 decimals.
	108: 0, // BIF Burundi franc
	152: 0, // CLP Chilean peso
	174: 0, // KMF Comorian franc
	262: 0, // DJF Djibouti franc
	324: 0, // GNF Guinean franc
	352: 0, // ISK Iceland króna
	JPY: 0,
	KRW: 0,
	548: 0, // VUV Vanuatu vatu
	600: 0, // PYG Paraguayan guaraní
	646: 0, // RWF Rwanda franc
	704: 0, // VND Vietnamese đồng
	800: 0, // UGX Uganda shilling
	940: 0, // UYI Uruguay peso en unidades indexadas
	950: 0, // XAF CFA franc BEAC
	952: 0, // XOF CFA franc BCEAO
	953: 0, // XPF CFP franc
	974: 0, // BYR Belarusian ruble, withdrawn
	// 3 decimals.
	BHD: 3,
	368: 3, // IQD Iraqi dinar
	JOD: 3,
	KWD: 3,
	434: 3, // LYD Libyan dinar
	OMR: 3,
	TND: 3,
	// 4 decimals.
	927: 4, // UYW Unidad previsional
	990: 4, // CLF Unidad de fomento
}

// Decimals returns the number of decimal places for the currency's
// major unit per ISO 4217: 2 for most currencies (UAH, USD, EUR, ...),
// 0 for some (JPY, KRW, VND, CLP, ...), 3 for BHD, IQD, JOD, KWD, LYD,
// OMR and TND, 4 for CLF and UYW. For a code that ISO 4217 does not
// list or assigns no minor unit (XAU, XXX), the default of 2 is a guess.
//
// Used by [money.Money.Major] and currency-aware money builders for
// the correct minor ↔ major conversion (1250 kopecks = 12.50 UAH;
// 1250 yen = 1250 yen; 1250 BHD-fils = 1.250 BHD).
func (c Code) Decimals() int {
	if d, ok := decimals[c]; ok {
		return d
	}
	return 2
}

// MinorPerMajor returns 10^Decimals — the factor that converts
// between a currency's major and minor units (100 for UAH/USD,
// 1 for JPY/KRW, 1000 for KWD, 10000 for CLF). Useful for
// currency-aware float-to-int conversion in API payloads that
// ship balance as a decimal float.
func (c Code) MinorPerMajor() int64 {
	switch c.Decimals() {
	case 0:
		return 1
	case 1:
		return 10
	case 2:
		return 100
	case 3:
		return 1000
	default:
		// CLF and UYW have 4.
		p := int64(1)
		for range c.Decimals() {
			p *= 10
		}
		return p
	}
}
