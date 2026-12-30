package corporate

import (
	"context"
	"iter"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// API is the interface of the Corporate Open API client (including
// monoKEP). It exists separately from *[Client] so callers can mock
// it via mockgen/testify-mock in their own tests. [Client]
// implements this interface (verified by the compile-time assert
// below).
type API interface {
	// Authorization and company settings.
	Auth(ctx context.Context, callbackURL string, permissions ...auth.Permission) (*TokenRequest, error)
	AuthWithOptions(ctx context.Context, callbackURL string, opts AuthOptions, permissions ...auth.Permission) (*TokenRequest, error)
	CheckAuth(ctx context.Context, requestID string) error
	CheckAuthStatus(ctx context.Context, requestID string) (*AccessStatus, error)
	Grants(ctx context.Context, limit int, cursor string) (*GrantsListResponse, error)
	GrantsIter(ctx context.Context) iter.Seq2[GrantInfo, error]
	RevokeGrant(ctx context.Context, requestID string) (*GrantRevokeResponse, error)
	Register(ctx context.Context, in *RegistrationRequest) (*RegistrationResponse, error)
	RegistrationStatus(ctx context.Context, pubkeyPEM []byte) (*RegistrationStatusResponse, error)
	RegistrationCancel(ctx context.Context, pubkeyPEM []byte) (*RegistrationCancelResponse, error)
	GetSettings(ctx context.Context) (*Settings, error)
	SetWebHook(ctx context.Context, uri string) error
	DeleteWebHook(ctx context.Context) error
	Rename(ctx context.Context, name string) (*ProviderInfo, error)
	RenameCancel(ctx context.Context) (*ProviderInfo, error)
	UpdateCompany(ctx context.Context, in *UpdateCompanyRequest) (*ProviderInfo, error)

	// Client data.
	ClientInfo(ctx context.Context, requestID string) (*bank.ClientInfo, error)
	MonoID(ctx context.Context, requestID string) (*MonoIDInfo, error)
	Transactions(ctx context.Context, requestID, accountID string, from, to time.Time) (bank.Transactions, error)
	TransactionsRange(ctx context.Context, requestID, accountID string, from, to time.Time) (bank.Transactions, error)
	TransactionsRangeIter(ctx context.Context, requestID, accountID string, from, to time.Time) iter.Seq2[bank.Transaction, error]

	// monoKEP.
	SignatureCreate(ctx context.Context, in *SignatureCreateRequest) (*SignatureCreateResponse, error)
	SignatureStatus(ctx context.Context, requestID string) (*SignatureStatusResponse, error)
	SignatureCancel(ctx context.Context, requestID string) error
}

// Compile-time assert: *Client satisfies [API].
var _ API = (*Client)(nil)
