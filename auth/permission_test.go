package auth

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// permissionLetters pairs each constant with the letter the corporate
// spec (https://api.monobank.ua/docs/corporate.json, section "Права
// (permissions)") gives the permission. The letters are typed here from
// the spec, not taken from the constants, so a wrong letter or the wrong
// case fails the test. The spec has more letters ("i", "m" and "c") that
// it does not define; they have no constants.
var permissionLetters = []struct {
	name   string
	perm   Permission
	letter string
}{
	{"PermPI", PermPI, "p"},
	{"PermSt", PermSt, "s"},
	{"PermFOP", PermFOP, "f"},
	{"PermAccountList", PermAccountList, "S"},
	{"PermFOPList", PermFOPList, "F"},
	{"PermJar", PermJar, "j"},
	{"PermAdult", PermAdult, "A"},
	{"PermMonoID", PermMonoID, "d"},
}

func TestPermission_lettersMatchSpec(t *testing.T) {
	seen := map[string]string{}
	for _, tc := range permissionLetters {
		assert.Equal(t, tc.letter, string(tc.perm), tc.name)
		if prev, dup := seen[string(tc.perm)]; dup {
			t.Errorf("%s and %s have the same letter %q", prev, tc.name, tc.perm)
		}
		seen[string(tc.perm)] = tc.name
	}
}

// A lower-case and an upper-case letter are different permissions: "s"
// has the balance and the statement, "S" only the list of IBANs.
func TestPermission_caseIsSignificant(t *testing.T) {
	assert.NotEqual(t, PermSt, PermAccountList)
	assert.NotEqual(t, PermFOP, PermFOPList)
}

// Every constant goes to the bank as its one letter, in the order given,
// with no separator.
func TestPermission_sentAsLetters(t *testing.T) {
	m, err := NewCorpAuthMaker(secKey)
	require.NoError(t, err)

	all := make([]Permission, 0, len(permissionLetters))
	want := ""
	for _, tc := range permissionLetters {
		all = append(all, tc.perm)
		want += tc.letter
	}
	r, err := http.NewRequest(http.MethodPost, "https://api.monobank.ua/personal/auth/request", http.NoBody)
	require.NoError(t, err)
	require.NoError(t, m.NewPermissions(all...).SetAuth(r))
	assert.Equal(t, want, r.Header.Get("X-Permissions"))
}
