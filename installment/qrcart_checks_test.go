package installment_test

import (
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// The expected values below are from the published spec:
//
//	CreateQrCartRequest             all four fields required
//	  .qr_id                        minLength 1
//	  .store_order_id               format uuid
//	  .products                     minItems 1
//	CancelQrCartRequest.qr_id       required, minLength 1
//	CreateOrderRequest.products     required, minItems 1
//	Product.name                    required, minLength 1, maxLength 500
//	Product.count                   format int32
//
// A required text of whitespace only is refused like an empty one.

const (
	testUUID = "fa4a8249-336e-4e6d-9b85-79bc8be62377"
	nilUUID  = "00000000-0000-0000-0000-000000000000"
)

// blanks are empty or hold only whitespace, U+00A0 and U+3000 included.
var blanks = []string{"", " ", "\t\r\n", "\u00a0", " \u3000 "}

func validCart() *installment.CreateQRCartRequest {
	return &installment.CreateQRCartRequest{
		QRID:           "qr-1",
		StoreOrderID:   testUUID,
		Products:       minimumsProducts(),
		ResultCallback: "https://example.com/cb",
	}
}

// eachCartMethod runs check for both methods that send a cart.
func eachCartMethod(t *testing.T, in *installment.CreateQRCartRequest, check func(*testing.T, func(*installment.Client) error)) {
	t.Helper()
	t.Run("CreateQRCartWithResponse", func(t *testing.T) {
		check(t, func(c *installment.Client) error { return errOf(c.CreateQRCartWithResponse(t.Context(), in)) })
	})
	t.Run("CreateQRCart", func(t *testing.T) {
		check(t, func(c *installment.Client) error { return c.CreateQRCart(t.Context(), in) })
	})
}

func assertRefused(t *testing.T, want error, call func(*installment.Client) error) {
	t.Helper()
	sent, err := send(t, call)
	require.ErrorIs(t, err, want)
	assert.Empty(t, sent, "a refused request is not sent")
}

func TestQRCart_storeOrderIDIsUUID(t *testing.T) {
	cases := []struct {
		name, id string
		ok       bool
	}{
		{"lower case", testUUID, true},
		{"upper case", "FA4A8249-336E-4E6D-9B85-79BC8BE62377", true},
		{"mixed case", "Fa4a8249-336E-4e6d-9B85-79bc8be6237F", true},
		{"every digit", "01234567-89ab-cdef-ABCD-EF0123456789", true},
		{"one digit from nil, first", "10000000-0000-0000-0000-000000000000", true},
		{"one digit from nil, last", "00000000-0000-0000-0000-000000000001", true},
		{"all ones", "ffffffff-ffff-ffff-ffff-ffffffffffff", true},

		{"nil UUID", nilUUID, false},
		{"empty", "", false},
		{"space", " ", false},
		{"36 spaces", strings.Repeat(" ", 36), false},
		{"36 hyphens", strings.Repeat("-", 36), false},
		{"free-form order id", "ORD-2024-001234", false},
		{"braces", "{" + testUUID + "}", false},
		{"parentheses", "(" + testUUID + ")", false},
		{"urn:uuid:", "urn:uuid:" + testUUID, false},
		{"no hyphens", strings.ReplaceAll(testUUID, "-", ""), false},
		{"36 digits", strings.Repeat("a", 36), false},
		{"one digit short", testUUID[:35], false},
		{"one digit long", testUUID + "0", false},
		{"leading space", " " + testUUID, false},
		{"trailing space", testUUID + " ", false},
		{"trailing newline", testUUID + "\n", false},
		{"space for the last digit", testUUID[:35] + " ", false},
		{"first hyphen one late", "fa4a82493-36e-4e6d-9b85-79bc8be62377", false},
		{"second hyphen one early", "fa4a8249-336-e4e6d-9b85-79bc8be62377", false},
		{"third hyphen one late", "fa4a8249-336e-4e6d9-b85-79bc8be62377", false},
		{"fourth hyphen one early", "fa4a8249-336e-4e6d-9b8-579bc8be62377", false},
		{"digit for the first hyphen", "fa4a82490336e-4e6d-9b85-79bc8be62377", false},
		{"digit for the second hyphen", "fa4a8249-336e04e6d-9b85-79bc8be62377", false},
		{"digit for the third hyphen", "fa4a8249-336e-4e6d09b85-79bc8be62377", false},
		{"digit for the fourth hyphen", "fa4a8249-336e-4e6d-9b85079bc8be62377", false},
		{"hyphen for a digit", "fa4a8249-336e-4e6d-9b85-79bc-be62377", false},
		{"underscores", strings.ReplaceAll(testUUID, "-", "_"), false},
		{"g, first", "g" + testUUID[1:], false},
		{"g, last", testUUID[:35] + "g", false},
		{"G", "G" + testUUID[1:], false},
		{"@, before A", "@" + testUUID[1:], false},
		{"backquote, before a", "`" + testUUID[1:], false},
		{"slash, before 0", "/" + testUUID[1:], false},
		{"colon, after 9", ":" + testUUID[1:], false},
		// U+0430 looks like a and takes two bytes: 36 bytes, then 36 characters.
		{"Cyrillic a, 36 bytes", "а" + testUUID[2:], false},
		{"Cyrillic a, 36 characters", "fа" + testUUID[2:], false},
		{"full-width digit", "０" + testUUID[1:], false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := validCart()
			in.StoreOrderID = tc.id
			eachCartMethod(t, in, func(t *testing.T, call func(*installment.Client) error) {
				if tc.ok {
					assertSentUnchanged(t, in, call)
				} else {
					assertRefused(t, installment.ErrInvalidStoreOrderID, call)
				}
			})
		})
	}
}

