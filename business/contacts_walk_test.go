package business

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// contactWalks are the two iterators; both must follow the same rules.
func contactWalks(ctx context.Context, c *Client, pageSize int) map[string]iter.Seq2[Contact, error] {
	return map[string]iter.Seq2[Contact, error]{
		"ContactsAll":       c.ContactsAll(ctx, pageSize),
		"SearchContactsAll": c.SearchContactsAll(ctx, "Петренко", pageSize),
	}
}

// fakeContacts pages list by limit (100 by default) and offset, as the spec
// says. hasMore is the raw member to send ("" for none), or "auto".
func fakeContacts(t *testing.T, list []Contact, hasMore string, calls *int) *Client {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		*calls++
		if *calls > len(list)+3 {
			t.Error("the walk does not end")
			w.WriteHeader(http.StatusBadRequest)

			return
		}
		limit, offset := 100, 0
		if l := r.URL.Query().Get("limit"); l != "" {
			limit, _ = strconv.Atoi(l)
		}
		if o := r.URL.Query().Get("offset"); o != "" {
			offset, _ = strconv.Atoi(o)
		}
		from := min(offset, len(list))
		to := min(from+limit, len(list))
		contacts, err := json.Marshal(append(Contacts{}, list[from:to]...))
		assert.NoError(t, err)
		more := hasMore
		if more == "auto" {
			more = fmt.Sprintf(`"hasMore":%t,`, to < len(list))
		}
		_, _ = fmt.Fprintf(w, `{%s"contacts":%s}`, more, contacts)
	})

	return c
}

func contactsNamed(prefix string, n int) []Contact {
	out := make([]Contact, n)
	for i := range out {
		out[i] = Contact{ID: fmt.Sprintf("%s-%d", prefix, i), FullName: "n"}
	}

	return out
}

func collectContacts(t *testing.T, seq iter.Seq2[Contact, error]) []Contact {
	t.Helper()
	var out []Contact
	for c, err := range seq {
		require.NoError(t, err)
		out = append(out, c)
	}

	return out
}

// hasMore is not a required field of SalaryContactPageResponse. Without it
// a full page asks for the next one.
func TestContactsWalk_withoutHasMore(t *testing.T) {
	for _, hasMore := range []string{"auto", "", `"hasMore":null,`} {
		for _, tc := range []struct {
			total, pageSize, calls int // calls without hasMore
		}{
			{0, 2, 1}, {1, 2, 1}, {2, 2, 2}, {3, 2, 2}, {4, 2, 3}, {5, 2, 3},
			// The page size of the bank's default is not known here: read
			// up to an empty page.
			{0, 0, 1}, {3, 0, 2}, {100, 0, 2}, {250, 0, 4},
			// Sent as 500.
			{501, 1000, 2},
		} {
			for name := range contactWalks(t.Context(), nil, 0) {
				t.Run(fmt.Sprintf("%s/%s/%d by %d", name, hasMore, tc.total, tc.pageSize), func(t *testing.T) {
					list, calls := contactsNamed("c", tc.total), 0
					c := fakeContacts(t, list, hasMore, &calls)
					got := collectContacts(t, contactWalks(t.Context(), c, tc.pageSize)[name])
					assert.Equal(t, tc.total, len(got))
					assert.Equal(t, list, append([]Contact{}, got...))
					if hasMore != "auto" {
						assert.Equal(t, tc.calls, calls, "requests")
					}
				})
			}
		}
	}
}

// hasMore, when it is there, decides: a full last page costs no extra call.
func TestContactsWalk_hasMoreFalseEndsAtAFullPage(t *testing.T) {
	for name := range contactWalks(t.Context(), nil, 0) {
		calls := 0
		c := fakeContacts(t, contactsNamed("c", 4), "auto", &calls)
		assert.Len(t, collectContacts(t, contactWalks(t.Context(), c, 2)[name]), 4)
		assert.Equal(t, 2, calls)
	}
}

