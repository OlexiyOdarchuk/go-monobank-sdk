package corporate

import (
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/statement"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// eventModels describes a statement event for the reports of undocumented
// API behaviour.
var eventModels = sync.OnceValue(func() *undoc.Registry {
	r := undoc.NewRegistry()
	r.Keys(reflect.TypeFor[bank.Transaction](), reflect.TypeFor[bank.Transaction]())
	r.Leaf(reflect.TypeFor[money.Money](), undoc.Integer)
	r.Leaf(reflect.TypeFor[epoch.Seconds](), undoc.Integer)

	return r
})

// undocumented is what the package knows of its answers. An enum has every
// value the package has a constant for.
// [RenameCause] is not one of them: it can be a comment, which the spec leaves
// free.
var undocumented = sync.OnceValue(func() *undocopt.Package {
	r := undoc.NewRegistry()
	undocopt.BankModels(r)
	undoc.Enum(r, ProlongWaitDecision)
	undoc.Enum(r, RenameWaitSign, RenameReview, RenameSignRejected, RenameApproved, RenameDeclined, RenameCanceled, RenameExpired, RenameFailed)
	undoc.Enum(r, PermissionRequestReview, PermissionRequestApproved, PermissionRequestPartial, PermissionRequestDeclined)
	undoc.Enum(r, RegistrationDraft, RegistrationWaitSigner, RegistrationWaitSignAs, RegistrationWaitSign, RegistrationNew,
		RegistrationApproved, RegistrationDeclined, RegistrationSignRejected, RegistrationSignExpired, RegistrationCanceled, RegistrationFailed)
	undoc.Enum(r, DocPending, DocSigned, DocCanceled, DocExpired)
	undoc.Enum(r, HashGost, HashDstu256)
	undoc.SensitiveEnum(r, MonoIDPassport, MonoIDForeignPassport, MonoIDCard, MonoIDResidencePermit)
	undoc.SensitiveEnum(r, MonoIDMan, MonoIDWoman)
	// The accounts that the same endpoint gives with other permissions.
	r.Unread(reflect.TypeFor[monoIDWire](), "name", "webHookUrl", "permissions", "accounts", "jars", "managedClients", "isAdult")
	r.Leaf(reflect.TypeFor[time.Time](), undoc.String)
	r.Keys(reflect.TypeFor[statement.Page](), reflect.TypeFor[[]bank.Transaction]())
	r.Keys(reflect.TypeFor[grantsWire](), reflect.TypeFor[grantsModel]())

	return &undocopt.Package{
		Client: undoc.ClientCorporate, BaseURL: "https://api.monobank.ua", Models: r,
		Requests: map[string]reflect.Type{
			"POST /personal/auth/registration":        reflect.TypeFor[RegistrationRequest](),
			"POST /personal/auth/registration/status": reflect.TypeFor[RegistrationStatusRequest](),
			"POST /personal/auth/registration/cancel": reflect.TypeFor[RegistrationStatusRequest](),
			"POST /personal/auth/request":             reflect.TypeFor[authBody](),
			"POST /personal/corp/update":              reflect.TypeFor[UpdateCompanyRequest](),
			"POST /personal/corp/webhook":             reflect.TypeFor[webhookRequest](),
			"POST /personal/signature/create":         reflect.TypeFor[SignatureCreateRequest](),
			"POST /personal/corp/rename": reflect.TypeFor[struct {
				Name string `json:"name"`
			}](),
			"POST /personal/corp/grants/revoke": reflect.TypeFor[struct {
				RequestID string `json:"requestId"`
			}](),
		},
	}
})

// grantsModel is a [grantsWire] with its rows.
type grantsModel struct {
	Grants     []grantWire `json:"grants"`
	NextCursor string      `json:"nextCursor"`
}

// LogValue and Format mask it as they do a [grantsWire].
func (w grantsModel) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("grants_count", len(w.Grants)))
}

func (w grantsModel) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

// ReadsAs says which type a report gives.
func (*textOrNumber) ReadsAs() reflect.Type { return reflect.TypeFor[string]() }

// ReadsAs says which type a report gives.
func (*lenientTexts) ReadsAs() reflect.Type { return reflect.TypeFor[[]string]() }

// ReadsAs says which type a report gives.
func (*lenientTime) ReadsAs() reflect.Type { return reflect.TypeFor[time.Time]() }

// delivered is a verified statement event for the reports.
func (h *BankRequestHandler) delivered(r *http.Request, body []byte) undoc.Delivery {
	return undoc.Delivery{
		Where: undoc.WebhookStatement, Via: undocopt.Via(h.opts.Keys), Models: eventModels(),
		Header: r.Header, Model: reflect.TypeFor[webhook.Response](), Body: body,
	}
}

// look looks at a verified body for undocumented API behaviour. The
// application gets every body as it came, so nothing else here reads a
// statement event with the SDK's types. A body without one type has no model.
func (h *BankRequestHandler) look(r *http.Request, body []byte) *undoc.Sighting {
	if undoc.Stopped() {
		return nil
	}
	// The key as it is written, and once: encoding/json takes "Type" too.
	root, _ := eventjson.Read(body)
	kind, ok := eventjson.Once(root, "type").(string)
	if !ok {
		return nil
	}
	d := h.delivered(r, body)
	if kind == statementItemType {
		return d.Raw()
	}

	return d.UnknownType(kind, undoc.PassedRawToOnRequest)
}
