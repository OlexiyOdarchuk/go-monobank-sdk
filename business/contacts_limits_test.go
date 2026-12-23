package business_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
)

// The expected values below are from the published corp-api spec
// (corp.yaml, as printed there):
//
//	GET /ext/v1/salary-contacts          limit   integer int32, minimum 1, maximum 500, default 100
//	                                     offset  integer int32, minimum 0, default 0   (lines 41-59)
//	GET /ext/v1/salary-contacts/search   query   string, minLength 3, required false   (lines 143-155)
//	                                     limit   integer int32, minimum 1, maximum 500, default 100
//	                                     offset  integer int32, minimum 0, default 0   (lines 172-190)
//
// minLength counts characters (code points), not bytes. The spec makes query
// optional, so an empty one is left out of the request, and a limit of 0 or
// less is left out as well: both are documented behaviour, not refusals.

// contactsProbe is a client whose server, request hook and rate limiter all
// count what reaches them, so that a refusal can be shown to have happened
// before every one of them.
type contactsProbe struct {
	c       *business.Client
	hooks   atomic.Int32
	waits   atomic.Int32
	mu      sync.Mutex
	queries []url.Values
	// pages are the bodies served for the first, second, ... request; the
	// last one repeats.
	pages []string
}

type waitCounter struct{ n *atomic.Int32 }

func (w waitCounter) Wait(context.Context) error {
	w.n.Add(1)

	return nil
}

func newContactsProbe(t *testing.T, pages ...string) *contactsProbe {
	t.Helper()
	if len(pages) == 0 {
		pages = []string{`{"hasMore":false,"contacts":[]}`}
	}
	p := &contactsProbe{pages: pages}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		i := min(len(p.queries), len(p.pages)-1)
		p.queries = append(p.queries, r.URL.Query())
		p.mu.Unlock()
		_, _ = w.Write([]byte(p.pages[i]))
	}))
	t.Cleanup(srv.Close)
	p.c = business.New("test-token",
		monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithRequestHook(func(*http.Request) { p.hooks.Add(1) }),
		monobank.WithRateLimiter(waitCounter{&p.waits}))
	t.Cleanup(func() { _ = p.c.Close() })

	return p
}

func (p *contactsProbe) sent() []url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]url.Values(nil), p.queries...)
}

// requireNothingSent checks that no request, no request hook and no limiter
// wait happened.
func (p *contactsProbe) requireNothingSent(t *testing.T) {
	t.Helper()
	assert.Empty(t, p.sent(), "a refused call sends no request")
	assert.Zero(t, p.hooks.Load(), "a refused call runs no request hook")
	assert.Zero(t, p.waits.Load(), "a refused call does not wait on the limiter")
}

// requireRefusal checks the sentinel, that the error is not an API error, that
// nothing was sent, and the text.
func (p *contactsProbe) requireRefusal(t *testing.T, err error, want string) {
	t.Helper()
	require.ErrorIs(t, err, business.ErrInvalidPaymentRequest)
	var apiErr *monobank.APIError
	assert.NotErrorAs(t, err, &apiErr)
	assert.EqualError(t, err, "business: invalid payment request: "+want)
	p.requireNothingSent(t)
}

// contactsCall is one of the calls that take a page size, reduced to a
// single request: ContactsAll and SearchContactsAll take the first item of
// the iterator.
type contactsCall struct {
	name string
	do   func(p *contactsProbe, query string, limit int) error
	// hasQuery is true for the search calls.
	hasQuery bool
	// iterator is true for the calls that cap a page size instead of
	// refusing it.
	iterator bool
}

func firstError(seq func(yield func(business.Contact, error) bool)) error {
	var err error
	seq(func(_ business.Contact, e error) bool {
		err = e

		return false
	})

	return err
}

