package installment_test

import (
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// The expected values below are from the published spec:
//
//	CreateOrderRequest
//	  .store_order_id       required, minLength 1, maxLength 64
//	  .client_phone         required, "in the international format"
//	  .invoice              required
//	  .available_programs   required, minItems 1, maxItems 1
//	CreateOrderInvoice
//	  .number               required, minLength 1
//	  .date                 required, format date (YYYY-MM-DD)
//	  .source               required, enum INTERNET, STORE
//	  .point_id             optional, minLength 1, maxLength 50
//	Program.available_parts_count
//	                        required, minItems 1, items int32 from 3 to 25
//	Product.count           format int32
//	FinancialCompanyMerchantInfo.edrpou_code
//	                        optional, pattern \d+, "digits only"
//	CreateAdditionalParams
//	  .seller_phone, .nds, .ext_initial_sum
//	                        optional, no limit
//
// Empty optional fields other than Program.Type are omitted.
//
// The SDK's own rules, which the spec does not state: store_order_id,
// invoice.number and point_id are not whitespace only; a phone has at most
// 15 digits, the maximum of an international number (ITU-T E.164);
// seller_phone has the form of client_phone; nds and ext_initial_sum are
// not negative.

// whiteSpace is every character with the White_Space property of Unicode,
// from PropList.txt.
const whiteSpace = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006" +
	"\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

// blanksAnd returns values and texts of whitespace only.
func blanksAnd(values ...string) []string {
	values = append(values, "   ", whiteSpace)
	for _, r := range whiteSpace {
		values = append(values, string(r))
	}

	return values
}

// badPhones are not + and 1 to 15 digits.
var badPhones = []string{
	"+", "380501234567", "0501234567", "+38 050 123 45 67", "+38(050)1234567", " +380501234567",
	"+380501234567 ", "++380501234567", "+38050123456a", "+３80501234567", "00380501234567", " ",
	"+1234567890123456", "+0000000000000000", "+" + strings.Repeat("1", 100), "1234567890123456",
}

// goodPhones include the shortest and the longest.
var goodPhones = []string{"+380501234567", "+380501234568", "+1", "+123456789012345"}

type order = installment.CreateOrderRequest

func createOrder(t *testing.T, in *order) func(*installment.Client) error {
	t.Helper()

	return func(c *installment.Client) error { return errOf(c.CreateOrder(t.Context(), in)) }
}

func TestCreateOrder_limits(t *testing.T) {
	type values struct {
		field             string // as the error text names it
		want              error
		set               func(*order, string)
		accepted, refused []string
	}
	for _, tc := range []values{
		{
			field: "store_order_id", want: installment.ErrInvalidStoreOrderID,
			set: func(in *order, v string) { in.StoreOrderID = v },
			accepted: []string{
				"1", "ORD-2024-001234", testUUID, nilUUID, " a ", "\u00a0a", "a\n",
				strings.Repeat("a", 64),
				strings.Repeat("ї", 64), // 128 bytes
				strings.Repeat("🐈", 64), // 256 bytes
			},
			refused: blanksAnd("", strings.Repeat("a", 65), strings.Repeat("ї", 65), " "+strings.Repeat("a", 64)),
		},
		{
			field: "client_phone", want: installment.ErrEmptyPhone,
			set:     func(in *order, v string) { in.ClientPhone = v },
			refused: []string{""},
		},
		{
			field: "client_phone", want: installment.ErrInvalidPhone,
			set:      func(in *order, v string) { in.ClientPhone = v },
			accepted: goodPhones,
			refused:  badPhones,
		},
		{
			field: "additional_params.seller_phone", want: installment.ErrInvalidPhone,
			set: func(in *order, v string) {
				in.AdditionalParams = &installment.CreateAdditionalParams{SellerPhone: v}
			},
			accepted: append([]string{""}, goodPhones...),
			refused:  badPhones,
		},
		{
			field: "invoice.number", want: installment.ErrInvalidInvoice,
			set:      func(in *order, v string) { in.Invoice.Number = v },
			accepted: []string{"1", " a ", "INV-2024-001234", strings.Repeat("a", 1000)},
			refused:  blanksAnd(""),
		},
		{
			field: "invoice.date", want: installment.ErrInvalidInvoice,
			set:      func(in *order, v string) { in.Invoice.Date = v },
			accepted: []string{"2024-01-15", "2024-02-29", "2000-02-29", "2024-12-31", "1999-01-01"},
			refused: []string{
				"", " ", "2023-02-29", "1900-02-29", "2024-13-01", "2024-00-10", "2024-01-00", "2024-04-31",
				"2024-1-15", "2024-01-5", "24-01-15", "2024/01/15", "15.01.2024", "20240115", "2024-01-15T00:00:00Z",
				"2024-01-15 ", " 2024-01-15", "2024-01-15\n", "-2024-01-15", "12024-01-15",
			},
		},
		{
			field: "invoice.source", want: installment.ErrInvalidInvoice,
			set:      func(in *order, v string) { in.Invoice.Source = installment.InvoiceSource(v) },
			accepted: []string{"INTERNET", "STORE"},
			refused:  []string{"", "CHECKOUT", "MARKETPLACE", "internet", "Store", "STORE ", "OTHER"},
		},
		{
			field: "invoice.point_id", want: installment.ErrInvalidInvoice,
			set:      func(in *order, v string) { in.Invoice.PointID = v },
			accepted: []string{"", "1", " a ", "STORE-001", strings.Repeat("a", 50), strings.Repeat("ї", 50)},
			refused:  blanksAnd(strings.Repeat("a", 51), strings.Repeat("ї", 51)),
		},
		{
			field: "financial_company_merchant_info.edrpou_code", want: installment.ErrInvalidEDRPOUCode,
			set: func(in *order, v string) {
				in.FinancialCompanyMerchantInfo = &installment.FinancialCompanyMerchantInfo{EDRPOUCode: v}
			},
			// The spec states no length.
			accepted: []string{"", "0", "12345678", "1234567890", "123456789012"},
			refused:  []string{" ", "1234567a", "a2345678", "12 345678", "12345678 ", "+12345678", "-1", "１2345678", "12345678\n"},
		},
	} {
		t.Run(tc.field+"/"+tc.want.Error(), func(t *testing.T) {
			for _, v := range tc.accepted {
				in := minimumsOrder()
				tc.set(in, v)
				assertSentUnchanged(t, in, createOrder(t, in))
			}
			for _, v := range tc.refused {
				in := minimumsOrder()
				tc.set(in, v)
				sent, err := send(t, createOrder(t, in))
				require.ErrorIs(t, err, tc.want, "%q", v)
				assert.Contains(t, err.Error(), ": "+tc.field, "%q", v)
				assert.Empty(t, sent, "a refused request is not sent")
			}
		})
	}
}

// The spec gives nds and ext_initial_sum no minimum; the SDK sends 0 and
// refuses what is below it.
func TestCreateOrder_additionalAmounts(t *testing.T) {
	fields := map[string]func(*installment.CreateAdditionalParams, *installment.Money){
		"additional_params.nds":             func(p *installment.CreateAdditionalParams, m *installment.Money) { p.NDS = m },
		"additional_params.ext_initial_sum": func(p *installment.CreateAdditionalParams, m *installment.Money) { p.ExtInitialSum = m },
	}
	for field, set := range fields {
		request := func(kopecks int64) *order {
			amount := installment.MoneyFromKopecks(kopecks)
			in := minimumsOrder()
			in.AdditionalParams = &installment.CreateAdditionalParams{}
			set(in.AdditionalParams, &amount)

			return in
		}
		// 416.67 and 500 are the examples of the spec.
		for _, kopecks := range []int64{0, 1, 41667, 50000, math.MaxInt64} {
			in := request(kopecks)
			assertSentUnchanged(t, in, createOrder(t, in))
		}
		for _, kopecks := range []int64{-1, -100, math.MinInt64} {
			sent, err := send(t, createOrder(t, request(kopecks)))
			require.ErrorIs(t, err, installment.ErrBelowMinimum, "%s %d", field, kopecks)
			assert.EqualError(t, err, installment.ErrBelowMinimum.Error()+": "+field+" must be at least 0.00 UAH")
			assert.Empty(t, sent, "a refused request is not sent")
		}
	}
	in := minimumsOrder()
	in.AdditionalParams = &installment.CreateAdditionalParams{}
	assertSentUnchanged(t, in, createOrder(t, in))
}

// The phone of the client checks has the same form as the one of an order.
func TestValidateClient_phoneForm(t *testing.T) {
	calls := map[string]func(*installment.Client, string) error{
		"ValidateClient": func(c *installment.Client, phone string) error { return errOf(c.ValidateClient(t.Context(), phone)) },
		"ValidateClientLegacy": func(c *installment.Client, phone string) error {
			return errOf(c.ValidateClientLegacy(t.Context(), phone)) //nolint:staticcheck // the deprecated call has the check too
		},
	}
	for name, call := range calls {
		for _, phone := range goodPhones {
			sent, err := send(t, func(c *installment.Client) error { return call(c, phone) })
			require.NotErrorIs(t, err, installment.ErrInvalidPhone, "%s %q", name, phone)
			assert.Len(t, sent, 1, "%s %q", name, phone)
		}
		for _, phone := range badPhones {
			sent, err := send(t, func(c *installment.Client) error { return call(c, phone) })
			require.ErrorIs(t, err, installment.ErrInvalidPhone, "%s %q", name, phone)
			assert.Empty(t, sent, "a refused request is not sent")
		}
	}
}

func TestCreateOrderProgramType(t *testing.T) {
	const golden = `{"store_order_id":"ORD-1","client_phone":"+380501234561","total_sum":2500.00,` +
		`"invoice":{"number":"INV-1","date":"2026-05-13","source":"INTERNET"},` +
		`"available_programs":[{"type":"payment_installments","available_parts_count":[3,6]}],` +
		`"products":[{"name":"a","count":1,"sum":0.01},{"name":"b","count":2,"sum":1.00}]}`
	for _, tc := range []struct{ name, input, want string }{
		{"default", "", "payment_installments"},
		{"spec example", "payment_installments", "payment_installments"},
		{"custom", " other ", " other "},
		{"whitespace", " ", " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, before := minimumsOrder(), minimumsOrder()
			in.AvailablePrograms[0].Type = tc.input
			before.AvailablePrograms[0].Type = tc.input
			sent, err := send(t, createOrder(t, in))
			require.NoError(t, err)
			require.Len(t, sent, 1)
			assert.Equal(t, strings.Replace(golden, "payment_installments", tc.want, 1), string(sent[0]))
			assert.Equal(t, before, in)
		})
	}
}

