package corporate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

const (
	mayBeRequested = "the name change may have been requested, look at RenameRequest of GetSettings"
	mayBeCanceled  = "the name change may have been canceled, look at RenameRequest of GetSettings"
)

// renamed is an answer with a renameRequest that has these fields.
func renamed(t *testing.T, request map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"email": "MARK", "renameRequest": request})
	require.NoError(t, err)

	return string(b)
}

// The answer is at fault, and its text has nothing of it.
func assertUnusable(t *testing.T, err error) {
	t.Helper()
	var unusable interface{ UnusableAnswer() }
	assert.ErrorAs(t, err, &unusable)
	assert.NotContains(t, err.Error(), "MARK")
	assert.NotContains(t, err.Error(), "Sent")
}

// The spec: "Дані компанії із відкритим запитом renameRequest" (with an open
// request).
func TestRename_statusOfTheRequest(t *testing.T) {
	refused := []RenameStatus{RenameDeclined, RenameSignRejected, RenameCanceled, RenameExpired, RenameFailed}
	for _, status := range refused {
		for _, sent := range []string{string(status), strings.ToUpper(string(status)), strings.ToLower(string(status)), " " + string(status) + "\n"} {
			body := renamed(t, map[string]any{"name": "Sent", "status": sent, "cause": "MARK"})
			out, err := answering(t, body).Rename(t.Context(), "Sent")
			require.ErrorContains(t, err, "with the status "+string(status), sent)
			assertUnusable(t, err)
			assert.NotContains(t, err.Error(), "may have been")
			assert.False(t, monobank.MayHaveBeenDone(err))
			require.NotErrorIs(t, err, monobank.ErrEmptyResponse)
			require.NotNil(t, out)
			assert.Equal(t, RenameStatus(sent), out.RenameRequest.Status)
			assert.Equal(t, RenameCause("MARK"), out.RenameRequest.Cause)
		}
	}
	// A status that the spec does not list is not known to be a refusal.
	for _, status := range []RenameStatus{RenameWaitSign, RenameReview, RenameApproved, "REVIEW", "later", "rejected"} {
		out, err := answering(t, renamed(t, map[string]any{"name": "Sent", "status": status})).Rename(t.Context(), "Sent")
		require.NoError(t, err, status)
		assert.Equal(t, status, out.RenameRequest.Status)
	}
}

func TestRename_withoutTheStatusOrTheName(t *testing.T) {
	for _, field := range []string{"status", "name"} {
		for _, bad := range []any{nil, "", " ", 5, []string{"MARK"}} {
			request := map[string]any{"id": "MARK", "name": "Sent", "status": "review"}
			request[field] = bad
			out, err := answering(t, renamed(t, request)).Rename(t.Context(), "Sent")
			require.ErrorIs(t, err, monobank.ErrEmptyResponse, "%s %v", field, bad)
			require.ErrorContains(t, err, "renameRequest."+field)
			require.ErrorContains(t, err, mayBeRequested)
			assert.True(t, monobank.MayHaveBeenDone(err))
			assert.NotContains(t, err.Error(), "MARK")
			require.NotNil(t, out)
			assert.Equal(t, "MARK", out.RenameRequest.ID)
		}
	}
}

func TestRename_nameOfTheRequest(t *testing.T) {
	const asked = " ТОВ  Sent "
	for _, same := range []string{asked, "ТОВ Sent", "\tТОВ\u00a0 Sent\n"} {
		_, err := answering(t, renamed(t, map[string]any{"name": same, "status": "review"})).Rename(t.Context(), asked)
		require.NoError(t, err, "%q", same)
	}
	// Another name is of an older request, whatever its status.
	for _, other := range []string{"MARK", "ТОВSent", "тов sent", "Sent ТОВ", "ТОВ Sent MARK", "ТОВ"} {
		for _, status := range []RenameStatus{RenameReview, RenameDeclined, "later"} {
			out, err := answering(t, renamed(t, map[string]any{"name": other, "status": status})).Rename(t.Context(), asked)
			require.ErrorIs(t, err, monobank.ErrEmptyResponse, "%q", other)
			require.ErrorContains(t, err, "another name")
			require.ErrorContains(t, err, mayBeRequested)
			assert.True(t, monobank.MayHaveBeenDone(err))
			assert.NotContains(t, err.Error(), "MARK")
			assert.NotContains(t, err.Error(), "Sent")
			require.NotNil(t, out)
			assert.Equal(t, other, out.RenameRequest.Name)
		}
	}
}

