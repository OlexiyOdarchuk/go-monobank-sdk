package corporate

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func answering(t *testing.T, body string) *Client {
	t.Helper()

	return newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
}

// Each field is required in the spec's schema of the answer.
func TestIncompleteAnswers(t *testing.T) {
	ctx := context.Background()
	registrationStatus := func(c *Client) error { _, err := c.RegistrationStatus(ctx, []byte("PEM")); return err }
	registrationCancel := func(c *Client) error { _, err := c.RegistrationCancel(ctx, []byte("PEM")); return err }
	settings := func(c *Client) error { _, err := c.GetSettings(ctx); return err }
	status := func(c *Client) error { _, err := c.SignatureStatus(ctx, "sig-1"); return err }
	info := func(c *Client) error { _, err := c.ClientInfo(ctx, "rq-1"); return err }
	for _, tc := range []struct {
		name  string
		call  func(c *Client) error
		body  string
		field string
	}{
		{"registration status", registrationStatus, `{}`, "status"},
		{"registration status", registrationStatus, `null`, "null"},
		{"registration status", registrationStatus, `{"status":" ","keyId":"k"}`, "status"},
		{"registration status", registrationStatus, `{"status":"Approved"}`, "keyId"},
		{"registration cancel", registrationCancel, `{}`, "status"},
		{"settings", settings, `{}`, "id"},
		{"settings", settings, `{"id":" ","name":"x"}`, "id"},
		{"signature status", status, `{}`, "requestId"},
		{"signature status", status, `{"requestId":"sig-1","documents":[{"status":"signed"},{"name":"b"}]}`, "documents[1].status"},
		{"client info", info, `{}`, "permissions"},
		{"client info", info, `null`, "null"},
	} {
		t.Run(tc.name+" "+tc.body, func(t *testing.T) {
			err := tc.call(answering(t, tc.body))
			require.ErrorIs(t, err, monobank.ErrEmptyResponse)
			assert.True(t, strings.HasSuffix(err.Error(), " "+tc.field), err.Error())
		})
	}
}

func TestIncompleteAnswersToCreates(t *testing.T) {
	const existence = "may have been created"
	for name, bodies := range map[string][]string{
		"Auth": {
			``, ` `, `{}`, `null`, `[]`, `{"tokenRequestId":`, `{"tokenRequestId":"rq-1"}`, `{"acceptUrl":"https://a"}`,
			`{"tokenRequestId":" ","acceptUrl":"https://a"}`, `{"tokenRequestId":"rq-1","acceptUrl":" "}`,
		},
		"Register": {``, `{}`, `[]`, `{"status":""}`, `{"status":" "}`},
		"SignatureCreate": {
			``, `{}`, `[]`, `{"requestId":"sig-1"}`, `{"deeplink":"https://d"}`,
			`{"requestId":"","deeplink":"https://d"}`, `{"requestId":"sig-1","deeplink":" "}`,
		},
	} {
		for _, body := range bodies {
			err := createCalls()[name](answering(t, body))
			require.ErrorContains(t, err, existence, "%s %s", name, body)
			assert.True(t, monobank.MayHaveBeenDone(err))
			assert.NotContains(t, err.Error(), "sig-1")
			assert.NotContains(t, err.Error(), "rq-1")
		}
		err := createCalls()[name](answering(t, `{}`))
		require.ErrorIs(t, err, monobank.ErrEmptyResponse)

		cut := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte(`{"requestId":`))
		})
		require.ErrorContains(t, createCalls()[name](cut), existence, "a body cut short")

		refused := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorDescription":"invalid name"}`))
		})
		err = createCalls()[name](refused)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), existence)
		assert.False(t, monobank.MayHaveBeenDone(err))
	}
}

// The id is what a request without a link can be canceled by.
func TestSignatureCreateKeepsTheID(t *testing.T) {
	in := &SignatureCreateRequest{Documents: []Document{goodDocument()}}
	out, err := answering(t, `{"requestId":"sig-1"}`).SignatureCreate(context.Background(), in)
	require.Error(t, err)
	require.NotNil(t, out)
	assert.Equal(t, "sig-1", out.RequestID)

	out, err = answering(t, `{"deeplink":"https://d"}`).SignatureCreate(context.Background(), in)
	require.Error(t, err)
	assert.Nil(t, out)
}

