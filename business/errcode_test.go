package business

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// errCodeCases pairs each constant with the literal printed in the
// corp-api spec (https://corp-api.monobank.ua/client-specification.yaml),
// the HTTP status the spec gives it and the call that returns it. The
// literals are typed here from the spec, not taken from the constants,
// so a typo in a constant fails the test.
var errCodeCases = []struct {
	name    string
	code    string
	literal string
	status  int
	call    string
}{
	{"SalaryAdditionalPurposeNotSupported", ErrCodeSalaryAdditionalPurposeNotSupported,
		"SALARY_ADDITIONAL_PURPOSE_NOT_SUPPORTED", http.StatusBadRequest, "CreateSalaryRegistry"},
	{"WebhookTokenUnauthorized", ErrCodeWebhookTokenUnauthorized,
		"WEBHOOK_TOKEN_UNAUTHORIZED", http.StatusBadRequest, "SaveWebhook"},
	{"WebhookTokenInvalidResponse", ErrCodeWebhookTokenInvalidResponse,
		"WEBHOOK_TOKEN_INVALID_RESPONSE", http.StatusBadRequest, "SaveWebhook"},
	{"WebhookTokenUnreachable", ErrCodeWebhookTokenUnreachable,
		"WEBHOOK_TOKEN_UNREACHABLE", http.StatusBadRequest, "SaveWebhook"},
	{"RegistryIdentifierRequired", ErrCodeRegistryIdentifierRequired,
		"REGISTRY_IDENTIFIER_REQUIRED", http.StatusBadRequest, "SearchSalaryRegistryRecipients"},
	{"RecipientIdentifierRequired", ErrCodeRecipientIdentifierRequired,
		"RECIPIENT_IDENTIFIER_REQUIRED", http.StatusBadRequest, "SearchSalaryRegistryRecipients"},
	{"IncorrectRecipientIdentifiers", ErrCodeIncorrectRecipientIdentifiers,
		"INCORRECT_RECIPIENT_IDENTIFIERS", http.StatusBadRequest, "SearchSalaryRegistryRecipients"},
	{"IncompleteDocument", ErrCodeIncompleteDocument,
		"INCOMPLETE_DOCUMENT", http.StatusBadRequest, "SearchSalaryRegistryRecipients"},
	{"RegistryNotFound", ErrCodeRegistryNotFound,
		"REGISTRY_NOT_FOUND", http.StatusNotFound, "SearchSalaryRegistryRecipients"},
	{"RecipientNotFound", ErrCodeRecipientNotFound,
		"RECIPIENT_NOT_FOUND", http.StatusNotFound, "SearchSalaryRegistryRecipients"},
	{"RegistryNotProcessed", ErrCodeRegistryNotProcessed,
		"REGISTRY_NOT_PROCESSED", http.StatusConflict, "SearchSalaryRegistryRecipients"},
	// The two generic codes are printed by both operations; the table
	// lists save-webhook, TestErrCode_genericCodesInBothOperations runs both.
	{"ValidationError", ErrCodeValidationError,
		"VALIDATION_ERROR", http.StatusBadRequest, "SaveWebhook"},
	{"BadRequest", ErrCodeBadRequest,
		"BAD_REQUEST", http.StatusBadRequest, "SaveWebhook"},
}

func TestErrCode_valuesMatchSpec(t *testing.T) {
	seen := map[string]string{}
	for _, tc := range errCodeCases {
		assert.Equal(t, tc.literal, tc.code, "ErrCode%s", tc.name)
		if prev, dup := seen[tc.code]; dup {
			t.Errorf("ErrCode%s and ErrCode%s have the same value %q", prev, tc.name, tc.code)
		}
		seen[tc.code] = tc.name
	}
}

// The constant name is ErrCode plus the code in PascalCase, the pattern
// of ErrCodeSalaryAdditionalPurposeNotSupported.
func TestErrCode_nameFollowsValue(t *testing.T) {
	for _, tc := range errCodeCases {
		var pascal strings.Builder
		for _, word := range strings.Split(tc.literal, "_") {
			pascal.WriteString(word[:1] + strings.ToLower(word[1:]))
		}
		assert.Equal(t, pascal.String(), tc.name, tc.literal)
	}
}

// callByName runs the call that the spec says returns the code, against
// a server that answers with status and body.
func callByName(t *testing.T, call string, status int, body string) error {
	t.Helper()
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	ctx := context.Background()
	switch call {
	case "SaveWebhook":
		in := testWebhook()
		return c.SaveWebhook(ctx, &in)
	case "SearchSalaryRegistryRecipients":
		_, err := c.SearchSalaryRegistryRecipients(ctx, &SearchSalaryRegistryRecipientRequest{RegistryID: testRegistryID, INN: "1234567890"})
		return err
	case "CreateSalaryRegistry":
		_, err := c.CreateSalaryRegistry(ctx, testSalaryKey, &CreateSalaryRegistryRequest{})
		return err
	}
	t.Fatalf("unknown call %q", call)
	return nil
}

// An *APIError that carries the code reaches the caller with the code
// equal to the constant, whatever the call.
func TestErrCode_matchesAPIError(t *testing.T) {
	for _, tc := range errCodeCases {
		t.Run(tc.name, func(t *testing.T) {
			// The wire value is the spec literal, not the constant under test.
			err := callByName(t, tc.call, tc.status,
				`{"errorCode":"`+tc.literal+`","errorDescription":"text"}`)
			require.Error(t, err)
			var apiErr *monobank.APIError
			require.True(t, errors.As(err, &apiErr), "want *monobank.APIError, got %T", err)
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.Equal(t, tc.code, apiErr.ErrorCode)
		})
	}
}

// VALIDATION_ERROR and BAD_REQUEST are printed by two operations of the
// spec (save-webhook, response 400; search-salary-registry-recipients,
// its table of errors, 400), so each is checked through both calls.
func TestErrCode_genericCodesInBothOperations(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    string
		literal string
	}{
		{"ValidationError", ErrCodeValidationError, "VALIDATION_ERROR"},
		{"BadRequest", ErrCodeBadRequest, "BAD_REQUEST"},
	} {
		for _, call := range []string{"SaveWebhook", "SearchSalaryRegistryRecipients"} {
			t.Run(tc.name+"/"+call, func(t *testing.T) {
				err := callByName(t, call, http.StatusBadRequest,
					`{"errorCode":"`+tc.literal+`","errorDescription":"text"}`)
				require.Error(t, err)
				var apiErr *monobank.APIError
				require.True(t, errors.As(err, &apiErr), "want *monobank.APIError, got %T", err)
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.Equal(t, tc.code, apiErr.ErrorCode)
				assert.Equal(t, tc.literal, apiErr.ErrorCode)
			})
		}
	}
}
