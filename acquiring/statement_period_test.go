package acquiring_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

func TestStatement_rejectsBadPeriodWithoutRequest(t *testing.T) {
	from := time.Unix(1_700_000_000, 0)
	cases := map[string]struct{ from, to time.Time }{
		"zero from":     {time.Time{}, time.Time{}},
		"zero from, to": {time.Time{}, from},
		"negative from": {time.Unix(-1, 0), time.Time{}},
		"from after to": {from, from.Add(-time.Second)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := monobanktest.NewServer(t)
			srv.Handle(http.MethodGet, "/api/merchant/statement",
				monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
					t.Errorf("request sent: %s", r.URL.RawQuery)
					_, _ = w.Write([]byte(`{"list":[]}`))
				}))
			cli := acquiring.New("tok", srv.Option())

			_, err := cli.Statement(context.Background(), tc.from, tc.to, "")
			require.ErrorIs(t, err, acquiring.ErrInvalidPeriod)
		})
	}
}

func TestStatement_acceptsEqualFromAndTo(t *testing.T) {
	srv := monobanktest.NewServer(t)
	var query string
	srv.Handle(http.MethodGet, "/api/merchant/statement",
		monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
			query = r.URL.RawQuery
			_, _ = w.Write([]byte(`{"list":[]}`))
		}))
	cli := acquiring.New("tok", srv.Option())

	at := time.Unix(1_700_000_000, 0)
	_, err := cli.Statement(context.Background(), at, at, "")
	require.NoError(t, err)
	assert.Equal(t, "from=1700000000&to=1700000000", query)
}
