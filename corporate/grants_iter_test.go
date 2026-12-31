package corporate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// grantsBank is an HTTPDoer that answers from pages, by cursor, and records
// when each request came.
type grantsBank struct {
	answer func(n int, cursor string) (status int, body string)
	at     []time.Time
	limits []string
}

func (b *grantsBank) Do(r *http.Request) (*http.Response, error) {
	b.at = append(b.at, time.Now())
	b.limits = append(b.limits, r.URL.Query().Get("limit"))
	status, body := b.answer(len(b.at), r.URL.Query().Get("cursor"))

	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (b *grantsBank) client(t *testing.T, opts ...monobank.Option) *Client {
	t.Helper()
	c, err := New(stubMaker{}, append([]monobank.Option{monobank.WithHTTPDoer(b)}, opts...)...)
	require.NoError(t, err)

	return c
}

// endless is a list whose every page has one grant and a new next cursor.
func endless(n int, _ string) (int, string) {
	return 200, `{"grants":[{"name":"g"}],"nextCursor":"` + strings.Repeat("c", n) + `"}`
}

func collect(c *Client, ctx context.Context) (names []string, err error) {
	for g, e := range c.GrantsIter(ctx) {
		if e != nil {
			return names, e
		}
		names = append(names, g.Name)
	}

	return names, nil
}

func TestGrantsIter(t *testing.T) {
	pages := map[string]string{
		"":  `{"grants":[{"name":"1"},{"name":"2"}],"nextCursor":"a"}`,
		"a": `{"grants":[],"nextCursor":"b"}`,
		"b": `{"grants":[{"name":"3"}],"nextCursor":null}`,
	}
	b := &grantsBank{answer: func(_ int, cursor string) (int, string) { return 200, pages[cursor] }}
	c := b.client(t)
	seq := c.GrantsIter(context.Background())
	for range 2 { // the sequence starts over each time
		var names []string
		for g, err := range seq {
			require.NoError(t, err)
			names = append(names, g.Name)
		}
		assert.Equal(t, []string{"1", "2", "3"}, names)
	}
	assert.Equal(t, []string{"100", "100", "100", "100", "100", "100"}, b.limits)
}

func TestGrantsIter_repeatedCursor(t *testing.T) {
	for name, next := range map[string]map[string]string{
		"the same":       {"": "a", "a": "a"},
		"an earlier one": {"": "a", "a": "b", "b": "a"},
	} {
		b := &grantsBank{answer: func(_ int, cursor string) (int, string) {
			return 200, `{"grants":[{"name":"g` + cursor + `"}],"nextCursor":"` + next[cursor] + `"}`
		}}
		names, err := collect(b.client(t), context.Background())
		require.ErrorIs(t, err, ErrGrantCursorRepeated, name)
		assert.Len(t, names, len(next), "the grants read before it are given")
		assert.Len(t, b.at, len(next))
	}
}

func TestGrantsIter_earlyBreak(t *testing.T) {
	b := &grantsBank{answer: func(int, string) (int, string) { return 200, `{"grants":[{"name":"1"},{"name":"2"}],"nextCursor":"a"}` }}
	n := 0
	for range b.client(t).GrantsIter(context.Background()) {
		n++

		break
	}
	assert.Equal(t, 1, n)
	assert.Len(t, b.at, 1)
}

func TestGrantsIter_errorEndsIt(t *testing.T) {
	b := &grantsBank{answer: func(n int, _ string) (int, string) {
		if n == 2 {
			return 400, `{"errorDescription":"invalid cursor"}`
		}
		return endless(n, "")
	}}
	var got []error
	for _, err := range b.client(t).GrantsIter(context.Background()) {
		got = append(got, err)
	}
	require.Len(t, got, 2)
	require.NoError(t, got[0])
	var apiErr *monobank.APIError
	require.ErrorAs(t, got[1], &apiErr)
}

// atMostTenAMinute checks the spec's limit over every 60 s.
func atMostTenAMinute(t *testing.T, at []time.Time) {
	t.Helper()
	for i := 10; i < len(at); i++ {
		assert.Greater(t, at[i].Sub(at[i-10]), time.Minute, "requests %d to %d", i-10, i)
	}
}

func TestGrantsIter_pace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &grantsBank{answer: func(n int, _ string) (int, string) {
			if n == 35 {
				return 200, `{"grants":[]}`
			}
			return endless(n, "")
		}}
		start := time.Now()
		names, err := collect(b.client(t), context.Background())
		require.NoError(t, err)
		assert.Len(t, names, 34)
		atMostTenAMinute(t, b.at)
		assert.Equal(t, start, b.at[9], "the first ten do not wait")
		assert.Less(t, time.Since(start), 4*time.Minute)
	})
}

