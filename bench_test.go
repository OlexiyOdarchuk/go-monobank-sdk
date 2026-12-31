package monobank

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func BenchmarkLimiterWait_Unlimited(b *testing.B) {
	lim := NewLimiter(0, 1) // every<=0 → fast path
	ctx := context.Background()
	b.ResetTimer()
	for range b.N {
		_ = lim.Wait(ctx)
	}
}

func BenchmarkLimiterWait_HighBurst(b *testing.B) {
	// burst large enough that Wait never blocks during the bench.
	lim := NewLimiter(time.Millisecond, b.N+1)
	ctx := context.Background()
	b.ResetTimer()
	for range b.N {
		_ = lim.Wait(ctx)
	}
}

func BenchmarkKeyedLimiterWait(b *testing.B) {
	klim := NewKeyedLimiter(0, 1, 0)
	ctx := WithLimiterKey(context.Background(), "acc-1")
	b.ResetTimer()
	for range b.N {
		_ = klim.Wait(ctx)
	}
}

var benchErrBody = []byte(`{"errorDescription":"Unknown 'X-Token'","traceId":"abc123"}`)

func BenchmarkParseErrorBody(b *testing.B) {
	b.ReportAllocs()
	for range b.N {
		_ = parseErrorBody(benchErrBody)
	}
}

// BenchmarkDo is a call that succeeds at once: "client" is the work of the
// client alone, "loopback" a whole request to a local server.
func BenchmarkDo(b *testing.B) {
	header := http.Header{}
	doer := doerFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") }))
	defer srv.Close()
	for name, c := range map[string]Client{
		"client":             New(WithBaseURL(srv.URL), WithHTTPDoer(doer)),
		"loopback":           New(WithBaseURL(srv.URL)),
		"loopback transport": New(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: &http.Transport{}, Timeout: time.Minute})),
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/x", strings.NewReader(`{"a":1}`))
				var v struct{}
				if err := c.Do(req, &v); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