// The spec: an access without an end is an empty object.
func TestAccessStatusWithoutAnObjectIsNotEndless(t *testing.T) {
	for _, body := range []string{``, ` `, `null`, `[]`, `""`, `0`, `true`, `{`} {
		status, err := answering(t, body).CheckAuthStatus(context.Background(), "rq-1")
		require.Error(t, err, "%q", body)
		require.NotErrorIs(t, err, ErrAccessStatusUnreadable, "%q", body)
		assert.Nil(t, status)
	}
	status, err := answering(t, `{}`).CheckAuthStatus(context.Background(), "rq-1")
	require.NoError(t, err)
	assert.Equal(t, &AccessStatus{}, status)
}

func TestAccessStatusKeepsWhatCanBeRead(t *testing.T) {
	until := time.Date(2027, 1, 31, 10, 0, 0, 0, time.UTC)
	for body, want := range map[string]AccessStatus{
		`{"validUntil":"31.01.2027","prolongStatus":"waitDecision"}`:           {ProlongStatus: ProlongWaitDecision},
		`{"validUntil":1801389600,"prolongStatus":"waitDecision"}`:             {ProlongStatus: ProlongWaitDecision},
		`{"validUntil":"","prolongStatus":"waitDecision"}`:                     {ProlongStatus: ProlongWaitDecision},
		`{"validUntil":"0001-01-01T00:00:00Z","prolongStatus":"waitDecision"}`: {ProlongStatus: ProlongWaitDecision},
		`{"validUntil":"2027-01-31T10:00:00Z","prolongStatus":1}`:              {ValidUntil: until},
	} {
		status, err := answering(t, body).CheckAuthStatus(context.Background(), "rq-1")
		require.ErrorIs(t, err, ErrAccessStatusUnreadable, body)
		assert.Equal(t, &want, status, body)
	}
}

// The spec: "RFC 3339; null — безстроковий".
func TestGrantExpiry(t *testing.T) {
	const page = `{"grants":[{"requestIdMask":"a","expiresAt":%},{"requestIdMask":"b","expiresAt":"2026-11-01T09:00:00Z"}]}`
	for value, text := range map[string]string{
		`""`: "", `"2026-11-01T09:00:00"`: "2026-11-01T09:00:00", `"01.11.2026"`: "01.11.2026",
		`1793523600`: "1793523600", `{"a":1}`: `{"a":1}`, `false`: "false",
	} {
		out, err := answering(t, strings.Replace(page, "%", value, 1)).Grants(context.Background(), 0, "")
		require.NoError(t, err, value)
		require.Len(t, out.Grants, 2)
		require.NotNil(t, out.Grants[0].ExpiresAt, "%s must not read as endless", value)
		assert.True(t, out.Grants[0].ExpiresAt.IsZero())
		assert.True(t, out.Grants[0].ExpiresAt.Before(time.Now()), "it reads as ended")
		assert.Equal(t, text, out.Grants[0].ExpiresAtText)
		assert.Equal(t, time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), out.Grants[1].ExpiresAt.UTC())
		assert.Equal(t, "2026-11-01T09:00:00Z", out.Grants[1].ExpiresAtText)
	}
}

// The spec gives only null the meaning "no expiry": without the field the end
// is not known. The page and the iterator read a row the same way.
func TestGrantExpiry_onlyNullIsEndless(t *testing.T) {
	valid := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		row  string
		at   *time.Time
		text string
	}{
		"null":       {`{"name":"a","expiresAt":null}`, nil, ""},
		"absent":     {`{"name":"a"}`, new(time.Time{}), ""},
		"empty row":  {`{}`, new(time.Time{}), ""},
		"unreadable": {`{"name":"a","expiresAt":"01.11.2026"}`, new(time.Time{}), "01.11.2026"},
		"valid":      {`{"name":"a","expiresAt":"2026-11-01T09:00:00Z"}`, &valid, "2026-11-01T09:00:00Z"},
	} {
		t.Run(name, func(t *testing.T) {
			c := answering(t, `{"grants":[`+tc.row+`,{"name":"b","expiresAt":null}],"nextCursor":null}`)
			page, err := c.Grants(context.Background(), 0, "")
			require.NoError(t, err)
			var all GrantList
			for g, err := range c.GrantsIter(context.Background()) {
				require.NoError(t, err)
				all = append(all, g)
			}
			for _, grants := range []GrantList{page.Grants, all} {
				require.Len(t, grants, 2)
				assert.Equal(t, tc.at, grants[0].ExpiresAt)
				assert.Equal(t, tc.text, grants[0].ExpiresAtText)
				assert.Equal(t, tc.at != nil, strings.Contains(grants[0].LogValue().String(), "expires=true"))
				assert.Nil(t, grants[1].ExpiresAt, "the row after it")
			}
		})
	}
}

