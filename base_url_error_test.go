package monobank

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Fake credentials and path in a base URL: errors show only the scheme
// and host of a base URL.
const (
	fakeBaseUser   = "rootuser"
	fakeBasePass   = "rootpass"
	fakeBasePrefix = "tenantprefix"
	fakeBaseURL    = "https://" + fakeBaseUser + ":" + fakeBasePass + "@api example/" + fakeBasePrefix
)

func assertBaseURLMasked(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	for e := err; e != nil; e = errors.Unwrap(e) {
		for _, s := range []string{fakeBaseUser, fakeBasePass, fakeBasePrefix} {
			assert.NotContains(t, e.Error(), s)
		}
	}
}

func doOnce(c Client) error {
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)

	return c.Do(req, nil)
}

func TestWithBaseURL_insecureErrorMasksURL(t *testing.T) {
	c := New(WithBaseURL("http://" + fakeBaseUser + ":" + fakeBasePass + "@api.example/" + fakeBasePrefix))
	err := doOnce(c)
	assertBaseURLMasked(t, err)
	require.ErrorIs(t, err, ErrInsecureBaseURL)
	assert.Contains(t, err.Error(), "http://api.example/***")
}

func TestSetBaseURL_parseErrorMasksURL(t *testing.T) {
	for _, uri := range []string{fakeBaseURL, fakeBaseURL + "#frag"} {
		t.Run(uri, func(t *testing.T) {
			c := New()
			c.SetBaseURL(uri)
			err := doOnce(c)
			assertBaseURLMasked(t, err)
			assert.ErrorIs(t, err, ErrInvalidURL)
		})
	}
}
