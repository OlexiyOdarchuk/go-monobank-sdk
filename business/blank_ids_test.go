package business

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathidtest"
)

// blankIDCalls are the calls that put an id into the query or the body,
// with the error each gives for an empty one.
var blankIDCalls = []struct {
	name string
	want error
	// sent reads the id back from the request.
	sent func(t *testing.T, r *http.Request) any
	call func(ctx context.Context, c *Client, id string) error
}{
	{"PaymentStateByReference", ErrInvalidRequest, inQuery("externalReference"),
		func(ctx context.Context, c *Client, id string) error {
			_, err := c.PaymentStateByReference(ctx, id)
			return err
		}},
	{"PayslipPDF", ErrInvalidRequest, inQuery("identification"),
		func(ctx context.Context, c *Client, id string) error {
			_, err := c.PayslipPDF(ctx, id, "2026-01")
			return err
		}},
	{"DeletePayslips", ErrInvalidRequest,
		inBody(func(body map[string]any) any { return body["identifications"].([]any)[1] }),
		func(ctx context.Context, c *Client, id string) error {
			return c.DeletePayslips(ctx, &DeletePayslipsRequest{
				Period: "2026-01", Identifications: []string{"1", id},
			})
		}},
	{"UploadPayslips", ErrInvalidRequest,
		inBody(func(body map[string]any) any {
			return body["employees"].([]any)[0].(map[string]any)["identification"]
		}),
		func(ctx context.Context, c *Client, id string) error {
			_, err := c.UploadPayslips(ctx, &BatchPayslipRequest{
				Period: "2026-01",
				Employees: BatchEmployees{{Identification: id, Attributes: BatchAttributes{
					{AttributeName: "x", Value: "1"},
				}}},
			})
			return err
		}},
}

func inQuery(name string) func(*testing.T, *http.Request) any {
	return func(_ *testing.T, r *http.Request) any { return r.URL.Query().Get(name) }
}

func inBody(pick func(map[string]any) any) func(*testing.T, *http.Request) any {
	return func(t *testing.T, r *http.Request) any {
		var body map[string]any
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.NoError(t, json.Unmarshal(data, &body))

		return pick(body)
	}
}

func TestBlankIDs_refusedBeforeRequest(t *testing.T) {
	var sent atomic.Int32
	c, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { sent.Add(1) })

	for _, tc := range blankIDCalls {
		for _, id := range pathidtest.Blank() {
			require.ErrorIs(t, tc.call(t.Context(), c, id), tc.want, "%s %q", tc.name, id)
		}
	}
	assert.Equal(t, int32(0), sent.Load(), "requests sent")
}

func TestBlankIDs_surroundingSpacesAreSent(t *testing.T) {
	const id = " a b "
	for _, tc := range blankIDCalls {
		t.Run(tc.name, func(t *testing.T) {
			var got []any
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				got = append(got, tc.sent(t, r))
				_, _ = w.Write([]byte(`{}`))
			})

			// Only what was sent matters here, not how the answer decodes.
			_ = tc.call(t.Context(), c, id)

			assert.Equal(t, []any{id}, got)
		})
	}
}

// Either reference of Operation may be left empty, which does not send
// it; a blank one is refused.
func TestOperation_blankReference(t *testing.T) {
	var queries []string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		_, _ = w.Write([]byte(`{}`))
	})

	for _, blank := range pathidtest.Blank() {
		refused := [][2]string{{blank, ""}, {"", blank}}
		if blank != "" {
			refused = append(refused, [2]string{blank, "ref"}, [2]string{"op", blank}, [2]string{blank, blank})
		}
		for _, p := range refused {
			_, err := c.Operation(t.Context(), p[0], p[1])
			require.ErrorIs(t, err, ErrOperationRefRequired, "%q", p)
		}
	}
	assert.Empty(t, queries, "requests sent")

	// Only the query matters here, not how the answer decodes.
	_, _ = c.Operation(t.Context(), " a b ", "")
	_, _ = c.Operation(t.Context(), "", " c d ")
	assert.Equal(t, []string{"id=+a+b+", "externalReference=+c+d+"}, queries)
}

// An empty externalReference of a payment stays off the wire; one of
// whitespace only is refused, long enough for minLength or not.
func TestPreparePayment_blankExternalReference(t *testing.T) {
	var bodies []string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		bodies = append(bodies, string(data))
		_, _ = w.Write([]byte(`{"id":"p"}`))
	})
	in := PaymentRequest{Destination: "destination", Amount: 100}

	for _, blank := range []string{" ", "   ", "\t\r\n", "\u00a0\u2003\u3000"} {
		in.ExternalReference = blank
		_, err := c.PreparePayment(t.Context(), "key", &in)
		require.ErrorIs(t, err, ErrInvalidRequest, "%q", blank)
	}
	assert.Empty(t, bodies, "requests sent")

	in.ExternalReference = " a b "
	_, err := c.PreparePayment(t.Context(), "key", &in)
	require.NoError(t, err)
	require.Len(t, bodies, 1)
	assert.Contains(t, bodies[0], `"externalReference":" a b "`)
}

// As bank.DrainWindow: an end before the start, in whole seconds, is an
// error and not an empty statement. A zero to means "until now".
func TestStatementAll_reversedRange(t *testing.T) {
	cases := map[string]struct{ from, to time.Time }{
		"one second before":   {time.Unix(t0, 0), time.Unix(t0-1, 999_000_000)},
		"long before":         {time.Unix(t0+10, 0), time.Unix(t0, 0)},
		"zero to, from ahead": {time.Now().Add(time.Hour), time.Time{}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fake := newFakeBank(t, rowsAt("op", t0, 2))
			c := fake.client(t)

			for _, account := range []string{"acc", " "} {
				got := drain(c.StatementAll(context.Background(), account, tc.from, tc.to, 0), false)

				require.Len(t, got.errs, 1)
				assert.ErrorIs(t, got.errs[0], bank.ErrInvalidTimeRange)
				assert.ErrorIs(t, got.errs[0], ErrInvalidTimeRange)
				assert.Empty(t, got.ids)
			}
			assert.Empty(t, fake.requests())
		})
	}
}

// Fractions of a second are dropped before the bounds are compared.
func TestStatementAll_reversedWithinOneSecond(t *testing.T) {
	fake := newFakeBank(t, rowsAt("op", t0, 2))
	c := fake.client(t)

	got := drain(c.StatementAll(context.Background(), "acc",
		time.Unix(t0, 900_000_000), time.Unix(t0, 100_000_000), 0), true)

	assert.Empty(t, got.errs)
	assert.Len(t, got.ids, 2)
}
