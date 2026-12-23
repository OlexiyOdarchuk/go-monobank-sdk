package monobanktest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"unicode/utf8"
)

// BusinessTokenRequest builds the request the bank sends to a company's
// token endpoint (tokenUrl) for the access token of its payment webhooks, so
// a test can drive that endpoint without the bank: a POST to target with the
// JSON body
//
//	{"client_id": "…", "client_secret": "…"}
//
// The values are the login and the tokenSecret of the webhook settings. Any
// value is sent as it is, an empty one too, to test the endpoint's answer to
// it.
//
//	req := monobanktest.BusinessTokenRequest(t, "/token", login, tokenSecret)
//	handler.ServeHTTP(rec, req)
//
// The access_token of the answer goes to [NewBusinessWebhookSigner], which
// builds the deliveries. The request can be read again through its GetBody.
// It fails the test (t.Fatalf) when target is not a URL, or when a value is
// not valid UTF-8, which JSON cannot carry.
//
// https://corp-api.monobank.ua/docs/#tag/webhooks
func BusinessTokenRequest(t testing.TB, target, clientID, clientSecret string) *http.Request {
	t.Helper()
	if !utf8.ValidString(clientID) || !utf8.ValidString(clientSecret) {
		t.Fatalf("monobanktest: the client_id or client_secret of a business token request is not valid UTF-8")
	}
	body, err := json.Marshal(struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}{clientID, clientSecret})
	if err != nil {
		t.Fatalf("monobanktest: marshal a business token request: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("monobanktest: build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	return req
}