// The check agrees with the grammar of a UUID written as a pattern, and
// what it lets through is sent once.
func FuzzQRCartStoreOrderID(f *testing.F) {
	for _, seed := range []string{
		testUUID, strings.ToUpper(testUUID), nilUUID, "", "ORD-1", "{" + testUUID + "}",
		"urn:uuid:" + testUUID, strings.ReplaceAll(testUUID, "-", ""), testUUID + "\n", "\xff" + testUUID[1:],
	} {
		f.Add(seed)
	}
	pattern := regexp.MustCompile(`\A[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}\z`)
	sent := 0
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sent++

		return &http.Response{
			StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(`{"id":"o"}`)),
			Request: r, Header: http.Header{},
		}, nil
	})
	cli, err := installment.New(testStoreID, testSecret, installment.WithHTTPClient(&http.Client{Transport: rt}))
	require.NoError(f, err)
	f.Fuzz(func(t *testing.T, id string) {
		sent = 0
		in := validCart()
		in.StoreOrderID = id
		_, err := cli.CreateQRCartWithResponse(t.Context(), in)
		if pattern.MatchString(id) && id != nilUUID {
			require.NoError(t, err)
			require.Equal(t, 1, sent)

			return
		}
		require.ErrorIs(t, err, installment.ErrInvalidStoreOrderID)
		require.Zero(t, sent)
	})
}

func TestQRCart_blankFields(t *testing.T) {
	for _, blank := range blanks {
		in := validCart()
		in.QRID = blank
		eachCartMethod(t, in, func(t *testing.T, call func(*installment.Client) error) {
			assertRefused(t, installment.ErrEmptyQRID, call)
		})
		in = validCart()
		in.ResultCallback = blank
		eachCartMethod(t, in, func(t *testing.T, call func(*installment.Client) error) {
			assertRefused(t, installment.ErrEmptyResultCallback, call)
		})
		assertRefused(t, installment.ErrEmptyQRID, func(c *installment.Client) error {
			return c.CancelQRCart(t.Context(), blank)
		})
	}
}

