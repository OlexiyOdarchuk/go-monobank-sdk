package corporate

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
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
	assert.Equal(t, PermissionRequestReview, s.PermissionRequest.Status)
	require.NotNil(t, s.RenameRequest)
	assert.Equal(t, RenameStatus("future"), s.RenameRequest.Status)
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

// The wire names of the 16 fields of the spec's SettingsResponse and of
// the two request records inside it (web_providers.PermRequestView and
// web_providers.RenameRequestView). A tag changed by mistake makes the
// field silently empty, so the names are pinned here.
var (
	settingsWireNames = []string{
		"canRename", "contactPerson", "description", "email", "id", "logo", "name", "permission",
		"permissionRequest", "permissionsPending", "permissionsWhitelist", "phone", "pubkey",
		"renameRequest", "status", "webhook",
	}
	permissionRequestWireNames = []string{
		"cause", "created", "granted", "id", "requested", "resolvedAt", "status",
	}
	renameRequestWireNames = []string{
		"cause", "created", "id", "modified", "name", "oldName", "resolvedAt", "status",
	}
)

func jsonNames(t *testing.T, v any) []string {
	t.Helper()
	typ := reflect.TypeOf(v)
	var names []string
	for f := range typ.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		require.NotEmpty(t, name, "field %s has no json name", f.Name)
		names = append(names, name)
	}
	slices.Sort(names)

	return names
}

func TestSettingsJSONNames(t *testing.T) {
	assert.Equal(t, settingsWireNames, jsonNames(t, Settings{}))
	assert.Equal(t, permissionRequestWireNames, jsonNames(t, PermissionRequestView{}))
	assert.Equal(t, renameRequestWireNames, jsonNames(t, RenameRequestView{}))
}

// Every field of the response lands in its own field of Settings, and
// encoding it again gives the same object.
func TestGetSettingsAllFields(t *testing.T) {
	const response = `{
		"id":"28a75537175a018645e6f8b14be7681791e701e0",
		"pubkey":"04a5c3f1e9",
		"name":"Компанія",
		"permission":"psf",
		"logo":"iVBORw0KGgo",
		"webhook":"https://example.com/mono/hook",
		"status":"Approved",
		"contactPerson":"Роман Шевченко",
		"description":"Облік фінансів",
		"phone":"380671234567",
		"email":"etc@example.com",
		"permissionsWhitelist":"psf",
		"permissionsPending":"psfj",
		"permissionRequest":{"cause":"c1","created":"t1","granted":"ps","id":"pr-1",
			"requested":"psfj","resolvedAt":"t2","status":"partial"},
		"canRename":true,
		"renameRequest":{"cause":"noFopCard","created":"t3","id":"rr-1","modified":"t4",
			"name":"Нова","oldName":"Стара","resolvedAt":"t5","status":"failed"}
	}`
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/personal/corp/settings", r.URL.Path)
		_, _ = w.Write([]byte(response))
	})
	s, err := c.GetSettings(context.Background())
	require.NoError(t, err)

	assert.Equal(t, "28a75537175a018645e6f8b14be7681791e701e0", s.ID)
	assert.Equal(t, "04a5c3f1e9", s.Pubkey)
	assert.Equal(t, "Компанія", s.Name)
	assert.Equal(t, "psf", s.Permission)
	assert.Equal(t, "iVBORw0KGgo", s.Logo)
	require.NotNil(t, s.Webhook)
	assert.Equal(t, "https://example.com/mono/hook", *s.Webhook)
	assert.Equal(t, RegistrationApproved, s.Status)
	assert.Equal(t, "Роман Шевченко", s.ContactPerson)
	assert.Equal(t, "Облік фінансів", s.Description)
	assert.Equal(t, "380671234567", s.Phone)
	assert.Equal(t, "etc@example.com", s.Email)
	assert.Equal(t, "psf", s.PermissionsWhitelist)
	assert.Equal(t, "psfj", s.PermissionsPending)
	require.NotNil(t, s.CanRename)
	assert.True(t, *s.CanRename)
	assert.Equal(t, &PermissionRequestView{
		Cause: "c1", Created: "t1", Granted: "ps", ID: "pr-1", Requested: "psfj",
		ResolvedAt: "t2", Status: PermissionRequestPartial,
	}, s.PermissionRequest)
	assert.Equal(t, &RenameRequestView{
		Cause: RenameCauseNoFopCard, Created: "t3", ID: "rr-1", Modified: "t4", Name: "Нова",
		OldName: "Стара", ResolvedAt: "t5", Status: RenameFailed,
	}, s.RenameRequest)

	body, err := json.Marshal(s)
	require.NoError(t, err)
	assert.JSONEq(t, response, string(body))
}

// The spec marks only id, logo, name, permission and pubkey as always
// present: a response without the rest decodes, and the optional fields
// stay empty.
func TestGetSettingsRequiredFieldsOnly(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"k","logo":"l","name":"n","permission":"s","pubkey":"p"}`))
	})
	s, err := c.GetSettings(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "k", s.ID)
	assert.Nil(t, s.Webhook)
	assert.Nil(t, s.CanRename)
	assert.Nil(t, s.PermissionRequest)
	assert.Nil(t, s.RenameRequest)
	assert.Empty(t, s.Status)
}

func TestSettingsCanRename(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name, body string
		want       *bool
	}{
		{"absent", `{}`, nil},
		{"null", `{"canRename":null}`, nil},
		{"true", `{"canRename":true}`, &yes},
		{"false", `{"canRename":false}`, &no},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Settings
			require.NoError(t, json.Unmarshal([]byte(tc.body), &s))
			assert.Equal(t, tc.want, s.CanRename)
		})
	}
}