// The list can move under the offsets, and a contact then comes on two
// pages. Contacts without an id cannot be told apart and are all given.
func TestContactsWalk_repeatedContactGivenOnce(t *testing.T) {
	a, b, x := Contact{ID: "a"}, Contact{ID: "b"}, Contact{ID: "c"}
	noID, blank := Contact{FullName: "same"}, Contact{ID: " ", FullName: "same"}
	list := []Contact{a, b, b, x, noID, noID, blank, a, blank}
	for name := range contactWalks(t.Context(), nil, 0) {
		for _, pageSize := range []int{0, 1, 2, 3} {
			calls := 0
			got := collectContacts(t, contactWalks(t.Context(), fakeContacts(t, list, "auto", &calls), pageSize)[name])
			assert.Equal(t, []Contact{a, b, x, noID, noID, blank, blank}, got, "%s by %d", name, pageSize)
		}
	}
}

// A page can rightly equal the one before it: contacts without an id may be
// alike, and a contact added at the front moves the list by one.
func TestContactsWalk_pageThatRepeatsOnce(t *testing.T) {
	a, b, x := Contact{ID: "a"}, Contact{ID: "b"}, Contact{ID: "c"}
	alike := Contact{FullName: "same"}
	for name := range contactWalks(t.Context(), nil, 0) {
		for _, hasMore := range []string{"auto", ""} {
			calls := 0
			c := fakeContacts(t, []Contact{alike, alike, a, b}, hasMore, &calls)
			assert.Equal(t, []Contact{alike, alike, a, b}, collectContacts(t, contactWalks(t.Context(), c, 1)[name]), name)

			// The list grows at the front after the first and the third page.
			list, pages := []Contact{a, b, x}, 0
			c, _ = newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if pages++; pages == 2 || pages == 4 {
					list = append([]Contact{{ID: fmt.Sprintf("new-%d", pages)}}, list...)
				}
				offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
				from := min(offset, len(list))
				to := min(from+1, len(list))
				contacts, err := json.Marshal(append(Contacts{}, list[from:to]...))
				assert.NoError(t, err)
				more := ""
				if hasMore == "auto" {
					more = fmt.Sprintf(`"hasMore":%t,`, to < len(list))
				}
				_, _ = fmt.Fprintf(w, `{%s"contacts":%s}`, more, contacts)
			})
			assert.Equal(t, []Contact{a, b, x}, collectContacts(t, contactWalks(t.Context(), c, 1)[name]), name)
		}
	}
}

// A server that ignores the offset sends the same page for ever. The third
// one in a row ends the walk with an error, whatever hasMore says there.
func TestContactsWalk_samePageAgain(t *testing.T) {
	for _, hasMore := range []string{`"hasMore":true,`, ``, `"hasMore":false,`} {
		for name := range contactWalks(t.Context(), nil, 0) {
			t.Run(name+"/"+hasMore, func(t *testing.T) {
				calls := 0
				c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
					calls++
					more := hasMore
					switch {
					case calls > 3:
						t.Error("the walk does not end")
						w.WriteHeader(http.StatusBadRequest)

						return
					case calls < 3 && more != "":
						more = `"hasMore":true,`
					}
					_, _ = w.Write([]byte(`{` + more + `"contacts":[{"id":"MARK"}]}`))
				})
				var got int
				var errs []error
				for _, err := range contactWalks(t.Context(), c, 0)[name] {
					if err != nil {
						errs = append(errs, err)

						continue
					}
					got++
				}
				assert.Equal(t, 1, got)
				assert.Equal(t, 3, calls)
				require.Len(t, errs, 1)
				require.ErrorIs(t, errs[0], monobank.ErrEmptyResponse)
				assert.NotContains(t, errs[0].Error(), "MARK")
			})
		}
	}
}

// Only repeats in a row count.
func TestContactsWalk_repeatsNotInARow(t *testing.T) {
	x, y := Contact{FullName: "x"}, Contact{FullName: "y"}
	list := []Contact{x, x, y, y, x, x}
	for name := range contactWalks(t.Context(), nil, 0) {
		calls := 0
		c := fakeContacts(t, list, "", &calls)
		assert.Equal(t, list, collectContacts(t, contactWalks(t.Context(), c, 1)[name]))
	}
}