func TestCreateOrder_programs(t *testing.T) {
	program := func(parts ...int) installment.Program {
		return installment.Program{Type: "payment_installments", AvailablePartsCount: parts}
	}
	every := make([]int, 0, 23)
	for parts := 3; parts <= 25; parts++ {
		every = append(every, parts)
	}
	for _, programs := range [][]installment.Program{
		{program(3)}, {program(25)}, {program(3, 6, 10)}, {program(every...)}, {program(6, 6)}, {program(10, 3)},
	} {
		in := minimumsOrder()
		in.AvailablePrograms = programs
		assertSentUnchanged(t, in, createOrder(t, in))
	}
	const parts = "available_programs[0].available_parts_count"
	for _, tc := range []struct {
		field    string
		programs []installment.Program
	}{
		{"available_programs must", nil},
		{"available_programs must", []installment.Program{}},
		{"available_programs must", []installment.Program{program(3), program(6)}},
		{parts, []installment.Program{{}}},
		{parts, []installment.Program{program()}},
		{parts + "[0]", []installment.Program{program(2)}},
		{parts + "[0]", []installment.Program{program(26)}},
		{parts + "[0]", []installment.Program{program(0)}},
		{parts + "[0]", []installment.Program{program(-3)}},
		{parts + "[0]", []installment.Program{program(math.MaxInt)}},
		{parts + "[0]", []installment.Program{program(math.MinInt)}},
		{parts + "[1]", []installment.Program{program(3, 26, 2)}},
		{parts + "[2]", []installment.Program{program(3, 6, 2)}},
	} {
		in := minimumsOrder()
		in.AvailablePrograms = tc.programs
		sent, err := send(t, createOrder(t, in))
		require.ErrorIs(t, err, installment.ErrInvalidPrograms, "%v", tc.programs)
		assert.Contains(t, err.Error(), ": "+tc.field, "%v", tc.programs)
		assert.Empty(t, sent, "a refused request is not sent")
	}
}