// The spec gives qr_id and result_callback no format, so any other text
// goes to the bank as it is, spaces around it included.
func TestQRCart_otherTextIsSent(t *testing.T) {
	in := validCart()
	in.QRID = " q "
	in.ResultCallback = "HTTPS://Shop.example.com/%20?a=b"
	eachCartMethod(t, in, func(t *testing.T, call func(*installment.Client) error) {
		assertSentUnchanged(t, in, call)
	})
}

// productCalls are the three methods that send products, each with a
// valid request but for the given products.
func productCalls(t *testing.T, products []installment.Product) map[string]func(*installment.Client) error {
	t.Helper()
	order, cart := minimumsOrder(), validCart()
	order.Products, cart.Products = products, products

	return map[string]func(*installment.Client) error{
		"CreateOrder":              func(c *installment.Client) error { return errOf(c.CreateOrder(t.Context(), order)) },
		"CreateQRCartWithResponse": func(c *installment.Client) error { return errOf(c.CreateQRCartWithResponse(t.Context(), cart)) },
		"CreateQRCart":             func(c *installment.Client) error { return c.CreateQRCart(t.Context(), cart) },
	}
}

func TestProducts_atLeastOne(t *testing.T) {
	for _, products := range [][]installment.Product{nil, {}} {
		for name, call := range productCalls(t, products) {
			t.Run(name, func(t *testing.T) { assertRefused(t, installment.ErrEmptyProducts, call) })
		}
	}
	for name, call := range productCalls(t, minimumsProducts()[:1]) {
		t.Run(name+" one", func(t *testing.T) {
			sent, err := send(t, call)
			require.NoError(t, err)
			assert.Len(t, sent, 1)
		})
	}
}

func TestProducts_name(t *testing.T) {
	refused := append([]string{
		strings.Repeat("a", 501),
		strings.Repeat("ї", 501),
		// Characters are counted with the spaces around the text.
		" " + strings.Repeat("a", 500),
	}, blanks...)
	accepted := []string{
		"a", "ї", " a ",
		strings.Repeat("a", 500),
		strings.Repeat("ї", 500), // 1000 bytes
		strings.Repeat("🐈", 500), // 2000 bytes
	}
	for i, prefix := range []string{"products[0]", "products[1]"} {
		products := minimumsProducts()
		for method, call := range productCalls(t, products) {
			t.Run(method+" "+prefix, func(t *testing.T) {
				for _, name := range refused {
					products[i].Name = name
					sent, err := send(t, call)
					require.ErrorIs(t, err, installment.ErrInvalidProductName)
					assert.Contains(t, err.Error(), prefix+".name")
					assert.Empty(t, sent, "a refused request is not sent")
				}
				for _, name := range accepted {
					products[i].Name = name
					sent, err := send(t, call)
					require.NoError(t, err)
					assert.Len(t, sent, 1)
				}
			})
		}
	}
}

// Only a QR cart needs a UUID: the store_order_id of an order is
// free-form.
func TestCreateOrder_freeFormStoreOrderID(t *testing.T) {
	for _, id := range []string{"ORD-2024-001234", "{" + testUUID + "}", nilUUID} {
		in := minimumsOrder()
		in.StoreOrderID = id
		assertSentUnchanged(t, in, func(c *installment.Client) error { return errOf(c.CreateOrder(t.Context(), in)) })
	}
}

