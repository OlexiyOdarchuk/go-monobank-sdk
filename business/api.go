package business

import (
	"context"
	"iter"
	"time"
)

// API is the interface of the corp-api client (legal entities). It
// exists separately from *[Client] so callers can mock it via
// mockgen/testify-mock in their own tests. [Client] implements this
// interface (verified by the compile-time assert below).
//
// Grouped by topic for convenience.
type API interface {
	// Accounts.
	Accounts(ctx context.Context) (Accounts, error)
	Account(ctx context.Context, iban string) (*Account, error)
	AccountBalances(ctx context.Context, iban, dateFrom, dateTo string) ([]BalancePoint, error)

	// Payroll contacts.
	Contacts(ctx context.Context, limit, offset int) (*ContactsPage, error)
	ContactsAll(ctx context.Context, pageSize int) iter.Seq2[Contact, error]
	SearchContacts(ctx context.Context, query string, limit, offset int) (*ContactsPage, error)
	SearchContactsAll(ctx context.Context, query string, pageSize int) iter.Seq2[Contact, error]
	ContactByID(ctx context.Context, id string) (*Contact, error)
	CreateContact(ctx context.Context, in *CreateContactRequest) error
	DeleteContact(ctx context.Context, id string) error
	DeleteContactsBatch(ctx context.Context, ids []string) error

	// Statement and operations.
	Statement(ctx context.Context, account string, from, to time.Time,
		direction StatementDirection, limit int) (StatementItems, error)
	Operation(ctx context.Context, id, externalReference string) (*StatementItem, error)

	// Payments.
	PreparePayment(ctx context.Context, idempotencyKey string,
		in *PaymentRequest) (*PaymentPrepared, error)
	PaymentState(ctx context.Context, id string) (*PaymentState, error)
	PaymentStateByReference(ctx context.Context, externalReference string) (*PaymentState, error)

	// Salary registries.
	CreateSalaryRegistry(ctx context.Context, idempotencyKey string,
		in *CreateSalaryRegistryRequest) (*SalaryRegistryCreated, error)
	SalaryRegistryTypes(ctx context.Context) ([]SalaryRegistryType, error)
	SalaryRegistryStatus(ctx context.Context, id string) (*SalaryRegistryStatus, error)
	SubmitSalaryRegistryBatch(ctx context.Context, idempotencyKey string,
		in *SubmitSalaryRegistryBatchRequest) (*SalaryRegistryBatchAccepted, error)
	FinalizeSalaryRegistry(ctx context.Context, registryReference string) error
	SearchSalaryRegistryRecipients(ctx context.Context,
		in *SearchSalaryRegistryRecipientRequest) (*SalaryRegistryRecipientSearchResponse, error)

	// Payment webhooks.
	SaveWebhook(ctx context.Context, in *WebhookRequest) error

	// Payslips.
	UploadPayslips(ctx context.Context, in *BatchPayslipRequest) (*BatchPayslipResponse, error)
	DeletePayslips(ctx context.Context, in *DeletePayslipsRequest) error
	ImportStatus(ctx context.Context, period string) (*ImportStatusResponse, error)
	DeleteImport(ctx context.Context, period string) error
	SendPayslipsToMobile(ctx context.Context, period string) (*SendResult, error)
	PayslipPDF(ctx context.Context, identification, period string) ([]byte, error)
}

// Compile-time assert: *Client satisfies [API].
var _ API = (*Client)(nil)