// count is an int32 in the spec, for an order and for a QR cart.
func TestProducts_countMaximum(t *testing.T) {
	if strconv.IntSize == 32 {
		t.Skip("an int cannot be over the maximum")
	}
	maximum := math.MaxInt32
	for i, prefix := range []string{"products[0]", "products[1]"} {
		products := minimumsProducts()
		for method, call := range productCalls(t, products) {
			t.Run(method+" "+prefix, func(t *testing.T) {
				for _, count := range []int{maximum + 1, math.MaxInt} {
					products[i].Count = count
					sent, err := send(t, call)
					require.ErrorIs(t, err, installment.ErrInvalidProductCount)
					assert.Contains(t, err.Error(), ": "+prefix+".count")
					assert.Empty(t, sent, "a refused request is not sent")
				}
				// Count is checked before Sum.
				sum := products[i].Sum
				products[i].Sum = installment.MoneyFromKopecks(0)
				_, err := send(t, call)
				require.ErrorIs(t, err, installment.ErrInvalidProductCount)
				products[i].Sum = sum

				products[i].Count = maximum
				sent, err := send(t, call)
				require.NoError(t, err)
				assert.Len(t, sent, 1)
			})
		}
	}
}

// The spec gives these fields no limit the SDK could check, so the bank
// decides.
func TestCreateOrder_uncheckedFieldsAreSent(t *testing.T) {
	in := minimumsOrder()
	in.ResultCallback = "https://shop.example.com/cb?a=b"
	in.FinancialCompanyMerchantInfo = &installment.FinancialCompanyMerchantInfo{StoreName: " ", IBANAccount: "UA1"}
	assertSentUnchanged(t, in, createOrder(t, in))
}