// Each refusal matches its own sentinel only, and its text repeats no
// value of the request.
func TestQRCart_refusalText(t *testing.T) {
	const marker = "zq-marker"
	sentinels := []error{
		installment.ErrEmptyQRID, installment.ErrInvalidStoreOrderID, installment.ErrEmptyResultCallback,
		installment.ErrEmptyProducts, installment.ErrInvalidProductName, installment.ErrBelowMinimum,
	}
	cases := []struct {
		want   error
		change func(*installment.CreateQRCartRequest)
	}{
		{installment.ErrEmptyQRID, func(in *installment.CreateQRCartRequest) { in.QRID = "" }},
		{installment.ErrInvalidStoreOrderID, func(in *installment.CreateQRCartRequest) { in.StoreOrderID = marker }},
		{installment.ErrEmptyResultCallback, func(in *installment.CreateQRCartRequest) { in.ResultCallback = "" }},
		{installment.ErrEmptyProducts, func(in *installment.CreateQRCartRequest) { in.Products = nil }},
		{installment.ErrInvalidProductName, func(in *installment.CreateQRCartRequest) {
			in.Products[0].Name = strings.Repeat(marker, 60)
		}},
		{installment.ErrBelowMinimum, func(in *installment.CreateQRCartRequest) { in.Products[0].Count = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.want.Error(), func(t *testing.T) {
			in := validCart()
			in.QRID, in.ResultCallback = "qr-"+marker, "https://example.com/"+marker
			in.Products[0].Name, in.Products[1].Name = marker, marker
			tc.change(in)
			eachCartMethod(t, in, func(t *testing.T, call func(*installment.Client) error) {
				_, err := send(t, call)
				require.Error(t, err)
				assert.NotContains(t, err.Error(), marker)
				for _, s := range sentinels {
					assert.Equal(t, s == tc.want, errors.Is(err, s), "%v", s)
				}
			})
		})
	}
}

// A request with several faults gets the error of the first check, and
// the order of the checks is part of the contract. Each case has two
// faults, so swapping their checks changes the error.
func TestChecks_order(t *testing.T) {
	type (
		cart    = installment.CreateQRCartRequest
		product = installment.Product
	)
	low := installment.MoneyFromKopecks(0)
	products := []struct {
		name   string
		want   error
		text   string
		change func([]product)
	}{
		{"name, count", installment.ErrInvalidProductName, "products[0].name", func(p []product) { p[0].Name, p[0].Count = "", 0 }},
		{"name, sum", installment.ErrInvalidProductName, "products[0].name", func(p []product) { p[0].Name, p[0].Sum = "", low }},
		{"count, sum", installment.ErrBelowMinimum, "products[0].count", func(p []product) { p[0].Count, p[0].Sum = 0, low }},
		{"first sum, second name", installment.ErrBelowMinimum, "products[0].sum", func(p []product) { p[0].Sum, p[1].Name = low, "" }},
	}
	for _, tc := range products {
		list := minimumsProducts()
		tc.change(list)
		for method, call := range productCalls(t, list) {
			t.Run(tc.name+"/"+method, func(t *testing.T) {
				sent, err := send(t, call)
				require.ErrorIs(t, err, tc.want)
				assert.Contains(t, err.Error(), tc.text)
				assert.Empty(t, sent)
			})
		}
	}

	carts := []struct {
		name   string
		want   error
		change func(*cart)
	}{
		{"qr_id, store_order_id", installment.ErrEmptyQRID, func(in *cart) { in.QRID, in.StoreOrderID = "", "" }},
		{"store_order_id, result_callback", installment.ErrInvalidStoreOrderID, func(in *cart) { in.StoreOrderID, in.ResultCallback = "", "" }},
		{"store_order_id, products", installment.ErrInvalidStoreOrderID, func(in *cart) { in.StoreOrderID, in.Products = "", nil }},
		{"result_callback, products", installment.ErrEmptyResultCallback, func(in *cart) { in.ResultCallback, in.Products = "", nil }},
		{"result_callback, count", installment.ErrEmptyResultCallback, func(in *cart) { in.ResultCallback, in.Products[0].Count = "", 0 }},
	}
	for _, tc := range carts {
		in := validCart()
		tc.change(in)
		t.Run(tc.name, func(t *testing.T) {
			eachCartMethod(t, in, func(t *testing.T, call func(*installment.Client) error) { assertRefused(t, tc.want, call) })
		})
	}

	t.Run("total_sum, products", func(t *testing.T) {
		in := minimumsOrder()
		in.TotalSum, in.Products = low, nil
		assertBelowMinimum(t, "total_sum", func(c *installment.Client) error { return errOf(c.CreateOrder(t.Context(), in)) })
	})
}