func TestNumbersWhereTheSpecHasText(t *testing.T) {
	info, err := answering(t, `{"fName":"Іван","inn":1234567890}`).MonoID(context.Background(), "rq-1")
	require.NoError(t, err)
	assert.Equal(t, "1234567890", info.INN)
	assert.Equal(t, "Іван", info.FirstName)

	const status = `{"requestId":"sig-1","documents":[{"status":"signed","signers":[{"name":"Шевченко","tin":%}]}]}`
	for value, want := range map[string]string{`1234567890`: "1234567890", `"0234567890"`: "0234567890", `null`: ""} {
		out, err := answering(t, strings.Replace(status, "%", value, 1)).SignatureStatus(context.Background(), "sig-1")
		require.NoError(t, err)
		assert.Equal(t, Signer{Name: "Шевченко", TIN: want}, out.Documents[0].Signers[0])
	}
	for _, value := range []string{`{}`, `[1234567890]`, `true`} {
		_, err := answering(t, strings.Replace(status, "%", value, 1)).SignatureStatus(context.Background(), "sig-1")
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "1234567890")
		_, err = answering(t, `{"fName":"x","inn":`+value+`}`).MonoID(context.Background(), "rq-1")
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "1234567890")
	}
}

// Everything else of the answers is still read.
func TestWireTypesReadEveryField(t *testing.T) {
	const identity = `{"clientId":"1","fName":"2","lName":"3","mName":"4","birthDay":"5","gender":"6","inn":"7","documentType":"8",
		"passportNumber":"9","passportSeries":"10","addressOfBirth":"11","addressOfRegistration":"12","phoneNumber":"13","email":"14"}`
	info, err := answering(t, identity).MonoID(context.Background(), "rq-1")
	require.NoError(t, err)
	got, err := json.Marshal(info)
	require.NoError(t, err)
	assert.JSONEq(t, identity, string(got))

	const status = `{"requestId":"sig-1","documents":[{"name":"1","hash":"2","hashType":"3","type":"4","link":"5","status":"6",
		"signers":[{"name":"7","tin":"8","certSerial":"9","signature":"10","date":"11","edrpou":"12","company":"13","post":"14"}]},
		{"name":"15","hash":"16","status":"17"}]}`
	out, err := answering(t, status).SignatureStatus(context.Background(), "sig-1")
	require.NoError(t, err)
	got, err = json.Marshal(out)
	require.NoError(t, err)
	assert.JSONEq(t, status, string(got))
}

