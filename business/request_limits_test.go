package business_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
)

// The expected values below are from the published corp-api spec (corp.yaml, as
// printed there):
//
//	GET /ext/v1/salary-contacts          offset  integer int32, minimum 0, default 0   (lines 51-59)
//	GET /ext/v1/salary-contacts/search   offset  integer int32, minimum 0, default 0   (lines 182-190)
//	GET /ext/v1/statement/{account}/...  limit   integer int32, minimum 1, maximum 500, default 10   (lines 732-740)
//	POST /ext/v1/payment/prepare         idempotency-key  header, string, minLength 3, maxLength 256, required   (lines 839-850)
//	GET, DELETE /ext/v1/salary-contacts/{id}   id  path, string, format uuid   (lines 229-236, 274-281)
//	DELETE /ext/v1/salary-contacts/batch ids  array of string, format uuid, minItems 1   (lines 2067-2077)
//
// minLength and maxLength count characters (code points), not bytes. A canonical
// UUID is 36 characters: hex digits in groups of 8, 4, 4, 4 and 12 separated by
// dashes, in either case. The spec sets no version or variant.

// seenRequest is what the fake server received.
type seenRequest struct {
	method string
	path   string
	query  url.Values
	header http.Header
	body   []byte
}

// limitsProbe is a client whose server, request hook and rate limiter all
// count what reaches them, so that a refusal can be shown to have happened
// before every one of them.
type limitsProbe struct {
	c     *business.Client
	hooks atomic.Int32
	waits atomic.Int32
	mu    sync.Mutex
	reqs  []seenRequest
}

func newLimitsProbe(t *testing.T) *limitsProbe {
	t.Helper()
	p := &limitsProbe{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.reqs = append(p.reqs, seenRequest{r.Method, r.URL.EscapedPath(), r.URL.Query(), r.Header.Clone(), body})
		p.mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/ext/v1/statement/") {
			_, _ = w.Write([]byte(`[]`))

			return
		}
		// The status is for SalaryRegistryStatus, registryState for the
		// recipient search: an answer without them is an error.
		_, _ = w.Write([]byte(`{"id":"pmt-1","status":"SAVED","registryState":"DONE"}`))
	}))
	t.Cleanup(srv.Close)
	p.c = business.New("test-token",
		monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithRequestHook(func(*http.Request) { p.hooks.Add(1) }),
		monobank.WithRateLimiter(waitCounter{&p.waits}))
	t.Cleanup(func() { _ = p.c.Close() })

	return p
}

func (p *limitsProbe) sent() []seenRequest {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]seenRequest(nil), p.reqs...)
}

// requireNothingSent checks that no request, no request hook and no limiter
// wait happened.
func (p *limitsProbe) requireNothingSent(t *testing.T) {
	t.Helper()
	assert.Empty(t, p.sent(), "a refused call sends no request")
	assert.Zero(t, p.hooks.Load(), "a refused call runs no request hook")
	assert.Zero(t, p.waits.Load(), "a refused call does not wait on the limiter")
}

// requireRefusal checks the sentinel, that the error is not an API error, the
// text and that nothing was sent.
func (p *limitsProbe) requireRefusal(t *testing.T, err error, want string) {
	t.Helper()
	require.ErrorIs(t, err, business.ErrInvalidRequest)
	var apiErr *monobank.APIError
	assert.NotErrorAs(t, err, &apiErr)
	assert.EqualError(t, err, "business: invalid request: "+want)
	p.requireNothingSent(t)
}

// requireOneRequest checks that exactly one request was sent and returns it.
func (p *limitsProbe) requireOneRequest(t *testing.T) seenRequest {
	t.Helper()
	sent := p.sent()
	require.Len(t, sent, 1)

	return sent[0]
}

// formsOf is every way the error is printed.
func formsOf(err error) []string {
	return []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err),
		fmt.Sprintf("%#v", err), fmt.Sprintf("%q", err)}
}

