package undoc_test

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

const byteOrderMark = "\ufeff"

// RFC 8259, section 8.1: a parser may ignore a byte order mark before the JSON.
// Every method of the clients does, with one: what it returns, its error and
// its reports are those of the same answer without the mark. Two are no JSON,
// and nothing but a mark is an empty answer.
func TestClientCalls_ByteOrderMark(t *testing.T) {
	csr := certificateRequest(t)
	good := func(body string) string { return enumValue.ReplaceAllString(body, "$1") }
	for name, answer := range map[string]answerFunc{
		"ordinary": func(_ int, body string, status int) (int, string) { return status, good(body) },
		"a new field": func(_ int, body string, status int) (int, string) {
			return status, withNewField(good(body))
		},
		"an errCode beside the answer": func(_ int, body string, status int) (int, string) {
			if !strings.HasPrefix(body, "{") {
				return status, good(body)
			}

			return status, strings.Replace(good(body), "{", `{"errCode":"X1",`, 1)
		},
		"nothing but an errCode": func(_ int, _ string, status int) (int, string) { return status, `{"errCode":"X1","errText":"why"}` },
		"cut":                    func(_ int, _ string, status int) (int, string) { return status, `{"id":"a","order_id":"a","x":` },
		"error": func(int, string, int) (int, string) {
			return http.StatusBadRequest, `{"errorDescription":"why","errCode":"X1","message":"why","tppMessages":[{"code":"X1","text":"why"}]}`
		},
		"error, forbidden": func(int, string, int) (int, string) { return http.StatusForbidden, `{"errText":"why","errCode":"X1"}` },
	} {
		// A PDF, or no body, is given as it came.
		marked := func(mark string) answerFunc {
			return func(attempt int, body string, status int) (int, string) {
				status, body = answer(attempt, body, status)
				if strings.HasPrefix(body, "{") || strings.HasPrefix(body, "[") {
					body = mark + body
				}

				return status, body
			}
		}
		t.Run(name, func(t *testing.T) {
			plain, one := callAll(t, csr, true, answer), callAll(t, csr, true, marked(byteOrderMark))
			require.Len(t, one, len(plain))
			for name, want := range plain {
				got := one[name]
				assert.Equal(t, want.err, got.err, name)
				assert.Equal(t, want.causes, got.causes, name)
				assert.Equal(t, want.results, got.results, name)
				assert.Equal(t, want.warns, got.warns, name)
				assert.Len(t, got.reports, len(want.reports), name)
				for _, body := range errorBodies(got.failed) {
					assert.True(t, strings.HasPrefix(string(body), byteOrderMark), "%s: the body as it came: %q", name, body)
				}
			}
			page := callAll(t, csr, true, func(attempt int, body string, status int) (int, string) {
				status, body = answer(attempt, body, status)
				if strings.HasPrefix(body, "{") || strings.HasPrefix(body, "[") {
					body = "<html>"
				}

				return status, body
			})
			for name, got := range callAll(t, csr, true, marked(byteOrderMark+byteOrderMark)) {
				assert.Equal(t, page[name].err != "", got.err != "", "%s, two marks: %s", name, got.err)
				assert.NotContains(t, got.err, "X1", name)
				assert.NotContains(t, got.err, "why", name)
			}
		})
	}

	// A whole answer is one, also when the connection breaks after it.
	broken := func(mark string) map[string]outcome {
		return callWithEach(t, csr, true, nil, &answerer{broken: errors.New("broken"), answer: func(_ int, body string, status int) (int, string) {
			if body = good(body); strings.HasPrefix(body, "{") || strings.HasPrefix(body, "[") {
				body = mark + body
			}

			return status, body
		}})
	}
	clock := regexp.MustCompile(`\b9466\d{5}\b`) // moved by the pauses of the retries, which are random
	plain := broken("")
	for name, got := range broken(byteOrderMark) {
		assert.Equal(t, clock.ReplaceAllString(plain[name].err, "T"), clock.ReplaceAllString(got.err, "T"), "%s, a broken connection", name)
		assert.Equal(t, plain[name].results, got.results, "%s, a broken connection", name)
	}

	only := func(body string) answerFunc {
		return func(_ int, _ string, status int) (int, string) { return status, body }
	}
	empty := callAll(t, csr, true, only(""))
	for name, got := range callAll(t, csr, true, only(byteOrderMark)) {
		switch name {
		case "business.Client.PayslipPDF", "installment.Client.GuaranteeLetterPDF": // a file, as it came
			require.Error(t, got.failed, name)

			continue
		}
		assert.Equal(t, empty[name].err, got.err, "%s, only the mark", name)
	}
}

func errorBodies(err error) (all [][]byte) {
	if e, ok := errors.AsType[*monobank.APIError](err); ok {
		all = append(all, e.Body)
	}
	if e, ok := errors.AsType[*jar.APIError](err); ok {
		all = append(all, e.Body)
	}

	return all
}