// additional returns the additional params of in, which it makes if needed.
func additional(in *order) *installment.CreateAdditionalParams {
	if in.AdditionalParams == nil {
		in.AdditionalParams = &installment.CreateAdditionalParams{}
	}

	return in.AdditionalParams
}

// Faults in the order of the checks. Each breaks one field, so a request
// with two of them gets the error of the earlier one.
var orderFaults = []struct {
	field string
	want  error
	set   func(*order)
}{
	{"store_order_id", installment.ErrInvalidStoreOrderID, func(in *order) { in.StoreOrderID = strings.Repeat("zq", 40) }},
	{"client_phone", installment.ErrInvalidPhone, func(in *order) { in.ClientPhone = "zq" }},
	{"total_sum", installment.ErrBelowMinimum, func(in *order) { in.TotalSum = installment.MoneyFromKopecks(-7777) }},
	{"invoice.number", installment.ErrInvalidInvoice, func(in *order) { in.Invoice.Number = "" }},
	{"invoice.date", installment.ErrInvalidInvoice, func(in *order) { in.Invoice.Date = "zq" }},
	{"invoice.source", installment.ErrInvalidInvoice, func(in *order) { in.Invoice.Source = "zq" }},
	{"invoice.point_id", installment.ErrInvalidInvoice, func(in *order) { in.Invoice.PointID = strings.Repeat("zq", 40) }},
	{"available_programs[0].available_parts_count[1]", installment.ErrInvalidPrograms, func(in *order) {
		in.AvailablePrograms[0].AvailablePartsCount[1] = 7777
	}},
	{"products[0].name", installment.ErrInvalidProductName, func(in *order) { in.Products[0].Name = strings.Repeat("zq", 300) }},
	{"products[0].count", installment.ErrBelowMinimum, func(in *order) { in.Products[0].Count = -7777 }},
	{"products[0].sum", installment.ErrBelowMinimum, func(in *order) { in.Products[0].Sum = installment.MoneyFromKopecks(-7777) }},
	{"products[1].name", installment.ErrInvalidProductName, func(in *order) { in.Products[1].Name = "" }},
	{"additional_params.seller_phone", installment.ErrInvalidPhone, func(in *order) { additional(in).SellerPhone = "zq" }},
	{"additional_params.nds", installment.ErrBelowMinimum, func(in *order) {
		additional(in).NDS = &installment.Money{Kopecks: -7777}
	}},
	{"additional_params.ext_initial_sum", installment.ErrBelowMinimum, func(in *order) {
		additional(in).ExtInitialSum = &installment.Money{Kopecks: -7777}
	}},
	{"financial_company_merchant_info.edrpou_code", installment.ErrInvalidEDRPOUCode, func(in *order) {
		in.FinancialCompanyMerchantInfo = &installment.FinancialCompanyMerchantInfo{EDRPOUCode: "zq"}
	}},
}

