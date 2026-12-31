package business

import (
	"bytes"
	"context"
	"fmt"
	"iter"
	"slices"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// ContactsAll returns an iter.Seq2 iterator over every payroll
// contact in the company. Pages are pulled lazily one by one via
// [Client.Contacts] with step pageSize (0 → API default). The spec
// allows at most 500: a larger pageSize is sent as 500 on every page,
// where [Client.Contacts] refuses it. If ctx is canceled or one of the
// calls fails, the iterator yields (Contact{}, err) and stops.
//
// The iterator goes on while the bank says hasMore. The spec does not
// require that field: without it a page of pageSize contacts asks for the
// next one, and with pageSize 0 every page does, up to an empty one. A
// contact that comes twice, because the list moved under the offsets, is
// yielded once, by its id. A page may equal the one before it, for the same
// reason; the same page three times in a row means that the bank does not
// follow the offset, and ends the iterator with an error wrapping
// [monobank.ErrEmptyResponse], whatever hasMore says. The same error ends it
// after ten pages in a row without a new contact while more are promised (one
// without an id is always yielded, and is new unless an equal one was), and
// after an empty page with hasMore true.
//
// Do not delete contacts inside the loop: the ones after them move up, and the
// next page skips as many as were deleted. Collect the ids first and delete
// after the loop, for example with [Client.DeleteContactsBatch]. Contacts that
// someone else deletes during the walk make it skip others in the same way.
//
//	for c, err := range cli.ContactsAll(ctx, 0) {
//	    if err != nil { return err }
//	    process(c)
//	}
//
// A contact that cannot be read gives a [monobank.RowError] after the others of
// its page, and the iterator goes on; any other error is the last item. The loop
// above stops at both.
//
// To stop early, use an ordinary break.
func (c *Client) ContactsAll(ctx context.Context, pageSize int) iter.Seq2[Contact, error] {
	return c.walkContacts(ctx, pageSize, func(limit, offset int) (*contactsAnswer, error) {
		return c.contacts(ctx, limit, offset)
	})
}

// SearchContactsAll is the [Client.ContactsAll] counterpart for
// full-text search: it lazily iterates over every contact that
// matches query (INN, IBAN, document number, full name, PAN) via
// [Client.SearchContacts]. A query of 1 or 2 characters is refused as
// there: the iterator yields the [ErrInvalidRequest] error and stops,
// with no request made. A pageSize above 500 is sent as 500 on every page,
// as in [Client.ContactsAll]; an empty query and a pageSize of 0 or less are
// left out of the request. The walk ends as there, and contacts are not to be
// deleted inside the loop either.
func (c *Client) SearchContactsAll(ctx context.Context, query string, pageSize int) iter.Seq2[Contact, error] {
	return c.walkContacts(ctx, pageSize, func(limit, offset int) (*contactsAnswer, error) {
		return c.searchContacts(ctx, query, limit, offset)
	})
}

// maxStalePages is how many pages in a row may have no new contact while more
// are promised; package acquiring has the same rule for its lists.
const maxStalePages = 10

func has(set map[string]struct{}, key string) bool {
	_, ok := set[key]

	return ok
}

func samePage(a, b *rowerr.List[Contact]) bool {
	return slices.Equal(a.Rows, b.Rows) && slices.EqualFunc(a.Lost, b.Lost, func(x, y rowerr.Lost) bool {
		return x.Index == y.Index && bytes.Equal(x.Raw, y.Raw)
	})
}

// walkContacts reads the pages of a contact list with fetch.
func (c *Client) walkContacts(ctx context.Context, pageSize int,
	fetch func(limit, offset int) (*contactsAnswer, error)) iter.Seq2[Contact, error] {

	pageSize = min(pageSize, maxContactsLimit)

	return func(yield func(Contact, error) bool) {
		given := make(map[string]struct{})      // the ids yielded
		withoutID := make(map[Contact]struct{}) // the contacts without an id yielded
		lost := make(map[string]struct{})       // the text of the rows that cannot be read
		previous := new(rowerr.List[Contact])
		repeats := 0 // pages in a row that equal the one before them
		stale := 0   // pages in a row without a new contact
		for offset := 0; ; offset += previous.Len() {
			if err := nilctx.Err(ctx); err != nil {
				_ = yield(Contact{}, err)
				return
			}
			page, err := fetch(pageSize, offset)
			if err != nil {
				_ = yield(Contact{}, err)
				return
			}
			if page.Contacts.Len() == 0 {
				if page.HasMore != nil && *page.HasMore {
					_ = yield(Contact{}, nofield.Error(fmt.Sprintf(
						"business: contacts: an empty page at offset %d, but hasMore is true", offset)))
				}
				return
			}
			// One repeat can be right: the list moved by one contact, or
			// contacts without an id are alike. After a second one the server
			// is taken to ignore the offset, and the walk would never end.
			if samePage(&page.Contacts, previous) {
				repeats++
			} else {
				repeats = 0
			}
			if repeats == 2 {
				_ = yield(Contact{}, noFieldError(fmt.Sprintf("new contacts at offset %d", offset)))
				return
			}
			stale++
			for _, contact := range page.Contacts.Rows {
				if blank(contact.ID) {
					// Two may be alike, so each is given, but one that equals
					// an earlier one does not show that the walk moves on.
					if _, dup := withoutID[contact]; !dup {
						withoutID[contact] = struct{}{}
						stale = 0
					}
				} else {
					if _, dup := given[contact.ID]; dup {
						continue
					}
					given[contact.ID] = struct{}{}
					stale = 0
				}
				if !yield(contact, nil) {
					return
				}
			}
			for i, row := range rowerr.Of(lostRows("contacts", page.Contacts.Lost)) {
				if text := string(page.Contacts.Lost[i].Raw); !has(lost, text) {
					lost[text] = struct{}{}
					stale = 0
				}
				if !yield(Contact{}, row) {
					return
				}
			}
			// Without hasMore a page that is not full is the last one. With
			// pageSize 0 or less the bank's default applies, the size of a
			// full page is not known, and every page may be one.
			more := page.Contacts.Len() >= pageSize
			if page.HasMore != nil {
				more = *page.HasMore
			}
			if !more {
				return
			}
			// Such pages yield nothing, so the caller could not stop the walk.
			if stale >= maxStalePages {
				_ = yield(Contact{}, nofield.Error(fmt.Sprintf(
					"business: contacts: %d pages in a row without a new contact, up to offset %d", stale, offset)))
				return
			}
			previous = &page.Contacts
		}
	}
}
