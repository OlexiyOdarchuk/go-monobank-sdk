package corporate

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
)

// The spec: the 200 of GET /personal/auth/request is an object, empty for an
// access without an end, or with validUntil and prolongStatus.
func TestCheckAuth_whatConfirmsTheAccess(t *testing.T) {
	check := func(body string) (error, *AccessStatus, error) {
		c := answering(t, body)
		status, statusErr := c.CheckAuthStatus(t.Context(), "rq-1")

		return c.CheckAuth(t.Context(), "rq-1"), status, statusErr
	}
	for _, body := range []string{`{}`, ` {} `, `{"validUntil":null}`, `{ }`, `{"validUntil":"2027-01-31T10:00:00Z"}`,
		`{"validUntil":null}`, `{"prolongStatus":null}`, `{"new":1,"validUntil":null}`} {
		err, _, statusErr := check(body)
		require.NoError(t, err, body)
		require.NoError(t, statusErr, body)
	}
	for _, body := range []string{
		`{"prolongStatus":5}`, `{"validUntil":"x"}`,
		// An offer to prolong means that there is an end.
		`{"prolongStatus":"waitDecision"}`, `{"validUntil":null,"prolongStatus":"waitDecision"}`,
		`{"validUntil":"x","prolongStatus":"waitDecision"}`, `{"validUntil":null,"prolongStatus":""}`,
	} {
		err, status, statusErr := check(body)
		require.ErrorIs(t, err, ErrAccessStatusUnreadable, body)
		require.ErrorIs(t, statusErr, ErrAccessStatusUnreadable, body)
		require.EqualError(t, err, statusErr.Error(), body)
		require.NotNil(t, status, body)
		assert.Zero(t, status.ValidUntil, body)
	}
	_, status, _ := check(`{"prolongStatus":"waitDecision"}`)
	assert.Equal(t, ProlongWaitDecision, status.ProlongStatus)
	// A time in the past is given as it is.
	err, status, statusErr := check(`{"validUntil":"2020-01-31T10:00:00Z","prolongStatus":"waitDecision"}`)
	require.NoError(t, err)
	require.NoError(t, statusErr)
	assert.Equal(t, 2020, status.ValidUntil.Year())

	for _, body := range []string{
		``, " \n", `null`, `[]`, `[{}]`, `true`, `"MARK"`, `200`, `<html>MARK</html>`, `{`, `{"validUntil":"2027-01-31T10:00:00Z"`, `{} {}`, `{}MARK`,
		`{"new":1}`, `{"MARK":null}`, `{"errorDescription":" "}`, `{"status":{"validUntil":"2027-01-31T10:00:00Z"}}`,
	} {
		err, status, statusErr := check(body)
		for name, err := range map[string]error{"CheckAuth": err, "CheckAuthStatus": statusErr} {
			require.Error(t, err, "%s %q", name, body)
			require.NotErrorIs(t, err, ErrAccessStatusUnreadable, "%s %q", name, body)
			assert.ErrorContains(t, err, "does not confirm the access", "%s %q", name, body)
			assert.NotContains(t, err.Error(), "MARK")
			assert.False(t, IsAuthPending(err))
		}
		assert.Nil(t, status, "%q", body)
	}
	err, _, statusErr = check(``)
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)
	require.ErrorIs(t, statusErr, monobank.ErrEmptyResponse)
}

// errorDescription, errorCode and errCode are what the bank says of an error.
func TestAnswersWithAnError(t *testing.T) {
	calls := map[string]func(c *Client) error{
		"CheckAuth":       func(c *Client) error { return c.CheckAuth(t.Context(), "rq-1") },
		"CheckAuthStatus": func(c *Client) error { _, err := c.CheckAuthStatus(t.Context(), "rq-1"); return err },
		"ClientInfo":      func(c *Client) error { _, err := c.ClientInfo(t.Context(), "rq-1"); return err },
		"RevokeGrant":     func(c *Client) error { _, err := c.RevokeGrant(t.Context(), "rq-1"); return err },
		"Rename":          func(c *Client) error { _, err := c.Rename(t.Context(), "New"); return err },
		"RenameCancel":    func(c *Client) error { _, err := c.RenameCancel(t.Context()); return err },
		"UpdateCompany": func(c *Client) error {
			_, err := c.UpdateCompany(t.Context(), &UpdateCompanyRequest{RemoveLogo: true})
			return err
		},
		"SetWebHook":      func(c *Client) error { return c.SetWebHook(t.Context(), "https://example.com/hook") },
		"SignatureCancel": func(c *Client) error { return c.SignatureCancel(t.Context(), "rq-1") },
	}
	const whole = `,"permissions":"s","validUntil":null,"requestId":"rq-1","renameRequest":{"id":"r"}}`
	for name, call := range calls {
		for _, field := range []string{`"errorDescription":"X-Request-Id unauthorized"`, `"errorCode":"NO"`, `"errCode":"NO"`} {
			err := call(answering(t, `{`+field+whole))
			var answer *monobank.APIError
			require.ErrorAs(t, err, &answer, "%s %s", name, field)
			assert.Equal(t, http.StatusOK, answer.StatusCode)
			require.NotErrorIs(t, err, ErrAccessStatusUnreadable)
		}
		for _, field := range []string{`"errorDescription":" "`, `"errorDescription":null`, `"errCode":""`} {
			assert.NoError(t, call(answering(t, `{`+field+whole)), "%s %s", name, field)
		}
	}
}

