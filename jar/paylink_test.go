package jar_test

import (
	"math"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// The id is made up. Links in these tests are for a charity event: a
// donation that gets a ticket, with the participant's code as the comment.
const payLinkTestID = "ExampleJar01"

// runes builds a string from code points, so that invisible and control
// characters are spelled out in the source rather than typed into it.
func runes(points ...rune) string { return string(points) }

func uah(minor int64) money.Money { return money.New(minor, currency.UAH) }

// readByThePage reads a link the way the bank's page does (seen on
// 2026-12-17): the whole address is lowercased first, then a and t are
// read by name, with + as a space and %XX in either case.
func readByThePage(t *testing.T, link string) (a, comment string) {
	t.Helper()
	u, err := url.Parse(strings.ToLower(link))
	require.NoError(t, err)
	q, err := url.ParseQuery(u.RawQuery)
	require.NoError(t, err)

	return q.Get("a"), q.Get("t")
}

func TestPayLink_amountText(t *testing.T) {
	const base = "https://send.monobank.ua/jar/" + payLinkTestID + "?a="
	for name, tc := range map[string]struct {
		minor int64
		want  string
	}{
		"round hryvnias":         {25_000, "250"},
		"kopiykas":               {25_050, "250.50"},
		"kopiykas 99":            {25_099, "250.99"},
		"kopiykas 01":            {25_001, "250.01"},
		"one hryvnia":            {100, "1"},
		"one kopiyka":            {1, "0.01"},
		"ninety nine kopiykas":   {99, "0.99"},
		"largest amount":         {math.MaxInt64, "92233720368547758.07"},
		"below the page's limit": {5, "0.05"},
		"page's lowest":          {10_00, "10"},
		"just under the lowest":  {9_99, "9.99"},
		"page's highest":         {29_999_00, "29999"},
		"just over the highest":  {30_000_00, "30000"},
	} {
		t.Run(name, func(t *testing.T) {
			// The page ignores an amount outside the jar's limits and the
			// link does not check them: the limits belong to the jar.
			link, err := jar.PayLink(payLinkTestID, uah(tc.minor), "k7qf3m9t")
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(link, base+tc.want+"&t="), link)
			a, _ := readByThePage(t, link)
			assert.Equal(t, tc.want, a)
		})
	}
}

func TestPayLink_amountMustBePositiveUAH(t *testing.T) {
	for name, tc := range map[string]struct {
		amount money.Money
		// words the error text must have
		words []string
	}{
		"zero":             {uah(0), []string{"above zero"}},
		"negative":         {uah(-100), []string{"above zero"}},
		"minimum int64":    {uah(math.MinInt64), []string{"above zero"}},
		"dollars":          {money.New(12_345, currency.USD), []string{"UAH", "USD"}},
		"zero in euros":    {money.New(0, currency.EUR), []string{"UAH", "EUR"}},
		"currency not set": {money.New(100, 0), []string{"UAH"}},
	} {
		t.Run(name, func(t *testing.T) {
			link, err := jar.PayLink(payLinkTestID, tc.amount, "k7qf3m9t")
			require.ErrorIs(t, err, jar.ErrInvalidPayLink)
			assert.Empty(t, link)
			for _, w := range tc.words {
				assert.Contains(t, err.Error(), w)
			}
			// The amount is not in the text: error text tends to reach logs.
			assert.NotContains(t, err.Error(), "12345")
		})
	}
}

// Every byte of the comment is %XX in upper case, letters and digits
// included: the page lowercases the address, and a letter written as %4B
// keeps its case.
func TestPayLink_commentIsPercentEncodedByteByByte(t *testing.T) {
	const prefix = "https://send.monobank.ua/jar/" + payLinkTestID + "?a=250&t="
	for name, tc := range map[string]struct{ comment, want string }{
		"capitals":     {"K7QF3M9T", "%4B%37%51%46%33%4D%39%54"},
		"lowercase":    {"k7qf3m9t", "%6B%37%71%66%33%6D%39%74"},
		"unreserved":   {"a-b.c_d~e", "%61%2D%62%2E%63%5F%64%7E%65"},
		"space":        {"a b", "%61%20%62"},
		"ampersand":    {"a&b", "%61%26%62"},
		"hash":         {"a#b", "%61%23%62"},
		"plus":         {"a+b", "%61%2B%62"},
		"percent":      {"100%", "%31%30%30%25"},
		"equals":       {"a=b?c/d", "%61%3D%62%3F%63%2F%64"},
		"cyrillic":     {"Замовлення", "%D0%97%D0%B0%D0%BC%D0%BE%D0%B2%D0%BB%D0%B5%D0%BD%D0%BD%D1%8F"},
		"emoji":        {"🥰", "%F0%9F%A5%B0"},
		"mixed":        {"Дякую 🥰", "%D0%94%D1%8F%D0%BA%D1%83%D1%8E%20%F0%9F%A5%B0"},
		"inner spaces": {" a ", "%20%61%20"},
	} {
		t.Run(name, func(t *testing.T) {
			link, err := jar.PayLink(payLinkTestID, uah(250_00), tc.comment)
			require.NoError(t, err)
			assert.Equal(t, prefix+tc.want, link)
		})
	}
}