// ---- offset of Contacts and SearchContacts ----

type offsetCall struct {
	name string
	do   func(p *limitsProbe, offset int) error
}

func offsetCalls() []offsetCall {
	return []offsetCall{
		{"Contacts", func(p *limitsProbe, offset int) error {
			_, err := p.c.Contacts(context.Background(), 0, offset)

			return err
		}},
		{"SearchContacts", func(p *limitsProbe, offset int) error {
			_, err := p.c.SearchContacts(context.Background(), "abc", 0, offset)

			return err
		}},
	}
}

func TestContactsOffset_negativeRefused(t *testing.T) {
	for _, call := range offsetCalls() {
		t.Run(call.name, func(t *testing.T) {
			for _, offset := range []int{-1, -2, -100, math.MinInt32, math.MinInt} {
				t.Run(strconv.Itoa(offset), func(t *testing.T) {
					p := newLimitsProbe(t)
					p.requireRefusal(t, call.do(p, offset), "offset must be at least 0")
				})
			}
		})
	}
}

func TestContactsOffset_sentFrom0(t *testing.T) {
	for _, call := range offsetCalls() {
		t.Run(call.name, func(t *testing.T) {
			// 0 is the spec's default, and it was never put in the URL: it
			// stays out.
			t.Run("0 is left out", func(t *testing.T) {
				p := newLimitsProbe(t)
				require.NoError(t, call.do(p, 0))
				assert.False(t, p.requireOneRequest(t).query.Has("offset"))
			})
			for _, offset := range []int{1, 2, 100, math.MaxInt32, math.MaxInt} {
				t.Run(strconv.Itoa(offset), func(t *testing.T) {
					p := newLimitsProbe(t)
					require.NoError(t, call.do(p, offset))
					assert.Equal(t, strconv.Itoa(offset), p.requireOneRequest(t).query.Get("offset"))
				})
			}
		})
	}
}

// A page with a valid limit and offset keeps both.
func TestContactsOffset_sentWithLimit(t *testing.T) {
	p := newLimitsProbe(t)
	_, err := p.c.Contacts(t.Context(), 500, 7)
	require.NoError(t, err)
	got := p.requireOneRequest(t).query
	assert.Equal(t, "500", got.Get("limit"))
	assert.Equal(t, "7", got.Get("offset"))
}

// A negative offset is refused whatever the limit is; a limit that is also out
// of range is still a refusal with the same sentinel.
func TestContactsOffset_withLimit(t *testing.T) {
	for _, limit := range []int{0, 1, 500, 501} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			p := newLimitsProbe(t)
			_, err := p.c.Contacts(t.Context(), limit, -1)
			require.ErrorIs(t, err, business.ErrInvalidRequest)
			p.requireNothingSent(t)

			_, err = p.c.SearchContacts(t.Context(), "abc", limit, -1)
			require.ErrorIs(t, err, business.ErrInvalidRequest)
			p.requireNothingSent(t)
		})
	}
}

func TestContactsOffset_refusalNeverCarriesTheValue(t *testing.T) {
	for _, call := range offsetCalls() {
		t.Run(call.name, func(t *testing.T) {
			p := newLimitsProbe(t)
			err := call.do(p, -9876543)
			require.ErrorIs(t, err, business.ErrInvalidRequest)
			for _, text := range formsOf(err) {
				assert.NotContains(t, text, "9876543")
				assert.NotContains(t, text, "987654")
			}
		})
	}
}

// ContactsAll and SearchContactsAll start at offset 0 and add the number of
// contacts each page returned, so the offset check never refuses one of their
// requests; TestContactsAll_capsPageSize follows the offsets over three pages.
func TestContactsAll_notAffectedByTheOffsetCheck(t *testing.T) {
	p := newLimitsProbe(t)
	for _, err := range p.c.ContactsAll(t.Context(), 0) {
		require.NoError(t, err)
	}
	for _, err := range p.c.SearchContactsAll(t.Context(), "abc", 0) {
		require.NoError(t, err)
	}
	sent := p.sent()
	require.Len(t, sent, 2)
	for _, r := range sent {
		assert.False(t, r.query.Has("offset"), "the first page is asked for without an offset")
	}
}