// The spec counts every request, a refused one too, so a retry takes a place.
func TestGrantsIter_paceCountsRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &grantsBank{answer: func(n int, _ string) (int, string) {
			switch {
			case n == 24:
				return 200, `{"grants":[]}`
			case n%2 == 1:
				return 502, ``
			}
			return endless(n, "")
		}}
		names, err := collect(b.client(t, monobank.WithRetry(3, time.Millisecond, time.Millisecond)), context.Background())
		require.NoError(t, err)
		assert.Len(t, names, 11)
		require.Len(t, b.at, 24)
		atMostTenAMinute(t, b.at)
	})
}

// Two walks and Grants share the limit of the key.
func TestGrantsIter_paceIsShared(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &grantsBank{answer: func(int, string) (int, string) { return 200, `{"grants":[{"name":"g"}]}` }}
		c := b.client(t)
		start := time.Now()
		for range 12 {
			_, err := c.Grants(context.Background(), 1, "")
			require.NoError(t, err)
		}
		assert.Equal(t, start, time.Now(), "Grants itself does not wait")
		_, err := collect(c, context.Background())
		require.NoError(t, err)
		assert.Greater(t, time.Since(start), time.Minute)
	})
}

func TestGrantsIter_context(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &grantsBank{answer: endless}
		c := b.client(t)
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(5*time.Second, cancel)
		names, err := collect(c, ctx)
		require.ErrorIs(t, err, context.Canceled)
		assert.Len(t, names, 10)
		assert.Len(t, b.at, 10)

		// A wait that would outlast the deadline is not begun.
		start := time.Now()
		ctx, cancel = context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err = collect(c, ctx)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, start, time.Now())
		assert.Len(t, b.at, 10)
	})
}

// An unreadable row costs neither the other grants nor the next pages: its
// error comes after the grants of its page.
func TestGrantsIter_unreadableRows(t *testing.T) {
	pages := map[string]string{
		"":  `{"grants":[{"name":"1"},null,{"name":"2"}],"nextCursor":"a"}`,
		"a": `{"grants":[{"name":"3"}],"nextCursor":"b"}`,
		"b": `{"grants":[7,{"name":"4"}]}`,
	}
	b := &grantsBank{answer: func(_ int, cursor string) (int, string) { return 200, pages[cursor] }}
	// walk gives the names, "row N" for an unreadable one, and the last error.
	walk := func() (got []string, last error) {
		for g, err := range b.client(t).GrantsIter(context.Background()) {
			require.NoError(t, last, "it ends the walk")
			if row, ok := errors.AsType[*monobank.RowError](err); ok {
				require.ErrorIs(t, err, ErrGrantsUnreadable)
				got = append(got, fmt.Sprintf("row %d", row.Index))
			} else if err != nil {
				last = err
			} else {
				got = append(got, g.Name)
			}
		}

		return got, last
	}
	got, err := walk()
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2", "row 1", "3", "4", "row 0"}, got)

	pages["a"] = `{}`
	got, err = walk()
	assert.Equal(t, []string{"1", "2", "row 1"}, got)
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)

	// More than rows is lost then, although a row is too.
	pages["a"] = `{"grants":[{"name":"3"},null],"nextCursor":1}`
	got, err = walk()
	assert.Equal(t, []string{"1", "2", "row 1", "3"}, got)
	require.ErrorIs(t, err, ErrGrantsUnreadable)
	require.ErrorContains(t, err, "nextCursor")
	require.ErrorContains(t, err, "row 2 of 2")
}

// A wait refused before a retry ends the call with the bank's last answer.
func TestGrantsIter_refusedWaitKeepsTheAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &grantsBank{answer: func(n int, _ string) (int, string) {
			if n == 10 {
				return 502, `{"errorDescription":"try later"}`
			}
			return endless(n, "")
		}}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		names, err := collect(b.client(t, monobank.WithRetry(3, time.Millisecond, time.Millisecond)), ctx)
		assert.Len(t, names, 9)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		var apiErr *monobank.APIError
		require.True(t, errors.As(err, &apiErr), "%v", err)
		assert.Equal(t, 502, apiErr.StatusCode)
		assert.Len(t, b.at, 10)
	})
}

// For -race: calls on one client share the record of requests.
func TestGrants_concurrent(t *testing.T) {
	c := answering(t, `{"grants":[]}`)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			_, err := c.Grants(context.Background(), 1, "")
			assert.NoError(t, err)
		})
		wg.Go(func() {
			_, err := collect(c, context.Background())
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.Len(t, c.grantsPace.sent, 10)
}
