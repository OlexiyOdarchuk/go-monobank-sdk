package monobank_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// filler fills the arguments of a call: every string is text, and every time
// is an hour after the one before.
type filler struct {
	text string
	at   time.Time
}

// fill sets v to a value that is not zero: a call with it gets past the
// checks for a missing argument.
func (f *filler) fill(v reflect.Value, depth int) {
	if depth > 4 {
		return
	}
	switch v.Interface().(type) {
	case time.Time:
		f.at = f.at.Add(time.Hour)
		v.Set(reflect.ValueOf(f.at))

		return
	case time.Duration: // long enough not to end the call
		v.SetInt(int64(time.Minute))

		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(f.text)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(100)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		f.fill(v.Elem(), depth+1)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		f.fill(v.Index(0), depth+1)
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				f.fill(v.Field(i), depth+1)
			}
		}
	default:
	}
}

// lastError calls the method with filled arguments and returns its error, or
// the first error of the iterator it returns.
func lastError(ctx context.Context, m reflect.Value, text string) error {
	t := m.Type()
	f := &filler{text: text, at: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}
	args := []reflect.Value{reflect.ValueOf(ctx)}
	for i := 1; i < t.NumIn(); i++ {
		if t.IsVariadic() && i == t.NumIn()-1 {
			break
		}
		a := reflect.New(t.In(i)).Elem()
		f.fill(a, 0)
		args = append(args, a)
	}
	out := m.Call(args)
	last := out[len(out)-1]
	if last.Kind() == reflect.Func { // iter.Seq2[T, error]
		var err error
		for _, e := range last.Seq2() {
			err, _ = e.Interface().(error)

			break
		}

		return err
	}
	err, _ := last.Interface().(error)

	return err
}

// clients builds each package's client. Those with a token take it.
func clients(t *testing.T, token string, opts ...monobank.Option) map[string]any {
	t.Helper()
	corp, err := corporate.New(publicMaker{}, opts...)
	require.NoError(t, err)

	return map[string]any{
		"personal": personal.New(token, opts...), "business": business.New(token, opts...),
		"acquiring": acquiring.New(token, opts...), "bank": bank.New(opts...),
		"corporate": corp, "openbanking": openbanking.New(opts...),
	}
}

// texts are the strings the walk tries for the arguments of a method, until
// they get past its own checks.
var texts = []string{
	"a1", "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d", "2026-01-02", "2026-01", "credit-transfers", "booked",
	"https://example.com/hook",
}

// walk calls every method of the clients that sends a request, and reports
// those whose error is not want.
func walk(t *testing.T, clients map[string]any, want error) {
	t.Helper()
	methods, explicit := 0, explicitCalls(t)
	for name, c := range clients {
		v := reflect.ValueOf(c)
		for i := range v.NumMethod() {
			m := v.Type().Method(i)
			if m.Type.NumIn() < 2 || m.Type.In(1) != reflect.TypeFor[context.Context]() {
				continue
			}
			methods++
			full := name + "." + m.Name
			// A method that polls would go on after a request.
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			var err error
			if call, ok := explicit[full]; ok {
				err = call(ctx, c)
			} else {
				for _, text := range texts {
					if err = lastError(ctx, v.Method(i), text); errors.Is(err, want) {
						break
					}
				}
			}
			cancel()
			if t.Failed() {
				t.Fatalf("%s: %v", full, err)
			}
			assert.ErrorIs(t, err, want, full)
			if err != nil {
				assert.NotContains(t, err.Error(), "s3cret", full)
			}
		}
	}
	assert.NotZero(t, methods)
}

// noSlot fails the test when a call takes a slot of the limiter.
type noSlot struct{ t *testing.T }

func (l noSlot) Wait(context.Context) error {
	l.t.Error("the limiter was asked")

	return errors.New("asked")
}

// noNetwork fails the test on a request, which ends the walk, and on a call
// that takes a slot of the limiter.
func noNetwork(t *testing.T) monobank.Option {
	doer := monobank.WithHTTPDoer(doFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("%s %s was sent", r.Method, r.URL)

		return nil, errors.New("sent")
	}))

	return func(c *monobank.Client) {
		doer(c)
		monobank.WithRetry(1, 0, 0)(c)
		monobank.WithRateLimiter(noSlot{t})(c)
	}
}

// Every request method refuses a base URL that is not one.
func TestEveryMethod_baseURL(t *testing.T) {
	for _, uri := range []string{"", "bank.example", "https://", "https://user:s3cret@bank.example", "https://bank.example?s3cret"} {
		walk(t, clients(t, "token", monobank.WithBaseURL(uri), noNetwork(t)), monobank.ErrInvalidURL)
	}
}

// Every request method that sends a token refuses one that cannot be a token.
func TestEveryMethod_token(t *testing.T) {
	for token, want := range map[string]error{
		"": auth.ErrEmptyToken, " \n": auth.ErrEmptyToken, " s3cret": auth.ErrInvalidToken, "s3cret\n": auth.ErrInvalidToken,
		"s3cret\x00": auth.ErrInvalidToken, "s3cretї": auth.ErrInvalidToken,
	} {
		all := clients(t, token, noNetwork(t))
		walk(t, map[string]any{"personal": all["personal"], "business": all["business"], "acquiring": all["acquiring"]}, want)
	}
}

type doFunc func(*http.Request) (*http.Response, error)

func (f doFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }
