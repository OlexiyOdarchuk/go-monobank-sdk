package installment_test

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// userAgents calls every method of the API interface and returns the
// User-Agent of each request. A method added later is called too.
func userAgents(t *testing.T, opts ...installment.Option) map[string]string {
	t.Helper()
	got := map[string]string{}
	var current string
	record := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		require.Len(t, r.Header["User-Agent"], 1, current)
		got[current] = r.Header.Get("User-Agent")

		return &http.Response{StatusCode: http.StatusBadRequest, Body: http.NoBody, Request: r}, nil
	})
	cli, err := installment.New(testStoreID, testSecret,
		append([]installment.Option{installment.WithHTTPClient(&http.Client{Transport: record})}, opts...)...)
	require.NoError(t, err)

	valid := map[reflect.Type]any{
		reflect.TypeFor[*installment.CreateOrderRequest]():  minimumsOrder(),
		reflect.TypeFor[*installment.CreateQRCartRequest](): validCart(),
		reflect.TypeFor[*installment.ReturnRequest](): &installment.ReturnRequest{
			OrderID: "o", StoreReturnID: "r", Sum: installment.NewMoney(1, 0),
		},
		reflect.TypeFor[*installment.OrderDataRequest](): &installment.OrderDataRequest{OrderID: "o"},
	}
	api := reflect.TypeFor[installment.API]()
	for i := range api.NumMethod() {
		m := api.Method(i)
		if m.Type.NumIn() == 0 || m.Type.In(0).String() != "context.Context" {
			continue // sends nothing
		}
		args := []reflect.Value{reflect.ValueOf(t.Context())}
		for _, in := range params(m.Type)[1:] {
			switch v, ok := valid[in]; {
			case ok:
				args = append(args, reflect.ValueOf(v))
			case m.Name == "DailyReport":
				args = append(args, reflect.ValueOf("2024-01-15"))
			case in.Kind() == reflect.String:
				args = append(args, reflect.ValueOf("+380501234567")) // a phone, and good as an id
			default:
				t.Fatalf("%s: add a valid %s to this test", m.Name, in)
			}
		}
		current = m.Name
		reflect.ValueOf(cli).MethodByName(m.Name).Call(args)
		require.Contains(t, got, m.Name, "the call sent nothing")
	}
	require.Contains(t, got, "GuaranteeLetterPDF")
	require.Contains(t, got, "CreateOrder")

	return got
}

func params(f reflect.Type) []reflect.Type {
	in := make([]reflect.Type, f.NumIn())
	for i := range in {
		in[i] = f.In(i)
	}

	return in
}

func assertAll(t *testing.T, want string, got map[string]string) {
	t.Helper()
	for method, ua := range got {
		assert.Equal(t, want, ua, method)
	}
}

func TestUserAgent(t *testing.T) {
	sdk := monobank.UserAgent()
	assertAll(t, sdk, userAgents(t))
	assertAll(t, "acme/1.2.3 "+sdk, userAgents(t, installment.WithUserAgentPrefix("acme/1.2.3")))
	assertAll(t, "Acme Shop/2 "+sdk, userAgents(t, installment.WithUserAgentPrefix(" Acme Shop/2\t")))
	// The last one counts, a refused earlier one included.
	assertAll(t, "b/2 "+sdk, userAgents(t, installment.WithUserAgentPrefix("a\n"), installment.WithUserAgentPrefix("b/2")))
}

// The transport of the caller's http.Client has the last word.
func TestUserAgent_transportWins(t *testing.T) {
	var got string
	_, srv := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte(`{"found":true}`))
	})
	cli, err := installment.New(testStoreID, testSecret, installment.WithBaseURL(srv.URL),
		installment.WithUserAgentPrefix("acme/1"), installment.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				r = r.Clone(r.Context())
				r.Header.Set("User-Agent", "mine/1")

				return http.DefaultTransport.RoundTrip(r)
			}),
		}))
	require.NoError(t, err)
	_, err = cli.ValidateClient(t.Context(), "+380501234567")
	require.NoError(t, err)
	assert.Equal(t, "mine/1", got)
}

func TestWithUserAgentPrefix_refused(t *testing.T) {
	for _, app := range []string{"", " ", "MARK\n", "MARK\r\nX: y", "MARK\x00", "MARK\t1", "MARK\x7f", "MARK\u0085", "MARK\u2028", "MARK-крамниця/1"} {
		c, err := installment.New(testStoreID, testSecret, installment.WithUserAgentPrefix(app))
		require.ErrorIs(t, err, installment.ErrInvalidUserAgent, "%q", app)
		assert.Nil(t, c)
		assert.NotContains(t, err.Error(), "MARK")
	}
	_, err := installment.New(testStoreID, testSecret, installment.WithUserAgentPrefix(""))
	require.EqualError(t, err, "installment: invalid User-Agent: the application part is empty")
	_, err = installment.New(testStoreID, testSecret, installment.WithUserAgentPrefix("a\n"))
	require.EqualError(t, err, "installment: invalid User-Agent: the application part has a character other than a space and visible ASCII")
}

func TestUserAgentIsNotPrinted(t *testing.T) {
	c, err := installment.New(testStoreID, testSecret, installment.WithUserAgentPrefix("MARK/1"))
	require.NoError(t, err)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		assert.NotContains(t, fmt.Sprintf(verb, c), "MARK")
	}
}
