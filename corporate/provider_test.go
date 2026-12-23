package corporate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func TestRenameCancel(t *testing.T) {
	const response = `{
		"canRename":true,"contactPerson":"Test","description":"demo","email":"test@example.org",
		"permissionsPending":"j","permissionsWhitelist":"sp","phone":"123","status":"Approved",
		"permissionRequest":{"cause":"text","created":"a","granted":"p","id":"1",
			"requested":"sp","resolvedAt":"b","status":"partial"},
		"renameRequest":{"cause":"note","created":"a","id":"2","modified":"b",
			"name":"New","oldName":"Old","resolvedAt":"c","status":"canceled"}
	}`
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/personal/corp/rename/cancel", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Empty(t, body)
		_, _ = w.Write([]byte(response))
	})
	out, err := c.RenameCancel(context.Background())
	require.NoError(t, err)
	require.NotNil(t, out.RenameRequest)
	assert.Equal(t, RenameCanceled, out.RenameRequest.Status)
	body, err := json.Marshal(out)
	require.NoError(t, err)
	assert.JSONEq(t, response, string(body))
}

func TestRenameCancel_noPendingRequest(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"no pending request"}`))
	})
	out, err := c.RenameCancel(context.Background())
	assert.Nil(t, out)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, "no pending request", apiErr.ErrorDescription)
}

// A 503 can arrive after the bank has canceled the request, so
// RenameCancel is sent once, also with WithUnsafeRetries, which covers
// POST.
func TestRenameCancel_sentOnce(t *testing.T) {
	for _, unsafe := range []bool{false, true} {
		t.Run(fmt.Sprintf("unsafe=%t", unsafe), func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/personal/corp/rename/cancel", r.URL.Path)
				n.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)
			c, err := New(stubMaker{}, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
				monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(unsafe))
			require.NoError(t, err)

			out, err := c.RenameCancel(context.Background())
			assert.Nil(t, out)
			var apiErr *monobank.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
			assert.Equal(t, int32(1), n.Load())
		})
	}
}

func TestProviderInfoCanRename(t *testing.T) {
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
			var p ProviderInfo
			require.NoError(t, json.Unmarshal([]byte(tc.body), &p))
			assert.Equal(t, tc.want, p.CanRename)

			// A flag the bank did not send is not sent back as false.
			out, err := json.Marshal(p)
			require.NoError(t, err)
			if tc.want == nil {
				assert.NotContains(t, string(out), "canRename")
			}
		})
	}
}

// LogValue shows the status and the canRename flag, and leaves the
// flag out when the bank did not send it: false would be a claim the
// bank never made.
func TestProviderInfoLogValueCanRename(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name string
		flag *bool
		want []slog.Attr
	}{
		{"nil", nil, []slog.Attr{slog.String("status", "Approved")}},
		{"true", &yes, []slog.Attr{slog.String("status", "Approved"), slog.Bool("canRename", true)}},
		{"false", &no, []slog.Attr{slog.String("status", "Approved"), slog.Bool("canRename", false)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := ProviderInfo{Status: RegistrationApproved, CanRename: tc.flag}.LogValue()
			require.Equal(t, slog.KindGroup, v.Kind())
			assert.Equal(t, tc.want, v.Group())
		})
	}
}

// The status values are the strings the spec lists for
// renameRequest.status, permissionRequest.status and the failure codes
// of renameRequest.cause.
func TestRequestStatusWireValues(t *testing.T) {
	for _, tc := range []struct {
		got  string
		wire string
	}{
		{string(RenameWaitSign), "waitSign"},
		{string(RenameReview), "review"},
		{string(RenameSignRejected), "signRejected"},
		{string(RenameApproved), "approved"},
		{string(RenameDeclined), "declined"},
		{string(RenameCanceled), "canceled"},
		{string(RenameExpired), "expired"},
		{string(RenameFailed), "failed"},
		{string(PermissionRequestReview), "review"},
		{string(PermissionRequestApproved), "approved"},
		{string(PermissionRequestPartial), "partial"},
		{string(PermissionRequestDeclined), "declined"},
		{string(RenameCauseNoFopCard), "noFopCard"},
		{string(RenameCauseNotDirector), "notDirector"},
		{string(RenameCauseInternal), "internal"},
	} {
		t.Run(tc.wire, func(t *testing.T) {
			assert.Equal(t, tc.wire, tc.got)
		})
	}
}

// A value the bank adds later still decodes, and the known ones decode
// to their constants.
func TestRequestStatusDecode(t *testing.T) {
	var p ProviderInfo
	require.NoError(t, json.Unmarshal([]byte(`{
		"renameRequest":{"status":"failed","cause":"noFopCard"},
		"permissionRequest":{"status":"partial"}}`), &p))
	assert.Equal(t, RenameFailed, p.RenameRequest.Status)
	assert.Equal(t, RenameCauseNoFopCard, p.RenameRequest.Cause)
	assert.Equal(t, PermissionRequestPartial, p.PermissionRequest.Status)

	require.NoError(t, json.Unmarshal([]byte(`{
		"renameRequest":{"status":"paused","cause":"new-code"},
		"permissionRequest":{"status":"paused"}}`), &p))
	assert.Equal(t, RenameStatus("paused"), p.RenameRequest.Status)
	assert.Equal(t, RenameCause("new-code"), p.RenameRequest.Cause)
	assert.Equal(t, PermissionRequestStatus("paused"), p.PermissionRequest.Status)
}