// ---- limit of Statement ----

var (
	statementFrom = time.Unix(1700000000, 0)
	statementTo   = time.Unix(1700086400, 0)
)

func statementWith(p *limitsProbe, limit int) error {
	_, err := p.c.Statement(context.Background(), "UA293220010000026000000000001",
		statementFrom, statementTo, business.StatementDown, limit)

	return err
}

func TestStatementLimit_aboveMaximumRefused(t *testing.T) {
	for _, limit := range []int{501, 502, 1000, 100000, math.MaxInt32, math.MaxInt} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			p := newLimitsProbe(t)
			p.requireRefusal(t, statementWith(p, limit), "limit must be at most 500")
		})
	}
}

func TestStatementLimit_sentFrom1To500(t *testing.T) {
	for _, limit := range []int{1, 2, 10, 499, 500} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			p := newLimitsProbe(t)
			require.NoError(t, statementWith(p, limit))
			r := p.requireOneRequest(t)
			assert.Equal(t, "/ext/v1/statement/UA293220010000026000000000001/1700000000/1700086400", r.path)
			assert.Equal(t, strconv.Itoa(limit), r.query.Get("limit"))
			assert.Equal(t, "DOWN", r.query.Get("direction"))
		})
	}
}

// A limit of 0 or less is not a refusal: it is left out, so the API default
// (10) applies, as before.
func TestStatementLimit_zeroAndNegativeLeftOut(t *testing.T) {
	for _, limit := range []int{0, -1, -500, math.MinInt32, math.MinInt} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			p := newLimitsProbe(t)
			require.NoError(t, statementWith(p, limit))
			assert.False(t, p.requireOneRequest(t).query.Has("limit"))
		})
	}
}

func TestStatementLimit_refusalNeverCarriesTheValue(t *testing.T) {
	p := newLimitsProbe(t)
	err := statementWith(p, 9876543)
	require.ErrorIs(t, err, business.ErrInvalidRequest)
	for _, text := range formsOf(err) {
		assert.NotContains(t, text, "9876543")
		assert.NotContains(t, text, "987654")
	}
}

// The window is checked first, as before: a window the URL cannot carry keeps
// its own error, whatever the limit is.
func TestStatementLimit_timeRangeKeepsPrecedence(t *testing.T) {
	p := newLimitsProbe(t)
	_, err := p.c.Statement(t.Context(), "UA1", time.Time{}, statementTo, business.StatementDown, 501)
	require.ErrorIs(t, err, business.ErrInvalidTimeRange)
	assert.NotErrorIs(t, err, business.ErrInvalidRequest)
	p.requireNothingSent(t)
}

// StatementAll caps the page size instead of refusing it, so it does not start
// failing for a page size above 500.
func TestStatementAll_pageSizeAboveMaximumIsSentAs500(t *testing.T) {
	for _, pageSize := range []int{501, 1000, math.MaxInt} {
		t.Run(strconv.Itoa(pageSize), func(t *testing.T) {
			p := newLimitsProbe(t)
			for _, err := range p.c.StatementAll(t.Context(), "UA1", statementFrom, statementTo, pageSize) {
				require.NoError(t, err)
			}
			r := p.requireOneRequest(t)
			assert.Equal(t, "500", r.query.Get("limit"))
		})
	}
}

// ---- Idempotency-Key of PreparePayment ----

const keyRefusal = "Idempotency-Key must be 3 to 256 characters"

func prepareWithKey(p *limitsProbe, key string) error {
	in := limitsRequest()
	_, err := p.c.PreparePayment(context.Background(), key, &in)

	return err
}