// The order of the checks is part of the contract.
func TestCreateOrder_checkOrder(t *testing.T) {
	for i, first := range orderFaults {
		for _, second := range orderFaults[i+1:] {
			in := minimumsOrder()
			second.set(in)
			first.set(in)
			sent, err := send(t, createOrder(t, in))
			require.ErrorIs(t, err, first.want, "%s, %s", first.field, second.field)
			assert.Contains(t, err.Error(), ": "+first.field, "%s, %s", first.field, second.field)
			assert.Empty(t, sent)
		}
	}
	// An empty list hides the items, so it cannot be paired above.
	in := minimumsOrder()
	in.AvailablePrograms, in.Products = nil, nil
	assertRefused(t, installment.ErrInvalidPrograms, createOrder(t, in))
	in = minimumsOrder()
	in.Products = nil
	in.FinancialCompanyMerchantInfo = &installment.FinancialCompanyMerchantInfo{EDRPOUCode: "zq"}
	assertRefused(t, installment.ErrEmptyProducts, createOrder(t, in))
}

// Each refusal matches its own sentinel only, and its text repeats no
// value of the request.
func TestCreateOrder_refusalText(t *testing.T) {
	sentinels := []error{
		installment.ErrInvalidStoreOrderID, installment.ErrEmptyPhone, installment.ErrInvalidPhone,
		installment.ErrBelowMinimum, installment.ErrInvalidInvoice, installment.ErrInvalidPrograms,
		installment.ErrEmptyProducts, installment.ErrInvalidProductName, installment.ErrInvalidProductCount,
		installment.ErrInvalidEDRPOUCode,
	}
	for _, fault := range orderFaults {
		t.Run(fault.field, func(t *testing.T) {
			in := minimumsOrder()
			fault.set(in)
			_, err := send(t, createOrder(t, in))
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "zq")
			assert.NotContains(t, err.Error(), "777")
			for _, s := range sentinels {
				assert.Equal(t, s == fault.want, errors.Is(err, s), "%v", s)
			}
		})
	}
}