func contactsCalls() []contactsCall {
	return []contactsCall{
		{"Contacts", func(p *contactsProbe, _ string, limit int) error {
			_, err := p.c.Contacts(context.Background(), limit, 0)

			return err
		}, false, false},
		{"SearchContacts", func(p *contactsProbe, query string, limit int) error {
			_, err := p.c.SearchContacts(context.Background(), query, limit, 0)

			return err
		}, true, false},
		{"SearchContactsAll", func(p *contactsProbe, query string, limit int) error {
			return firstError(p.c.SearchContactsAll(context.Background(), query, limit))
		}, true, true},
	}
}

// ContactsAll takes no query and never refuses (it caps the page size), so it
// is listed apart.
func contactsAllCall() contactsCall {
	return contactsCall{"ContactsAll", func(p *contactsProbe, _ string, limit int) error {
		return firstError(p.c.ContactsAll(context.Background(), limit))
	}, false, true}
}

// A query that is long enough to search with, used where only the limit is
// under test.
const okQuery = "abc"

func TestContactsLimit_refusedAbove500(t *testing.T) {
	for _, call := range contactsCalls() {
		// An iterator caps the page size instead of refusing it; see
		// TestContactsAll_capsPageSize.
		if call.iterator {
			continue
		}
		t.Run(call.name, func(t *testing.T) {
			for _, limit := range []int{501, 502, 1000, 100000, math.MaxInt32, math.MaxInt} {
				t.Run(strconv.Itoa(limit), func(t *testing.T) {
					p := newContactsProbe(t)
					err := call.do(p, okQuery, limit)
					p.requireRefusal(t, err, "limit must be at most 500")
				})
			}
		})
	}
}

func TestContactsLimit_sentFrom1To500(t *testing.T) {
	for _, call := range contactsCalls() {
		if call.iterator {
			continue
		}
		t.Run(call.name, func(t *testing.T) {
			for _, limit := range []int{1, 2, 100, 499, 500} {
				t.Run(strconv.Itoa(limit), func(t *testing.T) {
					p := newContactsProbe(t)
					require.NoError(t, call.do(p, okQuery, limit))
					sent := p.sent()
					require.Len(t, sent, 1)
					assert.Equal(t, strconv.Itoa(limit), sent[0].Get("limit"))
				})
			}
		})
	}
}

// A limit of 0 or less is not an error: it is left out, so the API default
// (100) applies. This is documented, and kept.
func TestContactsLimit_zeroAndNegativeLeftOut(t *testing.T) {
	calls := append(contactsCalls(), contactsAllCall())
	for _, call := range calls {
		t.Run(call.name, func(t *testing.T) {
			for _, limit := range []int{0, -1, -500, math.MinInt32, math.MinInt} {
				t.Run(strconv.Itoa(limit), func(t *testing.T) {
					p := newContactsProbe(t)
					require.NoError(t, call.do(p, okQuery, limit))
					sent := p.sent()
					require.Len(t, sent, 1)
					assert.False(t, sent[0].Has("limit"), "limit %d must be left out, got %q", limit, sent[0].Get("limit"))
				})
			}
		})
	}
}

