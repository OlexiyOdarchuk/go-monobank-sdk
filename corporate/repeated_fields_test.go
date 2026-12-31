package corporate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Which of two values the bank means is not known.
func TestRepeatedFieldIsAnError(t *testing.T) {
	ctx := t.Context()
	calls := map[string]func(c *Client) (any, error){
		"CheckAuth":          func(c *Client) (any, error) { return (*int)(nil), c.CheckAuth(ctx, "rq-1") },
		"CheckAuthStatus":    func(c *Client) (any, error) { return c.CheckAuthStatus(ctx, "rq-1") },
		"SignatureStatus":    func(c *Client) (any, error) { return c.SignatureStatus(ctx, "rq-1") },
		"RegistrationStatus": func(c *Client) (any, error) { return c.RegistrationStatus(ctx, []byte("PEM")) },
		"RegistrationCancel": func(c *Client) (any, error) { return c.RegistrationCancel(ctx, []byte("PEM")) },
		"RevokeGrant":        func(c *Client) (any, error) { return c.RevokeGrant(ctx, "rq-1") },
		"Rename":             func(c *Client) (any, error) { return c.Rename(ctx, "New") },
		"RenameCancel":       func(c *Client) (any, error) { return c.RenameCancel(ctx) },
		"UpdateCompany": func(c *Client) (any, error) {
			return c.UpdateCompany(ctx, &UpdateCompanyRequest{RemoveLogo: true})
		},
	}
	const access = `"validUntil":"2027-01-31T10:00:00Z"`
	const signature = `"requestId":"rq-1","documents":[{"status":"signed"}]`
	const rename = `"renameRequest":{"status":"review","name":"New"}`
	const canceled = `"renameRequest":{"status":"canceled"}`
	for name, tc := range map[string]struct {
		good     string
		repeated map[string]string
	}{
		"CheckAuth":       {access, map[string]string{"validUntil": `"ValidUntil":null`, "errCode": `"errCode":"","errcode":null`}},
		"CheckAuthStatus": {access, map[string]string{"validUntil": `"VALIDUNTIL":"MARK"`, "prolongStatus": `"prolongStatus":"MARK","prolongStatus":null`, "errorDescription": `"errorDescription":"","errorDescription":""`}},
		"SignatureStatus": {signature, map[string]string{
			"requestId": `"requestid":"rq-1"`, "documents": `"documents":[]`, "errorCode": `"errorCode":"","errorCode":""`,
		}},
		"RegistrationStatus": {`"status":"New"`, map[string]string{"status": `"STATUS":"New"`}},
		"RegistrationCancel": {`"status":"Canceled"`, map[string]string{"status": `"STATUS":"New"`}},
		"RevokeGrant":        {`"requestId":"rq-1"`, map[string]string{"requestId": `"requestId":"rq-1"`}},
		"Rename":             {rename, map[string]string{"renameRequest": rename, "status": `"status":"New","Status":"New"`}},
		"RenameCancel":       {canceled, map[string]string{"renameRequest": canceled}},
		"UpdateCompany":      {`"status":"New"`, map[string]string{"status": `"Status":"New"`}},
	} {
		_, err := calls[name](answering(t, `{`+tc.good+`,"new":1,"new":2}`))
		require.NoError(t, err, "%s: a field that is not read may be repeated", name)
		for field, again := range tc.repeated {
			out, err := calls[name](answering(t, `{`+tc.good+`,`+again+`}`))
			require.ErrorContains(t, err, `field "`+field+`" is repeated`, "%s %s", name, again)
			require.NotErrorIs(t, err, ErrAccessStatusUnreadable)
			assert.NotContains(t, err.Error(), "MARK")
			assert.Nil(t, out, "%s %s", name, again)
			switch name {
			case "RevokeGrant", "Rename", "RenameCancel", "UpdateCompany", "RegistrationCancel":
				assert.ErrorContains(t, err, "may have been done", name)
			case "CheckAuth", "CheckAuthStatus":
				assert.ErrorContains(t, err, "does not confirm the access", name)
			}
		}
	}
	_, err := calls["SignatureStatus"](answering(t, `{"requestId":"rq-1","documents":[{"status":"signed","Status":"pending"}]}`))
	require.ErrorContains(t, err, `field "documents[].status" is repeated`)
}

// The id is compared before the other fields are asked for.
func TestSignatureStatus_ofAnotherRequestAndIncomplete(t *testing.T) {
	out, err := answering(t, `{"requestId":"MARK","documents":[{"name":"a"}]}`).SignatureStatus(t.Context(), "rq-1")
	require.ErrorContains(t, err, "another request")
	assert.Nil(t, out)
}