// A method of a public type would be promoted into a struct that embeds it
// and drop the struct's other fields.
func TestTypes_embedded(t *testing.T) {
	const body = `{"fName":"F","post":"P","requestIdMask":"M","extra":"e"}`
	var identity struct {
		MonoIDInfo
		Extra string `json:"extra"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &identity))
	assert.Equal(t, []string{"F", "e"}, []string{identity.FirstName, identity.Extra})
	var signer struct {
		Signer
		Extra string `json:"extra"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &signer))
	assert.Equal(t, []string{"P", "e"}, []string{signer.Post, signer.Extra})
	var grant struct {
		GrantInfo
		Extra string `json:"extra"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &grant))
	assert.Equal(t, []string{"M", "e"}, []string{grant.RequestIDMask, grant.Extra})
}

func TestSignatureStatusKeepsWhatCanBeRead(t *testing.T) {
	out, err := answering(t, `{"requestId":"sig-1","documents":[{"name":"a","status":"signed"},{"name":"b"}]}`).
		SignatureStatus(context.Background(), "sig-1")
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)
	require.NotNil(t, out)
	assert.Equal(t, []Document{{Name: "a", Status: DocSigned}, {Name: "b"}}, out.Documents)
	assert.False(t, out.IsFinished())
}

func TestClientInfoKeepsWhatCanBeRead(t *testing.T) {
	out, err := answering(t, `{"name":"Test"}`).ClientInfo(context.Background(), "rq-1")
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)
	require.NotNil(t, out)
	assert.Equal(t, "Test", out.Name)
}

func TestRegistrationCancelWithoutStatus(t *testing.T) {
	_, err := answering(t, `{}`).RegistrationCancel(context.Background(), []byte("PEM"))
	require.EqualError(t, err, "corporate: the application may have been canceled: corporate: the response has no status")
	assert.True(t, monobank.MayHaveBeenDone(err))
}

func TestMonoIDWithBlankFieldsHasNoData(t *testing.T) {
	for _, body := range []string{`{"fName":" ","inn":"\t"}`, `{"clientId":"3MSaMMtczs","documentType":" ","gender":" "}`} {
		_, err := answering(t, body).MonoID(context.Background(), "rq-1")
		require.ErrorIs(t, err, ErrNoMonoIDData, body)
	}
	for _, field := range []string{"fName", "lName", "mName", "birthDay", "gender", "inn", "documentType", "passportNumber",
		"passportSeries", "addressOfBirth", "addressOfRegistration", "phoneNumber", "email"} {
		_, err := answering(t, `{"`+field+`":"x"}`).MonoID(context.Background(), "rq-1")
		require.NoError(t, err, field)
	}
}

func TestSignatureStatusHelpers(t *testing.T) {
	for _, tc := range []struct {
		statuses         []DocumentStatus
		signed, finished bool
	}{
		{nil, false, false},
		{[]DocumentStatus{DocPending}, false, false},
		{[]DocumentStatus{DocSigned}, true, true},
		{[]DocumentStatus{DocCanceled}, false, true},
		{[]DocumentStatus{DocExpired}, false, true},
		{[]DocumentStatus{DocSigned, DocPending}, false, false},
		{[]DocumentStatus{DocSigned, DocExpired}, false, true},
		{[]DocumentStatus{DocSigned, DocSigned}, true, true},
		{[]DocumentStatus{"signing"}, false, false},
		{[]DocumentStatus{""}, false, false},
	} {
		var r SignatureStatusResponse
		for _, s := range tc.statuses {
			r.Documents = append(r.Documents, Document{Status: s})
		}
		assert.Equal(t, tc.signed, r.IsSigned(), "%v signed", tc.statuses)
		assert.Equal(t, tc.finished, r.IsFinished(), "%v finished", tc.statuses)
	}
}

// The texts are the examples of the 403 in the spec.
func TestKeyReasonOf(t *testing.T) {
	refused := func(status int, text string) error {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"errorDescription": text})
		})
		_, err := c.GetSettings(context.Background())

		return err
	}
	for text, want := range map[string]KeyReason{
		"Unknown 'X-Key-Id'":                         KeyReasonUnknown,
		"Key is not active: agreement is not signed": KeyReasonNotActive,
		" Invalid header 'X-Sign' ":                  KeyReasonInvalidSign,
		"something new":                              "something new",
	} {
		assert.Equal(t, want, KeyReasonOf(refused(http.StatusForbidden, text)))
		assert.Empty(t, KeyReasonOf(refused(http.StatusBadRequest, text)))
	}
	assert.Empty(t, KeyReasonOf(nil))
	assert.Empty(t, KeyReasonOf(ErrEmptyID))
}

// An empty 200 keeps matching the error the client has for it.
func TestCreates_emptyBody(t *testing.T) {
	for name, call := range createCalls() {
		c := newTestClient(t, func(http.ResponseWriter, *http.Request) {})
		err := call(c)
		require.ErrorIs(t, err, monobank.ErrEmptyResponse, name)
		assert.ErrorContains(t, err, "may have been created", name)
		assert.True(t, monobank.MayHaveBeenDone(err))
	}
}