// The spec: revoke answers with the requestId, rename and rename/cancel with
// the company's data and the renameRequest.
func TestWritesWithoutTheirResult(t *testing.T) {
	revoke := func(c *Client) (any, error) { return c.RevokeGrant(t.Context(), "rq-1") }
	rename := func(c *Client) (any, error) { return c.Rename(t.Context(), "New") }
	cancel := func(c *Client) (any, error) { return c.RenameCancel(t.Context()) }
	for name, tc := range map[string]struct {
		call         func(c *Client) (any, error)
		bad          []string
		good         string
		field, where string
	}{
		"RevokeGrant":  {revoke, []string{`{}`, `{"requestId":null}`, `{"requestId":" "}`, `{"expiresAt":"MARK"}`}, `{"requestId":"rq-1"}`, "requestId", "Grants"},
		"Rename":       {rename, []string{`{}`, `{"renameRequest":null}`, `{"renameRequest":{}}`, `{"email":"MARK"}`, `{"renameRequest":5}`}, `{"renameRequest":{"status":"waitSign"}}`, "renameRequest", "GetSettings"},
		"RenameCancel": {cancel, []string{`{}`, `{"renameRequest":null}`, `{"renameRequest":{}}`, `{"email":"MARK"}`}, `{"renameRequest":{"status":"canceled"}}`, "renameRequest", "GetSettings"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, body := range tc.bad {
				_, err := tc.call(answering(t, body))
				require.ErrorIs(t, err, monobank.ErrEmptyResponse, body)
				for _, want := range []string{tc.field, tc.where, "may have been"} {
					assert.ErrorContains(t, err, want, body)
				}
				assert.NotContains(t, err.Error(), "MARK")
			}
			out, err := tc.call(answering(t, tc.good))
			require.NoError(t, err)
			assert.NotNil(t, out)
		})
	}
	_, err := revoke(answering(t, `{"requestId":5}`))
	require.ErrorContains(t, err, "may have been done")
}

func TestRevokeGrant_ofAnotherRequest(t *testing.T) {
	out, err := answering(t, `{"requestId":"MARK","expiresAt":"2027-01-31"}`).RevokeGrant(t.Context(), "rq-1")
	require.ErrorContains(t, err, "another request")
	require.ErrorContains(t, err, "may have been done")
	require.ErrorContains(t, err, "Grants")
	assert.NotContains(t, err.Error(), "MARK")
	assert.NotContains(t, err.Error(), "rq-1")
	assert.Nil(t, out)
}

// The bank took the call, and the request it names may have been declined.
func TestRename_statusOfTheRequest(t *testing.T) {
	for _, status := range []RenameStatus{RenameDeclined, RenameFailed, RenameExpired} {
		c := answering(t, `{"renameRequest":{"id":"r","status":"`+string(status)+`"}}`)
		out, err := c.Rename(t.Context(), "New")
		require.NoError(t, err)
		assert.Equal(t, status, out.RenameRequest.Status)
		out, err = c.RenameCancel(t.Context())
		require.NoError(t, err)
		assert.Equal(t, status, out.RenameRequest.Status)
	}
}

// Neither answer has anything the caller needs, but a page of a proxy is not
// the bank's answer.
func TestWritesWithoutAResult(t *testing.T) {
	calls := map[string]func(c *Client) error{
		"SetWebHook":      func(c *Client) error { return c.SetWebHook(t.Context(), "https://example.com/hook") },
		"DeleteWebHook":   func(c *Client) error { return c.DeleteWebHook(t.Context()) },
		"SignatureCancel": func(c *Client) error { return c.SignatureCancel(t.Context(), "rq-1") },
	}
	for name, call := range calls {
		for _, body := range []string{``, " \n", `{}`, `{"status":"ok"}`, `[]`, `"ok"`, `true`, `1`, `null`} {
			assert.NoError(t, call(answering(t, body)), "%s %q", name, body)
		}
		for _, body := range []string{`<html>MARK</html>`, `ok`, `{"a"`} {
			err := call(answering(t, body))
			require.ErrorContains(t, err, "may have been done", "%s %q", name, body)
			assert.NotContains(t, err.Error(), "MARK")
		}
		noContent := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		require.NoError(t, call(noContent), name)
	}
}