// The spec: "Дані компанії; renameRequest.status = canceled".
func TestRenameCancel_statusOfTheRequest(t *testing.T) {
	for _, status := range []string{"canceled", "CANCELED", "Canceled", " canceled "} {
		out, err := answering(t, renamed(t, map[string]any{"status": status})).RenameCancel(t.Context())
		require.NoError(t, err, status)
		assert.Equal(t, RenameStatus(status), out.RenameRequest.Status)
	}
	for _, status := range []RenameStatus{
		RenameWaitSign, RenameReview, RenameSignRejected, RenameApproved, RenameDeclined, RenameExpired, RenameFailed, "MARK",
	} {
		out, err := answering(t, renamed(t, map[string]any{"name": "MARK", "status": status, "cause": "MARK"})).RenameCancel(t.Context())
		require.ErrorContains(t, err, "not canceled", status)
		require.ErrorContains(t, err, mayBeCanceled)
		assert.True(t, monobank.MayHaveBeenDone(err))
		assertUnusable(t, err)
		require.NotErrorIs(t, err, monobank.ErrEmptyResponse)
		require.NotNil(t, out)
		assert.Equal(t, status, out.RenameRequest.Status)
	}
	for _, bad := range []any{nil, "", " ", 5} {
		out, err := answering(t, renamed(t, map[string]any{"id": "MARK", "status": bad})).RenameCancel(t.Context())
		require.ErrorIs(t, err, monobank.ErrEmptyResponse, "%v", bad)
		require.ErrorContains(t, err, "renameRequest.status")
		require.ErrorContains(t, err, mayBeCanceled)
		assert.True(t, monobank.MayHaveBeenDone(err))
		assert.NotContains(t, err.Error(), "MARK")
		require.NotNil(t, out)
		assert.Equal(t, "MARK", out.RenameRequest.ID)
	}
}

// The spec requires tin and signature of a signer; signers itself is optional.
func TestIsSigned_signersWithoutTheirData(t *testing.T) {
	whole := Signer{TIN: "1234567890", Signature: "c2ln"}
	signed := func(signers ...Signer) Document { return Document{Status: DocSigned, Signers: signers} }
	for name, tc := range map[string]struct {
		documents []Document
		want      bool
	}{
		"no signers":           {[]Document{signed()}, true},
		"whole":                {[]Document{signed(whole, whole)}, true},
		"no tin":               {[]Document{signed(Signer{Signature: "c2ln"})}, false},
		"blank tin":            {[]Document{signed(Signer{TIN: " ", Signature: "c2ln"})}, false},
		"no signature":         {[]Document{signed(Signer{TIN: "1234567890"})}, false},
		"blank signature":      {[]Document{signed(Signer{TIN: "1234567890", Signature: "\t"})}, false},
		"the second signer":    {[]Document{signed(whole, Signer{TIN: "1234567890"})}, false},
		"the second document":  {[]Document{signed(whole), signed(Signer{})}, false},
		"whole, but a pending": {[]Document{signed(whole), {Status: DocPending}}, false},
	} {
		r := SignatureStatusResponse{Documents: tc.documents}
		assert.Equal(t, tc.want, r.IsSigned(), name)
		assert.Equal(t, name != "whole, but a pending", r.IsFinished(), name)
	}
	out, err := answering(t, `{"requestId":"rq-1","documents":[{"status":"signed","signers":[{"tin":null,"signature":5}]}]}`).
		SignatureStatus(t.Context(), "rq-1")
	require.NoError(t, err)
	assert.False(t, out.IsSigned())
	assert.True(t, out.IsFinished())
}