func TestPreparePayment_idempotencyKeyLength(t *testing.T) {
	rep := strings.Repeat
	// One character each, of 2 and 4 bytes. The emoji is also two UTF-16 units.
	// minLength and maxLength count characters, not bytes.
	refused := map[string]string{
		"1 ascii":                "a",
		"2 ascii":                "ab",
		"2 spaces":               "  ",
		"1 cyrillic":             "ж",
		"2 cyrillic (4 bytes)":   rep("ж", 2),
		"1 emoji":                "😀",
		"2 emoji (8 bytes)":      rep("😀", 2),
		"2 bad bytes":            "\xff\xff",
		"257 ascii":              rep("a", 257),
		"258 ascii":              rep("a", 258),
		"1000 ascii":             rep("a", 1000),
		"257 cyrillic":           rep("ж", 257),
		"257 emoji":              rep("😀", 257),
		"257 bad bytes":          rep("\xff", 257),
		"272 hex digits":         rep("0123456789abcdef", 17),
		"257 of a repeated uuid": rep("123e4567-e89b-12d3-a456-426614174000", 8)[:257],
	}
	for name, key := range refused {
		t.Run("refused "+name, func(t *testing.T) {
			p := newLimitsProbe(t)
			p.requireRefusal(t, prepareWithKey(p, key), keyRefusal)
		})
	}
	sent := map[string]string{
		"3 ascii":              "abc",
		"4 ascii":              "abcd",
		"uuid":                 "123e4567-e89b-12d3-a456-426614174000",
		"255 ascii":            rep("a", 255),
		"256 ascii":            rep("a", 256),
		"3 cyrillic (6 bytes)": rep("ж", 3),
		"256 cyrillic":         rep("ж", 256),
		"3 emoji (12 bytes)":   rep("😀", 3),
		"256 emoji":            rep("😀", 256),
		"3 bad bytes":          "\xff\xff\xff",
		"mixed 256":            rep("aж😀", 85) + "a",
		"punctuation":          "a-_.",
		"digits":               "123",
		"dash at the end":      "ab-",
	}
	for name, key := range sent {
		t.Run("sent "+name, func(t *testing.T) {
			p := newLimitsProbe(t)
			require.NoError(t, prepareWithKey(p, key))
			r := p.requireOneRequest(t)
			assert.Equal(t, []string{key}, r.header.Values("Idempotency-Key"))
			want, err := json.Marshal(limitsRequest())
			require.NoError(t, err)
			assert.JSONEq(t, string(want), string(r.body))
		})
	}
}

// An empty key keeps its own sentinel, which is a released behavior.
func TestPreparePayment_emptyKeyKeepsItsSentinel(t *testing.T) {
	p := newLimitsProbe(t)
	err := prepareWithKey(p, "")
	require.ErrorIs(t, err, business.ErrIdempotencyKeyRequired)
	assert.NotErrorIs(t, err, business.ErrInvalidRequest)
	assert.EqualError(t, err, "business: Idempotency-Key is required")
	p.requireNothingSent(t)
}

// The order of checks: a nil request, then an empty key, then the key length,
// then the fields.
func TestPreparePayment_orderOfChecks(t *testing.T) {
	t.Run("nil request before a short key", func(t *testing.T) {
		p := newLimitsProbe(t)
		_, err := p.c.PreparePayment(t.Context(), "a", nil)
		require.ErrorIs(t, err, business.ErrNilRequest)
		assert.NotErrorIs(t, err, business.ErrInvalidRequest)
		p.requireNothingSent(t)
	})
	t.Run("empty key before a field", func(t *testing.T) {
		p := newLimitsProbe(t)
		in := limitsRequest()
		in.Amount = 0
		_, err := p.c.PreparePayment(t.Context(), "", &in)
		require.ErrorIs(t, err, business.ErrIdempotencyKeyRequired)
		p.requireNothingSent(t)
	})
	t.Run("short key and a bad field", func(t *testing.T) {
		p := newLimitsProbe(t)
		in := limitsRequest()
		in.Amount = 0
		_, err := p.c.PreparePayment(t.Context(), "a", &in)
		p.requireRefusal(t, err, keyRefusal)
	})
}