func TestContactsWalk_breakStops(t *testing.T) {
	for name := range contactWalks(t.Context(), nil, 0) {
		calls := 0
		for _, err := range contactWalks(t.Context(), fakeContacts(t, contactsNamed("c", 9), "", &calls), 2)[name] {
			require.NoError(t, err)

			break
		}
		assert.Equal(t, 1, calls)
	}
}

// A bank that shuffles the list and always promises more: no two pages are
// equal, so only the lack of new contacts can end the walk.
func TestContactsWalk_noNewContacts(t *testing.T) {
	for name := range contactWalks(t.Context(), nil, 0) {
		for _, tc := range []struct{ stale, calls int }{{9, 11}, {10, 11}} {
			t.Run(fmt.Sprintf("%s/%d", name, tc.stale), func(t *testing.T) {
				calls := 0
				c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
					calls++
					page := []string{`{"id":"MARK-a"},{"id":"MARK-b"}`, `{"id":"MARK-b"},{"id":"MARK-a"}`}[calls%2]
					more := true
					if calls == 1+tc.stale+1 && tc.stale == 9 {
						page, more = `{"id":"new"}`, false
					}
					assert.LessOrEqual(t, calls, 11, "the walk does not end")
					_, _ = fmt.Fprintf(w, `{"hasMore":%t,"contacts":[%s]}`, more && calls < 20, page)
				})
				got, last := walkToTheError(contactWalks(t.Context(), c, 2)[name])
				assert.Equal(t, tc.calls, calls)
				if tc.stale == 9 {
					require.NoError(t, last)
					assert.Equal(t, 3, got)

					return
				}
				assert.Equal(t, 2, got)
				require.ErrorIs(t, last, monobank.ErrEmptyResponse)
				assert.EqualError(t, last, "business: contacts: 10 pages in a row without a new contact, up to offset 20")
			})
		}
	}
}

// Ten pages without a new contact are fine when the bank says that the last
// one is the end.
func TestContactsWalk_noNewContactsAtTheEnd(t *testing.T) {
	for name := range contactWalks(t.Context(), nil, 0) {
		calls := 0
		c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls++
			page := []string{`{"id":"a"},{"id":"b"}`, `{"id":"b"},{"id":"a"}`}[calls%2]
			_, _ = fmt.Fprintf(w, `{"hasMore":%t,"contacts":[%s]}`, calls < 11, page)
		})
		got, err := walkToTheError(contactWalks(t.Context(), c, 2)[name])
		require.NoError(t, err, name)
		assert.Equal(t, 2, got)
		assert.Equal(t, 11, calls)
	}
}

func TestContactsWalk_emptyPageThatPromisesMore(t *testing.T) {
	for name := range contactWalks(t.Context(), nil, 0) {
		for _, before := range []int{0, 1} {
			calls := 0
			c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				if calls++; calls <= before {
					_, _ = w.Write([]byte(`{"hasMore":true,"contacts":[{"id":"a"}]}`))

					return
				}
				_, _ = w.Write([]byte(`{"hasMore":true,"contacts":[]}`))
			})
			got, err := walkToTheError(contactWalks(t.Context(), c, 1)[name])
			assert.Equal(t, before, got)
			assert.Equal(t, before+1, calls)
			require.ErrorIs(t, err, monobank.ErrEmptyResponse, name)
			assert.EqualError(t, err, fmt.Sprintf("business: contacts: an empty page at offset %d, but hasMore is true", before))
		}
	}
}

// walkToTheError counts the contacts up to the first error and returns it.
func walkToTheError(seq iter.Seq2[Contact, error]) (got int, err error) {
	for _, err := range seq {
		if err != nil {
			return got, err
		}
		got++
	}

	return got, nil
}