func TestPayLink_linkHasOnlyHexAfterT(t *testing.T) {
	link, err := jar.PayLink(payLinkTestID, uah(250_50), "Замовлення #12 & +1 🥰 K7QF3M9T")
	require.NoError(t, err)

	_, tail, ok := strings.Cut(link, "&t=")
	require.True(t, ok)
	// Only % and upper-case hex digits: nothing the lowercasing could change.
	for _, pair := range strings.Split(strings.TrimPrefix(tail, "%"), "%") {
		require.Len(t, pair, 2, tail)
		assert.Regexp(t, "^[0-9A-F]{2}$", pair)
	}
	// One ? and one &, and no #: the comment cannot add or end a parameter.
	assert.Equal(t, 1, strings.Count(link, "?"))
	assert.Equal(t, 1, strings.Count(link, "&"))
	assert.NotContains(t, link, "#")
	for _, r := range link {
		assert.Less(t, r, rune(0x80), "the link is ASCII")
	}
}

// The reason for the encoding: capitals, plus signs and everything else in
// the comment come back to the form as written, after the page lowercases
// the address.
func TestPayLink_pageReadsTheCommentBack(t *testing.T) {
	for _, comment := range []string{
		"K7QF3M9T",
		"k7qf3m9t",
		"Order ABC-123 #7 & Co + 100% 🥰",
		"ЗАМОВЛЕННЯ №12, Тарас",
		"Квиток за донат: Тарас",
		"a+b c",
		"+",
		"%41",
		"A=B&C=D",
		"É À Ü ẞ İ",
		strings.Repeat("Я", 160),
	} {
		t.Run(comment, func(t *testing.T) {
			link, err := jar.PayLink(payLinkTestID, uah(250_50), comment)
			require.NoError(t, err)

			a, got := readByThePage(t, link)
			assert.Equal(t, "250.50", a)
			assert.Equal(t, comment, got)

			// And a parser that does not lowercase reads the same.
			u, err := url.Parse(link)
			require.NoError(t, err)
			assert.Equal(t, "/jar/"+payLinkTestID, u.Path)
			assert.Equal(t, comment, u.Query().Get("t"))
		})
	}
}

// What the encoding avoids: the same read of a link with the capitals left
// bare loses them.
func TestPayLink_barePageReadLosesCapitals(t *testing.T) {
	_, got := readByThePage(t, "https://send.monobank.ua/jar/"+payLinkTestID+"?a=250&t=K7QF3M9T")
	assert.Equal(t, "k7qf3m9t", got)
}

func TestPayLink_commentErrors(t *testing.T) {
	zeroWidth := runes(0x200B)
	for name, tc := range map[string]struct {
		comment string
		word    string // in the error text
	}{
		"empty":                   {"", "empty"},
		"space":                   {" ", "empty"},
		"spaces":                  {"   ", "empty"},
		"tab":                     {runes(0x09), "empty"},
		"line break alone":        {runes(0x0A), "empty"},
		"no-break space":          {runes(0xA0, 0x20, 0xA0), "empty"},
		"zero width space":        {zeroWidth, "empty"},
		"zero width and spaces":   {runes(0x200B, 0x20, 0x200C, 0x200D, 0x2060, 0xFEFF), "empty"},
		"line break in text":      {"a" + runes(0x0A) + "b", "control"},
		"carriage return":         {"a" + runes(0x0D, 0x0A) + "b", "control"},
		"tab in text":             {"a" + runes(0x09) + "b", "control"},
		"nul":                     {"a" + runes(0x00) + "b", "control"},
		"delete":                  {"a" + runes(0x7F) + "b", "control"},
		"next line":               {runes(0x85) + "x", "control"},
		"161 letters":             {strings.Repeat("a", 161), "160"},
		"81 emoji, 162 UTF-16":    {strings.Repeat("🥰", 81), "160"},
		"invalid UTF-8":           {"a" + string([]byte{0xFF, 0xFE}) + "b", "UTF-8"},
		"truncated UTF-8":         {string([]byte{0xD0}), "UTF-8"},
		"160 letters and 1 emoji": {strings.Repeat("a", 160) + "🥰", "160"},
	} {
		t.Run(name, func(t *testing.T) {
			link, err := jar.PayLink(payLinkTestID, uah(250_00), tc.comment)
			require.ErrorIs(t, err, jar.ErrInvalidPayLink)
			assert.Empty(t, link)
			assert.Contains(t, err.Error(), tc.word)
			// The comment is the participant's code: it stays out of the text.
			if len(strings.TrimSpace(tc.comment)) > 2 {
				assert.NotContains(t, err.Error(), strings.TrimSpace(tc.comment))
			}
		})
	}
}

func TestPayLink_commentLimitIsUTF16Units(t *testing.T) {
	for name, comment := range map[string]string{
		"160 letters":  strings.Repeat("a", 160),
		"80 emoji":     strings.Repeat("🥰", 80),
		"159 and one":  strings.Repeat("a", 159) + "я",
		"inside space": " " + strings.Repeat("a", 158) + " ",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := jar.PayLink(payLinkTestID, uah(250_00), comment)
			require.NoError(t, err)
		})
	}
}

func TestPayLink_commentWithTextAroundSpacesIsFine(t *testing.T) {
	for _, comment := range []string{" a ", "🥰", "№", "x"} {
		_, err := jar.PayLink(payLinkTestID, uah(250_00), comment)
		require.NoError(t, err, comment)
	}
}

func TestPayLink_idErrors(t *testing.T) {
	for name, id := range map[string]string{
		"empty":         "",
		"slash":         "a/b",
		"query":         "a?b",
		"hash":          "a#b",
		"space":         "a b",
		"dot":           "a.b",
		"dots":          "../x",
		"escape":        "a%2Fb",
		"colon":         "https:",
		"cyrillic":      "Банка",
		"accented":      "café",
		"line break":    "ab" + runes(0x0A),
		"leading space": " abc",
		"trailing nul":  "abc" + runes(0x00),
	} {
		t.Run(name, func(t *testing.T) {
			link, err := jar.PayLink(id, uah(250_00), "k7qf3m9t")
			require.ErrorIs(t, err, jar.ErrInvalidPayLink)
			assert.Empty(t, link)
			if len(id) > 2 {
				assert.NotContains(t, err.Error(), id)
			}
		})
	}
}

func TestPayLink_idLettersAndDigits(t *testing.T) {
	for _, id := range []string{"a", "Z", "0", "3Abc9XyZ0q", strings.Repeat("a1B2", 20)} {
		link, err := jar.PayLink(id, uah(250_00), "k7qf3m9t")
		require.NoError(t, err, id)
		u, err := url.Parse(link)
		require.NoError(t, err)
		assert.Equal(t, "/jar/"+id, u.Path)
		assert.Equal(t, "send.monobank.ua", u.Host)
		assert.Equal(t, "https", u.Scheme)
	}
}

// Which argument is refused is told first by the id, then the amount, then
// the comment; the message of the first one is the one returned.
func TestPayLink_firstRefusedArgumentIsReported(t *testing.T) {
	_, err := jar.PayLink("", uah(0), "")
	require.ErrorIs(t, err, jar.ErrInvalidPayLink)
	assert.Contains(t, err.Error(), "jar id")

	_, err = jar.PayLink(payLinkTestID, uah(0), "")
	require.ErrorIs(t, err, jar.ErrInvalidPayLink)
	assert.Contains(t, err.Error(), "amount")

	_, err = jar.PayLink(payLinkTestID, uah(100), "")
	require.ErrorIs(t, err, jar.ErrInvalidPayLink)
	assert.Contains(t, err.Error(), "comment")
}

// Whatever the inputs, the result is either a refusal, or a link that the
// page reads back to the same amount and comment, under the same path.
func FuzzPayLink(f *testing.F) {
	f.Add(payLinkTestID, int64(250_50), "k7qf3m9t")
	f.Add("a", int64(1), "K7QF3M9T")
	f.Add("a/b", int64(100), "x")
	f.Add(payLinkTestID, int64(0), "x")
	f.Add(payLinkTestID, int64(math.MaxInt64), "Дякую 🥰 & +")
	f.Add(payLinkTestID, int64(100), "a"+runes(0x0A))
	f.Fuzz(func(t *testing.T, id string, minor int64, comment string) {
		link, err := jar.PayLink(id, uah(minor), comment)
		if err != nil {
			require.ErrorIs(t, err, jar.ErrInvalidPayLink)
			assert.Empty(t, link)

			return
		}
		a, got := readByThePage(t, link)
		assert.Equal(t, comment, got)
		// The amount is the kopiykas again: whole hryvnias, then no
		// decimals or exactly two, read back without the code under test.
		whole, frac, hasFrac := strings.Cut(a, ".")
		hryvnias, err := strconv.ParseInt(whole, 10, 64)
		require.NoError(t, err, a)
		kopiykas := int64(0)
		if hasFrac {
			require.Len(t, frac, 2, a)
			kopiykas, err = strconv.ParseInt(frac, 10, 64)
			require.NoError(t, err, a)
			assert.NotZero(t, kopiykas, "whole amounts are written without decimals: %s", a)
		}
		assert.Equal(t, minor, hryvnias*100+kopiykas, a)
		u, err := url.Parse(link)
		require.NoError(t, err)
		assert.Equal(t, "/jar/"+id, u.Path)
	})
}