func TestPreparePayment_keyRefusalNeverCarriesTheValue(t *testing.T) {
	// Greek letters cannot appear in the English text of the error.
	for _, key := range []string{"ψ", strings.Repeat("ψ", 300)} {
		p := newLimitsProbe(t)
		err := prepareWithKey(p, key)
		require.ErrorIs(t, err, business.ErrInvalidRequest)
		for _, text := range formsOf(err) {
			assert.NotContains(t, text, "ψ")
		}
	}
}

// PreparePayment checks the length of the key. The two salary calls ask for a
// UUID instead (format uuid in the spec), so a key of any other shape, however
// long, is refused before the request. Until then this test pinned the opposite
// ("not checked"); the full cases are in salary_uuid_test.go.
func TestSalaryCalls_keyMustBeAUUID(t *testing.T) {
	for name, key := range map[string]string{
		"one character":              "k",
		"words with dashes":          "uniq-key-42",
		"36 characters, all letters": strings.Repeat("a", 36),
	} {
		t.Run("CreateSalaryRegistry, "+name, func(t *testing.T) {
			p := newLimitsProbe(t)
			_, err := p.c.CreateSalaryRegistry(t.Context(), key, &business.CreateSalaryRegistryRequest{})
			p.requireRefusal(t, err, salaryKeyRefusal)
		})
		t.Run("SubmitSalaryRegistryBatch, "+name, func(t *testing.T) {
			p := newLimitsProbe(t)
			in := business.SubmitSalaryRegistryBatchRequest{Recipients: business.SalaryRecipients{salaryRecipient(100)}}
			_, err := p.c.SubmitSalaryRegistryBatch(t.Context(), key, &in)
			p.requireRefusal(t, err, salaryKeyRefusal)
		})
	}
	t.Run("CreateSalaryRegistry sends a UUID", func(t *testing.T) {
		p := newLimitsProbe(t)
		_, err := p.c.CreateSalaryRegistry(t.Context(), uuidLower, &business.CreateSalaryRegistryRequest{})
		require.NoError(t, err)
		assert.Equal(t, []string{uuidLower}, p.requireOneRequest(t).header.Values("Idempotency-Key"))
	})
	t.Run("SubmitSalaryRegistryBatch sends a UUID", func(t *testing.T) {
		p := newLimitsProbe(t)
		in := business.SubmitSalaryRegistryBatchRequest{
			RegistryReference: "salary-2026-09-001", // required since #399
			Recipients:        business.SalaryRecipients{salaryRecipient(100)},
		}
		_, err := p.c.SubmitSalaryRegistryBatch(t.Context(), uuidLower, &in)
		require.NoError(t, err)
		assert.Equal(t, []string{uuidLower}, p.requireOneRequest(t).header.Values("Idempotency-Key"))
	})
}

// ---- UUIDs of the contacts calls ----

const (
	uuidLower = "123e4567-e89b-12d3-a456-426614174000"
	uuidOther = "223e4567-e89b-12d3-a456-426614174000"
)

var validUUIDs = map[string]string{
	"lower case":       uuidLower,
	"upper case":       "123E4567-E89B-12D3-A456-426614174000",
	"mixed case":       "123e4567-E89b-12D3-a456-426614174000",
	"all zeros":        "00000000-0000-0000-0000-000000000000",
	"all f":            "ffffffff-ffff-ffff-ffff-ffffffffffff",
	"all F":            "FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF",
	"all digits":       "01234567-8901-2345-6789-012345678901",
	"version f":        "123e4567-e89b-f2d3-f456-426614174000",
	"hex at each edge": "a23e4567-e89b-12d3-a456-42661417400F",
}