func TestSearchQuery_minimum3Characters(t *testing.T) {
	cyr := func(n int) string { return strings.Repeat("ж", n) }
	// Outside the Basic Multilingual Plane a character is one code point,
	// four bytes and two UTF-16 units; minLength counts code points.
	emoji := func(n int) string { return strings.Repeat("😀", n) }

	refused := map[string]string{
		"1 ascii":      "a",
		"2 ascii":      "ab",
		"2 digits":     "12",
		"2 cyrillic":   cyr(2), // 4 bytes
		"1 emoji":      emoji(1),
		"2 emoji":      emoji(2), // 8 bytes, 4 UTF-16 units
		"2 spaces":     "  ",
		"2 bad bytes":  "\xff\xff",
		"1 cyrillic":   "ж",
		"2 mixed":      "а1",
		"newline pair": "\n\n",
		// One letter to the eye, two code points: minLength counts code
		// points.
		"2 code points, 1 letter": "и\u0306",
	}
	sent := map[string]string{
		"3 ascii":                 "abc",
		"3 digits":                "123",
		"3 cyrillic":              cyr(3), // 6 bytes
		"3 emoji":                 emoji(3),
		"4 ascii":                 "abcd",
		"3 spaces":                "   ", // the spec has no trim rule
		"long":                    "Петренко Петро Петрович",
		"inn":                     "3096889974",
		"3 code points, 1 letter": "и\u0306\u0306",
	}
	for _, call := range contactsCalls() {
		if !call.hasQuery {
			continue
		}
		t.Run(call.name, func(t *testing.T) {
			for name, query := range refused {
				t.Run("refused "+name, func(t *testing.T) {
					p := newContactsProbe(t)
					err := call.do(p, query, 0)
					p.requireRefusal(t, err, "query must be at least 3 characters")
				})
			}
			for name, query := range sent {
				t.Run("sent "+name, func(t *testing.T) {
					p := newContactsProbe(t)
					require.NoError(t, call.do(p, query, 0))
					got := p.sent()
					require.Len(t, got, 1)
					assert.Equal(t, query, got[0].Get("query"))
				})
			}
		})
	}
}

// The spec makes query optional, so an empty one is not a refusal: it is left
// out of the request, as before.
func TestSearchQuery_emptyLeftOut(t *testing.T) {
	for _, call := range contactsCalls() {
		if !call.hasQuery {
			continue
		}
		t.Run(call.name, func(t *testing.T) {
			p := newContactsProbe(t)
			require.NoError(t, call.do(p, "", 0))
			sent := p.sent()
			require.Len(t, sent, 1)
			assert.False(t, sent[0].Has("query"), "an empty query is left out of the request")
		})
	}
}

// Both limits broken at once is still a refusal with the sentinel and nothing
// sent; which of the two the text names is not part of the contract.
func TestSearchContacts_bothBroken(t *testing.T) {
	p := newContactsProbe(t)
	_, err := p.c.SearchContacts(t.Context(), "ab", 501, 0)
	require.ErrorIs(t, err, business.ErrInvalidPaymentRequest)
	p.requireNothingSent(t)
}

// The error names the field and its limit; it never carries the value the
// caller passed.
func TestContactsRefusals_neverCarryTheValue(t *testing.T) {
	t.Run("query", func(t *testing.T) {
		// Greek letters cannot appear in the English text of the error.
		const query = "ψξ"
		for _, call := range contactsCalls() {
			if !call.hasQuery {
				continue
			}
			p := newContactsProbe(t)
			err := call.do(p, query, 0)
			require.ErrorIs(t, err, business.ErrInvalidPaymentRequest)
			for _, text := range []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err),
				fmt.Sprintf("%#v", err), fmt.Sprintf("%q", err)} {
				assert.NotContains(t, text, query, call.name)
				assert.NotContains(t, text, "ψ", call.name)
			}
		}
	})
	t.Run("limit", func(t *testing.T) {
		const limit = 9876543
		for _, call := range contactsCalls() {
			if call.iterator {
				continue
			}
			p := newContactsProbe(t)
			err := call.do(p, okQuery, limit)
			require.ErrorIs(t, err, business.ErrInvalidPaymentRequest)
			for _, text := range []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err),
				fmt.Sprintf("%#v", err), fmt.Sprintf("%q", err)} {
				assert.NotContains(t, text, "9876543", call.name)
				assert.NotContains(t, text, "987654", call.name)
			}
		}
	})
}

// The refusal is wrapped with %w: the sentinel stays reachable through a
// caller's own wrapping.
func TestContactsRefusal_wrapsSentinel(t *testing.T) {
	p := newContactsProbe(t)
	_, err := p.c.Contacts(t.Context(), 501, 0)
	wrapped := fmt.Errorf("listing contacts: %w", err)
	assert.True(t, errors.Is(wrapped, business.ErrInvalidPaymentRequest))
	assert.NotErrorIs(t, err, business.ErrNilRequest)
}

