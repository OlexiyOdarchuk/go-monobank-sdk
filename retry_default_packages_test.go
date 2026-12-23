package monobank_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"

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

// publicMaker signs nothing: the test needs a client, not a signature.
type publicMaker struct{}

func (publicMaker) New(string) auth.Authorizer                        { return auth.Public{} }
func (publicMaker) NewPermissions(...auth.Permission) auth.Authorizer { return auth.Public{} }

type failingDoer int

func (d *failingDoer) Do(r *http.Request) (*http.Response, error) {
	*d++

	return &http.Response{
		StatusCode: http.StatusServiceUnavailable, Header: http.Header{},
		Body: io.NopCloser(strings.NewReader(`{}`)), Request: r,
	}, nil
}

// Every package built on the shared client gets its default: three
// attempts for a read, one once retries are switched off.
func TestDefaultRetry_reachesPackages(t *testing.T) {
	reads := map[string]func(context.Context, ...monobank.Option) error{
		"bank": func(ctx context.Context, o ...monobank.Option) error {
			_, err := bank.New(o...).Rates(ctx)
			return err
		},
		"personal": func(ctx context.Context, o ...monobank.Option) error {
			_, err := personal.New("t", o...).ClientInfo(ctx)
			return err
		},
		"corporate": func(ctx context.Context, o ...monobank.Option) error {
			c, err := corporate.New(publicMaker{}, o...)
			if err != nil {
				return err
			}
			_, err = c.GetSettings(ctx)
			return err
		},
		"business": func(ctx context.Context, o ...monobank.Option) error {
			_, err := business.New("t", o...).Accounts(ctx)
			return err
		},
		"acquiring": func(ctx context.Context, o ...monobank.Option) error {
			_, err := acquiring.New("t", o...).MerchantDetails(ctx)
			return err
		},
		"openbanking": func(ctx context.Context, o ...monobank.Option) error {
			_, err := openbanking.New(o...).ConsentStatus(ctx, "c-1")
			return err
		},
	}
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var byDefault, off failingDoer
				require.Error(t, read(t.Context(), monobank.WithHTTPDoer(&byDefault)))
				assert.Equal(t, 3, int(byDefault), "default")

				require.Error(t, read(t.Context(), monobank.WithHTTPDoer(&off), monobank.WithRetry(1, 0, 0)))
				assert.Equal(t, 1, int(off), "switched off")
			})
		})
	}
}