// invalidUUIDs are 0 or more characters off the 8-4-4-4-12 form. Every value
// is one the spec's format uuid does not describe.
var invalidUUIDs = map[string]string{
	"empty":                         "",
	"35 characters":                 "123e4567-e89b-12d3-a456-42661417400",
	"37 characters":                 "123e4567-e89b-12d3-a456-4266141740000",
	"1 character":                   "a",
	"no dashes":                     "123e4567e89b12d3a456426614174000",
	"36 letters":                    strings.Repeat("a", 36),
	"36 dashes":                     strings.Repeat("-", 36),
	"dash 1 replaced by underscore": "123e4567_e89b-12d3-a456-426614174000",
	"dash 2 replaced by underscore": "123e4567-e89b_12d3-a456-426614174000",
	"dash 3 replaced by underscore": "123e4567-e89b-12d3_a456-426614174000",
	"dash 4 replaced by underscore": "123e4567-e89b-12d3-a456_426614174000",
	"dash 1 replaced by a digit":    "123e45670e89b-12d3-a456-426614174000",
	"dash 1 replaced by a space":    "123e4567 e89b-12d3-a456-426614174000",
	"dash 4 replaced by a digit":    "123e4567-e89b-12d3-a4560426614174000",
	"dash 2 moved one left":         "123e4567-e89-b12d3-a456-426614174000",
	"dash 1 moved one left":         "123e456-7e89b-12d3-a456-426614174000",
	"dash 3 moved one right":        "123e4567-e89b-12d-3a456-426614174000",
	"an extra dash":                 "123e4567-e89b-12d3-a456-4266-1417400",
	"g first":                       "g23e4567-e89b-12d3-a456-426614174000",
	"g last":                        "123e4567-e89b-12d3-a456-42661417400g",
	"z in the 2nd group":            "123e4567-e8zb-12d3-a456-426614174000",
	"G in the 3rd group":            "123e4567-e89b-12G3-a456-426614174000",
	"x in the 4th group":            "123e4567-e89b-12d3-a4x6-426614174000",
	"non-hex char in the 5th group": "123e4567-e89b-12d3-a456-4266141z4000",
	"braces":                        "{" + uuidLower + "}",
	"urn prefix":                    "urn:uuid:" + uuidLower,
	"leading space, 36 characters":  " 123e4567-e89b-12d3-a456-42661417400",
	"trailing space":                uuidLower + " ",
	"trailing newline":              uuidLower + "\n",
	"36 characters with a space":    "123e4567-e89b-12d3-a456-4266141 4000",
	"slash in place of a digit":     "123e4567-e89b-12d3-a456-4266141/4000",
	"percent in place of a digit":   "123e4567-e89b-12d3-a456-4266141%4000",
	"question mark":                 "123e4567-e89b-12d3-a456-42661417400?",
	// The characters next to the ends of the ranges 0-9, A-F and a-f in ASCII.
	"slash, before 0":           "123e4567-e89b-12d3-a456-42661417400/",
	"colon, after 9":            "123e4567-e89b-12d3-a456-42661417400:",
	"at sign, before A":         "123e4567-e89b-12d3-a456-42661417400@",
	"G, after F":                "123e4567-e89b-12d3-a456-42661417400G",
	"backtick, before a":        "123e4567-e89b-12d3-a456-42661417400`",
	"g, after f":                "123e4567-e89b-12d3-a456-42661417400g",
	"colon in the 1st group":    ":23e4567-e89b-12d3-a456-426614174000",
	"at sign in the 2nd group":  "123e4567-@89b-12d3-a456-426614174000",
	"backtick in the 3rd group": "123e4567-e89b-`2d3-a456-426614174000",
	"colon in the 4th group":    "123e4567-e89b-12d3-a4:6-426614174000",
	"36 characters, 37 bytes":   "123e4567-e89b-12d3-a456-42661417400ї",
	"35 characters, 36 bytes":   "123e4567-e89b-12d3-a456-4266141740ї",
	"36 NUL bytes":              strings.Repeat("\x00", 36),
	"two uuids":                 uuidLower + uuidOther,
	"two uuids with a comma":    uuidLower + "," + uuidOther,
}