// The rules for text and phones agree with a reading by hand, and what they
// let through is sent once, if it is UTF-8.
func FuzzCreateOrderText(f *testing.F) {
	for _, list := range [][]string{goodPhones, badPhones, blanksAnd(
		"", "a", " a ", "\u200b", "\xff", strings.Repeat("ї", 50), strings.Repeat("ї", 51), strings.Repeat("ї", 64), strings.Repeat("ї", 65),
	)} {
		for _, seed := range list {
			f.Add(seed)
		}
	}
	sent := 0
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sent++

		return &http.Response{
			StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(`{"order_id":"o"}`)),
			Request: r, Header: http.Header{},
		}, nil
	})
	cli, err := installment.New(testStoreID, testSecret, installment.WithHTTPClient(&http.Client{Transport: rt}))
	require.NoError(f, err)
	f.Fuzz(func(t *testing.T, s string) {
		length, blank := 0, true
		for _, r := range s {
			length++
			blank = blank && strings.ContainsRune(whiteSpace, r)
		}
		digits := strings.TrimPrefix(s, "+")
		phone := len(digits) == len(s)-1 && digits != "" && len(digits) <= 15 && strings.Trim(digits, "0123456789") == ""
		for _, tc := range []struct {
			field string
			valid bool
			want  error
			set   func(*order)
		}{
			{"store_order_id", !blank && length <= 64, installment.ErrInvalidStoreOrderID, func(in *order) { in.StoreOrderID = s }},
			{"invoice.number", !blank, installment.ErrInvalidInvoice, func(in *order) { in.Invoice.Number = s }},
			{"invoice.point_id", s == "" || !blank && length <= 50, installment.ErrInvalidInvoice, func(in *order) { in.Invoice.PointID = s }},
			{"seller_phone", s == "" || phone, installment.ErrInvalidPhone, func(in *order) { additional(in).SellerPhone = s }},
		} {
			sent = 0
			in := minimumsOrder()
			tc.set(in)
			_, err := cli.CreateOrder(t.Context(), in)
			if tc.valid && !utf8.ValidString(s) {
				require.ErrorContains(t, err, "is not valid UTF-8", tc.field)
				require.Zero(t, sent)

				continue
			}
			if tc.valid {
				require.NoError(t, err, tc.field)
				require.Equal(t, 1, sent)

				continue
			}
			require.ErrorIs(t, err, tc.want, tc.field)
			require.Zero(t, sent)
			if len(s) > 20 {
				require.NotContains(t, err.Error(), s)
			}
		}
	})
}

// The date check agrees with the grammar of full-date in RFC 3339 and
// with the calendar, and what it lets through is sent once.
func FuzzCreateOrderInvoiceDate(f *testing.F) {
	for _, seed := range []string{
		"2024-01-15", "2024-02-29", "2023-02-29", "2024-1-5", "", "0000-01-01", "2024-01-15T00:00:00Z", "2024-01-15\n", "２024-01-15",
	} {
		f.Add(seed)
	}
	pattern := regexp.MustCompile(`\A([0-9]{4})-([0-9]{2})-([0-9]{2})\z`)
	sent := 0
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sent++

		return &http.Response{
			StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(`{"order_id":"o"}`)),
			Request: r, Header: http.Header{},
		}, nil
	})
	cli, err := installment.New(testStoreID, testSecret, installment.WithHTTPClient(&http.Client{Transport: rt}))
	require.NoError(f, err)
	f.Fuzz(func(t *testing.T, date string) {
		valid := false
		if m := pattern.FindStringSubmatch(date); m != nil {
			year, _ := strconv.Atoi(m[1])
			month, _ := strconv.Atoi(m[2])
			day, _ := strconv.Atoi(m[3])
			// Day 0 of the next month is the last day of this one.
			valid = month >= 1 && month <= 12 && day >= 1 &&
				day <= time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
		}
		sent = 0
		in := minimumsOrder()
		in.Invoice.Date = date
		_, err := cli.CreateOrder(t.Context(), in)
		if valid {
			require.NoError(t, err)
			require.Equal(t, 1, sent)

			return
		}
		require.ErrorIs(t, err, installment.ErrInvalidInvoice)
		require.Zero(t, sent)
	})
}