// ContactsAll and SearchContactsAll do not refuse a larger page size: they
// send 500, as StatementAll does for StatementMaxLimit, on every page.
func TestContactsAll_capsPageSize(t *testing.T) {
	type iterCall struct {
		name string
		seq  func(c *business.Client, pageSize int) func(yield func(business.Contact, error) bool)
		// query is what the call must send on every page, if anything.
		query string
	}
	calls := []iterCall{
		{"ContactsAll", func(c *business.Client, pageSize int) func(yield func(business.Contact, error) bool) {
			return c.ContactsAll(context.Background(), pageSize)
		}, ""},
		{"SearchContactsAll", func(c *business.Client, pageSize int) func(yield func(business.Contact, error) bool) {
			return c.SearchContactsAll(context.Background(), "Петренко", pageSize)
		}, "Петренко"},
	}
	cases := []struct {
		pageSize int
		want     string // "" means the limit is left out
	}{
		{math.MaxInt, "500"},
		{math.MaxInt32, "500"},
		{100000, "500"},
		{1000, "500"},
		{502, "500"},
		{501, "500"},
		{500, "500"},
		{499, "499"},
		{100, "100"},
		{1, "1"},
		{0, ""},
		{-1, ""},
		{math.MinInt, ""},
	}
	for _, call := range calls {
		t.Run(call.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(strconv.Itoa(tc.pageSize), func(t *testing.T) {
					// Three pages: the cap has to hold on every one, and the
					// offset has to follow the contacts the bank returned.
					p := newContactsProbe(t,
						`{"hasMore":true,"contacts":[{"id":"a"},{"id":"b"}]}`,
						`{"hasMore":true,"contacts":[{"id":"c"}]}`,
						`{"hasMore":false,"contacts":[{"id":"d"}]}`)
					var ids []string
					for c, err := range call.seq(p.c, tc.pageSize) {
						require.NoError(t, err)
						ids = append(ids, c.ID)
					}
					assert.Equal(t, []string{"a", "b", "c", "d"}, ids)
					sent := p.sent()
					require.Len(t, sent, 3)
					for i, wantOffset := range []string{"", "2", "3"} {
						assert.Equal(t, tc.want, sent[i].Get("limit"), "page %d limit", i+1)
						assert.Equal(t, tc.want != "", sent[i].Has("limit"), "page %d limit present", i+1)
						assert.Equal(t, wantOffset, sent[i].Get("offset"), "page %d offset", i+1)
						assert.Equal(t, call.query, sent[i].Get("query"), "page %d query", i+1)
					}
				})
			}
		})
	}
}

// A refusal inside an iterator is one (Contact{}, err) and the end: nothing is
// sent, and the loop is not asked for more.
func TestSearchContactsAll_shortQueryYieldsOneError(t *testing.T) {
	p := newContactsProbe(t)
	var errs []error
	var contacts int
	for _, err := range p.c.SearchContactsAll(t.Context(), "ab", 0) {
		if err != nil {
			errs = append(errs, err)

			continue
		}
		contacts++
	}
	require.Len(t, errs, 1)
	assert.Zero(t, contacts)
	assert.EqualError(t, errs[0], "business: invalid payment request: query must be at least 3 characters")
	require.ErrorIs(t, errs[0], business.ErrInvalidPaymentRequest)
	p.requireNothingSent(t)
}

// An existing check keeps its place: a canceled context is reported before the
// query is looked at.
func TestSearchContactsAll_canceledContextFirst(t *testing.T) {
	p := newContactsProbe(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var got error
	for _, err := range p.c.SearchContactsAll(ctx, "ab", 0) {
		got = err

		break
	}
	require.ErrorIs(t, got, context.Canceled)
	assert.NotErrorIs(t, got, business.ErrInvalidPaymentRequest)
	p.requireNothingSent(t)
}
