package webhook

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Ported from monobank-rs relay/raw.rs, the_time_is_read_as_leniently_as_the_keys.
func TestEventTimeOfABodyIsReadLeniently(t *testing.T) {
	for body, want := range map[string]int64{
		`{"type":"StatementItem","data":{"account":1e400,"statementItem":{"amount":1e400,"time":1554466347}}}`: 1554466347,
		`{"type":"X","data":{"statementItem":{"time":1e400},"time":5}}`:                                        5,
		`{"type":"X","data":{"time":7}}`:                              7,
		`{"type":"X","data":{"statementItem":{"time":"1"},"time":8}}`: 8,
		`{"type":"X","data":{"x":"\ud800","time":9}}`:                 9,
		`{"data":{"statementItem":{"time":1,"time":1}}}`:              -1,
		`{"data":{"statementItem":{"time":"1"}}}`:                     -1,
		`{"data":{"time":-0}}`:                                        -1,
		`not json`:                                                    -1,
	} {
		at, ok := eventTime(nil, []byte(body))
		if want < 0 {
			assert.False(t, ok, body)

			continue
		}
		if assert.True(t, ok, body) {
			assert.Equal(t, want, at.Unix(), body)
		}
	}
}