// A guard for the tables above: a name that states a length is right about it,
// so the cases are about the shape and not about a typo in the length.
func TestUUIDTables_namesStateTheirLengths(t *testing.T) {
	for name, v := range invalidUUIDs {
		var chars, bytes int
		if n, _ := fmt.Sscanf(name, "%d characters, %d bytes", &chars, &bytes); n == 2 {
			assert.Len(t, []rune(v), chars, name)
			assert.Len(t, v, bytes, name)
		} else if n, _ := fmt.Sscanf(name, "%d characters", &chars); n == 1 {
			assert.Len(t, []rune(v), chars, name)
		}
		assert.NotContains(t, validUUIDs, v, name)
	}
	for name, v := range validUUIDs {
		assert.Len(t, v, 36, name)
	}
}

// idCall is a call that takes one contact id.
type idCall struct {
	name   string
	method string
	do     func(p *limitsProbe, id string) error
	// path is the path of the request for id; its body is checked apart.
	path func(id string) string
	// field is what the error names.
	field string
}

func idCalls() []idCall {
	byID := func(id string) string { return "/ext/v1/salary-contacts/" + id }

	return []idCall{
		{"ContactByID", http.MethodGet, func(p *limitsProbe, id string) error {
			_, err := p.c.ContactByID(context.Background(), id)

			return err
		}, byID, "id must be a UUID"},
		{"DeleteContact", http.MethodDelete, func(p *limitsProbe, id string) error {
			return p.c.DeleteContact(context.Background(), id)
		}, byID, "id must be a UUID"},
		{"DeleteContactsBatch", http.MethodDelete, func(p *limitsProbe, id string) error {
			return p.c.DeleteContactsBatch(context.Background(), []string{id})
		}, func(string) string { return "/ext/v1/salary-contacts/batch" }, "ids: item 1 must be a UUID"},
	}
}

func TestContactID_validUUIDsAreSentAsGiven(t *testing.T) {
	for _, call := range idCalls() {
		t.Run(call.name, func(t *testing.T) {
			for name, id := range validUUIDs {
				t.Run(name, func(t *testing.T) {
					p := newLimitsProbe(t)
					require.NoError(t, call.do(p, id))
					r := p.requireOneRequest(t)
					assert.Equal(t, call.method, r.method)
					assert.Equal(t, call.path(id), r.path)
					if call.name == "DeleteContactsBatch" {
						assert.JSONEq(t, `{"ids":["`+id+`"]}`, string(r.body))
					}
				})
			}
		})
	}
}

func TestContactID_invalidIsRefused(t *testing.T) {
	for _, call := range idCalls() {
		t.Run(call.name, func(t *testing.T) {
			for name, id := range invalidUUIDs {
				t.Run(name, func(t *testing.T) {
					p := newLimitsProbe(t)
					p.requireRefusal(t, call.do(p, id), call.field)
				})
			}
		})
	}
}

