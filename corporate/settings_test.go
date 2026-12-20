package corporate

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetSettingsCompanyDetails(t *testing.T) {
	const response = `{
		"id":"key","pubkey":"04ab","name":"Company","permission":"sp","logo":"png","webhook":null,
		"status":"Approved","contactPerson":"Test","description":"demo","phone":"123","email":"test@example.org",
		"permissionsWhitelist":"spf","permissionsPending":"j","canRename":false,
		"permissionRequest":{"status":"review","requested":"j"},
		"renameRequest":{"status":"future","name":"New"}
	}`
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(response))
	})
	s, err := c.GetSettings(context.Background())
	require.NoError(t, err)
	assert.Equal(t, RegistrationApproved, s.Status)
	assert.Equal(t, "Test", s.ContactPerson)
	assert.Equal(t, "demo", s.Description)
	assert.Equal(t, "123", s.Phone)
	assert.Equal(t, "test@example.org", s.Email)
	assert.Equal(t, "spf", s.PermissionsWhitelist)
	assert.Equal(t, "j", s.PermissionsPending)
	require.NotNil(t, s.CanRename)
	assert.False(t, *s.CanRename)
	require.NotNil(t, s.PermissionRequest)
	assert.Equal(t, "review", s.PermissionRequest.Status)
	require.NotNil(t, s.RenameRequest)
	assert.Equal(t, "future", s.RenameRequest.Status)
	body, err := json.Marshal(s)
	require.NoError(t, err)
	assert.Contains(t, string(body), `"canRename":false`)
}

func TestGetSettingsInvalidFlag(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"canRename":"false"}`))
	})
	out, err := c.GetSettings(context.Background())
	require.Error(t, err)
	assert.Nil(t, out)
}
