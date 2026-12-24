package openbanking

import (
	"encoding/json"
	"testing"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func FuzzMessages(f *testing.F) {
	f.Add([]byte(`{"apiClientMessages":[{"category":"ERROR","code":"BAD_REQUEST","text":"bad"}]}`))
	f.Add([]byte(`{"apiClientMessages":[{"category":"ERROR","code":1001,"text":"bad"}]}`))
	f.Add([]byte(`{"apiClientMessages":[{"code":1e3,"text":5},7,null,"x",[1]]}`))
	f.Add([]byte(`{"apiClientMessages":[{"code":[1],"text":{"a":1}}]}`))
	f.Add([]byte(`{"apiClientMessages":{"code":"A"}}`))
	f.Add([]byte(`{"apiClientMessages":[]}`))
	f.Add([]byte(`{"apiClientMessages":[{"code":1001`))
	f.Add([]byte(`<html>error</html>`))
	f.Add([]byte(``))

	f.Fuzz(func(t *testing.T, body []byte) {
		// Property: never panics. A body that is not valid JSON gives
		// nothing.
		msgs := Messages(&monobank.APIError{Body: body})
		if !json.Valid(body) && msgs != nil {
			t.Fatalf("messages from a body that is not JSON: %+v", msgs)
		}
	})
}