func TestDeleteContactsBatch_idsOfTheList(t *testing.T) {
	del := func(p *limitsProbe, ids ...string) error {
		return p.c.DeleteContactsBatch(context.Background(), ids)
	}
	t.Run("all valid, in order, with a repeat", func(t *testing.T) {
		p := newLimitsProbe(t)
		require.NoError(t, del(p, uuidLower, uuidOther, uuidLower, strings.ToUpper(uuidOther)))
		assert.JSONEq(t, `{"ids":["`+uuidLower+`","`+uuidOther+`","`+uuidLower+`","`+strings.ToUpper(uuidOther)+`"]}`,
			string(p.requireOneRequest(t).body))
	})
	t.Run("the position of the first bad one is named", func(t *testing.T) {
		for _, tc := range []struct {
			ids  []string
			want string
		}{
			{[]string{"bad", uuidLower, uuidOther}, "ids: item 1 must be a UUID"},
			{[]string{uuidLower, "bad", uuidOther}, "ids: item 2 must be a UUID"},
			{[]string{uuidLower, uuidOther, "bad"}, "ids: item 3 must be a UUID"},
			{[]string{uuidLower, "bad", "worse"}, "ids: item 2 must be a UUID"},
			{[]string{uuidLower, "", uuidOther}, "ids: item 2 must be a UUID"},
		} {
			p := newLimitsProbe(t)
			p.requireRefusal(t, del(p, tc.ids...), tc.want)
		}
	})
	t.Run("a long list", func(t *testing.T) {
		ids := make([]string, 1000)
		for i := range ids {
			ids[i] = fmt.Sprintf("%08x-e89b-12d3-a456-426614174000", i)
		}
		p := newLimitsProbe(t)
		require.NoError(t, del(p, ids...))
		var got struct{ IDs []string }
		require.NoError(t, json.Unmarshal(p.requireOneRequest(t).body, &got))
		assert.Equal(t, ids, got.IDs)

		ids[999] = "bad"
		p = newLimitsProbe(t)
		p.requireRefusal(t, del(p, ids...), "ids: item 1000 must be a UUID")
	})
	t.Run("the caller's slice is not changed", func(t *testing.T) {
		ids := []string{uuidLower, "bad"}
		p := newLimitsProbe(t)
		_ = del(p, ids...)
		assert.Equal(t, []string{uuidLower, "bad"}, ids)
	})
}

// An empty list is what it was: ErrNilRequest, a released behavior. It is not
// the new sentinel, and nothing is sent.
func TestDeleteContactsBatch_emptyListKeepsItsSentinel(t *testing.T) {
	for name, ids := range map[string][]string{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			p := newLimitsProbe(t)
			err := p.c.DeleteContactsBatch(t.Context(), ids)
			require.ErrorIs(t, err, business.ErrNilRequest)
			assert.NotErrorIs(t, err, business.ErrInvalidRequest)
			assert.EqualError(t, err, "business: request body is nil")
			p.requireNothingSent(t)
		})
	}
}

// The error names the field and the position, never an id the caller passed,
// good or bad.
func TestContactID_refusalNeverCarriesTheValue(t *testing.T) {
	const bad = "zzzzzzzz-zzzz-zzzz-zzzz-zzzzzzzzzzzz"
	for _, call := range idCalls() {
		t.Run(call.name, func(t *testing.T) {
			p := newLimitsProbe(t)
			err := call.do(p, bad)
			require.ErrorIs(t, err, business.ErrInvalidRequest)
			for _, text := range formsOf(err) {
				assert.NotContains(t, text, "zzzz")
			}
		})
	}
	t.Run("a valid id of the same list", func(t *testing.T) {
		p := newLimitsProbe(t)
		err := p.c.DeleteContactsBatch(t.Context(), []string{uuidLower, bad})
		require.ErrorIs(t, err, business.ErrInvalidRequest)
		for _, text := range formsOf(err) {
			assert.NotContains(t, text, "zzzz")
			assert.NotContains(t, text, "123e4567")
		}
	})
}

// The refusal is wrapped with %w: the sentinel stays reachable through a
// caller's own wrapping.
func TestContactID_refusalWrapsSentinel(t *testing.T) {
	p := newLimitsProbe(t)
	_, err := p.c.ContactByID(t.Context(), "bad")
	wrapped := fmt.Errorf("loading a contact: %w", err)
	assert.True(t, errors.Is(wrapped, business.ErrInvalidRequest))
	assert.NotErrorIs(t, err, business.ErrNilRequest)
}