func TestNew_typedNilMaker(t *testing.T) {
	var maker *auth.CorpAuthMaker
	c, err := New(maker)
	require.ErrorIs(t, err, ErrEmptyAuthMaker)
	assert.Nil(t, c)
}

// The spec: "один символ на дозвіл"; Auth refuses the same characters.
func TestUpdateCompany_permissionLetters(t *testing.T) {
	update := func(c *Client, p string) error {
		_, err := c.UpdateCompany(context.Background(), &UpdateCompanyRequest{Permissions: &p})

		return err
	}
	for _, p := range []string{"s,p", "s p", "sp\n", " sp", "ѕp", "s1", "s\x00"} {
		err := update(newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("nothing must be sent") }), p)
		require.ErrorIs(t, err, ErrInvalidCompanyUpdate, "%q", p)
		assert.ErrorContains(t, err, "Permissions")
	}
	for _, p := range []string{"s", "spfSFA", "zZ"} {
		assert.NoError(t, update(answering(t, `{}`), p), "%q", p)
	}
}

func TestSignatureStatus_ofAnotherRequest(t *testing.T) {
	out, err := answering(t, `{"requestId":"MARK","documents":[{"status":"signed"}]}`).SignatureStatus(t.Context(), "rq-1")
	require.ErrorContains(t, err, "another request")
	assert.NotContains(t, err.Error(), "MARK")
	assert.NotContains(t, err.Error(), "rq-1")
	assert.Nil(t, out)
}

// laravelmonobank answers 502 to an error with this mark.
func TestErrorsOfAnUnusableAnswer(t *testing.T) {
	access := func(c *Client) error { _, err := c.CheckAuthStatus(t.Context(), "rq-1"); return err }
	for _, tc := range []struct {
		body string
		call func(c *Client) error
	}{
		{`null`, access}, {`[]`, access}, {`{"validUntil":"x"}`, access}, {`{"prolongStatus":5}`, access},
		{`{"validUntil":null,"validUntil":null}`, access},
		{`{"requestId":"a"}`, func(c *Client) error { _, err := c.RevokeGrant(t.Context(), "rq-1"); return err }},
		{`{"requestId":"a"}`, func(c *Client) error { _, err := c.SignatureStatus(t.Context(), "rq-1"); return err }},
	} {
		var unusable interface{ UnusableAnswer() }
		require.ErrorAs(t, tc.call(answering(t, tc.body)), &unusable, tc.body)
	}
}

// The spec does not promise the name, so only another one tells of another
// request.
func TestRename_ofAnotherName(t *testing.T) {
	for _, body := range []string{
		`{"renameRequest":{"status":"waitSign","name":"New"}}`, `{"renameRequest":{"status":"waitSign","name":" New\n"}}`,
		`{"renameRequest":{"status":"waitSign"}}`, `{"renameRequest":{"status":"waitSign","name":" "}}`,
		`{"renameRequest":{"status":"waitSign","name":null}}`, `{"renameRequest":{"status":"waitSign","name":5}}`,
	} {
		_, err := answering(t, body).Rename(t.Context(), " New ")
		require.NoError(t, err, body)
	}
	const other = `{"renameRequest":{"status":"declined","name":"MARK"}}`
	out, err := answering(t, other).Rename(t.Context(), "Sent")
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)
	require.ErrorContains(t, err, "the name change may have been requested, look at RenameRequest of GetSettings")
	assert.NotContains(t, err.Error(), "MARK")
	assert.NotContains(t, err.Error(), "Sent")
	require.NotNil(t, out)
	assert.Equal(t, RenameDeclined, out.RenameRequest.Status)

	_, err = answering(t, other).RenameCancel(t.Context())
	require.NoError(t, err)
}

func TestGetSettings_hasPermission(t *testing.T) {
	for body, want := range map[string]Settings{
		`{"id":"k","permission":"sp"}`: {ID: "k", Permission: "sp", HasPermission: true},
		`{"id":"k","permission":""}`:   {ID: "k", HasPermission: true},
		`{"id":"k"}`:                   {ID: "k"},
		`{"id":"k","permission":null}`: {ID: "k"},
		`{"id":"k","permission":5}`:    {ID: "k"},
	} {
		got, err := answering(t, body).GetSettings(t.Context())
		require.NoError(t, err, body)
		assert.Equal(t, &want, got, body)
	}
}

func TestSignatureStatus_signerWithoutTIN(t *testing.T) {
	for _, tin := range []string{`"tin":null,`, ``} {
		got, err := answering(t, `{"requestId":"rq-1","documents":[{"status":"signed","signers":[{`+tin+`"name":"A"}]}]}`).
			SignatureStatus(t.Context(), "rq-1")
		require.NoError(t, err)
		require.Len(t, got.Documents[0].Signers, 1)
		assert.Equal(t, Signer{Name: "A"}, got.Documents[0].Signers[0])
	}
}
