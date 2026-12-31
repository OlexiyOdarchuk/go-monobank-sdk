package nofield

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// Only an errCode in an answer with an expected status leaves something beside it.
func TestBeside(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   bool
	}{
		{200, `{"errCode":"X","id":"a"}`, true},
		{200, `{"errCode":"X","id":"a","n":"bad"}`, true},
		{200, `{"id":"a"}`, false},
		{200, `{"errorCode":"X","id":"a"}`, true},
		{200, `{"errorDescription":"X","id":"a"}`, true},
		{200, `{"errCode":"","id":"a"}`, false},
		{202, `{"errCode":"X","id":"a"}`, false},
		{400, `{"errCode":"X","id":"a"}`, false},
	} {
		var out struct {
			ID string
			N  int
		}
		err := fmt.Errorf("call: %w", &monobank.APIError{StatusCode: tc.status, ExpectedStatusCodes: []int{200}, Body: []byte(tc.body)})
		assert.Equal(t, tc.want, Beside(err, &out), "%d %s", tc.status, tc.body)
		assert.Equal(t, tc.want, out.ID == "a", "%d %s", tc.status, tc.body)
	}
	assert.False(t, Beside(errors.New("x"), new(any)))
}