// A contact that cannot be read counts for the offset and for a full page, and
// costs no other contact, also when a whole page is of such.
func TestContactsWalk_unreadableProperty(t *testing.T) {
	for seed := range uint64(200) {
		rng := rand.New(rand.NewPCG(seed, 0x677))
		var rows, want []string
		bad := 0
		for i := range rng.IntN(40) {
			switch id := fmt.Sprintf("c%d", i); rng.IntN(4) {
			case 0:
				rows, bad = append(rows, `["`+id+`"]`), bad+1
			case 1:
				rows, bad = append(rows, `{"id":{"x":"`+id+`"}}`), bad+1
			default:
				rows, want = append(rows, `{"id":"`+id+`"}`), append(want, id)
			}
		}
		pageSize := 1 + rng.IntN(6)
		c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			from := min(offset, len(rows))
			page := rows[from:min(from+pageSize, len(rows))]
			more := ""
			if seed%2 == 0 {
				more = fmt.Sprintf(`"hasMore":%t,`, from+pageSize < len(rows))
			}
			_, _ = w.Write([]byte(`{` + more + `"contacts":[` + strings.Join(page, ",") + `]}`))
		})
		var got []string
		lost := 0
		for contact, err := range c.ContactsAll(t.Context(), pageSize) {
			if _, ok := errors.AsType[*monobank.RowError](err); ok {
				lost++

				continue
			}
			require.NoError(t, err, "seed %d", seed)
			got = append(got, contact.ID)
		}
		require.Equal(t, want, got, "seed %d", seed)
		require.Equal(t, bad, lost, "seed %d", seed)
	}
}

// Whatever the bank repeats, a walk loses no contact before it ends, gives none
// twice, and ends: at most ten requests in a row bring nothing new.
func TestContactsWalk_repeatedPagesProperty(t *testing.T) {
	stopped := 0
	for seed := range uint64(300) {
		rng := rand.New(rand.NewPCG(seed, 0x704))
		var pages []string
		var ids [][]string
		id := 0
		for range 1 + rng.IntN(8) {
			var rows, good []string
			for range 1 + rng.IntN(3) {
				if id++; rng.IntN(2) == 0 {
					rows = append(rows, fmt.Sprintf(`[%d]`, id))
				} else {
					good = append(good, strconv.Itoa(id))
					rows = append(rows, fmt.Sprintf(`{"id":"%d"}`, id))
				}
			}
			pages, ids = append(pages, strings.Join(rows, ",")), append(ids, good)
		}
		const most = 60
		at, calls := 0, 0
		var want []string
		fresh := 0
		c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			if calls > 0 && at < len(pages)-1 && rng.IntN(3) == 0 {
				at++
			}
			if at == fresh {
				want = append(want, ids[at]...)
				fresh++
			}
			calls++
			_, _ = fmt.Fprintf(w, `{"hasMore":%t,"contacts":[%s]}`, calls < most, pages[at])
		})
		var got []string
		var last error
		for contact, err := range c.ContactsAll(t.Context(), 3) {
			if last = err; err == nil {
				got = append(got, contact.ID)
			}
		}
		require.Equal(t, want, got, "seed %d", seed)
		require.LessOrEqual(t, calls, fresh*(maxStalePages+1), "seed %d", seed)
		if calls < most {
			require.Error(t, last)
			_, ok := errors.AsType[*monobank.RowError](last)
			require.False(t, ok, "seed %d", seed)
			stopped++
		}
	}
	assert.Greater(t, stopped, 200)
}

// Two pages that take turns are never the same as the one before.
func TestContactsWalk_unreadablePagesInTurns(t *testing.T) {
	calls := 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls > 30 {
			t.Error("the walk does not end")
			w.WriteHeader(http.StatusBadRequest)

			return
		}
		_, _ = fmt.Fprintf(w, `{"hasMore":true,"contacts":[[%d]]}`, calls%2)
	})
	var last error
	for _, err := range c.ContactsAll(t.Context(), 1) {
		last = err
	}
	require.ErrorContains(t, last, "10 pages in a row without a new contact")
	assert.Equal(t, 2+maxStalePages, calls)
}

// Pages of unreadable contacts, each another one, are no walk in place.
func TestContactsWalk_manyUnreadablePages(t *testing.T) {
	const pages = maxStalePages + 5
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		_, _ = fmt.Fprintf(w, `{"hasMore":%t,"contacts":[[%d]]}`, offset+1 < pages, offset)
	})
	n := 0
	for _, err := range c.ContactsAll(t.Context(), 1) {
		_, ok := errors.AsType[*monobank.RowError](err)
		require.True(t, ok, "%v", err)
		n++
	}
	assert.Equal(t, pages, n)
}
