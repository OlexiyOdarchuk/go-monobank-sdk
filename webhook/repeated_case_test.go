package webhook

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Of two times, or two accounts, that encoding/json takes for one field
// neither is the event's, also when their letter case differs: the event is
// neither dropped as old nor taken for another account's.
func TestHandler_repeatedKeyInAnotherCaseDecidesNothing(t *testing.T) {
	now := time.Now().Unix()
	const old = 1554466347
	event := func(data, item string) string {
		return `{"type":"StatementItem","data":{` + data + `"statementItem":{"id":"tx","amount":1,"currencyCode":980,` + item + `}}}`
	}
	mine, fresh := `"account":"mine",`, fmt.Sprintf(`"time":%d`, now)
	for name, body := range map[string]string{
		"time, Time":       event(mine, fmt.Sprintf(`"time":%d,"Time":%d`, old, now)),
		"Time, time":       event(mine, fmt.Sprintf(`"Time":%d,"time":%d`, now, old)),
		"item, Item":       event(mine+`"StatementItem":{`+fresh+`},`, fmt.Sprintf(`"time":%d`, old)),
		"account, Account": event(`"account":"other","Account":"mine",`, fresh),
		"data, Data":       strings.Replace(event(mine, fresh), `"data":`, `"data":{"account":"other"},"Data":`, 1),
		// Beside two times data.time is not the event's either.
		"time, time, data.time": event(mine+fmt.Sprintf(`"time":%d,`, old), fresh+`,`+fresh),
	} {
		g := &received{}
		post := g.overHTTP(t, Options{MaxEventAge: time.Hour, Accounts: []string{"mine"}, OnUnparsed: g.onUnparsed})
		assert.Equal(t, http.StatusOK, post(body), name)
		assert.Len(t, g.unparsed, 1, name)
		assert.Empty(t, g.errs, name)
	}

	// One time and one account decide as always, whatever else is repeated.
	for name, tc := range map[string]struct {
		body string
		err  error
	}{
		"old":           {event(mine, fmt.Sprintf(`"time":%d,"x":1,"x":2`, old)), ErrEventTooOld},
		"old, Time":     {event(mine, fmt.Sprintf(`"Time":%d,"x":1,"x":2`, old)), ErrEventTooOld},
		"other account": {event(`"account":"other",`, fresh+`,"x":1,"x":2`), ErrUnparsedOtherAccount},
	} {
		g := &received{}
		post := g.overHTTP(t, Options{MaxEventAge: time.Hour, Accounts: []string{"mine"}, OnUnparsed: g.onUnparsed})
		assert.Equal(t, http.StatusOK, post(tc.body), name)
		assert.Empty(t, g.unparsed, name)
		if assert.Len(t, g.errs, 1, name) {
			assert.ErrorIs(t, g.errs[0], tc.err, name)
		}
	}
}
