package site_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// countRequests adds one to n for every request sent.
func countRequests(n *int) monobank.Option {
	return monobank.WithRequestHook(func(*http.Request) { *n++ })
}

// deliver gives a request to a handler and returns the status of the answer.
func deliver(h http.Handler, r *http.Request) int {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec.Code
}

// answers replies with each body in turn, then repeats the last one.
func answers(t *testing.T, s *monobanktest.Server, method, path string, bodies ...string) {
	t.Helper()
	list := make([]monobanktest.Responder, len(bodies))
	for i, body := range bodies {
		list[i] = monobanktest.JSON(body)
	}
	s.Handle(method, path, monobanktest.Sequence(list...))
}

func nowUnix() string { return strconv.FormatInt(time.Now().Unix(), 10) }
