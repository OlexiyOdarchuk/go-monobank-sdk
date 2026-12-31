# Changelog

Усі помітні зміни в `go-monobank-sdk` фіксуються в цьому файлі.

Формат — [Keep a Changelog](https://keepachangelog.com/uk/1.1.0/);
версіонування — [SemVer](https://semver.org/lang/uk/).

## [Unreleased]

### Added

- `relay.ErrStateFileInUse` — файл стану relay зайнятий іншим процесом або може бути зайнятий (#708),
  див. «Changed».
- **`monobank.RowError` (#677)** — помилка одного рядка списку, який не вдалося прочитати: `Index` (номер
  від 0 у своєму списку) і `Err`. `errors.As` знаходить її, лише коли бракує тільки таких рядків; див.
  «Changed».
- **`monobank.MayHaveBeenDone(err)` (#676).** `true`, коли виклик, що щось змінює, банк міг виконати,
  попри помилку: відповідь загубилася, не встигла чи непридатна, 408 або 5xx. Також коли остання
  відповідь — звичайна відмова 4xx, а попередня спроба могла виконатися. Досі про це казав лише текст
  помилки. Працює з помилками всіх пакетів, також обгорнутими й обʼєднаними через `errors.Join`; для
  читань — `false`, разом із `NotSent` `true` не буває ніколи. Для `relay.AdoptExisting` — `true`, коли
  текст помилки каже, що результат невідомий (#702).
- `corporate.Settings.HasPermission` — чи було у відповіді `GetSettings` поле `permission`: так
  відсутнє чи `null` відрізняється від «дозволів немає». `Settings` без назв полів у коді перестане
  компілюватися (#666).
- `bank.ErrStatementRowsUnreadable` — помилка виписки, частину рядків якої не вдалося прочитати
  (#666), див. «Fixed».
- **`monobanktest.NewPersonalWebhookSigner` (#670)** підписує вебхуки персонального й корпоративного
  API, як банк (`X-Sign`, `X-Key-Id`), для тестів `webhook.NewHandler` і
  `corporate.NewBankRequestHandler`. Публічний ключ віддає `Server.WithPersonalWebhookKey` або сам
  підписувач як `Keys`.
- **`WaitForHandlers(ctx)` у `webhook.Handler`, `acquiring.WebhookHandler`,
  `corporate.BankRequestHandler`, `corporate.SignatureCallbackHandler`,
  `installment.CallbackHandler` і `business.WebhookHandler` (#631)** чекає, доки завершаться події, що вже обробляються. По HTTP/2 `http.Server.Shutdown` не чекає
  на подію, з’єднання якої банк закрив. Викликайте його після `http.Server.Shutdown`; relay, як і
  раніше, зупиняйте першим (`Relay.Shutdown`).
- **`monobank.NotSent(err)` (#601).** `true`, лише коли запит точно не дійшов до банку: SDK
  відмовив йому сам, не дочекався черги в лімітері або не зміг зʼєднатися (останнє відомо лише зі
  стандартним транспортом). Працює з помилками всіх пакетів, також `jar` та `installment`.

- **Поле `APIError.TraceID` і методи `APIError.IsEdgeBlock` та `IsVPNBlocked` (#600).** `TraceID` —
  заголовок `Trace-Id` відповіді, для звернення до підтримки банку. Методи впізнають блокування
  адреси на межі мережі банку (403 зі сторінкою замість JSON) і відмову `VPN_BLOCKED`. `APIError` без
  назв полів у коді перестане компілюватися.
- `DedupToken` в опціях `webhook.Handler`, `acquiring.WebhookHandler`,
  `corporate.BankRequestHandler`, `installment.CallbackHandler` і `business.WebhookHandler` та
  інтерфейс `TokenDeduper` у `webhook`, `acquiring`, `installment` і `business`: це
  `DedupClaim`, де `Claim` повертає токен, а `Complete` і `Release` отримують його назад. Так
  сховище не закриє й не звільнить ключ, оренда якого минула і який уже взяла інша репліка.
  `MemoryDeduper` реалізує цей інтерфейс; наявні дедуплікатори працюють як раніше (#605).

- `acquiring`: помилка `ErrInvalidRequest`, константи `POSLanguageUkrainian`,
  `POSLanguageEnglish`, `QRAmountMerchant`, `QRAmountClient`, `QRAmountFixed` (#603).
- `corporate.Client.GrantsIter` читає всі чинні доступи й тримається 10 запитів на хвилину
  разом із повторами; повторений банком курсор завершує його помилкою
  `ErrGrantCursorRepeated`. Власним реалізаціям інтерфейсу `corporate.API` і мокам треба
  додати метод `GrantsIter` (#596).
- `corporate.SignatureStatusResponse.IsSigned` та `IsFinished`. **Увага:** `IsSigned` дає `false`,
  якщо підписант у списку не має `tin` чи `signature` (#695). `corporate.KeyReasonOf` з типом
  `KeyReason` називає причину 403 (`KeyReasonUnknown`, `KeyReasonNotActive`,
  `KeyReasonInvalidSign`) (#596).
- `corporate` читає `inn` (`MonoID`) і `tin` підписанта також як число; `auth.Corp` маскується у
  `fmt` і `slog`, як інші типи (#596).

- **`openbanking`: виписка всіма сторінками й зручніші відповіді (#590).** Інтерфейс `API` не
  змінився.
  - `Client.TransactionsAll` — ітератор за всіма сторінками виписки; курсор, що повторився, —
    помилка `ErrRepeatedPage`.
  - Поля `SCAApproach` у `CreatePaymentResponse` і `StartAuthorisationResponse` та `Location` у
    `CreateConsentResponse` і `StartAuthorisationResponse` — із заголовків відповіді; у JSON їх
    нема.
  - `NewSandbox` — клієнт для заявок на тестовий сертифікат.
  - `ConsentStatus.IsValid` і `IsFinal`; `Amount.Money` — точна сума в `money.Money` або
    `false`.

- `openbanking.AcceptedError` і `openbanking.ErrUnreadablePageLink` (#589), див. «Changed».
- `openbanking.ErrUnreadableRow` — рядок списку, якого немає в результаті (#672), див. «Changed».

- `bank.Rates.Pair` знаходить рядок курсу пари; `bank.Jar.HasBalance` показує, чи був у відповіді
  баланс банки; `personal.ErrInvalidReceiver` і `personal.ErrInvalidPurpose` (#593).

- `installment.WithRetry` змінює або вимикає (`WithRetry(1, 0, 0)`) повтори викликів, що
  читають; `installment.APIError` має поля `RetryAfter` (пауза, про яку просить банк) і
  `Route` (шлях виклику). Якщо ви створюєте `APIError` без назв полів, додайте назви (#583).

- `installment.OrderStateInfo.IsWaitingForStoreConfirm` — чи замовлення у стані
  `IN_PROCESS/WAITING_FOR_STORE_CONFIRM`; `installment.ErrInvalidBaseURL` і
  `installment.ErrInvalidStoreID` — помилки `New` про хибні налаштування (#582).
- `installment.OrderStateInfo.IsPaid` — чи покупка відбулася: `SUCCESS` із `ACTIVE` або `DONE`. Самого
  `SUCCESS` замало: його має й повернуте замовлення (#672).
- `installment.ErrInvalidResultCallback` — адреса для callback-а, на яку SDK не дає його надсилати;
  `installment.WithInsecureResultCallback` дозволяє в ній `http` для розробки (#672).
- `installment.APIError` і `jar.APIError` за статусом відповідають помилкам кореневого пакета:
  `monobank.ErrUnauthorized`, `ErrForbidden`, `ErrNotFound`, `ErrTooManyRequests` (#672).

- **Увага: `corporate.BankRequestHandler` дедуплікує за замовчуванням (#604).** Повтор
  отримує 200 без `OnRequest`. Ключ — `bank-request|` і `statementItem.id`, як радить
  специфікація, а без нього хеш тіла; через префікс одне сховище може служити й
  `webhook.Handler`. Нові поля `BankRequestOptions`: `Dedup`, `DedupContext`, `DedupClaim` (типи з
  пакета `webhook`) і `NoDedup`, що вимикає дедуплікацію; більше ніж одне з них — помилка
  `corporate.ErrDedupConflict`. Без власного сховища ключі живуть у пам'яті процесу.
- `corporate.SignatureCallbackHandler` (`NewSignatureCallbackHandler`,
  `SignatureCallbackOptions`) приймає сповіщення monoКЕП, які банк надсилає на `callbackUrl`,
  на окремому маршруті й передає в `OnRequestID` лише неперевірений `requestId` (#321).
  Специфікація (v261113) не згадує підпису; співробітники monobank написали в чаті
  розробників 2026-12-14, що сповіщення не має `X-Key-Id` і `X-Sign`. Стан власних запитів
  читайте через `SignatureStatus`; сповіщення може й не надійти, тож опитуйте стан і без
  нього. `EventTimeout` (0 означає 30 с) обмежує `OnRequestID`, `BodyTimeout` (0 означає
  10 с, після нього 408) читання тіла, `MaxBodyBytes`
  (`DefaultSignatureCallbackMaxBodyBytes`, 1 МіБ) його розмір. Без `OnRequestID` конструктор
  повертає `ErrNilOnRequestID`. `BankRequestHandler` і далі вимагає підпису.

- **`webhook.Options.OnPayment`: кінцевий стан платежу (#604).** За специфікацією банк
  надсилає його на вебхук токена, коли платіж створено без `callbackUrl`; раніше таке тіло
  потрапляло в `OnUnknownType`. Чи підписаний цей запит, специфікація не каже: без дійсного
  `X-Sign` відповідь 401, як і для решти.
- **`acquiring.WebhookHandlerOptions.OnUnparsed` (#604)** отримує підписаний стан інвойсу,
  який SDK не може прочитати (`acquiring.UnparsedWebhook`: тіло, причина й готовий звіт). Без
  цієї функції відповідь 400, а `OnError` отримує `acquiring.ErrWebhookUnparsed`.

- `jar.ParseShareLink` дістає короткий id з посилання на банку (#594):
  `https://send.monobank.ua/jar/<id>` або старішого без `/jar/`, зі схемою чи без неї, з
  параметрами чи без них. Усе інше — `jar.ErrInvalidShareLink`.
- Нові поля `jar` (#594): `Info.Description`, `Info.Closed` і `Info.HasClosed`, за яким видно, чи
  відомо, що банку закрито; `SendInfo.OwnerName`, `SendInfo.Currency` і `SendInfo.HasJarAmount`,
  за яким відсутній `jarAmount` відрізняється від нуля. У логах опис та імʼя власника
  замасковано. Якщо ви створюєте `Info` чи `SendInfo` без назв полів, додайте назви.
- `currency` знає коди, вилучені з ISO 4217 від 2017 року, які лишилися в старих виписках
  (#594): `BYR`, `MRO`, `STD`, `VEF`, `CUC`, `HRK`, `SLL`, `ZWL`, `BGN`. `ANG` читається як 532, номер
  його наступника `XCG`, тож друкується як `XCG`.

- `installment.ErrInvalidDate`: дата в `installment.DailyReport`, що не є справжньою датою у
  формі `YYYY-MM-DD` (#497).

- `acquiring.ClassifyChargeWithPaid` і `acquiring.HealthAwaitingFirstPayment` (#515)
  враховують кількість успішних списань для рішення про доступ. Відповідь без `summary`
  декодується як 0 оплат, тож результат — `HealthAwaitingFirstPayment`; `totalPaid`, не більший
  за нуль, означає, що оплат не було.

- Методи `LogValue` і `Format` для `monobank.Client`, `jar.Client`,
  `personal.Client`, `corporate.Client`, `business.Client`, `acquiring.Client`,
  `openbanking.Client` і `bank.Client` показують тип і замасковані базові
  адреси, `acquiring` також режим. Токени, ключі та User-Agent приховано (#523).

- **Списки з персональними даними маскують себе у `fmt` самі (#505).** Метод `Format` отримали:
  `bank.Accounts`, `bank.Jars`, `bank.ManagedClients`, `bank.Transactions`, `business.Accounts`,
  `business.Contacts`, `business.SalaryRecipients`, `business.StatementItems`,
  `business.BatchAttributes`, `business.BatchEmployees`, `business.FailedEmployees`,
  `business.SalaryRegistryRecipients`, `business.SalaryRegistryRecipientErrors`,
  `openbanking.AccountList`, `openbanking.TransactionList`, `personal.PaymentLegs` (`LogValue`
  вони вже мали). Маска тепер діє з `%s` і `%q` й тоді, коли вказівник на список лежить у
  структурі, зрізі чи map. JSON не змінився.

- **`installment`, `openbanking`, `corporate`: решту персональних даних і посилань замасковано
  в логах і `fmt` (#464).** Методи `LogValue` і `Format` отримали: `installment.Product`,
  `installment.CreateQRCartRequest`, `installment.FinancialCompanyMerchantInfo`,
  `installment.Bank`, `openbanking.ConsentLinks`, `openbanking.AuthorisationLinks`,
  `openbanking.PaymentLinks`, `openbanking.AccountReportLinks`,
  `openbanking.CreateConsentResponse`, `openbanking.CreatePaymentResponse`,
  `openbanking.CardTransactionDetails`, `openbanking.CertificateStatusResponse`,
  `corporate.AuthOptions`. У `slog` та з кожним дієсловом `fmt`, що форматує значення, видно
  id, суми, статуси й дати; від назв товарів, магазину й торгової точки, сертифіката, причини
  відмови та посилань `openbanking` лишається ознака, що їх задано (`name_set:true`), від
  списків товарів і `SendIDs` — кількість, від `ResultCallback` — схема й хост, ЄДРПОУ — `***`,
  IBAN — країна й останні 4 символи, `BankExecutive` — перша літера. Якщо ви показували такі
  значення через `%v`, беріть потрібні поля напряму. JSON не змінився.

- **`monobank.WithUserAgentPrefix` (#501).** Опція спільного клієнта, що додає частину
  застосунку перед `User-Agent` SDK: `acme/1.2.3 go-monobank-sdk/…`, за тими самими правилами,
  що й у `jar` та `installment`. Порожнє значення або значення не лише з видимих символів ASCII
  і пробілів відхиляється: `New` не повертає помилки, тож кожен виклик повертає
  `ErrInvalidUserAgent`, нічого не надсилаючи. `WithUserAgent`, як і раніше, замінює заголовок
  цілком. Нові експортовані імена: `monobank.WithUserAgentPrefix`,
  `monobank.ErrInvalidUserAgent`.

- **`jar` і `installment`: опція `WithUserAgentPrefix` (#485).** Додає частину застосунку перед
  `User-Agent` SDK: `acme/1.2.3 go-monobank-sdk/…`. Нові експортовані імена:
  `jar.WithUserAgentPrefix`, `jar.ErrInvalidUserAgent`, `installment.WithUserAgentPrefix`,
  `installment.ErrInvalidUserAgent`. Докладніше — у розділі Changed.

- `corporate.Client.Grants` повертає сторінку чинних доступів компанії з курсором.
  На останній сторінці `NextCursor` дорівнює `nil`, навіть якщо банк надіслав порожній
  рядок. `GrantedAt` і `ExpiresAt` мають типи `time.Time` і `*time.Time`.
  `GrantedAt` нульовий, якщо банк не надіслав дати або її не вдалося прочитати;
  безстроковим доступ робить лише `"expiresAt": null` (`ExpiresAt` дорівнює `nil`). Якщо поля
  немає або воно не є RFC 3339, сторінка читається далі, а `ExpiresAt` вказує на нульовий час
  (доступ читається як завершений, а не безстроковий); текст банку лежить у новому полі
  `ExpiresAtText`, порожньому, коли поля не було (#596, #625). У решті полів рядка число читається
  як текст, а значення іншого типу лишається порожнім. Рядок, що не є об'єктом, зокрема `null`, не потрапляє на сторінку, а разом із нею повертається
  `ErrGrantsUnreadable`; `GrantsIter` повідомляє про це й читає далі. Відповідь без
  `grants` є помилкою, що обгортає `monobank.ErrEmptyResponse`.
  Власним реалізаціям інтерфейсу `corporate.API` і мокам треба додати метод `Grants`.

- `corporate.Client.MonoID` читає окрему відповідь для права `d`. `MonoIDInfo`
  приховує всі поля у `fmt` та `slog`. Якщо у відповіді немає жодного поля monoID
  (сам `clientId` не рахується), метод повертає нову помилку `corporate.ErrNoMonoIDData`:
  перевірте права доступу. Реалізаціям `corporate.API`
  і мокам треба додати метод `MonoID`.

- **`acquiring`: персональні дані й посилання замасковано в логах і `fmt` (#463).** Методи
  `LogValue` і `Format` отримали: `MerchantPaymInfo`, `SyncMerchantPaymInfo`, `BasketItem`,
  `CancelItem`, `Basket`, `CreateInvoiceRequest`, `CreateInvoiceResponse`, `PaymentInfo`,
  `CancelOp`, `CancelRequest`, `PartialCancelRequest`, `FinalizeRequest`,
  `PartialFinalizeRequest`, `PaymentDirectResponse`, `FiscalCheck`, `FiscalChecksResponse`,
  `ReceiptResponse`, `MerchantDetails`, `Employee`, `EmployeeList`, `Submerchant`,
  `SubmerchantList`, `SplitReceiver`, `SplitReceiverListResponse`, `SplitReceiverDetails`,
  `QR`, `QRList`, `SubscriptionWebHookURLs`, `SubscriptionCreateRequest`,
  `SubscriptionCreateResponse`, `StatementInvoice`, `StatementRefund`, `StatementResponse`,
  `Reconciliation`, `WalletResponse`, `T2PPaymentStatusResponse`, `MonoPayKey`,
  `MonoPayKeyImportRequest`, `MonoPayKeyListResponse`. У `slog` та з кожним дієсловом `fmt`,
  що форматує значення, видно id, суми, статуси й валюти; імена, ЄДРПОУ, IBAN і маски карток
  — `***`; від текстів замовлення, назв товарів і файлів лишається ознака, що їх задано
  (`referenceSet:true`), від email, `metadata` і списків — кількість, від посилань — схема й
  хост. Якщо ви показували такі значення користувачеві через `%v`, беріть потрібні поля
  напряму. JSON не змінився.

- **`webhook/relay`: програма може сама забирати події, `GET /relay/v1/events/next` (#461).**
  Програма, яка не приймає з'єднань, питає relay власним relay-ключем
  `?after=<курсор>&wait=<0..25>` і отримує одну подію такою, як її надіслав банк (тіло байт
  у байт, `X-Sign`, `X-Key-Id`), або `204`, якщо за `wait` секунд нічого не надійшло. Курсор
  `<епоха>.<номер>` приходить у `X-Mono-Relay-Cursor`; наступний запит із ним в `after`
  підтверджує події, тож доставка щонайменше одна. Події чекають у пам'яті, до 1024 на ключ
  і до `APIOptions.MaxPullBytes` (нове поле, 64 МіБ) на всі ключі; про відкинуті повідомляє
  `OnError`. Другий одночасний запит того самого ключа — `409 PULL_IN_PROGRESS`.
  `GET /relay/v1/info` тепер містить `"features":["pull"]`. Протокол спільний з monobank-rs.
  Новий метод `Relay.CheckMaxBody` викликає лише сам SDK.

- У `personal.PaymentCreateRequest` додано необов’язкове поле `Account` для вибору
  рахунку списання. Без нього вибір залишається за банком. Додано `PaymentCardWhite`
  і `PaymentCardFOP`. Якщо в літералі структури поля задано позиційно, вкажіть їхні назви.

- **`openbanking`: `TransactionStatus.IsFinal`, `TransactionStatus.IsDebited` і `SCAStatus.IsFinal` (#427).**
  `TransactionStatus.IsFinal()` каже, коли припинити опитувати платіж (`ACSC`, `ACCC`,
  `RJCT`, `CANC`), `IsDebited()` — чи списано кошти з рахунку платника (`ACSC`, `ACCC`);
  `SCAStatus.IsFinal()` так само каже, коли припинити опитувати авторизацію (`finalised`,
  `failed`). Невідоме значення дає `false`. Опитування, що чекало саме `ACCC`, варто
  перевести на `IsFinal`. Також нове ім'я `openbanking.ErrInvalidRequest`: помилка перевірок,
  описаних у розділі Changed. Інтерфейс `API` не змінено.

- **`installment` перевіряє QR-кошик і товари в `CreateOrder` та QR-кошику до надсилання
  (#440).**
  `CreateQRCartWithResponse` і `CreateQRCart` відхиляють `StoreOrderID`, що не є UUID із
  дефісами (8-4-4-4-12 шістнадцяткових цифр у будь-якому регістрі; нульовий UUID теж
  відхиляється), порожній або з самих пробілів `ResultCallback` і такий самий `QRID`
  (раніше лише порожній рядок; `CancelQRCart` так само). Ці два методи й `CreateOrder`
  відхиляють запит без товарів і товар, назва якого порожня, з самих пробілів або довша за
  500 символів (у символах, не байтах). Запит не надсилається, помилка не повторює значення.
  Нові експортовані імена: `ErrInvalidStoreOrderID`, `ErrEmptyResultCallback`,
  `ErrEmptyProducts`, `ErrInvalidProductName`; для `QRID` лишається `ErrEmptyQRID`. Раніше
  такі запити йшли до банку. Якщо виклик тепер відхиляється: для кожного кошика створюйте
  новий UUID, наприклад `uuid.NewString()` з `github.com/google/uuid`, а власний номер
  замовлення зберігайте поруч із ним у себе; передавайте адресу для callback, хоча б один
  товар і назву до 500 символів. `StoreOrderID` у `CreateOrder` лишається довільним рядком
  (1–64 символи, див. #447 у розділі Changed).

- **`personal.Client.SetWebHookWithFilter`: вебхук із фільтром для relay (#404).** Новий
  метод `SetWebHookWithFilter(ctx, uri, filter json.RawMessage) error` надсилає
  `{"webHookUrl": uri, "filter": filter}` на `POST /personal/webhook`, у тій формі, яку
  читає `webhook/relay` (протокол `relay/1`, спільний з monobank-rs). Фільтр SDK не читає:
  його ви пишете самі або маршалите `relay.Filter`; хибний відхиляє relay (`400
  BAD_FILTER`, `403 OUT_OF_SCOPE`), і відповідь приходить як `*monobank.APIError` з кодом
  в `ErrorCode` (relay відповідає `{"errCode", "errText"}`; текст — в `ErrorDescription`). Адреса
  перевіряється першою і так само, як у `SetWebHook`. Порожній, з самих пробілів чи `null`
  фільтр, а також текст, що не є JSON, дає `ErrInvalidWebHook`, запит не надсилається: для
  запиту без фільтра є `SetWebHook`. `SetWebHook` для тієї самої адреси лишає фільтр, який
  relay уже має; щоб знову отримувати все, надішліть `{}`. Сам банк поля `filter` не знає і
  ігнорує його або відхиляє, тож метод призначено для базового URL relay. Запит той самий, що в `SetWebHook`: `POST` без
  ключа ідемпотентності, який клієнт надсилає один раз і повторює лише з
  `WithUnsafeRetries`. **Інтерфейс `personal.API` отримав метод `SetWebHookWithFilter`:
  власні реалізації й моки мають його додати.** Нових помилок немає. Приклад є в документації
  пакета `webhook/relay`.

- **`openbanking.AccountReport.Pending`: непроведені рядки виписки (#400).** Нове
  експортоване поле того самого типу, що й `Booked`. Його заповнює список `pending`
  у відповіді на `Transactions` з `BookingPending` чи `BookingBoth`; раніше ці рядки мовчки
  губилися. У схемі відповіді специфікація описує лише `booked`, хоча `bookingStatus`
  приймає `pending` і `both`, тож назву списку взято зі стандарту Berlin Group. На живому банку
  не перевірено, і порожній список не доводить, що таких рядків немає.
  У логах видно лише кількість рядків. Літерали `AccountReport` без назв полів треба
  доповнити.

- **`corporate.Register` перевіряє межі заявки зі специфікації до надсилання (#353).**
  `name` довше за 200 символів, `description` довше за 94, `contactPerson` довше за 100
  (у символах, не байтах) і `phone`, що не складається з 10 чи 12 цифр ASCII, без плюса
  й пробілів, метод відхиляє новою помилкою `corporate.ErrInvalidRegistration`; запит не
  надсилається, помилка називає поле, а не значення. Порядок перевірок: `nil`
  (`ErrNilRequest`), логотип (`ErrLogoTooLarge`, `ErrLogoWrongType`), потім поля. Порожні
  `name` і `contactPerson`, унікальність назви та `email` залишено банку. Раніше SDK цього
  не перевіряв. Нове експортоване ім'я: `ErrInvalidRegistration`.

- **`business`: межі зарплатних контактів перевірено до надсилання (#353).**
  `Contacts` і `SearchContacts` не надсилають `limit` більший за 500, а `SearchContacts`
  і `SearchContactsAll` — непорожній `query` коротший за 3 символи (у символах, не байтах).
  Поза межами метод повертає наявну `business.ErrInvalidRequest`, запит не
  надсилається; помилка називає поле, а не значення. `ContactsAll` і `SearchContactsAll`
  більший розмір сторінки не відхиляють, а надсилають як 500, як `StatementAll`. Порожній
  `query` і `limit` 0 чи менший, як і раніше, у запит не потрапляють. Нових експортованих
  імен немає. Раніше такі значення доходили до банку як є.

- **`business`: ще кілька меж зі специфікації перевіряються до надсилання (#360).**
  `Contacts` і `SearchContacts` відхиляють від'ємний `offset` (раніше його мовчки не
  надсилали), `Statement` — `limit` більший за 500, `PreparePayment` — непорожній
  `Idempotency-Key` не з 3–256 символів (у символах, не байтах; порожній, як і раніше,
  дає `ErrIdempotencyKeyRequired`), `ContactByID`, `DeleteContact` і
  `DeleteContactsBatch` — id, що не є UUID (36 символів, hex у будь-якому регістрі,
  дефіси на своїх місцях). Поза межами метод повертає наявну `business.ErrInvalidRequest`,
  запит не надсилається; помилка називає поле (для списку id ще й номер елемента з 1),
  а не значення. Код, що передавав у ці виклики id не у форматі UUID, тепер отримає
  помилку. Порожній список у `DeleteContactsBatch` і далі дає `ErrNilRequest`;
  `StatementAll` більший розмір сторінки, як і раніше, надсилає як 500. Для
  `corporate.Register` лише доповнено документацію: `Pubkey` і формат `Email` не
  перевіряються. Нових експортованих імен немає. Решта таких значень раніше доходила до
  банку як є.

- **`business`: ключ і id зарплатних реєстрів мають бути UUID, це перевіряється до надсилання (#375).**
  `CreateSalaryRegistry` і `SubmitSalaryRegistryBatch` відхиляють непорожній
  `Idempotency-Key`, що не є UUID, `SalaryRegistryStatus` — `id`, що не є UUID (порожній
  теж), `SearchSalaryRegistryRecipients` — непорожній `RegistryID`, що не є UUID (36
  символів, hex у будь-якому регістрі, дефіси на своїх місцях; версію не перевіряють).
  Поза форматом метод повертає наявну `business.ErrInvalidRequest`, запит не надсилається;
  помилка називає поле, а не значення. Порядок для двох викликів із ключем: `nil`
  (`ErrNilRequest`), порожній ключ (`ErrIdempotencyKeyRequired`, як і раніше), формат
  ключа, далі решта полів. Код, що передавав у ці виклики ключ чи id не у форматі UUID,
  тепер отримає помилку; ключ від `business.NewIdempotencyKey` підходить. Нових
  експортованих імен немає, інтерфейс `API` не змінено. Раніше такі значення доходили до
  банку як є. Виклики, розпочаті до оновлення з ключем не у форматі UUID, треба завершити
  або звірити до оновлення: після нього повтор із тим самим ключем відхиляється локально, а
  новий ключ означає нову операцію (захист від дубліката банк обіцяє лише для запиту з тим
  самим ключем).

- У `acquiring` дати підписок, скасування POS та ключів MonoPay можна читати як
  `time.Time` (#426). Нові методи:
  - `MonoPayKey.ExpiresAtTime`, `MonoPayKeyImportRequest.ExpiresAtTime`;
  - `POSTransactionCancelStatusResponse.CreateTimeParsed` і `ModifyTimeParsed`;
  - `SubscriptionStatusResponse.StartDateTime`, `EndDateTime` і `NextChargeDateTime`;
  - `SubscriptionPayment.ChargedAtTime`;
  - `SubscriptionListItem.StartDateTime`, `CreatedTime`, `NextChargeDateTime` і
    `EndDateTime`.

  Самі поля лишаються рядками. Приймається лише RFC 3339: порожній або некоректний рядок,
  зокрема без часової зони, дає помилку.

- **`acquiring`: підпис замовлення для кнопки monopay (#306).** `SignMonoPayOrder`
  приймає приватний ключ P-256, `requestId` і JSON замовлення та повертає
  `MonoPaySignedOrder` з полями `signature`, `requestId` і `payloadBase64` для
  `window.MonoPay.init`. Підписуються й кодуються ті самі байти, без змін.
  `ParseMonoPayPrivateKey` читає ключ із PEM (SEC 1 або PKCS#8), зокрема з файлу
  `openssl ecparam -genkey`, де перед ключем є блок `EC PARAMETERS`. Якщо в ключі
  записано й публічний ключ, він має відповідати приватному, інакше функція повертає
  `ErrInvalidMonoPayKey` (#364); те саме стосується окремого поля публічного ключа в
  PKCS#8 версії 2 (#369). Ключ без публічного приймається. Функція нова в цьому
  випуску, тож наявний код це не зачіпає. Нові помилки:
  `ErrInvalidMonoPayKey`, `ErrInvalidMonoPayPayload`, `ErrInvalidMonoPayRequestID`.
  У логах і `fmt` підпис і замовлення приховано. На живому банку підпис не перевірено.

- **`business.PreparePayment` перевіряє межі зі специфікації до надсилання (#299).**
  Поле поза межами дає нову помилку `business.ErrInvalidRequest` з назвою поля,
  запит не надсилається. У символах, не байтах: `destination` 6–420, `payCode` рівно 3,
  `additionalInfo` 6–130 без розриву рядка, `externalReference` 3–256,
  `ultimateDebit.name` 3–240; `amount` від 1 до 10000000000 мінімальних одиниць.
  Незаповнені `payCode`, `additionalInfo`, `externalReference` та `ultimateDebit` не
  перевіряються.

- **`business`: суму отримувача зарплатного реєстру і кількість співробітників у розрахункових листах перевірено до надсилання (#324).**
  `CreateSalaryRegistry` і `SubmitSalaryRegistryBatch` перевіряють `amount` кожного отримувача:
  від 1 до 10000000000 мінімальних одиниць. `UploadPayslips` перевіряє, що співробітників від 1 до 1000.
  Поза межами метод повертає наявну `business.ErrInvalidRequest`, запит не надсилається.
  Помилка називає поле і номер отримувача (з 1), а не значення. Нових експортованих
  імен немає. Раніше SDK цього не перевіряв. Для `SubmitSalaryRegistryBatch` порожній
  чи завеликий пакет, як і раніше, дає `ErrBatchSize`.

- **`business`: решту меж розрахункових листів перевірено до надсилання (#348).**
  `UploadPayslips` перевіряє `period` (формат `YYYY-MM`), `identification` співробітника
  (від 1 до 50 символів, не байтів), що в співробітника є хоча б один атрибут, що
  `attributeName` не порожній і `sortOrder` не менший за 0. `DeletePayslips` перевіряє
  `period` і що є хоча б одна ідентифікація. `ImportStatus`, `DeleteImport`,
  `SendPayslipsToMobile` і `PayslipPDF` перевіряють `period` так само. Поза межами метод
  повертає наявну `business.ErrInvalidRequest`, запит не надсилається; помилка
  називає поле та номери співробітника й атрибута (з 1), а не значення. Нових
  експортованих імен немає. Раніше такі значення доходили до банку. Не перевіряються
  (у godoc це зазначено): повне призначення платежу в межах 420 символів і ІПН разом із
  документом, бо специфікація описує для них помилку рядка, а не відхилений запит; та
  100 000 одержувачів у відомості, бо SDK не веде стану між викликами.

- **`auth`: константи для решти прав зі специфікації corporate (#319).**
  `PermAccountList` (`S`), `PermFOPList` (`F`), `PermJar` (`j`), `PermAdult` (`A`) і
  `PermMonoID` (`d`) доповнюють `PermSt`, `PermPI` і `PermFOP`. Раніше ці літери
  доводилося писати як `Permission("S")`. `i`, `m` і `c` специфікація згадує, але не
  визначає, тож констант для них немає.

- **`business`: константи для кодів помилок зі специфікації corp-api (#318).**
  `ErrCodeWebhookTokenUnauthorized`, `ErrCodeWebhookTokenInvalidResponse`,
  `ErrCodeWebhookTokenUnreachable` (їх повертає `SaveWebhook`),
  `ErrCodeRegistryIdentifierRequired`, `ErrCodeRecipientIdentifierRequired`,
  `ErrCodeIncorrectRecipientIdentifiers`, `ErrCodeIncompleteDocument`,
  `ErrCodeRegistryNotFound`, `ErrCodeRecipientNotFound` і `ErrCodeRegistryNotProcessed`
  (їх повертає `SearchSalaryRegistryRecipients`) порівнюються з `APIError.ErrorCode`,
  як `ErrCodeSalaryAdditionalPurposeNotSupported`. Документація `SaveWebhook`
  називає свої коди `WEBHOOK_TOKEN_*`.

- **`business`: константи для кодів `VALIDATION_ERROR` і `BAD_REQUEST` (#354).**
  `ErrCodeValidationError` і `ErrCodeBadRequest` порівнюються з `APIError.ErrorCode`,
  як решта `ErrCode*`. Специфікація друкує обидва коди у відповідях 400 для
  `SaveWebhook` і `SearchSalaryRegistryRecipients`. Це загальні слова, їх
  використовують також інші сервіси, тож порівнюйте їх із помилкою саме цих викликів.

- **`installment` перевіряє мінімальні суми зі специфікації до надсилання (#300).**
  `CreateOrder` не надсилає `total_sum` менше 1 грн, `ReturnOrder` — `sum` менше 1 грн,
  `CreateOrder`, `CreateQRCartWithResponse` і `CreateQRCart` — товар із `count` менше 1
  чи `sum` менше 0,01 грн. Нова помилка `installment.ErrBelowMinimum` називає поле.
  Для `total_sum` схема специфікації дає мінімум 2 грн, а її текст 1 грн, тож суму від
  1 до 1,99 грн SDK надсилає, рішення за банком.

- **`webhook/relay`: реєстрація цілей через HTTP API (#183).** Клієнт SDK з базовою
  адресою relay і relay-ключем ставить, читає й прибирає свій вебхук, як у банку:
  `POST /personal/webhook` (з необов'язковим `filter`) і `GET /personal/client-info`.
  `GET`/`POST /relay/v1/targets`, `PATCH`/`DELETE /relay/v1/targets/<id>` — перелік, фільтр,
  пауза, видалення. Перед збереженням ціль має відповісти `200` на `GET` за 5 с, адреси
  перевіряються на кожному з'єднанні. Нові коди: `403 OUT_OF_SCOPE`, `409 KEY_FULL`,
  `409 TOO_MANY_TARGETS`, `422 TARGET_CHECK_FAILED`, `422 TARGET_ADDRESS_FORBIDDEN`.
  Перевірочних `GET` — один одночасно й 10 за хвилину на ключ, 16 одночасно на весь
  relay, понад це `429` з `Retry-After`. Ціль, яка не приймає події
  добу (`APIOptions.FailureTTL`), видаляється; цілі відкликаного чи простроченого ключа —
  теж. Усього цілей не більше за `APIOptions.MaxTargets` (256). `Relay.AdoptExisting`
  додає наявний вебхук банку як ціль і ставить relay на його місце,
  `Relay.BankWebhookPointsHere` перевіряє, чи банк надсилає події на relay.
  Якщо невідомо, чи банк перемкнувся, стара адреса лишається ціллю, а виклик можна
  повторити. Збережена ціль, яку налаштування більше не дозволяють, завантажується на паузі
  з повідомленням в `OnError`. `TargetStatus` має `ID` і `Owner`. Файл стану містить
  повні адреси цілей: зберігайте його як секрет. Після `Shutdown` зміни ключів і цілей повертають
  `webhook.ErrShuttingDown` (`503`), а файл стану більше не записується. З `Options.API`
  потрібне одне з `Owner`, `Accounts` чи `AnyAccount`, інакше `New` повертає `ErrInvalidAccounts`. Приклад: `examples/relay-charity`.

- **`corporate.AuthOptions.DisableDeeplink` (#164).** Якщо встановити `true`,
  `AuthWithOptions` надсилає `X-Use-Deeplink: false`, щоб після надання чи відхилення
  доступу клієнт не повертався до застосунку компанії. Типово заголовок відсутній.

- **`personal` (#249)** — `CreatePayment`, `PaymentStatus` і `CancelPayment`
  для платежів з особистої картки, моделі платежу й частин списання (`PaymentLegs`).
  `CreatePayment` надсилає запит один раз, навіть із `WithUnsafeRetries`; після
  таймауту, 5xx або нечитабельної відповіді виклик можна повторити з тим самим
  `ExternalID`. До надсилання перевіряються сума (`ErrInvalidPaymentAmount`), довжина
  `ExternalID` (`ErrInvalidExternalID`), `CallbackURL` (`ErrInvalidCallback`,
  `ErrInsecureCallback`) і порожній ідентифікатор платежу (`ErrEmptyID`).
  **Несумісна зміна інтерфейсу** — власні реалізації й моки `personal.API` мають
  додати всі три методи. У `monobanktest.Server` додано `WithPaymentCreate`,
  `WithPaymentStatus` і `WithPaymentCancel`.

- **`webhook/relay`: HTTP API relay, ключі та облікові дані (#182).** Нове поле
  `relay.Options.API` (`relay.APIOptions`) і `Relay.APIHandler()`: `GET /relay/v1/info`,
  `GET /relay/v1/whoami`, `GET`/`POST /relay/v1/keys`, `PATCH`/`DELETE /relay/v1/keys/<id>`;
  будь-який шлях `/bank/*` — `404`. Облікові дані в `X-Token`: relay-ключ (`mrk_…`, у стані
  лише його SHA-256), admin-секрет (`relay.NewSecret`, щонайменше 32 символи ASCII, без пробілу
  на початку й у кінці та без керівних символів: заголовок їх не передає) і токен власника
  рахунку,
  лише з `relay.AccountCheck` (перевірка через client-info банку, не частіше ніж раз на 5 с,
  з кешем; токен, який банк прийняв за останні 24 години, цих 5 с не чекає). Після 10
  невдалих облікових даних за хвилину з однієї адреси (IPv6 — за /64) — `429` з
  `Retry-After` для всього, крім чинного relay-ключа; `X-Forwarded-For` читається лише від
  `TrustedProxies`. Ключі в коді: `Relay.IssueKey`, `Keys`, `UpdateKey`, `RevokeKey`; стан у
  `APIOptions.StateFile` (атомарний запис, режим `0600`). Пошкоджений файл стану `New`
  відхиляє: кожне поле обов'язкове, назви точні, повтори, невідомі поля й текст після
  об'єкта — помилка, яка називає поле й номер запису. Client-info банку, у якому поле
  верхнього рівня повторюється або який не є UTF-8, дає `503 BANK_UNAVAILABLE`. Тіла запитів
  читаються так само строго, як фільтр, і не більші за 64 KiB; `name` — до 256 байтів,
  `expiresAt` — не більше за 253402207200 (30 грудня 9999 року, 22:00 UTC), як і в
  monobank-rs; пізніший у файлі стану читається як ця межа. Тіло, що не надійшло повністю,
  бо обірвалося, має хибні chunk-и чи надходило довше за `BodyTimeout`, — `408`.
  `errText` не має префіксів на
  кшталт `relay: bad filter:`; у помилках Go вони є. `DELETE` ключа відповідає `204`, інший
  метод на відомому шляху — `405` з `Allow`, ключ понад `MaxKeys` — `409 TOO_MANY_KEYS`;
  повна таблиця відповідей — у документації пакета. Нові типи й помилки: `Secret`,
  `KeyRequest`, `KeyUpdate`, `KeyInfo`, `IssuedKey`, `ProtocolHeader`,
  `ErrInvalidAPIOptions`, `ErrNoAPI`, `ErrKeyNotFound`, `ErrInvalidKeyRequest`,
  `ErrTooManyKeys`. Адреси цілей: лише `https`, без діапазонів IPv4 з переліку протоколу, з
  IPv6 лише `2000::/3` без службових діапазонів і `64:ff9b::/96`.
- **`jar.PayLink`: посилання на банку з підставленими сумою й коментарем (#173).** `jar.PayLink(jarID, amount, comment)` будує `https://send.monobank.ua/jar/<id>?a=…&t=…` без запиту до банку й повертає `jar.ErrInvalidPayLink` на суму не в гривнях або не більшу за нуль, порожній чи без видимих символів коментар, керівний символ, понад 160 одиниць UTF-16, id не з латинських літер і цифр. Коментар записано байт у байт як `%XX`: сторінка зводить адресу до нижнього регістру, і великі літери зберігаються. Межі суми банки (10–29 999 ₴ на перевірених) не перевіряються, вони свої в кожної банки. Параметри `a` і `t` банк не документує. Поведінка та сама, що в monobank-rs. Банка — для зборів; приймати на неї оплату за товари чи послуги неофіційно, і це регулює НБУ.

- **[Agent Skill для Go](skills/monobank/SKILL.md) (#76).** Додано поради щодо
  інтеграції SDK, пʼять прикладів з тестами й архів `monobank-skill.zip` у релізах.
- **`webhook.Options.OnUnknownEvent` (#604)** отримує подію невідомого типу, як і
  `OnUnknownType`, але може повернути помилку: тоді відповідь 500, і банк повторить доставку.
  Обидві функції разом — помилка `webhook.ErrUnknownTypeConflict`.
- **Пакет `undocumented` з `Configure`** для налаштування звітів про незадокументовану
  поведінку API monobank, а також тип `Report` і `Kind`. `Config.Autoreport` — згода
  застосунку надсилати звіти (лише назви й JSON-типи, без значень) на сервер супровідника
  SDK, щонайбільше 20 на годину; `Config.OnReport` передає звіти вашому коду. За
  замовчуванням нічого не надсилається. Звіти про вебхуки `business` і callback-и `installment` не
  надсилаються ніколи, бо секрет для їх перевірки дає застосунок (#606).
- **Обробники вебхуків `webhook`, `acquiring`, `corporate` (`BankRequestHandler`),
  `installment` і `business` пишуть у лог попередження** про подію з дійсним підписом, яка не
  декодується, має невідомий тип або невідоме значення enum: одне на процес для кожної такої
  поведінки, у `Config.Logger` пакета `undocumented`, а без нього в `slog.Default()`. Відповідь
  банку й виклики ваших функцій не змінилися (#606).
- **Клієнти всіх пакетів пишуть у лог таке саме попередження** про відповідь, яка не декодується,
  має невідоме значення enum, незадокументований статус або не має поля, без якого виклик повертає
  помилку. Результати викликів, помилки, повтори й хуки не змінилися. Про відсутнє поле є лише
  попередження, без звіту. Відповідь з `errCode` — помилка сама, тож про відсутнє чи нечитне
  поле в ній попередження немає. `jar` повідомляє лише про відповідь 200: його API не має
  специфікації (#606).
- **Звіти про нові поля**, яких немає в моделях SDK (`undocumented.NewField`): лише коли задано
  `Config.OnReport` або `Config.Autoreport`, у першій успішній відповіді ендпоінта чи події
  вебхука, а потім не частіше ніж раз на годину. Звіт має місце й JSON-тип, без назви поля. Тест
  із `monobanktest.CaptureReports` отримає такий звіт, якщо в його тілі є зайвий ключ (#606).
- `monobanktest.CaptureReports` передає тесту звіти про незадокументовану поведінку й нічого
  не надсилає (#606).
- `laravelmonobank` тепер вимагає Laravel Go v0.7.0. Мінорна версія модуля відповідає версії фреймворку.

- **`laravelmonobank`: пакет для [Laravel Go](https://github.com/laravel/go-framework),
  окремий модуль `github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank` (Go 1.27).**
  `laravelmonobank.New()` у `laravel.Options.Packages` створює клієнти з
  `MONOBANK_PERSONAL_TOKEN`, `MONOBANK_ACQUIRING_TOKEN` або
  `MONOBANK_ACQUIRING_TEST_TOKEN` (клієнт у `acquiring.ModeTest`),
  `MONOBANK_BUSINESS_TOKEN` і пари `MONOBANK_INSTALLMENT_STORE_ID` та
  `MONOBANK_INSTALLMENT_SECRET`, монтує вебхуки personal і еквайрингу поза CSRF
  на адресах із секретом (`MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET`,
  `MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET`), перевіряє змінні на старті й
  відповідає 502 на помилку банку. Кореневий модуль Laravel Go не імпортує й далі
  збирається на Go 1.26.
- **Опція `BodyTimeout` обмежує читання тіла вебхуків, callback, запитів токена та API
  relay (#521).** Нуль означає типові 10 с, від’ємне значення вимикає власну межу.
  Дедлайн, який встановив middleware, обробник замінює. Так само й на маршрутах
  `laravelmonobank`: тіло там читає сам обробник ще до розбору в Laravel, тож підписане тіло, яке
  не є правильним JSON, потрапляє в `OnUnparsed` (#646). `SERVER_BODY_TIMEOUT` Laravel діє теж.

- **`installment.NewCallbackHandler`: готовий `http.Handler` для callback-ів Покупки
  частинами (#191).** Обмежує тіло (`DefaultCallbackMaxBodyBytes`, 1 MiB), перевіряє
  заголовок `signature` через `Client.VerifyCallback` на сирому тілі, розбирає callback
  і передає `*OrderStateInfo` в `CallbackHandlerOptions.OnEvent`: 401 без підпису чи з
  хибним, 413 на завелике тіло, 400 на тіло без `order_id` чи `state`, 500 на помилку
  `OnEvent`, інакше 200. `OnEvent` отримує контекст, який не скасовується разом із
  запитом (`EventTimeout`, 30 с), а callback-и одного `order_id` в межах обробника
  виконуються по одному. Нові `CallbackHandler`, `CallbackHandlerOptions`,
  `ErrNilClient`, `ErrNilOnEvent`.
- **`laravelmonobank`: маршрут `POST /webhooks/monobank/installment`** (ім'я
  `InstallmentCallbackRoute`) з `installment.CallbackHandler`, коли задано
  `Config.InstallmentCallback.OnEvent`. Без секрету в адресі: callback підписано
  секретом магазину. Підпис перевіряє клієнт із `MONOBANK_INSTALLMENT_STORE_ID` і
  `MONOBANK_INSTALLMENT_SECRET`, без них застосунок не стартує. Коли ці змінні —
  тестовий магазин зі специфікації (sandbox чи stage), а `APP_ENV=production`,
  застосунок стартує й пише попередження.
- **`laravelmonobank`: маршрут `POST /webhooks/monobank/business` (#297)** (ім'я
  `BusinessWebhookRoute`) з `business.WebhookHandler`, коли задано
  `Config.BusinessWebhook.OnEvent`. Адресу видачі токенів обслуговує застосунок, приклад у
  README модуля.
- **`laravelmonobank`: `Monobank.WaitForHandlers(ctx)` (#638)** чекає на події всіх змонтованих
  вебхуків. Потрібен застосунку за власним `http.Server`, після його `Shutdown`. Під сервером
  Laravel задайте `SERVER_SHUTDOWN_TIMEOUT=45`: типові 20 с менші за `EventTimeout`.
- `business.WebhookHandlerOptions` у логах показує, чи задано `DedupToken`.
- **`installment.CallbackHandler`: дедуплікатор (#198).** Нові поля
  `CallbackHandlerOptions.Dedup`, `DedupContext` і `DedupClaim` з тими самими
  відповідями, що в `acquiring`, і власні типи пакета: `Deduper`, `ContextDeduper`,
  `ClaimDeduper`, `ClaimState` (`ClaimAcquired`, `ClaimDone`, `ClaimBusy`),
  `NewMemoryDeduper` / `MemoryDeduper`, `DedupKey`, `ErrDedupConflict`. Ключ —
  `order_id|state|order_sub_state`, як у monobank-rs. Повторний callback отримує 200
  без `OnEvent`; помилка `OnEvent` звільняє ключ і дає 500, щоб повтор відпрацював, а
  паніка звільняє ключ і йде далі як паніка обробника. Нульове значення
  `MemoryDeduper` готове до роботи (місткість 100 000).
  Це не захист від повтору чужого запиту: підпис не покриває часу, тож перед дією
  читайте стан через `OrderState`. `laravelmonobank` дає маршруту Покупки частинами
  дедуплікатор у пам'яті, коли застосунок не задав свого, як для personal і
  еквайрингу. Інтерфейс `installment.API` не змінився.
- **`laravelmonobank`: `Monobank.PersonalWebhookPath` і
  `Monobank.AcquiringWebhookPath` повертають шлях вебхука з налаштованого секрету**
  (для `personal.Client.SetWebHook` і `WebHookURL` рахунку; хост додає застосунок).
  Результат, `WebhookPath`, `fmt` і текстовий обробник `slog` друкують із `***` замість
  секрету, зокрема в полі іншої структури й у тексті помилки, а JSON-обробник `slog`
  друкує для нього всередині структури порожній об'єкт; секрет лежить за вказівником,
  тож там, де `fmt` не може викликати методи, він друкує адресу, а не секрет. Програма, що читає
  поля через reflection, секрет усе ж прочитає. Справжній шлях віддає лише `Reveal()`.
  Коли маршрут не змонтовано, помилка з `ErrNotConfigured` називає змінну й не містить
  значень. Документація (`doc.go`, обидва README) уточнює відповіді на хибний секрет
  (404 з тим самим тілом, 405 із `Allow` на метод, якого маршрут не має, 200 із
  `Allow` на `OPTIONS`; коли в застосунку є запасний маршрут, 404 на `GET` із хибним
  секретом теж показує існування префікса) і додає до місць, де видно повну адресу, звіти про помилки для
  стороннього сервісу та рядки журналу, що пишуться під час запиту.
- **Заміна секрету токена corp-api і зупинка сервера вебхуків.** Godoc
  `business.TokenHandler`, README і Agent Skill описують заміну покроково: `SaveWebhook`
  викликають, коли жодна доставка не чекає на повтор, а стару пару прибирають щонайменше
  через 30 хвилин після його успіху, а не через 12. Приклади серверів завершують роботу на
  SIGTERM через `Shutdown` з таймаутом, другий сигнал зупиняє процес одразу; описано, який
  час на зупинку потрібен контейнеру.
- **Godoc `acquiring.WebhookHandlerOptions.OnEvent`: звірте `InvoiceID` події з
  рахунками, які створив застосунок, і перевірте суму й валюту.**
- **Godoc `acquiring.PaymentDirectRequest` і `acquiring.CardData` звірено з порталом
  monobank.ua/api-docs і ReDoc (#205).** Описано: `ccy` необовʼязкове (за
  замовчуванням 980), усі три поля `cardData` обовʼязкові, `exp` у форматі `mmyy`,
  `paymentType` лише `debit` чи `hold`, `redirectUrl` обовʼязкове при
  `initiationKind=client`. Поведінка й типи не змінилися.
- **Godoc `acquiring` звірено з поточною специфікацією (v2412) (#305).**
  Описано: `CancelInvoice` до фіналізації холду розблоковує кошти (`reverse`),
  після неї повертає (`refund`), для звичайної оплати повне скасування в день
  оплати за київським часом є `reverse`, а повторне скасування вже розблокованої
  суми повертає помилку; `validity` не більше 30 днів, довше обрізається до 30;
  `metadata` до 10 елементів, `destination` і `comment` до 280 символів;
  `Adjustment.Value` у копійках для `VALUE` і до двох знаків для `PERCENT`;
  `tax` обов'язкове для Вчасно.Каса й необов'язкове для Checkbox; порожній
  `T2PStatus` означає «не визначено», а не помилку. Для `FinalizeRequest.Amount`
  сказано, що специфікація вважає його обов'язковим, тож явна сума надійніша, а
  нульову SDK і далі приймає й не надсилає. `Employees`, `Employee`,
  `EmployeeList`, `TipsEmployeeID` і `TipsInfo` відсутні в поточній специфікації
  й можуть перестати працювати. Поведінка й типи не змінилися.
- **Godoc `acquiring`: чеки й податкові ставки для термінала з розщепленням (#337).** За
  оновленим текстом специфікації v2412 `FiscalChecks` повертає для інвойсу такого термінала
  чеки всіх спліт-отримувачів із підключеною касою в порядку створення,
  `FiscalCheck.SplitReceiverID` вказує отримувача, у касі якого виписано чек, а
  `BasketItem.Tax` обов'язкове для позицій отримувачів із Вчасно.Касою. Поведінка й типи не
  змінилися.
- **Godoc `acquiring`, README і Agent Skill: як визначити, що оплата відбулася.** Чотири
  правила для оплат і повернень із невідомим результатом: одна відкрита спроба на
  замовлення, пошук за `Reference` після втраченої відповіді, запис кожної спроби
  повернення, перевірка людиною. Рядок виписки означає оплату лише зі статусом `success`, а
  повернення є тільки в його `CancelList`. Для підписки описано порожній список списань,
  пошук останнього успішного списання на всіх сторінках, перевірку скасування перед
  `ClassifyChargeWithPaid` і скасування старої підписки після `HealthWalletDead`. Покупця
  відправляють на `TDSUrl` лише зі статусом `processing`. `SyncPayment` не має `webHookUrl`,
  тож вебхука не чекають. Відповіді 408 і 429 godoc більше не називає відмовою банку.
  Поведінка й типи не змінилися.
- **`jar.ErrRateLimited`: відповідь «забагато запитів» у `ByLongID` і `ByShortID`
  (#172).** API банок на перевищення ліміту відповідає `429`, а також `200`, з `errCode`
  `TMR` у тілі. Тепер для будь-якого `429` від цих endpoint-ів (і від проксі перед ними)
  та для відповіді з `errCode` `TMR` будь-яким статусом `errors.Is(err, jar.ErrRateLimited)`
  істинне, а `errors.As` до `*jar.APIError`, як і раніше, дає відповідь банку. `200` з
  `TMR` — це помилка, навіть коли в тілі є поля банки: методи не повертають за нього
  дані. Інші статуси й коди лишаються звичайним `*jar.APIError`. `ByLongID` повторює `429`
  сам (див. #395), `ByShortID` теж (див. #410), а `200` з `TMR` — ні: після помилки
  перед наступним викликом варто зачекати. Текст `Error()` такої помилки тепер
  починається з `jar: rate limited: `; порівнюйте через `errors.Is`.
- **`bank.Rebuilding`, `bank.ATB` і `bank.MadeInUkraine`: решта значень `Account.type`
  з корпоративної специфікації (#203).** Enum типу рахунку в специфікації v261113:
  `black`, `white`, `platinum`, `iron`, `yellow`, `fop`, `eAid`, `rebuilding`, `atb`,
  `madeInUkraine`, `diia`; у `bank.CardType` бракувало `rebuilding`, `atb` і
  `madeInUkraine` (значення `"rebuilding"`, `"atb"`, `"madeInUkraine"`). Тип лишається
  рядковим, тож нове значення банку й далі декодується. В enum особистої специфікації
  (v250818) цих значень немає, як і `diia`.
- **`acquiring.FiscalCheck.SplitReceiverID` (#303).** Нове поле `string` з JSON-ключем
  `splitReceiverId`: ідентифікатор отримувача розщепленого платежу, який специфікація
  v2412 дозволяє в кожному елементі `checks[]` відповіді `FiscalChecks`. Поле необов'язкове:
  коли банк його не надсилає, воно порожнє. Раніше значення губилося під час розбору
  відповіді. Нове експортоване поле структури відповіді; наявну поведінку не змінює.
- **`scripts/check-spec-drift.py` стежить за специфікаціями, вбудованими в JavaScript порталу
  документації (#301).** Нові джерела: `acquiring-portal` (специфікація еквайрингу зі сторінки
  `monobank.ua/api-docs/acquiring`, `v2412`; сторінка ReDoc, що лишається джерелом `acquiring`,
  містить `v2410`) і `monobank` (розділ `monobank.ua/api-docs/monobank`, публічні курси).
  Файл `openapi-data-<хеш>.js` міняє ім'я з кожним деплоєм, тому скрипт іде за посиланнями від
  сторінки (`index`, `main`, `pages-api_docs`, `openapi-data`), шукає об'єкт за `info.title` і
  шляхом, читає його як дані (код не виконується) і хешує канонічно. Цілі числа (`5e3`, `5000`,
  `5000.0`) дають один відбиток. Якщо ланки чи об'єкта нема, джерело вважається нечитабельним.
  Відбитки обох джерел додано до `testdata/spec-checksums.json`; наявні відбитки не змінено.
  Колонка статусу у виводі скрипта розширюється під найдовшу назву джерела.

### Changed

- **Увага: з одним `APIOptions.StateFile` працює лише один relay (#708).** Досі два процеси
  перезаписували ключі й цілі один одного. Тепер `relay.New` блокує файл `<StateFile>.lock` поруч
  (`flock`, у Windows `LockFileEx`), чекає до 30 с, доки інший процес чи relay завершиться, а тоді
  повертає `ErrStateFileInUse`. `Relay.Shutdown` звільняє файл після останнього запису; кінець процесу
  звільняє його завжди. Якщо під час оновлення старий процес зупиняють лише після готовності нового,
  новий не запуститься: спершу зупиняйте старий, а його `Shutdown` має вкластися в ці 30 с. У коді, що
  створює другий relay на тому самому файлі, спершу викличте `Shutdown` першого. Наявний файл
  блокування, який не дозволено відкрити, одразу дає ту саму помилку. Де заблокувати неможливо (файлу
  блокування немає, а створити його не дозволено, або файлова чи операційна система без таких блокувань),
  relay один раз повідомляє про це в `OnError` і працює як раніше. За будь-якої іншої помилки цього файлу
  (вводу-виводу, повний диск, забагато відкритих файлів, каталог,
  FIFO чи посилання в нікуди на його місці) `New` повертає помилку (#718).
  Усім процесам задавайте той самий шлях: файл стану, до якого ведуть дві
  назви (символічне чи жорстке посилання), для блокування — два різні файли.
- **Увага: каталог для `APIOptions.StateFile` має існувати до виклику `relay.New` (#712).** Якщо його немає
  або частина шляху не є каталогом, `New` повертає помилку, для якої `errors.Is(err, fs.ErrNotExist)`
  істинне. Раніше relay запускався, а зберегти ключ не міг, доки каталогу не було. SDK каталог не
  створює: створіть його до запуску.
- Відносний шлях у `APIOptions.StateFile` `relay.New` один раз робить абсолютним: якщо програма згодом
  змінить робочий каталог, relay і далі пише в той самий файл. Якщо робочий каталог визначити не
  вдалося, `New` повертає помилку (#708).
- **Увага: звернення до сховищ до `OnEvent` мають спільну межу (#705).** Це перевірка дедуплікатора
  (`Has` чи `Claim`) і `relay.Options.Record`. Кожне, як і досі, має до 2 с, а разом вони тривають до
  4 с від приходу доставки або 2 с на всі виклики, залежно від того, що закінчиться пізніше. Далі
  відповідь 503, і банк доставить подію знову. Так перевірки закінчуються в межах 5 с, які дає банк,
  щонайпізніше за 5,5 с. `Record.Has` має щонайменше 0,5 с, а `Record.Add` після того, як подію
  поставлено в чергу, — 1 с. `Add`, `Complete` і `Release` дедуплікатора мають власні 2 с, як і раніше. Без relay з `Record` нічого не змінилося.
- **Увага: одне правило для рядків списку, які не вдалося прочитати (#677).** Такий рядок дає помилку
  `*monobank.RowError` з його номером, а решта рядків приходить. Метод повертає прочитане разом із
  помилкою, ітератор віддає `RowError` окремо й **іде далі**. Якщо ваш цикл після будь-якої помилки
  виходить, він і далі нічого не губить мовчки. Щоб дочитати решту, після `RowError` робіть `continue`;
  будь-яка інша помилка — кінець обходу, крім `StatementOverflowError` у `business.StatementAll`: після
  неї обхід, як і раніше, йде далі з наступної секунди. Не переносьте позначку «прочитано до» за такий
  рядок. Що змінилося:
  - `personal` і `corporate`: рядок виписки без `id`, `time` чи `amount` або з нечитним `id` чи `time`
    більше не губить усю сторінку. Ітератори віддають помилку на місці рядка, а не наприкінці. Текст
    помилки називає номер рядка й поле, а не час;
  - `corporate.GrantsIter` віддає помилку після доступів тієї ж сторінки, а не наприкінці;
  - `business.Accounts`, `AccountBalances`, `Statement`, `Contacts`, `SearchContacts`,
    `SalaryRegistryTypes`, `SearchSalaryRegistryRecipients` і `bank.Client.Rates` повертають решту
    рядків разом із помилкою, а не лише помилку. `StatementAll`, `ContactsAll` і `SearchContactsAll` ідуть
    далі;
  - усі списки `acquiring` і записи виписки `openbanking.Transactions` — так само; `null` у списку теж
    є таким рядком. `openbanking.TransactionsAll` іде далі;
  - `RowError` — лише про рядок списку, який повертає сам виклик. Нечитний запис `cancelList` в
    `acquiring.InvoiceStatus` і `PollInvoice`, повернення в `installment.OrderData` чи баланс усередині
    рахунку в `openbanking.Accounts` дає помилку поруч з обʼєктом, але `errors.As` не знайде в ній
    `RowError`: не вирішуйте за таким рахунком, чи робити ще одне повернення;
  - помилка рядка в `acquiring`, як і раніше, називає `invoiceId`, `subscriptionId`, `extRef` чи `rrn`, якщо
    він прочитався. Не передавайте в `acquiring.ReconcileStatement` виписку, яка прийшла з помилкою.
- **Увага: поле, яке SDK читає і яке прийшло двічі в одному обʼєкті, — помилка в кожній відповіді (#677).**
  Регістр літер не має значення. Яке з двох значень мав на увазі банк, невідомо; досі здебільшого вирішувало
  останнє. Помилка називає поле (`field "amount" is repeated`) і не показує значень. У списку це втрачений рядок
  (`monobank.RowError`), решта приходить. Після запису помилка каже, що дію могло бути виконано
  (`monobank.MayHaveBeenDone` — `true`), а результат з `id` приходить поруч, якщо сам `id` прийшов один раз.
  `id`, який `acquiring` порівнює з тим, про який питали, теж рахується, навіть якщо в результаті його немає.
  Повторене поле, якого SDK не знає, і однакові ключі в `metadata` — не помилка. Якщо двічі прийшов `errCode`,
  `errorCode` чи `errorDescription` і хоч одне зі значень заповнене, це відмова банку (`*monobank.APIError`, код
  — останній заповнений), а порожнє значення чи `null` поруч її не ховає; так само в тілі відповіді зі статусом
  помилки. `Client.Do` з вашим власним типом читає відповідь, як і раніше, з одним винятком: заповнений
  `errCode` поруч із порожнім повтореним і там тепер відмова банку.
- **Увага: `errCode` без `invoiceId` — відмова банку (`*monobank.APIError` з цим кодом) у
  `acquiring.InvoiceStatus`, `PollInvoice`, `SyncPayment`, `PaymentDirect` і `WalletPayment` (#711)**, хай що
  стоїть поруч: `failureReason`, `message`, невідоме поле. Досі це була помилка `the answer has no invoiceId, but
  errCode …`, яку `acquiring.Code` не читав. Прочитаний стан, як і раніше, приходить поруч, а
  `monobank.MayHaveBeenDone` після запису лишається `true`. `PollInvoice` закінчується на такій відповіді, як і
  раніше, але з кодом `TMR` (забагато запитів) тепер чекає й питає далі. `errors.Is(err,
  monobank.ErrEmptyResponse)` для такої відповіді тепер `false`: це відмова, а не відповідь без потрібного поля. Повторений `errCode` — відмова, лише
  якщо поруч немає нічого, крім `errText`, `message`, `errorDescription`, `errorCode` і номера трасування.
- Один byte order mark перед JSON відповіді пропускають усі клієнти, а не лише `installment` (#711): і в
  успішній відповіді, і в тілі помилки. Досі це була помилка `not JSON (offset 1)`. Другий поспіль чи той, що
  всередині, — далі помилка. `APIError.Body`, файли й PDF приходять як були, а тіло вебхука з ним, як і
  раніше, не JSON.
- **Увага: причина непрочитаного вебхука з повтореним ключем, якого SDK не знає, — `the body has a key
  twice`, а не `?: repeated` чи `payment.?: duplicate field` (#677).** Так само в помилках `webhook.Parse`,
  `acquiring.ParseWebhook` та `installment.ParseCallback`. Повторене відоме поле, як і раніше, названо.
- **Увага: `acquiring.PollInvoice` закінчується одразу, якщо інша сторона не говорить TLS або не має з
  вами спільної версії TLS (#677).** Раніше він питав до кінця часу. Інша помилка TLS, крім недовіреного
  сертифіката, і далі вважається тимчасовою.
- `business.SearchSalaryRegistryRecipients` надсилає `DocumentNumber` і `DocumentSeries` з керівним символом
  як є, а не повертає `ErrInvalidRequest` (#677): специфікація про нього не каже, а пошук лише читає.
- **Увага: `acquiring.SubscriptionListAll` і `SubscriptionPaymentsAll` не гублять сторінок, коли у
  відповіді немає `currentPage` (#677).** Якщо `totalPages` менший за номер сторінки, яку просили, а на ній
  є рядок, якого ще не було, обхід закінчується помилкою (`monobank.ErrEmptyResponse`): далі можуть бути ще
  сторінки. Раніше це був кінець без помилки. Остання сторінка, віддана вдруге, лишається кінцем, і її
  списання без дати більше не повторюються.
- **`relay.AdoptExisting` скасовує додану ціль і після 429 на кожну спробу та без зʼєднання з банком (#702).**
  У банку тоді лишається стара адреса, і наступний виклик прочитає її знову. Відсутність зʼєднання
  видно лише зі стандартним транспортом. «The result is unknown» помилка каже тільки тоді, коли банк
  міг змінити вебхук: ціль тоді лишається, а `monobank.MayHaveBeenDone` дорівнює `true`.
- Помилка `relay.AdoptExisting` називає лише вид мережевої помилки (#702).
- **Увага: обробники вебхуків спершу перевіряють заголовок підпису, тоді читають тіло (#699).**
  - `webhook`, `acquiring`, `installment` і `corporate.BankRequestHandler`: `POST` без заголовка
    підпису або із заголовком, що не має форми підпису, отримує `401`, хоч яке тіло, а `OnError` —
    помилку підпису. `corporate` так само вимагає `X-Key-Id`. `413` і `408` тепер лише для запитів із
    заголовком, що має форму підпису. Відповідь, дана до читання тіла, закриває з’єднання.
  - Порожній `POST` на адресу `webhook` чи `corporate`, як і раніше, отримує `200`. Тому ці два
    обробники на запит без придатного заголовка й без `Content-Length` відповідають не одразу, а
    чекають, чи тіло порожнє: до 1 с або менше, якщо коротший `BodyTimeout` чи `ReadTimeout` сервера.
    За `ResponseWriter` без `SetReadDeadline` і `Unwrap` це очікування обмежує лише `ReadTimeout`
    сервера.
  - `business`: спершу форма всіх заголовків, тоді `Tokens`. Запит із хибним заголовком отримує `401`,
    навіть коли токенів немає (було `503`), і `Tokens` для нього не викликається. Невідома версія
    підпису дає `503` лише з чинним токеном.

  Якщо ваші тести чи моніторинг надсилають запит без підпису й чекають `413`, `408` або `503`, оновіть
  їх.
- **Увага: `acquiring` — самого `reference` для оплати замало (#699).** Godoc, README і приклади тепер
  кажуть, що звіряти: `invoiceId` з тим, який повернув ваш `CreateInvoice`, а також суму й валюту. Якщо
  ваш обробник шукає замовлення лише за `reference`, додайте ці перевірки.
- **`webhook/relay`: черга запиту подій після від’єднання клієнта (#699).** Документація каже, коли
  вона вільна: щойно сервер це помітить, найпізніше в кінці очікування (до 25 с).
- **Увага: код валюти — від 1 до 999 (#690).** `currency.Parse` відмовляє `"1000"` і більшим (як і
  раніше, `"000"`); невідомий код у цих межах читається. У відповідях банку 0 означає «валюти нема», а
  інше число поза межами — значення, яке не вдалося прочитати:
  - виписка `personal` і `corporate`: рядок пропущено, решта приходить разом із
    `bank.ErrStatementRowsUnreadable`;
  - рядок пропущено й названо в помилці: `bank.Client.Rates`, `business.Client.Accounts`;
  - помилка виклику: `business.Client.Account`, `jar.Client.ByLongID`, а також декодування `bank.Account`, `bank.Jar`, `bank.Transaction` і
    `bank.Rate` із JSON, який ви зберегли;
  - `acquiring`: рядок списку пропущено й названо в помилці; у стані інвойсу чи підписки — помилка;
  - код 0 без помилки, як без валюти: рахунки й банки в `ClientInfo`, `personal.PaymentStatus`,
    `jar.Client.ByShortID`, `Amount` рядка виписки `business`, `T2PPaymentStatus`, відповіді
    `acquiring` на оплату, `QRDetails` і повернення в `CancelList` стану інвойсу. Поле (назва й тип,
    без значення) потрапляє у звіт про недокументовану поведінку, крім виписки `business` (#707);
  - **увага:** запис `CancelList` у відповіді `acquiring.SyncPayment`, який не вдалося прочитати (наприклад,
    `"amount":"x"` або `ccy` текстом поза 1–999), тепер дає помилку поруч із результатом, як в `InvoiceStatus`:
    вона називає номер запису й поле, а решта повернень на місці. Раніше весь `CancelList` зникав без помилки.
    `monobank.MayHaveBeenDone` для неї `true`: перш ніж платити чи повертати кошти ще раз, прочитайте
    `InvoiceID`, `Status` і `CancelList` результату (#707). Те саме, якщо в цій відповіді чи в `InvoiceStatus`
    є ще одна помилка (немає `status`, відмова банку): вона більше не ховає втрачене повернення (#711);
  - вебхуки (`webhook`, `acquiring`, `business`): подія йде в `OnUnparsed`, а не в `OnEvent` чи
    `OnPayment`; `webhook.Parse` і `acquiring.ParseWebhook` повертають помилку. Подія `webhook` з кодом 0 —
    теж `OnUnparsed`, як і без коду.

  Запити `acquiring` з таким кодом (`CreateInvoice`, `PaymentDirect`, `WalletPayment`, `SyncPayment`,
  `SubscriptionCreate`) повертають `ErrInvalidRequest` і не надсилаються. Якщо ваші тести мають вигаданий код
  на зразок 7777, замініть його.
- **Увага: після 501 і 505 запит не повторюється (#690).** Вони кажуть, що сервер не підтримує запиту,
  тож відповідь була б та сама. Правило одне для спільного клієнта, `installment` і `jar`: повтор після
  429 і решти 5xx. `installment` тепер повторює читання після кожного з них, а не лише після 500, 502,
  503 і 504. Запити, які SDK не повторює, не змінилися.
- **Увага: `acquiring.PollInvoice` закінчується на 501 і 505 одразу, як на 4xx, а його помилка завжди має
  останню невдачу (#690).** Якщо контекст скасовано чи його час вийшов після невдалого опитування, помилка
  містить і її: `errors.As` знаходить `*monobank.APIError`. `ErrPollTimeout`, `context.DeadlineExceeded` і
  `context.Canceled` шукайте через `errors.Is`, а не порівнянням `==`. Після скасування помилка може
  відповідати й `context.DeadlineExceeded`, якщо час вийшов в останнього запиту, тож таймаут самого
  опитування розпізнавайте за `ErrPollTimeout`.
- **Увага: `corporate` і `personal` перевіряють відповіді зі статусом 200 суворіше (#666).**
  - `CheckAuth` і `CheckAuthStatus`: доступ підтверджує лише порожній об'єкт JSON або об'єкт з
    `validUntil` чи `prolongStatus`. Відповідь зі статусом без жодного описаного поля — помилка,
    як і будь-яке інше тіло. Обидва методи оцінюють відповідь однаково: якщо поля статусу не вдалося
    прочитати або `prolongStatus` прийшов без `validUntil`, це `ErrAccessStatusUnreadable`. Кому досить
    знати, що банк відповів 200, перевіряє її через `errors.Is`.
  - `RevokeGrant` без `requestId` — помилка (`monobank.ErrEmptyResponse`), яка каже, що дію могло
    бути виконано, і що перевірити це можна в `Grants`.
  - `SignatureStatus`, `PaymentStatus`, `CancelPayment` і `RevokeGrant`: відповідь з іншим ID, ніж у
    запиті, — помилка без результату.
  - Повторений ключ поля, яке читається, — помилка в `CheckAuth`, `CheckAuthStatus`,
    `SignatureStatus`, `RegistrationStatus`, `RegistrationCancel`, `RevokeGrant`, `Rename`,
    `RenameCancel`, `UpdateCompany`, `PaymentStatus` і `CancelPayment`.
  - `SetWebHook`, `SetWebHookWithFilter`, `DeleteWebHook` і `SignatureCancel`: успіх — порожнє
    тіло або цілий JSON без помилки в ньому. Інше тіло, наприклад сторінка проксі, — помилка, яка
    каже, що операцію могло бути виконано.

  Якщо ваші тести підставляють такі відповіді, доповніть їх.
- **Увага: `corporate.Rename` і `RenameCancel` перевіряють стан заявки у відповіді (#666, #695).**
  Результат повертається разом із помилкою; регістр літер у статусі не важливий.
  - `Rename`: `renameRequest` без статусу чи назви, з іншою назвою, ніж у запиті (зайві пробіли не
    враховуються), або його відсутність — помилка (`monobank.ErrEmptyResponse`), яка каже, що зміну
    могло бути подано: перевірте `GetSettings`. Заявка зі статусом `declined`, `signRejected`,
    `canceled`, `expired` чи `failed` — помилка, яка називає цей статус. Невідомий статус помилкою
    не є.
  - `RenameCancel`: статус, відмінний від `canceled`, або його відсутність — помилка, яка каже, що
    зміну могло бути скасовано.
- **Увага: виписка в `personal` і `corporate` та `bank.DrainWindow` не приймають `from`, не
  пізніший за 1970-01-01 UTC (#666).** Це нульовий `time.Time` або незаданий Unix-час; помилка —
  `bank.ErrInvalidTimeRange`, запит не надсилається. Щоб прочитати всю історію, передайте дату,
  раніше за яку рахунку не було.
- **Увага: `corporate.New` не приймає `*auth.CorpAuthMaker`, що дорівнює `nil`
  (`ErrEmptyAuthMaker`), а `UpdateCompany` — символи в `Permissions`, які не є латинськими літерами
  (`ErrInvalidCompanyUpdate`) (#666).**
- **Увага: `business` перевіряє відповіді зі статусом 2xx суворіше (#663).** Помилкою є:
  - відповідь `PayslipPDF`, що не починається з `%PDF-`: JSON, сторінка HTML, порожнє тіло;
  - рахунок без `currency` або з `currency: 0` в `Accounts` і `Account`, як і без `iban` чи `balance`;
  - тіло, що не є одним цілим JSON (наприклад, сторінка HTML), у відповіді на запис без результату:
    `CreateContact`, `DeleteContact`, `DeleteContactsBatch`, `FinalizeSalaryRegistry`,
    `SaveWebhook`, `DeletePayslips`, `DeleteImport`. Помилка каже, що операцію могло бути виконано.
    Порожнє тіло й будь-який цілий JSON без `errCode`, `errorCode` та `errorDescription` — успіх.
- **Увага: `business.Client.ContactsAll` і `SearchContactsAll` закінчує помилка, що відповідає
  `monobank.ErrEmptyResponse`, після десяти сторінок поспіль без нового контакту, коли банк обіцяє
  ще, і після порожньої сторінки з `hasMore: true` (#663).** Не видаляйте контакти всередині циклу:
  спершу зберіть їхні ID.
- **Увага: `business` перевіряє значення запиту до надсилання (#678).** Нічого не надсилається, а
  помилка відповідає `ErrInvalidRequest`, коли:
  - IBAN не має форми IBAN: дві великі літери, дві цифри й до 30 латинських літер чи цифр без
    пробілів, для `UA` разом 29 символів. Так у `PreparePayment`, `CreateContact`, зарплатних
    реєстрах, `Account`, `AccountBalances`, `Statement` і `StatementAll`. Контрольні цифри перевіряє банк;
  - ІПН (`INN`) — не 10 цифр. Для людини без ІПН дайте `DocumentType` і `DocumentNumber`;
  - у назві, імені, коді чи референсі є керівний символ. Призначення платежу й атрибути
    розрахункового листа можуть мати переноси рядка й табуляцію, а `AdditionalInfo` — будь-які
    керівні символи, крім переносу рядка, як дозволяє його шаблон у специфікації;
  - код і назву отримувача платежу переплутано: назва — лише число з 8–10 цифр або код без жодної
    цифри (крім коду із самих латинських літер).
- **Увага: відповідь без списку в `business` — помилка, а не порожній список (#678).** `Contacts`,
  `SearchContacts`, `ContactsAll` і `SearchContactsAll` без `contacts` та
  `SearchSalaryRegistryRecipients` без `recipients` повертають помилку, що відповідає
  `monobank.ErrEmptyResponse`. Порожній список лишається порожнім.
- **Увага: подію `business.WebhookHandler` з порожнім `currencyCode` отримує `OnUnparsed` (#678)**, із
  причиною `payment.currencyCode: empty`. Невідомий код валюти, як і раніше, приходить у `OnEvent`.
- `business.Client.ContactsAll` і `SearchContactsAll` закінчуються помилкою й тоді, коли десять
  сторінок поспіль повторюють контакти без ID (#678).
- `business.Client.PreparePayment` повертає ID платежу разом із помилкою, коли відповідь обірвалася
  після нього (#678).
- **Увага: `otelmonobank` не ставить успішному span-у статус `Ok`, а вид span-а тепер `Client`
  (#671).** Статус лишається незаданим (`Unset`), як специфікація OpenTelemetry радить бібліотекам;
  `Error` — як і раніше, для збою звʼязку і HTTP-статусу від 400. Відмова банку з `errCode` у
  відповіді 200 статусу span-а не змінює: її повертає сам виклик. Панелі та сповіщення, що
  рахують span-и зі статусом `Ok` чи видом `Internal`, треба змінити.
- **Увага: кожна спроба `Client.Do` має власний запит (#665).** Зміни, які хук `WithRequestHook`
  вніс у запит (заголовок, контекст з обмеженням часу), більше не переходять у наступну спробу:
  вона починається із заголовків і контексту виклику. Хук, що ставить заголовок «лише якщо його ще
  нема», тепер ставить його в кожній спробі; спільне для всіх спроб значення передавайте в самому
  запиті чи контексті виклику. Заголовки, які поставив `auth.Authorizer`, лишаються на весь виклик,
  як і раніше. `Client.Do` більше не змінює переданий запит (URL, заголовки, контекст), лише
  закриває його тіло, тож після виклику в ньому нема ні токена, ні спану `otelmonobank`.
- **Увага: запис, зокрема видалення, повторюють лише власні повтори SDK, і кожна спроба
  порахована (#665).**
- Дата в `Retry-After` відлічується від `Date` тієї самої відповіді, тож неточний годинник на
  вашому боці не змінює паузи; якщо `Date` нема або він не читається — від локального годинника.
  Так само в `jar` та `installment` (#665).
- **`webhook/relay`: ціль видаляється за `APIOptions.FailureTTL`, лише коли за цей час не доставлено
  щонайменше три різні події (#669).** Раніше вистачало однієї невдалої спроби, тихої доби й ще
  однієї. Спроби однієї події рахуються раз, успіх обнуляє лік. Він у пам'яті, тож після
  перезапуску починається з нуля; формат файлу стану не змінився.
- **`webhook/relay` повідомляє в `OnError` про кожну подію, яку не переслано, бо не вдалося
  дізнатися, чий це рахунок (#669):** минуло 3 с, client-info не прочитано або від останнього
  читання минуло менше хвилини. Id рахунку в повідомленні нема. Про події рахунку, який точно
  чужий, повідомлень нема.
- **`webhook/relay`: читання client-info власника триває й тоді, коли подія, що його почала, вже не
  чекає (#683).** Подія, як і раніше, чекає до 3 с від свого приходу, а читання має власні 5 с:
  пізня відповідь оновлює список рахунків для наступних подій. `ClientInfo` з `Options.Owner`
  викликається в окремій горутині; `Shutdown` скасовує його й чекає на завершення, але не довше за
  власний контекст. Якщо читання не вдалося, причина є в повідомленнях про події наступної хвилини. З `*personal.Client` одне читання — це один запит, без повторів після
  5xx чи 429.
- **`webhook/relay`: client-info без жодного рахунку — невдале читання (#683).** Подія, що на нього
  чекала, не пересилається, а `OnError` отримує причину. Її рахунок не вважається чужим, а id, які
  є у відповіді, додаються до списку.
- **`webhook/relay`: ціль на паузі не видаляється за `APIOptions.FailureTTL` (#683).** Спроба, що
  почалася до паузи й завершилася невдало під час неї чи пізніше, не рахується.
- **Увага: текст запиту не в UTF-8 — помилка кожного методу кожного клієнта, і нічого не надсилається
  (#662).** Досі `encoding/json` мовчки замінював такі байти на U+FFFD: імʼя, призначення платежу чи
  номер у windows-1251 доходили до банку зміненими, а два різні номери могли стати однаковими. Тепер
  перевіряється все тіло запиту на будь-якій глибині, з ключами `map`, а також шлях і параметри
  адреси. Помилка називає поле, а не значення (`acquiring: merchantPaymInfo.reference is not valid
  UTF-8`), і відповідає `ErrInvalidRequest` в `acquiring`, `business` та `openbanking`; у `corporate` і
  `personal` — помилці цього методу чи поля (`ErrInvalidSignatureRequest`, `ErrInvalidPurpose`), а для
  ідентифікатора — `ErrEmptyID`. Так само `relay.Filter`: `Validate` і `json.Marshal` відмовляють
  ідентифікатору рахунку не в UTF-8. Правильний текст, зокрема зі
  справжнім U+FFFD, надсилається тими самими байтами. Текст, що йде лише в заголовок
  (`Idempotency-Key` у `PreparePayment`, `Consent-ID`), і те, що додає `WithRequestHook`, не
  перевіряються: байти там не змінюються. Перекодуйте старі вивантаження в UTF-8 до виклику.
- **Увага: `acquiring`: відповідь про інший рахунок, підписку, платіж, ключ чи QR-касу, ніж
  просили, — помилка (#681)**, що відповідає `monobank.ErrEmptyResponse`, у кожному методі, де у
  відповіді є цей ID, також у `PollInvoice`. ID порівнюються точно, з урахуванням регістру; лише
  два UUID у `T2PPaymentStatus` — без нього, бо iOS пише їх великими літерами. Помилка запису каже,
  що операцію могло бути виконано. У тексті є обидва ID, крім токена картки й `walletId`.
  Відсутній ID — помилка лише там, де його обіцяє документація.
- **Увага: `acquiring.Client.Statement` без `list` у відповіді повертає помилку, а не порожню виписку
  (#681).** Так само `SubscriptionList`, `QRList`, `Submerchants`, `Employees`, `SplitReceivers`,
  `FiscalChecks` і `MonoPayKeyList`. `null` — порожній список. `Terminals` може не мати списку, як
  каже документація; так само відповідь, де `pagination.totalItems` дорівнює 0.
- **Увага: `acquiring.ReconcileStatement`: рядок `hold` чи `processing` поруч із локальним записом без
  статусу — розбіжність `status` (#681).**
- **Увага: `acquiring` перевіряє дані картки до надсилання (#681).** `PaymentDirect` і `SyncPayment`
  повертають `ErrInvalidRequest`, якщо номер не з 12–19 цифр, строк дії не `MMYY` з місяцем від 01 до
  12 (також в `ApplePay` і `GooglePay`) або CVV не з 3–4 цифр, а `SyncPayment` ще й якщо
  заповнений `EciIndicator` не з 1–3 цифр. Помилка називає поле, а не значення.
  Контрольна цифра номера й прострочена дата не перевіряються.
- `acquiring.APIError` друкує через `fmt` і `slog` лише текст `Error()`, як `monobank.APIError`,
  і як значення, і як покажчик (#681). Godoc нагадує, що `CancelInvoice` може повернути статус
  `failure` без помилки, а `WRONG_CANCEL_AMOUNT` не доводить, що гроші повернуто.
- **Увага: `acquiring` не вважає успіхом відповідь, яка нічого не доводить (#664).**
  - `RemoveInvoice`, `SubscriptionEdit`, `SubscriptionRemove`, `QRResetAmount`, `DeleteCard`,
    `MonoPayKeyDelete` і `POSTransactionCancel`: 200 з тілом, яке не є цілим JSON (HTML-сторінка
    проксі, текст, зайві дані після JSON), дає помилку, у якій сказано, що операцію могло бути
    виконано. Порожнє тіло лишається успіхом.
  - `T2PPaymentStatus` і `POSTransactionCancelStatus`: `status` чи `amount`, які є, але не
    читаються, дають помилку; раніше поле лишалося порожнім, а сума нульовою. Відсутнє поле, як і
    раніше, порожнє.
  - `SubscriptionListAll` і `SubscriptionPaymentsAll`: рядки на сторінці з номером, який просили,
    але з `totalPages`, меншим за нього, закінчують обхід помилкою, що відповідає
    `monobank.ErrEmptyResponse`. Раніше обхід мовчки закінчувався, а решта сторінок губилася.
    Порожня сторінка й остання сторінка у відповідь на номер за кінцем лишаються кінцем списку.
- **Увага: `acquiring.WebhookHandler` віддає подію, де запис `cancelList` дорівнює `null` або не має
  статусу, в `OnUnparsed` (#664)**, а без цієї функції відповідає 400. Причина —
  `cancelList[].status: missing`. Раніше `OnEvent` отримував повернення з порожнім статусом.
- **Увага: дата в році 1 в `acquiring` означає, що дати немає (#664).** `VerifyWebhookFresh`
  повертає `ErrWebhookNoTimestamp`, а методи дат (`EndDateTime` та інші) — помилку. Обробник із
  `MaxAge` віддає таку подію в `OnEvent`; раніше він відповідав 200 як на застарілу.
- **Увага: `acquiring.Client.CreateInvoice` і `SubscriptionCreate` відхиляють відʼємні `Currency` і
  `Validity` (#664)** помилкою `ErrInvalidRequest` і нічого не надсилають.
- `acquiring.Client.MonoPayKeyImport` повертає разом із помилкою `keyId`, який надійшов до обриву
  відповіді (#664). Godoc `acquiring` пояснює, чому підписки не можна змінювати всередині циклу
  `SubscriptionListAll`, і попереджає, що рахунок в EUR чи USD може повернутися в гривнях: про це
  повідомляли в чаті розробників monobank, у специфікаціях цього немає.
- **Увага: `acquiring.Client.SubscriptionListAll` і `SubscriptionPaymentsAll` перевіряють, що
  отримали сторінку, яку просили (#655).** Обхід закінчує помилка, що відповідає
  `monobank.ErrEmptyResponse`: за іншого `currentPage`, а коли `totalPages` обіцяє ще — за тієї
  самої сторінки тричі поспіль у відповідях без `currentPage` або за десяти сторінок поспіль без
  нового рядка. Лік сторінок від 0 приймається. Остання сторінка у відповідь на номер за кінцем
  списку й сторінка без рядків із `totalPages: 0` закінчують обхід без помилки. Рядок, який уже
  віддала попередня сторінка, не віддається вдруге: підписка — за ID, списання, у якого ID немає, —
  за моментом `ChargedAt`, статусом, сумою й валютою. Два списання, однакові в усьому цьому, на
  різних сторінках віддаються один раз. Списання без дати, яку можна прочитати, за повтор не
  вважається.

- **Увага: `jar.APIError.ErrCode` зберігає числовий `errCode` як текст, як `acquiring` і
  `monobank.APIError` (#486).** Число стає кодом у тому написанні, у якому його надіслав банк (`5` —
  це `"5"`, `5.0` — `"5.0"`, `1e3` — `"1e3"`), а відповідь 200 з ним — це `*jar.APIError`, як і для
  коду-рядка: `jar: 200 7014`. Раніше `ErrCode` лишався порожнім, а відповідь 200 з числом
  поверталася як банка. Коли ключ повторено, вирішує останній, будь-якого типу:
  `{"errCode":1,"errCode":"TMR"}` — це `jar.ErrRateLimited`, а `{"errCode":"TMR","errCode":1}` — код
  `"1"`. Про `errCode` інших типів див. #216 у «Fixed».

- **Увага: підписана подія з повтореним ключем — подія, яку SDK не може прочитати (#656).** Коли в
  об'єкті на будь-якій глибині ключ є двічі, невідомо, яке з двох значень мав на увазі банк; раніше
  вирішувало останнє. Тепер `webhook`, `acquiring` і `business` віддають таку подію в `OnUnparsed`
  (без нього — як будь-яку непрочитану), а `installment` відповідає 400. `webhook.Parse`,
  `acquiring.ParseWebhook` та `installment.ParseCallback` повертають помилку. Назви полів SDK
  вважаються однаковими в будь-якому регістрі, як їх читає `encoding/json` (у `business` — лише
  точно), решта ключів — лише точно. Relay пересилає тіло, як і раніше. Якщо повторено
  `modifiedDate`, `acquiring.VerifyWebhookFresh` повертає `ErrWebhookNoTimestamp`. `business` також
  не читає подію, вкладену глибше за 10 000 рівнів.

- **Доставка чекає не довше 3 с від свого приходу (#631)**: на ключ банку й на паралельну доставку
  тієї самої події разом, також у `webhook/relay`. Потім відповідь 503, `OnError` отримує помилку, і
  банк доставить подію знову. Раніше кожне очікування ключа мало власні 3 с, а повторна доставка
  чекала, доки банк закриє з’єднання.
- **Увага: `Has` і `Claim` дедуплікатора та `Record.Has` у relay мають по 2 с (#631)**, як досі
  `Add`, `Complete` і `Release`. Сховище, повільніше за 2 с, тепер дає 503 там, де раніше його
  чекали до `EventTimeout`; `OnError` отримує помилку. Цю межу не налаштувати, а після трьох
  невдалих доставок поспіль банк вимикає персональний вебхук. `EventTimeout` тепер цілком належить
  функції застосунку (`OnEvent` тощо), тому оренда ключа для `DedupClaim` і `DedupToken` має бути
  довшою за `EventTimeout` плюс 4 с, а з relay плюс 8 с (було 2 с). `Claim` із токеном може
  повернути токен разом із помилкою: обробник звільнить ключ, якщо сховище встигло його взяти.
- **Увага: один типовий тайм-аут у всіх пакетах (#601).** 60 с на спробу й 10 с на зʼєднання; було
  30 с в `installment` і `openbanking` (`DefaultTimeout`), 15 с у `jar`, а зʼєднання чекало до 30 с.
  Власний `*http.Client` чи транспорт не змінюється. Якщо змінити `http.DefaultTransport` на місці
  після першого запиту, SDK цього не побачить: присвойте змінній інший транспорт або передайте
  власний клієнт.

- **Увага: помилку, з якою запит не дійшов до банку, SDK загортає (#601).** Текст, `errors.Is` і
  `errors.As` ті самі, `*url.Error` лишається зверху. Порівняння через `==`, наприклад із
  `context.Canceled` після очікування в лімітері, замініть на `errors.Is`.

- **Увага: `Limiter` одразу відмовляє виклику, черга якого не дійде до дедлайну контексту (#601).**
  Помилка відповідає `context.DeadlineExceeded`, але `ctx.Err()` у цю мить ще `nil`: перевіряйте
  помилку, а не `ctx.Err()`. Цикл, який повторює виклик без власної паузи, раніше чекав у лімітері
  до дедлайну, тепер не чекає. Оцінка враховує всіх, хто попереду, також тих, хто згодом скасує
  очікування.

- **`Limiter` обслуговує виклики в порядку черги (#601).** Скасоване очікування віддає своє місце.
  Хибний токен `personal`, `business` чи `acquiring` місця в лімітері не займає. `KeyedLimiter` має
  окрему чергу на кожен ключ.

- **Увага: налаштування й токен перевіряються до першого запиту (#600).** Базова адреса без схеми
  чи хоста, з логіном, query, fragment або портом поза 1–65535 дає `monobank.ErrInvalidURL`
  (`jar.New` — новий `jar.ErrInvalidBaseURL`). Логін до власного проксі з Basic auth задавайте через
  `WithRequestHook` і `r.SetBasicAuth`. `http://LOCALHOST` приймається, як і `http://localhost`, також
  для адрес вебхуків. Порожній токен або з самих пробілів — `auth.ErrEmptyToken`, тепер
  також у `business` і `acquiring`; токен із пробілом чи переносом рядка на початку або в кінці чи
  з недозволеним у заголовку символом — новий `auth.ErrInvalidToken`. Токен із файлу обріжте
  через `strings.TrimSpace`. Адреса запиту для `Client.Do` — лише шлях, без власного хоста.

- **Увага: `null` замість даних і зайві дані після JSON у відповіді тепер помилка (#600).** `null`
  відповідає `ErrEmptyResponse`; `Client.Do` з `*json.RawMessage` віддає його як є.

- **Увага: текст `monobank.APIError` — статус, метод, шаблон маршруту, код і опис від банку (#600).**
  Тіла в ньому більше немає, воно в полі `Body`. `ErrorDescription` заповнюється також з `errText`
  і `message`. `%#v`, `slog` і `encoding/json` показують ті самі дані, що й текст; поля не
  змінилися. Помилка читання відповіді називає метод, маршрут, статус і поле:
  `decode response of GET https://api.monobank.ua/personal/client-info (HTTP 200): field …`.
  Ваш тип, у який вбудовано `*monobank.APIError`, тепер отримує і його `Format`, `LogValue` та
  `MarshalJSON`, тобто друкується як сама `APIError`: дайте йому власні методи або тримайте помилку в
  полі з імʼям і повертайте її з `Unwrap`. Те саме з `installment.APIError` і
  `jar.APIError` (#630): `fmt` і `slog` друкують їхній текст, а `encoding/json` пише поля, де тексти
  банку обрізано так само. `monobank.APIError{…}` без назв полів перестане компілюватися через нове
  поле `TraceID`.

- `Accept: application/json` надсилається завжди, `Content-Type` — лише з тілом (#600).

- `acquiring`: порожній `ccy` (`""` або самі пробіли) чи `0` там, де специфікація його не вимагає
  (`cancelList` інвойсу, також у вебхуку, і `QRDetails`), означає, що валюти немає: `Currency`
  дорівнює 0. Раніше це була помилка (0 — лише в `cancelList` з `InvoiceStatus` і `PollInvoice`).
  `SyncPayment` лишає в `CancelList`
  повернення з порожнім `ccy`: раніше воно зникало зі списку без помилки (#660).
- **Увага: подію `acquiring.WebhookHandler`, де `ccy` самого інвойсу дорівнює 0 або де число в `ccy`
  інвойсу чи `cancelList` не є кодом валюти (відʼємне або завелике), отримує `OnUnparsed`, а не
  `OnEvent`; без `OnUnparsed` відповідь 400 (#660).** Якщо ваш тест підписує
  `InvoiceStatusResponse` через `monobanktest`, вкажіть у ньому `Currency`.

- `jar`: інший тип JSON у необовʼязковому полі (назва, ціль, імʼя, аватар тощо) більше не є
  помилкою всієї відповіді; поле лишається порожнім. ID, сума й валюта перевіряються, як і
  досі (#600).
- **Увага: `jar.ByShortID` повертає помилку, якщо `extJarId` чи `longJarId` у відповіді порожній, а
  іншого ID немає (#672).** Відповідь 200, що не є JSON або більша за `MaxResponseBytes`, — помилка
  з `*jar.APIError` і статусом 200; для завеликої вона відповідає й `monobank.ErrResponseTooLarge`.
  404 теж має `*jar.APIError` поруч із `ErrNotFound`, тож порівнюйте через `errors.Is`, а не `==`.

- **Увага: адресу вебхука, яку можна прочитати як іншу, відхилено (#620).** SDK надсилає адресу
  такою, як її написано, або не надсилає зовсім. Відхиляються `\` і текст не в UTF-8 будь-де;
  у хості невидимі й повноширинні символи, крапки не з ASCII (`。`, `．`, `｡`), `%` і все інше
  не з ASCII, що не є літерою, цифрою чи діакритичним знаком (`ⓔ`, емодзі), стилізовані
  цифри (`𝟏`) та шістнадцяткове число замість IPv4 (`0x7f000001`); частина хоста, де змішано
  напрямки письма, як-от латинська літера з арабськими цифрами (#635); сегмент `.` або `..` у
  шляху, також як `%2e`. Таке ім'я можна задати у формі `xn--`. Помилка називає правило, але
  не адресу. Діє для `SetWebHook`, `SetWebHookWithFilter`, `CreatePayment`, `corporate.Auth`,
  `SignatureCreate`, `SaveWebhook`, а в `webhook/relay` для цілей і `IngressURL`. Хост і
  порт в `IngressURL` записують так само, як для цілі, зареєстрованої через HTTP (#635): імʼя з
  ASCII (`xn--`) без `_` або IP-адреса в канонічній формі, порт не порожній і без нуля на початку.
  `http`, приватні адреси й будь-який порт дозволені. Ціль, яку релей зберіг раніше, стає на паузу
  зі звітом в `OnError`; старт це не зупиняє. Ціллю не може бути й адреса самого релея в іншій
  формі: IPv6, що містить ту саму IPv4. Регістр, `:443`, крапка в кінці хоста, `приклад.укр`
  (крім `IngressURL`) і крапки всередині сегмента дозволені, як і раніше.

- **Увага: запити повторюються й після мережевих помилок (#587).** Читання й запити з
  `Idempotency-Key` SDK повторює після розриву зʼєднання чи тайм-ауту спроби так само, як після
  5xx: до 3 спроб, з тими самими паузами й у межах дедлайну контексту. Якщо зʼєднатися не
  вдалося зовсім (помилка DNS, відмова у зʼєднанні, TLS), нічого не надіслано, тож повторюється
  будь-який запит, також той, що надсилається один раз. Записів без ключа це стосується лише зі
  стандартним транспортом: інший, зокрема обгортка для трасування, може не повідомляти про свої
  зʼєднання. Решта записів після мережевої помилки не
  повторюється. `jar` повторює обидва пошуки після мережевої помилки теж. Тайм-аут діє на кожну
  спробу, тож без дедлайну контексту виклик може тривати довше, ніж раніше. Помилка, яка сама
  не мине (недовірений сертифікат, відмова вашого власного `HTTPDoer`), для читань теж
  повторюється, тож типово приходить на 0,75–1,5 с пізніше.
  `WithRetry(1, 0, 0)` вимикає всі повтори.

- **Увага: відповідь, що обірвалася, більше не кінець виклику (#587).** Читання й запити з
  `Idempotency-Key` SDK повторює, як після іншої мережевої помилки, також у `jar` та `installment`.
  Запис, відповідь на який не вдалося використати (обірвалася, задовга, не той JSON, немає ID), дає
  помилку, яка каже, що операція могла виконатися: банк запит прийняв. Те саме каже помилка з
  неочікуваним успішним статусом, наприклад 202. Це стосується й викликів без тіла відповіді: вони
  успішні, лише якщо відповідь прийшла цілою. Якщо JSON (обʼєкт, список чи рядок) встиг прийти
  цілим, запис успішний. Метод, який повертає лише помилку й очікує 200, приймає і 204.
- **Увага: помилка запису каже, що операція могла виконатися (#633).** Так після втраченої
  відповіді, тайм-ауту після надсилання, 408 і 5xx, а після відмови банку (4xx, також 429) чи
  невдалого зʼєднання — лише якщо так закінчилася попередня спроба того самого виклику. Якщо
  `monobank.NotSent` дає `true`, примітки немає. `*monobank.APIError`, `*installment.APIError` і
  `*url.Error` тоді всередині обгортки: діставайте їх через `errors.As`, а не приведенням типу.
  `os.IsTimeout(err)` і `err.(net.Error)` для такої помилки тепер дають `false`: беріть
  `errors.As` з `net.Error` або `errors.Is(err, context.DeadlineExceeded)`. Документація методів
  теж називає 429 відмовою. `acquiring.Client.Receipt` з адресою пошти так само каже, що лист
  могли надіслати.
- **Увага: відповідь 2xx з `errCode`, `errorCode` або `errorDescription` — помилка кожного виклику
  кожного пакета, навіть якщо у відповіді є все інше (#633, #663).** Це `*monobank.APIError` зі
  статусом відповіді й цим кодом чи текстом (`errCode` дає і `acquiring.Code`), в `jar` —
  `*jar.APIError`, в `installment` — `ErrIncompleteResponse` з назвою поля та його значенням у
  тексті. Для списання, повернення чи іншого запису результат після такої відповіді лишається
  невідомим. Не помилка — `null`, порожній рядок, `false`, а також список чи обʼєкт, де
  немає нічого іншого. Решта значень — помилка, число теж, зокрема `0`; для значення, що не є ні
  рядком, ні числом, текст помилки називає лише поле. Перевірка токена рахунку в relay діє за тим самим правилом.
  `corporate.Register` зі статусом `FAILED` і далі дає `ErrRegistrationFailed`, а з одним із цих
  полів поруч — ще й `*monobank.APIError`.
  - Винятки: `InvoiceStatus` (і `PollInvoice`), `SyncPayment`, `PaymentDirect` та `WalletPayment` в
    `acquiring`, і лише для `errCode`. Там код пояснює невдалу оплату, тож це помилка, лише коли поруч немає даних:
    `errText`, номер трасування, `null`, порожній рядок, а також список чи обʼєкт, де немає нічого
    іншого, даними не вважаються. `PollInvoice` після 200 з кодом `TMR` опитує далі.
  - **Разом із помилкою може прийти результат, не `nil`:** якщо поруч є ID створеного,
    його не втрачено. Так роблять `PreparePayment`, `CreateSalaryRegistry` і
    `SubmitSalaryRegistryBatch` у `business`; `Auth`, `AuthWithOptions` і `SignatureCreate` у
    `corporate`; `CreateOrder` і `CreateQRCartWithResponse` в `installment`; `CreatePayment` і
    `CancelPayment` у `personal`; створення в `openbanking`; записи в `acquiring`, зокрема
    `MonoPayKeyImport`. Після інших помилок результат такий, як раніше.
  - Власний запит через `Client.Do` дає таку помилку, якщо модель не може показати це поле. Може
    структура з полем, що має таке JSON-імʼя, `map`, `any`, тип із власним `UnmarshalJSON`,
    `*json.RawMessage`, `*[]byte` і `io.Writer`: для них помилка — лише відповідь без даних поруч.
- `acquiring.PaymentDirectResponse.ErrCode` — код невдалої оплати у відповіді `PaymentDirect` і
  `WalletPayment`. У специфікації цих відповідей його немає (#633).
- **Увага: видалення повторюються й після втраченої відповіді (#587).** `DeleteContact`,
  `DeleteContactsBatch`, `DeletePayslips` і `DeleteImport` у `business`, `RevokeConsent` і
  `CancelPayment` в `openbanking` SDK повторює, коли зʼєднання розірвалося чи минув тайм-аут спроби,
  а відповіді не було зовсім. Якщо відповідь почалася й обірвалася, вони не повторюються.
- **Увага: 4xx після повтору (#587, #633).** Якщо попередня спроба того самого виклику могла
  виконатися (наприклад, 502, а потім 403), помилка зберігає статус і каже, що операція могла
  виконатися, а виклик з `Idempotency-Key` треба повторювати з тим самим ключем.
- **Увага: 404 чи інший 4xx на повторене видалення або скасування (#587).** У `business` і
  `openbanking` 404 означає «вже видалено», лише якщо попередня спроба могла виконатися (відповідь
  загубилася або 5xx; не 429) і тіло 404 порожнє або JSON-обʼєкт. Інакше після такої спроби, а для
  `DeleteContactsBatch` завжди, `business` повертає помилку з `ErrOutcomeUnknown` і статусом, а
  `openbanking` читає стан. Якщо в `openbanking` і повтор, і читання стану дали 404, це тепер
  означає, що скасовано. Після самих лише 429 помилка банку повертається як є.

- **Увага: журнал рівня Debug показує шаблон маршруту замість шляху зі значеннями (#587).** Було
  `/personal/statement/<рахунок>/…`, стало `/personal/statement/{account}/{from}/{to}`. Шаблон
  знаходиться й тоді, коли базова адреса має власний шлях; так само в спанах `otelmonobank`.

- **Увага: інший текст помилок (#587).** Помилка декодування називає поле, а не його значення:
  `decode response: field "accounts[0].balance" is not a whole number`; `*json.UnmarshalTypeError`
  і далі знаходить `errors.As`. Відповідь, яка не є JSON, дає `not JSON (offset 0)` із місцем
  замість символу з неї. Текст остаточної помилки після повторів більше не починається з
  `transient HTTP 503:`.

- **Увага: `corporate` перевіряє запити до надсилання (#596).** Нічого не надсилається, а помилка
  називає поле, якщо:
  - `requestID` у `ClientInfo`, `MonoID`, `Transactions`, `TransactionsRange(Iter)`, `CheckAuth`,
    `CheckAuthStatus`, `SignatureStatus` чи `SignatureCancel` порожній, має пробіли на краях або
    керівні символи (`ErrEmptyID`);
  - у `SignatureCreate` не від 1 до 10 документів, немає назви чи типу, геш не з
    шістнадцяткових цифр (для `Dstu256` і `Gost` їх має бути 64), не задано `HashType`
    (банк узяв би застарілий Gost) або `CallbackURL` не є адресою, придатною для вебхука (`ErrInvalidSignatureRequest`). Адресу `http` поза
    localhost, яку раніше SDK надсилав, тепер пропускає лише `AllowInsecureCallback(true)`,
    призначений для тестів і налагодження; для `X-Callback` він діє, як і раніше;
  - період `Transactions` не йде від меншого до більшого або довший за 2 682 000 с
    (`bank.ErrInvalidTimeRange`);
  - право не є латинською літерою (`ErrInvalidPermissions`), `SendIDs` не мають вигляду `jar/…`
    (`ErrInvalidSendID`), `X-Callback` містить пробіли, логін, фрагмент, не-ASCII символи чи
    неможливий порт (`ErrInvalidCallback`, її текст тепер «corporate: invalid X-Callback»);
  - назва в `Rename` порожня або довша за 200 символів (`ErrInvalidCompanyName`).
- **Увага: неповна відповідь у `corporate` стала помилкою (#596).** Вона обгортає
  `monobank.ErrEmptyResponse`, коли бракує `id` у `GetSettings`, `permissions` у `ClientInfo`,
  `status` у `RegistrationStatus` і `RegistrationCancel` (а для `Approved` і `keyId`), `requestId`
  чи статусу документа в `SignatureStatus`; `ClientInfo` і `SignatureStatus` разом із помилкою
  повертають те, що вдалося прочитати. Після `Auth`, `Register` і `SignatureCreate`
  помилка каже, що запит міг бути створений; `SignatureCreate` разом із нею повертає відповідь,
  якщо в ній є `requestId`.
  `MonoID` із самими пробілами в полях повертає `ErrNoMonoIDData`.
- **Увага: `corporate.Auth`, `AuthWithOptions`, `Register` і `SignatureCreate` надсилаються один раз
  і з `WithUnsafeRetries` (#596).** `RegistrationStatus` лише читає, тож повторюється, як `GET`.
- **Увага: `corporate.Register`, `RegistrationStatus` і `RegistrationCancel` звіряють відкритий ключ
  (#596).** Без ключа береться ключ, яким клієнт підписує запити; інший ключ відхиляється
  (`ErrPublicKeyMismatch`). Якщо власна реалізація `auth.CorpAuthMakerAPI` не має `PublicKeyPEM`,
  переданий ключ надсилається як є, а без ключа повертається `ErrNoPublicKey`. `X-Key-Id` у цих
  запитах більше не надсилається: за специфікацією він не потрібен.

- **Увага:** `openbanking.RequestTestCertificate` на продакшн-адресі (типова для `New`)
  повертає `ErrInvalidRequest`, нічого не надсилаючи (#590). Створюйте клієнт через
  `NewSandbox`.
- **Увага:** з `monobank.KeyedLimiter` типовий ключ `openbanking.Accounts`, `Balances` і
  `Transactions` — ID згоди, а не порожній (#590). Ключ із `WithLimiterKey` має пріоритет.
- `openbanking`, тестові сертифікати (#590): 201 без тіла — успіх; якщо тіло 201 не
  читається — `*AcceptedError`; `TestCertificateStatus` повторюється після 429 і 5xx, як
  читання; CSR у вигляді PEM SDK сам кодує в base64.
- **Увага:** `openbanking.RequestTestCertificate` і `TestCertificateStatus` приймають лише запит
  на сертифікат: один блок PEM або його base64, інакше `ErrInvalidRequest`, нічого не
  надсилаючи (#590). Текст навколо блока відкидається.

- **Увага: `openbanking` повідомляє про неповні відповіді (#589).** Раніше відсутнє поле
  читалося як порожнє значення.
  - Відсутнє, `null` або порожнє обов'язкове поле (ID, статус, `accounts`, `balances`,
    `account`, поля згоди) — помилка, сумісна з `monobank.ErrEmptyResponse`.
  - Якщо `CreateConsent`, `StartConsentAuthorisation`, `CreatePayment` чи
    `StartPaymentAuthorisation` отримав 201, а відповіддю не можна скористатися, помилка —
    `*AcceptedError`. Не повторюйте виклик: об'єкт може існувати. Прочитане (зокрема ID)
    метод повертає разом із помилкою, тіло — в `AcceptedError.Body`. Перевіряйте цю помилку
    першою: причиною в ній може бути тайм-аут, але як `net.Error` вона тайм-аутом не є.
  - `_links.next` з адресою, у якій не читається `pageId`, — `ErrUnreadablePageLink` від
    `Transactions` разом зі сторінкою. Раніше така сторінка вважалася останньою. Посилання без
    адреси й далі означає останню сторінку, `Links.Next` тоді `nil`. `NextPageID` тепер читає
    `pageId` і з адреси, шлях якої не розбирається.
  - `PSU.IDType` без `ID` і `CorporateIDType` без `CorporateID` — `ErrInvalidRequest`.
- **Увага:** `openbanking.CreateConsent` і `StartConsentAuthorisation` надсилаються один раз і з
  `WithUnsafeRetries` (#589): друга згода може замінити першу.
- **Увага:** текст помилки API в `openbanking` — код і текст першого повідомлення банку (#589).
  Вони ж у `APIError.ErrorCode` і `ErrorDescription`, які досі були порожніми. Якщо
  повідомлення нема, текст так і каже; тіло лишається в `APIError.Body`.
- `openbanking`: поле рядка виписки з іншим типом, ніж у специфікації, більше не є помилкою
  всієї сторінки (#589). Число замість тексту зберігається як записане, призначення текстом
  стає списком з одного елемента, решта лишається порожньою. Так само читається рахунок
  сторінки. Рядок `null` — помилка, як і будь-який рядок, що не є об'єктом.
- `openbanking`: помилка розбору відповіді називає поле, але не його значення (#589). Для дати
  це тепер `*json.UnmarshalTypeError`, а не `*time.ParseError`.
- `openbanking.RevokeConsent` і `CancelPayment` читають статус із власним `X-Request-ID`, а не з
  тим, що заданий через `ContextWithRequestID` (#589).
- **Увага: `openbanking.Accounts` і `Balances` повертають рядки, які вдалося прочитати, разом із
  помилкою `ErrUnreadableRow` про решту (#672).** Пропущено рахунок без `resourceId` і баланс без
  придатного `balanceAmount` (сума й код валюти з трьох великих латинських літер) або з
  `creditLimitIncluded`, що не є `true` чи `false`; помилка називає місце рядка, від 0. Якщо рядок потрібен, перевіряйте `err`, а не лише результат.
- **Увага: `openbanking.TestCertificateStatus` зі статусом `approved` без сертифіката — помилка,
  а запит на сертифікат із ключем, що не є ECDSA, `RequestTestCertificate` відхиляє до надсилання
  з `ErrInvalidRequest` (#672).**
- **Увага: `openbanking.StartConsentAuthorisation` і `StartPaymentAuthorisation` повертають
  `*AcceptedError`, якщо посилання `scaRedirect` прийшло без адреси (#672).** Авторизацію створено, і
  вона повертається поруч із помилкою. Відповідь без цього посилання — не помилка.
- `openbanking.StartAuthorisationResponse` у `fmt` та `slog` показує не ID авторизації, а лише те, чи
  він є (#672).
- `openbanking.AccountOptions` і `openbanking.CreateConsentResponse` у `fmt` та `slog` показують лише
  кінець ID згоди, як monobank-rs: `***` і останні 4 символи, а якщо в ID до 8 символів — `***`
  (#693). JSON і самі значення не змінилися.

- **Увага: неповні відповіді `personal`, `corporate` і `bank` тепер є помилкою (#593).** `null`
  замість виписки чи курсів, дані клієнта без `clientId` (лише `personal`), статус або скасування
  платежу без `paymentId` чи `status`, ключ банку без `serverKeyId` дають помилку, що відповідає
  `monobank.ErrEmptyResponse`; рядок виписки без `id`, `time` або `amount` — помилку з його
  номером. Раніше це читалося як порожній результат. `ClientInfo`, `PaymentStatus`,
  `CancelPayment` і `CreatePayment` разом із такою помилкою повертають те, що вдалося
  прочитати, тож перевіряйте `err`, а не результат на `nil`. Помилка `CancelPayment` після
  відповіді 200 каже, що платіж може бути скасований. У тестах із `monobanktest.WithClientInfo` задайте `ID`.
- **Увага: `personal.CreatePayment` перевіряє отримувача й призначення до запиту (#593)**:
  реквізити лише одного виду, IBAN, код, картка (з контрольною цифрою) і телефон у форматах
  специфікації, призначення 3–420 символів і не з самих пробілів. Номер із `+` або пробілами
  відхиляється.
- **Увага:** `personal.Transactions` відхиляє `bank.ErrInvalidTimeRange` період, у якому `to` не
  пізніше за `from`, і довший за 2 682 000 с (#593). Нульовий `to` не перевіряється.
- **Увага:** адреса вебхуку чи callback у `personal`, `corporate`, `business` і `webhook/relay` не
  може містити пробілів, порту поза 1–65535 чи неможливого хоста, як-от `1.2.3.4.5` (#593).
  Ціль `webhook/relay` з такою адресою у файлі стану не зникає: вона на паузі, а `OnError`
  отримує попередження.
- **Увага:** `bank.Rates.Convert` за відсутності курсу пари рахує через гривню замість
  `ErrNoRate` (#593). Це оцінка, а не курс банку; `Rates.Pair` покаже, чи є курс самої пари.
- `personal.PaymentStatus` лише читає, тож повторюється після 429 і 5xx, як `GET` (#593).
- `bank.ServerKey.ServerTime` без часу у відповіді є нульовим `time.Time`, а не 1970 роком;
  у логах банка без балансу не показує `0` (#593).

- **`installment` типово повторює виклики, що лише читають** (стан, дані й інформація про
  заявку, перевірка сплати, перевірка клієнта, звіт, гарантійні листи): до 3 спроб після 429,
  500, 502, 503, 504 і мережевих помилок, з паузою від 500 мс до 30 с або за `Retry-After`, у
  межах дедлайну контексту. Тайм-аут HTTP-клієнта діє на кожну спробу, тож без дедлайну
  контексту виклик може тривати довше, ніж раніше. Виклики, що створюють або змінюють,
  надсилаються один раз, як і досі. Якщо ви повторюєте запити самі, вимкніть це через
  `installment.WithRetry(1, 0, 0)` (#583).

- **Увага: `installment` повертає помилку там, де відповідь 200 не дає того, заради чого зроблено
  виклик (#672).** Усі вони — `ErrIncompleteResponse`:
  - `ReturnOrder` зі статусом, відмінним від `OK`. Банк міг прийняти повернення: помилка має статус
    і повідомлення банку, відповідь повертається разом із нею;
  - `OrderState`, `ConfirmOrder` і `RejectOrder` з відповіддю про інший `order_id`;
  - дані гарантійного листа без жодного поля специфікації;
  - операція в `DailyReport`, що не є об'єктом, без `order_id` або без придатної `total_sum`,
    `transferred_sum` чи `commission`, і повернення в `OrderData` без придатної суми. Решта рядків повертається разом із помилкою, яка
    називає номер пропущеного, від 1. Не підсумовуйте такий результат.
- **Увага: `installment.CreateOrder` і `CreateQRCartWithResponse` перевіряють `ResultCallback` до
  надсилання (#672):** це абсолютний `https` URL із хостом і без пробілів, інакше
  `ErrInvalidResultCallback`. Відхиляються також адреси з логіном, з fragment, зі зворотною скісною
  рискою та із сегментами `.` і `..` у шляху. `http` приймається лише на localhost і loopback-IP; для розробки його
  дозволяє `installment.WithInsecureResultCallback(true)`, решта перевірок адреси діє й тоді.
  Порожній у `CreateOrder` не надсилається, як і раніше.

- **Увага: `installment` перевіряє налаштування в `New` і відхиляє неповні відповіді (#582).**
  `New` повертає `ErrInvalidBaseURL`, якщо базова адреса без схеми `http(s)` чи хоста або має ім'я
  користувача, пароль, порт поза 1–65535, query чи fragment; скісні риски в кінці адреси
  відкидаються. Доступ до власного проксі за логіном задавайте в `Transport` клієнта з
  `WithHTTPClient`. Id магазину з самих пробілів — `ErrEmptyStoreID`, з керівним символом —
  `ErrInvalidStoreID`; секрет із самих пробілів — `ErrEmptySecret`.
  `OrderState`, `ConfirmOrder` і `RejectOrder` без `order_id` у відповіді та `ReturnOrder` без
  `status` повертають `ErrIncompleteResponse`. Після `ConfirmOrder`, `RejectOrder` і
  `ReturnOrder` ця помилка означає, що банк міг уже виконати дію: її текст радить прочитати
  стан замовлення, перш ніж повторювати виклик.
  Порожній рядок замість суми — `ErrInvalidMoney`, а не 0; виняток — суми в даних гарантійного
  листа, де сама сума дорівнює нулю, а текст лишається в полі `…Raw`. `ParseCallback` і `CallbackHandler`
  відхиляють `order_id` чи `state` із самих пробілів. Порожні `AdditionalParams`,
  `FinancialCompanyMerchantInfo` та `Invoice` гарантійного листа не потрапляють у запит. У логах
  і `fmt` замість довжини `sign_len` і `stamp_len` тепер `sign:***` і `stamp:***`.

- **Увага: `acquiring.Client.FinalizeInvoice` із сумою 0 повертає `ErrInvalidAmount` (#603)** і нічого
  не надсилає: специфікація вимагає `amount`. Раніше запит ішов без суми. Щоб списати весь
  холд, передайте його суму.
- **Увага: `acquiring` відхиляє до надсилання запити, які не відповідають специфікації (#603).**
  Нова помилка `ErrInvalidRequest`: `WalletPayment` і `SyncPayment` не рівно з одним джерелом
  оплати чи без валюти, `WalletPayment` без `InitiationKind`; `SubscriptionCreate` з `Interval`
  не у формі `1d`, `2w`, `1m`, `1y`; `SubscriptionEdit` з дією, відмінною від `cancel`; відʼємні
  `Limit` і `Page` у списках підписок (0, як і раніше, означає типове значення);
  `MonoPayKeyImport` без ключа; `Receipt` з адресою із самих пробілів (порожня, як і раніше,
  означає «без листа»); `Language` повернення за POS, відмінна від `uk` і `en`. `DateTo`, раніший
  за `DateFrom`, дає `ErrInvalidPeriod`. У кошику назва чи код із самих пробілів дають
  `ErrBasketName` і `ErrBasketCode`.
- **Увага: `acquiring.Client.MonoPayKeyImport` і `MonoPayKeyDelete` надсилаються один раз (#603)**,
  навіть із `WithUnsafeRetries`: повтор міг додати ключ удруге або показати виконане видалення як
  помилку.
- `acquiring`: безкоштовний рядок кошика надсилається з `"total":0` (#603). `Terminal` і
  `TerminalListResponse` приховують назву в логах і `fmt`. `WithCMS` не надсилає значення із
  самих пробілів, а друге значення надсилає й без нього. Текст `ErrInvalidPeriod` більше не
  згадує виписку.
- **Увага: `acquiring` перевіряє відповіді 200 (#602).** Раніше відповідь без потрібних полів
  декодувалася як порожня. Тепер запис без ID чи статусу (для рахунку й підписки без ID чи
  `PageURL`) повертає помилку, у тексті якої сказано, що операцію могло бути виконано, з ID, якщо
  він відомий, і разом із тим, що вдалося прочитати. Так само, якщо зʼєднання обірвалося посеред
  тіла чи воно довше за `WithMaxResponseSize`; ціле JSON-значення перед обривом приймається.
  Відсутнє, `null` чи порожнє поле відповідає `monobank.ErrEmptyResponse`. Читання без
  обовʼязкових полів, `errCode` замість списку й текст після JSON теж дають помилку.
  `RemoveInvoice`, `SubscriptionEdit`, `SubscriptionRemove`, `POSTransactionCancel`,
  `QRResetAmount`, `DeleteCard` і `MonoPayKeyDelete` повертають таку помилку за `errCode` у тілі
  200 і за обірваного тіла, навіть якщо не прийшло нічого: там міг бути `errCode`. Порожнє тіло,
  204 чи ціле JSON-значення без `errCode` означає успіх (#664).
- **Увага: `Statement`, `SubscriptionList` і `SubscriptionPayments` в `acquiring` повертають
  прочитані рядки разом із помилкою (#602)**, якщо в іншому рядку немає ID, статусу, суми чи
  валюти, або не читаються `profitAmount`, `agentFee` чи `splitReceiverList`. Так само `Wallet` з
  карткою без токена чи номера та `InvoiceStatus` з історією повернень і `finalAmount`.
  `SubscriptionListAll` і `SubscriptionPaymentsAll` віддають таку помилку після рядків сторінки й
  читають далі, якщо цикл не зупинено; порожня сторінка перед останньою їх більше не закінчує
  (три поспіль закінчують помилкою), а рядки без `totalPages` закінчуються помилкою. Інші поля,
  що не читаються, лишаються порожніми, а числа замість тексту в кодах (`rrn`, `approvalCode`) і
  валюта текстом приймаються. З `metadata` лишаються рядкові значення, навіть якщо є інші.
- **Увага: `acquiring.Client.PollInvoice` перечікує 408, 429, 5xx і запит без цілої відповіді
  (#602)** до свого дедлайну, з паузою `Interval` або довшою з `Retry-After`; раніше така помилка
  закінчувала опитування. Якщо пауза довша за дедлайн, `ErrPollTimeout` повертається одразу й
  містить цю помилку. Без `Timeout` і дедлайну контексту опитування недоступного банку триває,
  доки контекст не скасовано. З іншою помилкою повертається останній відомий стан, а не nil.
- **Увага: `acquiring.ReconcileStatement` (#602)** додає лише повернення у валюті рахунку;
  повернення в іншій валюті чи сума понад int64 завжди дають розбіжність `refund`. З кількох
  рядків одного рахунку рядок `success` пояснює рядки `failure` і старіші `hold` та `processing`,
  решта порівнюється: кожен наступний `success` дає розбіжність `extra`, а повернення всіх рядків
  додаються. Повернення, яке є лише в пропущеному рядку, теж дає розбіжність `refund`. Локальний
  статус `reversed` збігається з `success`, якщо повернуто всю суму.
- **Увага: `acquiring.ReconcileStatement` і дати рядків (#640).** Рядок `hold` чи `processing`
  пояснено, лише якщо обидві дати можна прочитати і він старіший за оплачений; інакше його
  порівняно, хоч би де він стояв у виписці. Однакові в усіх полях рядки з такою датою рахуються як
  один, також в `OnlyRemote`, де раніше були всі; без неї кожен рядок окремий, тож другий `success`
  дає `extra`. Дата в році 1 означає, що дати немає, а той самий момент у різних часових поясах —
  та сама дата. Порядок рядків у виписці на результат не впливає.
- **Увага: `acquiring.ReconcileStatement` завжди звіряє повернення (#640).** `LocalPayment` без
  `Refunded` означає, що ви не знаєте про жодне, тож кожне повернення у виписці дає розбіжність
  `refund`, також для локального статусу `reversed`. Раніше `Clean()` давав `true`, хоча банк
  повернув гроші; тепер без `Refunded` досить одного повернення у виписці, щоб він дав `false`.
  Якщо ви не ведете обліку повернень, замість `Clean()` перевіряйте, що `OnlyRemote` і `OnlyLocal`
  порожні, а в `Mismatches` немає розбіжностей з іншим `Reason`, ніж `refund`.

- **Увага: виклики, що рухають гроші, надсилаються один раз і з `WithUnsafeRetries` (#577).**
  Банк не описує для них дедуплікації, тож автоматичний повтор після 5xx міг виконати операцію
  двічі. Опція більше не діє на: `acquiring` — `CreateInvoice`, `CancelInvoice`,
  `CancelInvoicePartial`, `FinalizeInvoice`, `FinalizeInvoicePartial`, `RemoveInvoice`,
  `PaymentDirect`, `SyncPayment`, `WalletPayment`, `POSTransactionCancel`,
  `POSTransactionCancelWithResponse`, `QRResetAmount`, `SubscriptionCreate`,
  `SubscriptionEdit`, `SubscriptionRemove`; `openbanking` — `CreatePayment`,
  `StartPaymentAuthorisation`; `personal` — `CancelPayment` (`CreatePayment` уже був таким).
  Якщо ви вмикали опцію, тепер отримаєте 429 чи 5xx після першого запиту: перевірте стан
  операції, перш ніж повторювати. Без опції клієнт, як і раніше, не повторює ці виклики. Три виклики `business` із
  `Idempotency-Key` повторюються, як і раніше; решту `POST` опція повторює, крім
  тих, чий godoc каже, що запит надсилається один раз.

- **Увага: порожній або з самих пробілів ID у запиті чи тілі відхиляється до запиту (#563).** Інші
  значення надсилаються без змін. `acquiring`: `ErrEmptyID` для всіх обов'язкових ID, а
  `SubscriptionEdit`, який ID не перевіряв, тепер теж; помилка `SubscriptionPayments` без
  `SubscriptionID` відповідає `ErrEmptyID`. `personal`: `ErrEmptyID` для `PaymentStatus`,
  `CancelPayment` і `ExternalID` у `CreatePayment`. `corporate`: `ErrEmptyID` для `RevokeGrant`,
  `SignatureStatus` і `SignatureCancel`. Помилка в `acquiring` і `personal.PaymentStatus` /
  `CancelPayment` тепер обгорнута й називає аргумент або поле: порівнюйте її через `errors.Is`,
  а не `==`. `business`: `ErrInvalidRequest` для
  `PaymentStateByReference`, `PayslipPDF`, `UploadPayslips` і `DeletePayslips`;
  `ErrOperationRefRequired` для значення з самих пробілів у `Operation`.
- **Увага: `jar.Client.ByLongID` повертає помилку, якщо у відповіді немає `jarId`, `amount` чи
  `currency` (#594).** Раніше такі поля ставали нулем або порожнім рядком.
- **Увага: `jar.Client.ByShortID` перевіряє id до запиту (#594).** Id із самих пробілів —
  `ErrEmptyClientID`, а не з латинських літер і цифр (наприклад, ціле посилання) — новий
  `ErrInvalidClientID`.
- **Увага: вилучені валюти тепер мають назву й свою кількість знаків (#594).**
  `currency.Code(191).String()` повертає `HRK` замість `191`; `BYR` не має дробових знаків, тож
  125 — це `125 BYR`, а не 1.25. `business.Account.BalanceMoneyChecked`,
  `business.BalancePoint.MoneyChecked` і `business.WebhookPayment.AmountMoney` перераховують
  такі валюти замість `ErrUnknownCurrency`.
- `money.ParseMajor` приймає зайві нулі в кінці дробової частини (#594): `"1.500"` у гривнях —
  це 1.50. Інші зайві знаки, як і раніше, помилка.
- **Увага: `business` відхиляє до надсилання запити, що не можуть бути правильними (#581).**
  Помилка називає поле, а для отримувача й номер рядка, і ніколи не повторює значення.
  - `PreparePayment`: `Currency` має бути `980`, єдина валюта за специфікацією. **Якщо ви
    передавали `"UAH"`, як у попередньому прикладі в документації пакета, замініть на `"980"`.**
    Ключ ідемпотентності — без пробілів на краях і без керівних символів; решта ключів
    надсилається без змін.
  - `CreateSalaryRegistry` і `SubmitSalaryRegistryBatch`: обов'язкові `SenderIBAN`,
    `SalaryRegistryType`, `From` і `To` (`YYYY-MM-DD`, `To` не раніше за `From`), `IBAN` кожного
    отримувача; для `CreateSalaryRegistry` ще `RegistryName`, `FullName` і щонайменше один
    отримувач. **Один неправильний рядок зупиняє весь реєстр чи пакет до надсилання**; помилка
    називає перший такий рядок.
  - `SubmitSalaryRegistryBatch` і `SearchSalaryRegistryRecipients`: людину визначає або `INN`, або
    `DocumentType` з `DocumentNumber`. Обидва разом чи жодного — помилка: за специфікацією
    рядок пакета з обома зберігається з помилкою і не оплачується, а пошук відповідає 400.
    Пошук без `RegistryID` і без `RegistryReference` теж відхиляється (400 за специфікацією).
  - `CreateContact` і `CreateSalaryRegistry`: `INN`, `DocumentType` чи `DocumentNumber` із самих
    пробілів або, без `INN`, документ без типу чи номера.
  - `AccountBalances`: справжні дати `YYYY-MM-DD`, `dateTo` не раніше за `dateFrom`.
  - `SaveWebhook` (`ErrInvalidWebhook`): `Login` чи секрет із самих пробілів.
  - Рік `0000` у датах і в періоді розрахункових листів.

  Решта помилок — `business.ErrInvalidRequest`. Нових експортованих імен немає.
- **Увага: `business`: відповідь, якою не можна скористатися, тепер помилка (#580).** Помилка
  відповідає `monobank.ErrEmptyResponse` і називає поле, а в списку й номер рядка; раніше на
  місці відсутнього був нуль або порожня структура.
  - `Accounts`, `Account`: немає `iban` чи `balance` або там `null`; `AccountBalances`: немає
    `balance`; `Statement`, `StatementAll`: немає `amount`.
  - `Operation`: немає `id` чи `amount`; `ContactByID`: немає `id`;
    `SearchSalaryRegistryRecipients`: немає `registryState`.
  - `UploadPayslips`, `ImportStatus`, `SendPayslipsToMobile`: немає `result`, статусу чи однієї з
    кількостей. Для `UploadPayslips` і `SendPayslipsToMobile` така помилка, як і відповідь 200,
    яку не вдалося розібрати, відповідає ще й `business.ErrOutcomeUnknown`: листи могли бути
    завантажені або надіслані, тож перед повтором перевірте `ImportStatus`.
  - `StatementAll`: операція поза запитаним періодом (`business.ErrStatementOrder`) зупиняє ітератор,
    а операція без часу дає помилку рядка (`monobank.ErrEmptyResponse`); раніше їх мовчки пропускали.
  - `ContactsAll`, `SearchContactsAll`: та сама сторінка тричі поспіль зупиняє ітератор з
    `monobank.ErrEmptyResponse`, незалежно від `hasMore`.

  Тестові заглушки, що відповідали `{}`, тепер отримають помилку.
- **`business.StatementAll`: `pageSize` 0 означає 500, а не типові для банку 10 (#580).** Довгий
  період коштує менше запитів. На кожному краю ітератор просить на секунду більше й відкидає
  зайве, бо специфікація не каже, чи входять межі до періоду. З нульовим `to` секунди з майбутнього
  він не просить, крім випадку, коли лишилася одна секунда.
- **Увага:** `business.StatementAll` з `to` раніше за `from` повертає одну помилку
  `bank.ErrInvalidTimeRange` (також `business.ErrInvalidTimeRange`) замість порожнього
  результату, також із нульовим `to`, коли `from` у майбутньому (наприклад, опитування з
  `from` = остання операція + 1 с).
- **Увага:** `business.PreparePayment` відхиляє `ErrInvalidRequest` порожні або з самих
  пробілів `SenderIBAN`, `Receiver.IBAN`, `Receiver.EDRPOU`, `Receiver.Name`,
  `UltimateDebit.ID`, а також `Destination` і непорожній `ExternalReference` з самих пробілів.
- **Увага:** `acquiring.WalletPayment` відхиляє `ErrEmptyID` непорожні `CardToken`, `GToken` і
  `AToken` з самих пробілів.
- **Увага:** `corporate.RevokeGrant` відхиляє `ErrEmptyID` також `requestID` з пробілами на
  краях або керівними символами. Так само роблять решта викликів `corporate` з `requestID` (#596).
- **Увага.** `bank.DrainWindow` повертає `ErrInvalidTimeRange` для `to < from` замість порожнього успішного результату. Запитів немає (#392).

- **Увага: порожній ідентифікатор у шляху або самі пробіли тепер відхиляються до запиту (#524).**
  Для виписок `personal` і `corporate` повертають `ErrEmptyID`, для `jar.ByLongID` —
  `jar.ErrEmptyJarID`. У `business` методи `Account`, `AccountBalances`, `PaymentState`,
  `Statement` і `StatementAll` повертають помилку, сумісну з `ErrInvalidRequest`.

- **Увага: пробільний `Consent-ID` і некоректна дата рахунку в гарантійному листі тепер
  відхиляються до запиту (#518).** `openbanking` повертає `ErrMissingConsentID`, а три методи
  гарантійних листів `installment` перевіряють передану дату рахунку й повертають
  `ErrInvalidInvoice`.

- **Увага: `installment.CreateOrder` тепер надсилає поле `type` навіть за порожнього
  `Program.Type` (#520).** У такому разі метод надсилає `"payment_installments"`.
  Непорожнє значення передає без змін. За специфікацією поле не використовується,
  значення надсилається за замовчуванням для сумісності.

- **Увага: `acquiring.ClassifySubscription` для активної підписки без оплат повертає
  `HealthAwaitingFirstPayment` (#515).** Доступ і пільговий період ще не діють. Так само й
  для відповіді без `summary`: вона декодується як 0 оплат.

- **Увага: `acquiring.ClassifyCharge` для успішного списання з гаманцем `WalletFailed`
  повертає `HealthActive` (#515).** Раніше було `HealthWalletDead`.

- Увага: клієнти інакше друкуються у `fmt` і slog (#523). Весь вивід `fmt` — тепер лише
  маскований вигляд; наприклад, у текстовому slog режим `acquiring.Client` — це
  `client.mode=test`. Типізований nil-вказівник на клієнт у slog дає значення
  «LogValue panicked» замість `<nil>`, тож перевіряйте на nil перед записом. Структура, що
  вбудовує клієнта, успадковує його `Format` і `LogValue`: `fmt` друкує лише клієнта, без
  решти полів структури.

- **Увага: `installment.Client`, надрукований або записаний у slog як значення (`*cli`), тепер
  маскується, як і вказівник (#504).** Було: поля структури, зокрема базова адреса як є (ключ
  магазину не показувався й раніше); стало:
  `{storeID:… secret:*** baseURL:https://u2.monobank.com.ua}`, від адреси лише схема, хост і
  порт. `LogValue`, `String`, `GoString` і `Format` мають тепер отримувач-значення; набір методів
  `*installment.Client` не змінився, `installment.Client` отримав ці чотири методи.

- **Увага: списки з маскою друкуються однаково з кожним дієсловом `fmt` (#505).** Було: вказівник
  на `bank.Accounts` та інші списки з розділу Added — `&[{…}]`, а `%#v` — `bank.Accounts{{…}}`;
  стало: `[{…}]`. `%v` самого списку не змінився.

- **Увага: адреса, у хості якої є керівний, невидимий символ чи символ зміни напрямку або
  хибний UTF-8, друкується в логах, `fmt` і текстах помилок як `***` (#505).** Було: хост як є;
  стало: `***`. Хости звичайними літерами, зокрема кирилицею, друкуються, як і раніше.

- **Увага: наявна маска в логах і `fmt` стала суворішою в `bank` і `business` (#503).** Було →
  стало:
  - імена: перша літера й стільки зірочок, скільки літер (`О*****`) → перша літера й `***`
    (`О***`), ім'я з однієї літери — `***`;
  - `bank.Transaction.CounterName`: перша літера → `***`;
  - `bank.Account`: `id` видно → `***`, як у `webhook.Data`; `bank.Jar`: `id` видно → `***`;
  - `business.SalaryRecipient`: `amount` видно → `amountSet:true`;
  - `business.Contact`: `leClientID` видно → `leClientIDSet:true`;
  - `business.SalaryRegistryStatus`: `declineReasonLen` показував довжину причини → поля нема,
    лишилося `declineReasonSet`;
  - `business.WebhookPayment` і `business.WebhookEvent`: IBAN показували країну й останні 4
    символи, ім'я контрагента — першу літеру → `***`;
  - IBAN із 7–8 символів і маска картки з 5–6, а також такі значення з не-ASCII символом:
    було видно частину → приховано цілком.

  Якщо ви шукаєте в логах за цими значеннями, записуйте потрібне поле окремо, наприклад
  `slog.String("account", acc.AccountID)`. JSON не змінився, нових експортованих імен немає.

- **Увага: наявна маска в логах і `fmt` стала суворішою в `installment`, `corporate`,
  `openbanking` і `bank` (#464).** Телефони (`ClientPhone`, `SellerPhone`,
  `ValidateClientRequest.Phone`, `RegistrationRequest.Phone`) та email
  (`RegistrationRequest.Email`) — це тепер `***` цілком, а від `RegistrationRequest.Name`
  видно лише першу літеру. Імена в `installment`, `corporate` і `openbanking` друкуються як
  перша літера й `***` (`О***`), раніше кількість зірочок показувала довжину.
  `installment.Client` показує від базової адреси тільки схему, хост і порт, а
  `bank.ClientInfo` так само показує `webHookUrl`, зокрема без запиту й фрагмента.
  Надто короткий або не-ASCII IBAN чи номер картки в `installment`, як і такий IBAN в
  `openbanking`, приховується цілком. Якщо ви шукаєте в логах за цими значеннями, записуйте
  власний ідентифікатор окремим полем. JSON не змінився.

- **Увага: адреса без `//` після двокрапки друкується в логах і `fmt` як `***` (#464).** Для
  схем, відмінних від `http`, `https`, `ws`, `wss` і `ftp`, маска показує схему, лише якщо за
  двокрапкою йде `//`: `myapp://callback` — це, як і раніше, `myapp://***`, а `myapp:done`,
  `mailto:…` і `localhost:8080` — тепер `***`, раніше `myapp://***`, `mailto://***` і
  `localhost://***`. Правило спільне для полів з адресами в усіх типах із маскою й для
  текстів помилок і збігається з monobank-rs. Адреси `http` і `https` друкуються, як і
  раніше: схема, хост і порт. JSON не змінився.

- **Увага: `installment`: виклики гарантійного листа відхиляють порожній номер заявки й
  пробільний номер рахунку (#496).** `GuaranteeLetterPDF`, `GuaranteeLetterData` і
  `GuaranteeLetterDataV2` не надсилають запит, у якому `OrderID` порожній або з самих
  пробільних символів (`ErrEmptyOrderID`) чи `Invoice.Number` складається з самих пробільних
  символів (`ErrInvalidInvoice`, як у `CreateOrder`). Порядок перевірок: `nil`, `OrderID`,
  `Invoice.Number`. Раніше такі запити йшли до банку. Порожній `Invoice.Number` означає «не
  задано» й у запит не потрапляє, тож рахунок лише з `Date` надсилається, як і раніше. Якщо
  виклик тепер відхиляється: передайте id заявки, який повернув `CreateOrder`, і справжній
  номер рахунку або лишіть номер порожнім. Нових експортованих імен немає.

- `webhook/relay` екранує керівні символи в назвах хостів у звітах про помилки (#499).

- **Увага: `acquiring`: тексти помилок про суму, тип платежу, період і кошик більше не містять
  значень (#454).** Раніше текст цитував значення, яке передав виклик: `got -5`,
  `PaymentType "verification"`, дати `from` і `to`, а в кошику назву товару (`item "Кава"`),
  кількість, ціну й суми. Тепер він називає поле запиту й правило, наприклад
  `CancelRequest.Amount must not be negative`, а в кошику ще й позицію рядка, від 0, як у
  `BasketOrder[i]`: `acquiring: basket item code is required (item 2)`. Позицію додають
  `Basket.Add` і `AddItem`; `BasketItem.Validate` і `NewBasketItem` самі її не знають і
  повертають сентинел, а для кількості, що не є скінченним числом, добутку, що не вміщується,
  та підсумку з округленням — сентинел з коротким поясненням без значень. Зачеплено
  `ErrInvalidAmount` (`CancelInvoice`, `FinalizeInvoice`, обидва `*Partial`, `CreateInvoice`,
  `PaymentDirect`, `WalletPayment`, `SyncPayment`, `POSTransactionCancel`,
  `SubscriptionCreate`, `SubscriptionEdit`), `ErrInvalidPaymentType`, `ErrInvalidPeriod` у
  `Statement` і `ErrBasketCode`, `ErrBasketQty`, `ErrBasketSum`, `ErrBasketOverflow`,
  `ErrBasketTotal`. Сентинели, `errors.Is`, умови відмови й запити не змінилися. Якщо код
  порівнює чи розбирає текст цих помилок, переведіть його на `errors.Is`. Нових експортованих
  імен немає.

- **Увага: `acquiring`: наявна маска в логах і `fmt` стала суворішою (#463).** `CardData` і
  `SyncCardData` показують лише останні 4 цифри номера картки, `ApplePayPayload` і
  `GooglePayPayload` приховують `Token` цілком, `WalletCard` і `InvoiceStatusResponse` —
  `maskedPan`. `InvoiceStatusResponse` замість `reference` показує `referenceSet`, а в
  `paymentInfo` тепер видно також `approvalCode`, `rrn`, `tranId`, `terminal`, `bank`,
  `country`, `fee` і `agentFee`. У v2.3.0 ці типи друкувалися без маски. Якщо ви шукаєте в
  логах за `reference`, записуйте його окремим полем:
  `slog.String("reference", inv.Reference)`. JSON не змінився.

- **Увага: `installment.DailyReport` і `openbanking` відхиляють значення, які не можуть бути
  правильними (#497).** Запит не надсилається, помилка не повторює значення; раніше такі запити
  йшли до банку.
  - `installment.DailyReport`: дата із самих пробільних символів дає `ErrEmptyDate`, як і порожня,
    а та, що не є справжньою датою у формі `YYYY-MM-DD` (`2024-1-15`, `2024-02-30`, дата з часом
    чи з пробілами навколо), — нову `installment.ErrInvalidDate`. Беріть
    `t.Format(time.DateOnly)`.
  - `openbanking`: id згоди, рахунку, платежу й авторизації із самих пробільних символів дає
    `ErrEmptyID`, як і порожній. Передавайте id таким, як його повернув банк.

  Нове експортоване ім'я: `installment.ErrInvalidDate`. Інтерфейси `API` не змінено.

- **Увага: `Error()` помилок банку екранує невидимі й керівні символи (#472).** Стосується
  `monobank.APIError`, `acquiring.APIError` і `jar.APIError`: текст помилки лишається в одному
  рядку й читабельним у логах. Перенесення рядка, повернення каретки й табуляція пишуться як
  `\n`, `\r`, `\t`; інші керівні символи, роздільники U+2028 і U+2029, символи нульової ширини,
  керування напрямком письма та варіантні селектори (зокрема після емодзі) — як `\u{202e}`;
  зворотна скісна риска — як `\\`; байти, що не є UTF-8, — як U+FFFD. Звичайний текст,
  українською також, не змінюється. Набір і форма такі самі, як у monobank-rs. Опис чи текст
  помилки, довший за 512 символів, у `Error()` обрізається з «…». Поля (`ErrorDescription`, `ErrorCode`, `Body`, `Code`,
  `Text`, `ErrCode`, `ErrText`), `errors.Is` і `errors.As` не змінилися: якщо код порівнює чи
  розбирає текст `Error()`, переведіть його на поля.

- **Увага: `installment.APIError.Message` зберігає повний текст поля JSON (#502).**
  Межа читання тіла помилки залишається 1 МіБ. Для логів використовуйте `Error()`,
  що екранує керівні символи й обмежує текст до 512 символів.

- **Увага: `installment.APIError.Error()` екранує невидимі й керівні символи (#484).** Тепер
  так само, як у `monobank`, `acquiring` і `jar` (#472): `Message` і `TraceID` лишаються в
  одному рядку, перенесення рядка пишеться як `\n`, невидимі символи — як `\u{202e}`, зворотна
  скісна риска — як `\\`. Кожне з них, довше за 512 символів, у тексті обрізається з «…».
  Звичайний текст, українською також, не змінюється. В усіх чотирьох пакетах тепер
  екрануються ще й символи міжрядкових приміток U+FFF9, U+FFFA і U+FFFB. Поля (`Message`,
  `TraceID`, `Body` інших пакетів), `errors.Is` і `errors.As` не змінилися: якщо код порівнює
  чи розбирає текст `Error()`, переведіть його на поля.

- **Увага: `monobank.WithUserAgent`: пробільне значення ігнорується, а таке, що його не можна
  надіслати, дає `monobank.ErrInvalidUserAgent` (#501).** Стосується всіх клієнтів на спільному
  `monobank.Client`. Значення із самих пробілів тепер нічого не змінює, як і порожнє: банк
  отримує стандартний `User-Agent` SDK, а не порожній заголовок. Якщо у значенні є перенос
  рядка, NUL чи інший керівний символ ASCII, крім табуляції, кожен виклик клієнта повертає
  `ErrInvalidUserAgent` ще до надсилання, без самого значення в тексті; раніше такий виклик
  завершувався помилкою `net/http`. Це стосується й запиту до `Client.Do` із власним
  `User-Agent`. Табуляція та українські літери всередині значення працюють, як і раніше. Якщо
  виклики тепер відхиляються, приберіть із назви й версії застосунку перенос рядка, наприклад
  через `strings.TrimSpace`.

- **Увага: `WithUserAgentPrefix` приймає лише видимі символи ASCII і пробіли (#501).** Правило
  спільне для `jar`, `installment` і нової опції спільного клієнта та узгоджене з monobank-rs.
  Пробіли й табуляції на краях прибираються, решта має складатися з видимих символів ASCII і
  пробілів; назва кирилицею, табуляція всередині, перенос рядка чи інший символ дає
  `ErrInvalidUserAgent`. Якщо назва застосунку не латиницею, запишіть її латиницею:
  `kramnytsia/1.2.3`. Парність дужок не перевіряється. У випущених версіях цієї опції ще не
  було.

- **Увага: `installment.CreateOrder` перевіряє межі зі специфікації до надсилання (#447).**
  Запит, що їх порушує, не надсилається; помилка називає поле, а не значення. Раніше такі
  запити йшли до банку. Що перевіряється і як виправити відхилений виклик:
  - `StoreOrderID` — від 1 до 64 символів (у символах, не байтах): `ErrInvalidStoreOrderID`.
    Довший номер скоротіть або замініть власним коротким ідентифікатором;
  - `ClientPhone` — `+` і цифри, без пробілів і дужок (`+380501234567`): `ErrEmptyPhone` або
    `ErrInvalidPhone`, як у `ValidateClient`;
  - `Invoice` — непорожній `Number`, справжня дата `Date` у формі `YYYY-MM-DD`, `Source`
    `SourceInternet` або `SourceStore`, `PointID` до 50 символів (порожній не надсилається):
    `ErrInvalidInvoice`. `SourceCheckout` і `SourceMarketplace` бувають лише у відповідях
    банку, тож у запиті відхиляються;
  - `AvailablePrograms` — рівно один елемент, у ньому хоча б одна кількість платежів, кожна
    від 3 до 25: `ErrInvalidPrograms`. Кілька варіантів записуйте в одному елементі:
    `[]Program{{AvailablePartsCount: []int{3, 6, 10}}}`;
  - `FinancialCompanyMerchantInfo.EDRPOUCode` — лише цифри (порожній не надсилається):
    `ErrInvalidEDRPOUCode`;
  - `Count` товару — не більше за 2147483647: `ErrInvalidProductCount`. Цю межу мають і
    `CreateQRCartWithResponse` та `CreateQRCart`.

  Запит із кількома помилками отримує помилку першої перевірки, порядок є в godoc
  `CreateOrder`: `StoreOrderID` і `ClientPhone` тепер перевіряються до `TotalSum`, а рахунок і
  програми — між `TotalSum` і товарами. Нові експортовані імена: `ErrInvalidInvoice`,
  `ErrInvalidPrograms`, `ErrInvalidProductCount`, `ErrInvalidEDRPOUCode`; інтерфейс `API` не
  змінився.

- **Увага: `installment` відхиляє ще кілька значень замовлення, які не можуть бути правильними (#474).**
  Специфікація їх не обмежує, це власні правила SDK. Запит не надсилається; помилка називає
  поле, а не значення. Раніше такі запити йшли до банку. Нових експортованих імен немає. Що
  перевіряє `CreateOrder` і як виправити відхилений виклик:
  - `StoreOrderID` і `Invoice.Number` не складаються з самих пробільних символів
    (`ErrInvalidStoreOrderID`, `ErrInvalidInvoice`): передайте справжній номер, свій для
    кожного замовлення й рахунку;
  - `Invoice.PointID` не з самих пробільних символів (`ErrInvalidInvoice`): вкажіть точку або
    залиште поле порожнім, тоді воно не надсилається;
  - `ClientPhone` — `+` і від 1 до 15 цифр, найбільше для міжнародного номера (ITU-T E.164):
    `ErrInvalidPhone`. Передайте номер у міжнародній формі, `+380501234567`;
  - `AdditionalParams.SellerPhone` — у тій самій формі (`+380501234568`, без пробілів і
    дужок) або порожній: `ErrInvalidPhone`;
  - `AdditionalParams.NDS` і `AdditionalParams.ExtInitialSum` не від'ємні: `ErrBelowMinimum`.
    Нуль надсилається; якщо суми немає, залиште `nil`.

  `AdditionalParams` перевіряється після товарів і до `FinancialCompanyMerchantInfo`.

  `ValidateClient` і `ValidateClientLegacy` теж відхиляють номер, у якому понад 15 цифр
  (`ErrInvalidPhone`): передайте номер у міжнародній формі, `+380501234567`.

  Текст `ErrInvalidPhone` змінився, тепер він називає межу в 15 цифр: порівнюйте помилку через
  `errors.Is`, а не за текстом.

- **Увага: `installment` і `openbanking` відхиляють порожні й пробільні ідентифікатори (#481).**
  Запит не надсилається, помилка не повторює значення. Раніше такі запити йшли до банку.
  Специфікація вимагає `store_return_id` щонайменше з одного символу й обов'язковий
  `order_id`; що самі пробільні символи означають «порожньо», а `nds` не від'ємний, — власні
  правила SDK. Що перевіряється і як виправити відхилений виклик:
  - `OrderState`, `ConfirmOrder`, `RejectOrder`, `OrderInfo`, `OrderData` і `CheckPaid`
    відхиляють `orderID` із самих пробільних символів так само, як порожній: `ErrEmptyOrderID`.
    Передайте `order_id`, який повернув `CreateOrder`;
  - `ReturnOrder` відхиляє порожній або з самих пробільних символів `OrderID`
    (`ErrEmptyOrderID`) і такий самий `StoreReturnID`: нова помилка
    `installment.ErrEmptyStoreReturnID`. Передайте власний номер повернення, свій для кожного
    повернення;
  - `ReturnOrder` відхиляє від'ємний `AdditionalParams.NDS`: `ErrBelowMinimum`, як у
    `CreateOrder`. Нуль надсилається; якщо суми немає, залиште `nil`;
  - `openbanking.Client.TestCertificateStatus` відхиляє CSR із самих пробільних символів так
    само, як порожній: `openbanking.ErrEmptyID`. Передайте той самий CSR, що й у заявці.

  Порядок перевірок `ReturnOrder`: `nil`, `OrderID`, `StoreReturnID`, `Sum`, `NDS`. Нове
  експортоване ім'я одне: `installment.ErrEmptyStoreReturnID`.

- **Увага: приймачі вебхуків і callback-ів однаково відповідають на хибні запити (#605).**
  Стосується `webhook.Handler`, `acquiring.WebhookHandler`, `corporate.BankRequestHandler`,
  `corporate.SignatureCallbackHandler`, `installment.CallbackHandler`,
  `business.WebhookHandler` і `business.TokenHandler`.
  - `acquiring.WebhookHandler` відповідає на `GET` 405, а не 200; `webhook.Handler` на `HEAD`
    відповідає 200, а не 405. Кожна відповідь 405 має `Allow`.
  - Обірване тіло отримує 408; раніше `webhook`, `acquiring`, `corporate` та `installment`
    відповідали 400.
  - `Content-Length`, більший за ліміт, отримує 413 одразу.
  - Відповідь, дана до читання тіла, закриває зʼєднання HTTP/1. `BodyTimeout` рахується
    відтоді, як обробник отримав запит.
  - Підпис, який не може бути підписом (не base64, не та довжина чи форма), отримує 401 без
    запиту ключа; раніше міг отримати 503.
- **Увага: інші паузи запитів ключа у `webhook.Handler`, `acquiring.WebhookHandler` і
  `corporate.BankRequestHandler` (#605).** Новий запит — через 30 с після успішного (було 5 с)
  і 5 с після невдалого. Доставка чекає на ключ до 3 с, а розпочатий запит триває далі, до
  45 с, і його ключ отримає наступна доставка; раніше повільний запит обривався. Підпис під
  новим `X-Key-Id` або хибний підпис еквайрингу отримує 503 протягом 30 с після запиту ключа.
- Обробники вебхуків беруть ключ поза лімітером клієнта (`WithRateLimiter`): доставка не чекає
  на вільний слот і не забирає його. Прямий виклик `ServerKey` чи `PubKey` чекає, як і раніше
  (#586).
- **Увага: `MemoryDeduper` типово памʼятає 100 000 ключів (#605).** У випуску 2.3.0 було 1024. Повний займає
  приблизно 13–25 МБ, залежно від довжини ключів, і росте поступово; місткість задає
  `NewMemoryDeduper(n)`. Якщо він забув ключ, використаний менш ніж 11 хвилин тому (`webhook`,
  `corporate`) чи 20 хвилин (`acquiring`, `installment`, `business`), `OnError` отримає про це
  помилку без самого ключа, не частіше ніж раз на цей час.
- Помилка тіла запиту, яке не вдалося прочитати, у приймачах вебхуків і callback-ів більше не
  цитує запит (#605). `errors.Is` і `errors.As` знаходять причину, як і раніше.
- **Увага: паніка `OnError` більше не змінює відповіді банку (#605).** Про паніку іншої функції
  застосунку `OnError` дізнається до того, як вона піде далі в `net/http`.
- **Увага: `business.NewWebhookHandler` і `NewTokenHandler` відхиляють секрети й логін із самих
  пробілів (#605).**
- **Увага: `BodyTimeout` типово обмежує читання тіла запиту 10 с (#521).** Від’ємне значення
  вимикає власну межу. На таймаут читання обробники personal, acquiring, corporate,
  installment і relay тепер відповідають 408, раніше 400. Це стосується й таймауту від
  `ReadTimeout` сервера, також із від’ємним `BodyTimeout`. Після тіла, яке не прочитано до
  кінця, обробники закривають з’єднання HTTP/1.

- **Увага: `webhook.NewHandler` відхиляє relay, у якого `MaxPullBytes` менше за `MaxBodyBytes` обробника (#461).**
  Повертається `relay.ErrInvalidAPIOptions`. Без явного `relay.APIOptions.MaxPullBytes`
  межа становить 64 МіБ, тож обробник із `MaxBodyBytes` понад 64 МіБ і relay з `Options.API`,
  що раніше створювався, тепер дає помилку. Якщо це ваш випадок, задайте `MaxPullBytes` не
  меншим за `MaxBodyBytes`. Relay без `Options.API` це не стосується.

- **Адреси власної схеми застосунку в логах і текстах помилок показано без хоста (#449).** Для
  схем, відмінних від `http`, `https`, `ws`, `wss` і `ftp`, видно лише схему: `myapp://callback`
  тепер друкується як `myapp://***`, раніше `myapp://callback`. Адреса без хоста
  (`com.example.app:/done`) теж показує схему, раніше `***`, а адреса без схеми
  (`//example.com/x`) — це `***`. Стосується адрес у `acquiring`, `corporate`, `installment`,
  `jar`, `openbanking`, `webhook/relay` і в помилках спільного клієнта. Адреси `http` і `https`
  друкуються, як і раніше. Нових експортованих імен немає.

- **Увага: `acquiring` перевіряє межі зі специфікації до надсилання (#425).**
  `CreateInvoice`, `PaymentDirect` і `WalletPayment` відхиляють `MerchantPaymInfo`, у якому
  `Destination` або `Comment` довші за 280 символів (у символах, не байтах:
  `ErrDestinationTooLong`, `ErrCommentTooLong`), `Metadata` має понад 10 записів
  (`ErrTooManyMetadata`) або `Value` знижки чи надбавки (на весь кошик або на позицію)
  менше за 0.01, має понад два знаки після крапки чи для `AdjustmentValue` не є цілим
  числом копійок (`ErrInvalidDiscount`). `CreateInvoice` з `PaymentVerification` потребує
  `SaveCardData.SaveCard: true` (`ErrSaveCardRequired`), а `PaymentDirect` з `InitClient` —
  непорожнього `RedirectURL` (`ErrEmptyRedirectURL`). Запит не надсилається, текст помилки
  називає поле, а не значення. Шість названих помилок — нові експортовані імена; інтерфейс
  `acquiring.API` не змінився. Раніше такі запити йшли до банку. Якщо виклик тепер
  відхиляється: скоротіть текст до 280 символів, залиште до 10 записів у `Metadata`,
  округліть обчислену знижку, наприклад `math.Round(v*100)/100` для відсотка й
  `math.Round(v)` для суми в копійках, додайте
  `SaveCardData: &acquiring.SaveCardData{SaveCard: true}` або `RedirectURL`. Якщо після
  округлення знижка дорівнює 0, не додавайте її до запиту. Лише описано в godoc, без
  перевірки: `hold` працює тільки з `ccy` 980, QR-каса приймає тільки `debit`,
  `withAppUrl` не підтримується з `qrId` і для верифікації.

- **Увага: `openbanking` відхиляє запити, форма яких не відповідає специфікації (#427).**
  `CreatePayment`, `CreateConsent`, `StartPaymentAuthorisation`, `Accounts`, `Balances` і
  `Transactions` повертають нову помилку `openbanking.ErrInvalidRequest`, і запит не
  надсилається; помилка називає поле, а не значення. Раніше SDK таких значень не перевіряв.
  Що перевіряється і як виправити відхилений виклик:
  - `InstructedAmount.Value` — шаблон `-?[0-9]{1,14}(\.[0-9]{1,3})?`: крапка, а не кома, без
    пробілів і `+`, не більше трьох знаків після крапки (`"1.0000"` теж відхиляється: нулі
    SDK не обрізає). Сума має бути більшою за нуль: `"0"`, `"0.00"` і `"-1"` відхиляються;
  - валюта суми й рахунків — три великі латинські літери: `"UAH"`, а не `"uah"` чи `"980"`.
    Валюту рахунку можна не вказувати, валюту суми — ні;
  - `InitiationOptions.TPPRedirectURI` — абсолютний URI зі схемою, для `http` і `https` ще й
    з `//` і хостом (`https:///x` відхиляється), порт не більший за 65535. Лише ASCII, без
    пробілів, керівних символів і зворотної скісної риски: розділяйте частини знаком `/`,
    такі символи й кирилицю в шляху кодуйте (`%20`, `%D0%BE`), а хост поза ASCII записуйте
    в punycode (`xn--…`). Знак `%` має починати код із двох шістнадцяткових цифр. Адреси
    власної схеми застосунку (`myapp://callback`, `myapp:done`,
    `com.example.app:/oauth2redirect`) підходять, порожня, як і раніше, не надсилається;
  - `PSU.IPAddress` і `AccountOptions.PSUIPAddress` — адреса IPv4 (`format: ipv4` у
    специфікації). IPv4 у записі IPv6 (`::ffff:203.0.113.7`) надсилається як `203.0.113.7`,
    будь-яка інша адреса IPv6 і текст, що не є адресою (з портом, пробілом, нулем на початку
    октету), відхиляються. Для `CreateConsent` і `CreatePayment` порожнє поле дає
    `ErrMissingPSUIPAddress`, тож потрібна справжня адреса IPv4 клієнта; не підставляйте
    адресу власного сервера. Лише в `Accounts`, `Balances` і `Transactions` адреса
    необов'язкова: якщо в клієнта IPv6, залиште поле порожнім. Чи приймає банк IPv6, ще не
    з'ясовано;
  - `AuthorisationOptions.SCAApproachPreference` — `SCARedirect`, `SCADecoupled` або порожнє.

- **Увага: `openbanking` перевіряє й решту обмежень специфікації до надсилання (#448).**
  Значення, що їх не виконує, дає наявну помилку `openbanking.ErrInvalidRequest`, запит не
  надсилається, помилка називає поле, а не значення. Раніше такі запити йшли до банку.
  Довжини рахуються в символах, не в байтах. Нових експортованих імен немає. Що перевіряється
  і як виправити відхилений виклик:
  - `X-Request-ID` (`ContextWithRequestID`, `RequestIDAuth.NewRequestID`) — UUID із дефісами,
    8-4-4-4-12 шістнадцяткових цифр, будь-якої версії. Власний ідентифікатор трасування
    іншого вигляду тримайте у своїх логах поруч із UUID;
  - IBAN рахунків згоди й платежу, `PSU.ID` і `PSU.CorporateID` —
    `[A-Z]{2}[0-9]{2}[a-zA-Z0-9]{1,30}`: приберіть пробіли, країну пишіть великими
    латинськими літерами. Порожній IBAN, як і раніше, не надсилається. РНОКПП чи код ЄДРПОУ
    в `PSU.ID` і `PSU.CorporateID` не підходять: передайте IBAN клієнта або залиште поле
    порожнім;
  - `PSU.IDType` і `PSU.CorporateIDType` — `PSUIDTypeIBAN` або порожнє;
  - `PaymentProduct` в усіх методах платежів — `CreditTransfers` або
    `InstantCreditTransfers`; `BookingStatus` — `BookingBooked`, `BookingPending` або
    `BookingBoth`. Порожні дають ті самі `ErrEmptyID` і `ErrMissingBookingStatus`;
  - згода: `Rights` кожного рахунку задано (не `nil`) і всі значення — з констант
    `AccessRight`; `ConsentType` — `ConsentDetailed`; `ValidTo` задано;
  - платіж: `Creditor.Name` — від 1 до 140 символів; `Creditor.CreditorIDType` — одна з
    констант; `Creditor.CreditorID` має форму свого типу: `USRC` — 8 цифр, `RNRCT` — 10 цифр
    (не всі нулі), `PSPT` — 2 великі українські літери (кирилиця, не схожі латинські) і 6
    цифр або 9 цифр, `OT` — 2 великі латинські літери і 6 цифр, для решти — не порожній;
    `RemittanceInformationUnstructured` — не більше одного рядка до 420 символів: кілька
    рядків з'єднайте в один;
  - `RequestTestCertificate`: усі поля заповнено, `Organization` до 500 символів,
    `ContactPerson` і `Email` до 200, `Phone` до 50, `Description` до 2000, `EDRPOU` до 10;
  - `InitiationOptions.TPPRedirectURI`: додатково відхиляються символи, яких RFC 3986 не
    дозволяє (`"` `<` `>` `^` `` ` `` `{` `|` `}`, а `[` і `]` — будь-де, крім дужок навколо
    IPv6-адреси хоста), — кодуйте їх (`|` як `%7C`, `[` як `%5B`). Для `http` і `https` — ще
    й код із `%` у хості та більше одного `@` до шляху: `@` у логіні чи паролі пишіть як
    `%40`. Помилка тепер називає перше порушене правило, а не всі разом. В адресі власної
    схеми застосунку код із `%` у хості тепер приймається.

- **Увага: `openbanking` відхиляє ще кілька значень, з якими запит не має змісту (#476).**
  Специфікація їх не обмежує, це власні правила SDK. Помилка — наявна
  `openbanking.ErrInvalidRequest`, запит не надсилається, текст називає поле, а не значення.
  Раніше такі запити йшли до банку. Нових експортованих імен немає. Що перевіряється і як
  виправити відхилений виклик:
  - `Rights` рахунку згоди має хоча б один елемент: вкажіть потрібні права, а рахунок, до
    якого доступ не потрібен, приберіть зі списку. Порожній список дає ту саму помилку, що й
    `nil`;
  - `FrequencyPerDay` — від 1: вкажіть, скільки разів на день запитуватимете дані рахунків;
  - `CreditorAccount.IBAN` платежу задано: передайте IBAN отримувача. `DebtorAccount` і
    рахунки згоди без IBAN, як і раніше, надсилаються;
  - `Creditor.Name`, `Creditor.CreditorID` і всі поля `CertificateRequest` не складаються з
    самих пробільних символів: заповніть їх;
  - рядок `RemittanceInformationUnstructured` не порожній і не з самих пробільних символів:
    якщо призначення немає, не задавайте поле.

  Також `PSU.ID` без `PSU.IDType` і `PSU.CorporateID` без `PSU.CorporateIDType` тепер
  надсилаються з типом `IBAN`, єдиним у специфікації. Раніше заголовка типу в такому запиті не
  було.

- **Увага: `auth.NewCorpAuthMaker` каже, що приватний ключ зашифровано (#434).** Для блоку
  `ENCRYPTED PRIVATE KEY` і для ключа із заголовком `Proc-Type: 4,ENCRYPTED` текст помилки
  тепер називає причину й команду для розшифрування: `openssl ec -in key.pem -out plain.pem`.
  Раніше це були «failed to find private key block» і помилка розбору ASN.1. Помилка так само
  відповідає `ErrDecodePrivateKey`, а для блоку `ENCRYPTED PRIVATE KEY` ще й
  `ErrNoPrivateKey`. Незашифрований `EC PRIVATE KEY` чи `PRIVATE KEY`, у якому лишився
  заголовок `Proc-Type: 4,ENCRYPTED`, раніше завантажувався, а тепер відхиляється так само.
  Команда з повідомлення такому файлу не допоможе: якщо ключ насправді не зашифровано,
  приберіть із нього рядки `Proc-Type` і `DEK-Info`. Нових експортованих імен немає.
- **Увага: `corporate.Client.Register` і `UpdateCompany` відхиляють логотип, що не є PNG чи
  JPEG (#428).** За специфікацією логотип — PNG або JPEG. SDK дивиться на перші байти: сигнатура PNG
  або початок JPEG; інакше запит не надсилається, а метод повертає нову помилку
  `corporate.ErrLogoWrongType`, у тексті якої немає нічого з логотипа. Раніше такий виклик
  доходив до банку. У `Logo` передавайте байти файлу зображення, а не текст base64 чи
  `data:image/...`: base64 додає сам SDK. Порожній логотип `Register` теж відхиляє, бо поле
  обов'язкове; в `UpdateCompany` він, як і раніше, означає «не задано». Тип перевіряється після
  розміру (`ErrLogoTooLarge`) і до решти полів. Пропорції перевіряє банк. Нове експортоване ім'я:
  `ErrLogoWrongType`.
- **Увага: `auth.NewCorpAuthMaker` відхиляє повторені або переставлені поля
  атрибутів і відкритого ключа PKCS#8 (#462).** Експортуйте ключ повторно й звірте KeyID.

- **Увага: `auth.NewCorpAuthMaker` суворіше читає файл ключа (#413).** Ключ SEC1
  (`EC PRIVATE KEY`, сам чи всередині PKCS#8) може містити лише версію, приватне значення,
  криву й публічний ключ, у цьому порядку. Функція повертає `ErrDecodePrivateKey` для ключа
  з іншим елементом, для ключа SEC1 чи PKCS#8, після якого в блоці PEM є ще байти, і для
  ключа, де поле публічного ключа порожнє (разом з `ErrInvalidEC`, як для публічного ключа,
  що не відповідає приватному); раніше такі ключі завантажувалися. Ключі, записані `openssl`
  (з публічним ключем і без нього, з назвою кривої чи з явними параметрами, SEC1 і PKCS#8),
  працюють, як і раніше, а додаткові атрибути PKCS#8 після ключа й далі ігноруються. Якщо
  ключ перестав завантажуватися, експортуйте його ще раз із програми, що його створила, або
  перепишіть файл `EC PRIVATE KEY` (`old.pem`, приватне значення 32 байти) через OpenSSL:

  ```sh
  d=$(sed -n '/BEGIN EC PRIVATE KEY/,/END EC PRIVATE KEY/p' old.pem | openssl asn1parse | sed -n '/OCTET STRING/{s/.*://p;q}')
  printf '302e0201010420%sa00706052b8104000a' "$d" | xxd -r -p | openssl ec -inform DER -out new.pem
  unset d
  ```

  `unset d` прибирає приватне значення зі змінної оболонки. Видаляйте `old.pem` лише після
  того, як `new.pem` завантажився. Ключ і `X-Key-Id` залишаються ті самі, тож нова
  реєстрація в банку не потрібна. Нових експортованих імен немає.

- **`auth.NewCorpAuthMaker` приймає лише один приватний ключ і суворіше читає PKCS#8 (#424).**
  Функція повертає `ErrDecodePrivateKey` для файлів, які раніше завантажувалися:

  - у тексті PEM більше ніж один блок `EC PRIVATE KEY` чи `PRIVATE KEY`, навіть якщо в них
    той самий ключ або один із блоків пошкоджений (раніше брався перший, який вдалося
    прочитати). Приберіть зайвий блок: залиште у файлі лише ключ, чий `X-Key-Id`
    зареєстровано в банку;
  - публічний ключ, записаний у PKCS#8 поруч із приватним (`[1]`, RFC 5958), не відповідає
    приватному або не читається (разом з `ErrInvalidEC`);
  - версія PKCS#8 не 0 і не 1;
  - в `AlgorithmIdentifier` є щось, крім алгоритму й кривої;
  - після приватного ключа в PKCS#8 є елемент, що не має контекстного тегу.

  В останніх чотирьох випадках експортуйте ключ ще раз із програми, що його створила, і
  перевірте, що `KeyID` той самий, що зареєстрований у банку. Інші блоки PEM, як-от
  `EC PARAMETERS`, і далі пропускаються, атрибути PKCS#8 після ключа ігноруються, а ключі,
  записані `openssl`, працюють, як і раніше. Нових експортованих імен немає.

- **Увага: `auth.NewCorpAuthMaker` відхиляє ще три форми файлу ключа (#433).** Функція повертає
  `ErrDecodePrivateKey` для ключів, які раніше завантажувалися:

  - публічний ключ усередині SEC1 записано як BIT STRING з невикористаними бітами (разом з
    `ErrInvalidEC`);
  - атрибути (`[0]`) після приватного ключа в PKCS#8 мають примітивну форму замість складеної;
  - інший елемент із контекстним тегом після приватного ключа в PKCS#8 (`[2]` тощо) має
    примітивну форму або містить не рівно один елемент, який можна прочитати.

  Якщо ключ перестав завантажуватися, експортуйте його ще раз із програми, що його створила, і
  перевірте, що `KeyID` той самий, що зареєстрований у банку. Невідомий `[2]` із правильним
  вмістом і далі ігнорується, а ключі, записані `openssl` і Python-бібліотеками `cryptography`
  та `ecdsa`, працюють, як і раніше. Нових експортованих імен немає.

- **Увага: `acquiring.APIError.Code` і `jar.APIError.ErrCode` мають щонайбільше 512 символів
  (#473).** Довший код обрізається до перших 512 (у символах, не байтах), як `ErrorCode` у
  спільному клієнті; раніше він лишався таким, як надіслано. Текст помилки й `Body` не
  обрізаються. Решта без змін: `TMR` за будь-якого статусу — це обмеження частоти і для
  `acquiring.IsTooManyRequests`, і для `jar.ErrRateLimited`; тепер це описано в godoc. Нових
  експортованих імен немає.

- **`monobank.APIError.ErrorCode` має щонайбільше 512 символів (#441).** Довший код
  обрізається до перших 512 символів (у символах, не байтах), як у monobank-rs; раніше він
  лишався таким, як надіслано. Повна відповідь (до 64 КіБ) — у `Body`. Решта без змін і тепер
  описана в godoc: назви `errorCode` і `errCode` читаються в будь-якому регістрі, число
  зберігає свій запис (`1e3`), а код `TMR` зі статусом,
  відмінним від 429, не є `ErrTooManyRequests`. Нових експортованих імен немає.

- **`monobank.APIError.ErrorCode` читає й `errCode` (#429).** Код береться з `errorCode`, а
  коли його немає чи він порожній — з `errCode`, яким відповідають acquiring і relay. Тож помилку
  relay з `personal.Client` (`BAD_FILTER`, `OUT_OF_SCOPE`) можна розрізнити за `ErrorCode`, не
  розбираючи `Body`. Число й тут лишається текстом, яким його записано, а `null`, об'єкт, масив і
  булеве значення коду не дають. `errText` потрапляє в `ErrorDescription` (#600). Для помилок acquiring `ErrorCode` раніше був порожнім, тепер заповнений, тож
  непорожній `ErrorCode` більше не означає, що помилка прийшла від corp-api; результат
  `acquiring.AsAPIError` той самий. `monobanktest.ErrorWithCode` надсилає `errCode` разом з
  `errorDescription`, тож через спільний клієнт теж дає `ErrorCode`: тест, що очікував порожнє
  поле, треба оновити. Помилка `relay.AdoptExisting` тепер містить і код з `errCode`, якщо він
  має вигляд коду, як і код з `errorCode`.

- `business.SearchSalaryRegistryRecipients` типово повторює пошук після 429 або 5xx
  без `WithUnsafeRetries` (#507). Правила повторів для запису не змінилися.

- **Безпечні для повтору запити типово повторюються (#382).** Відповідь 429 або 5xx на
  `GET`, `HEAD`, `PUT`, `DELETE` чи `OPTIONS`, а також на `POST` і `PATCH` із заголовком
  `Idempotency-Key`, клієнт тепер повторює сам: 3 спроби разом із першою, базова пауза 500
  мс, щонайбільше 30 с на паузу, як у monobank-rs. Раніше без `monobank.WithRetry` запит
  надсилався один раз. Вимкнути: `monobank.WithRetry(1, 0, 0)`; зробіть це, якщо повтори
  вже робить ваш `*http.Client` чи `HTTPDoer`, бо спроби двох рівнів множаться. Які запити
  можна повторювати, не змінилося: `POST` і `PATCH` без ключа та методи, що надсилають
  запит один раз, не повторюються, а `Retry-After`, довший за 30 с, одразу дає помилку з
  паузою в `APIError.RetryAfter`. Виклик, що закінчується помилкою 5xx чи 429, тепер
  триває довше: без `Retry-After` приблизно до 1,5 с, з `Retry-After: 30` на кожну
  відповідь — 3 запити й 60 с пауз, а з лімітером «1 запит на хвилину» і постійним 503 —
  близько 2 хвилин, а якщо токен щойно витрачено — до 3, тож обмежуйте виклик дедлайном
  контексту. Тести, що рахують запити, побачать три. `WithRetry(0, …)` дає ті самі типові
  числа, тобто 3 спроби замість 4. Якщо пауза закінчилася б не раніше за дедлайн
  контексту, клієнт не чекає, а одразу повертає помилку. Ця помилка, як і помилка
  контексту чи лімітера під час очікування повтору, містить і причину, і останню відповідь
  банку. `installment` має власний клієнт і, як і раніше, нічого не повторює; `jar` — див.
  #395. Нових експортованих імен немає.

- **`jar` і `installment` надсилають `User-Agent` SDK у кожному запиті (#485).** Раніше йшов
  типовий для Go `Go-http-client/1.1`; тепер — `go-monobank-sdk/<версія> (<ОС>; <версія Go>)`, як
  у решти клієнтів (`monobank.UserAgent()`), тож підтримка банку впізнає запити SDK. Нова опція
  `WithUserAgentPrefix("acme/1.2.3")` в обох пакетах додає попереду частину застосунку:
  `acme/1.2.3 go-monobank-sdk/…`. Порожнє значення або значення не лише з видимих символів ASCII і
  пробілів `New` відхиляє новою помилкою `ErrInvalidUserAgent`, яка значення не повторює. Не
  передавайте там секретів і персональних даних. **Увага:** заголовок, який ставить `Transport`
  вашого `http.Client`, і далі має перевагу, але якщо він ставить його лише тоді, коли заголовка
  немає, тепер піде значення SDK: перейдіть на `WithUserAgentPrefix` або ставте його завжди.

- **`jar`: `ByLongID` типово повторює відповіді 429 і 5xx (#395).** Раніше пакет `jar` не
  повторював нічого. Тепер `ByLongID`, єдиний `GET` пакета, на відповідь 429 або 5xx
  надсилає запит ще раз: 3 спроби разом із першою, базова пауза 500 мс, щонайбільше 30 с на
  паузу, з повагою до `Retry-After`, як спільний клієнт (#382) і monobank-rs. Це зміна
  поведінки: виклик, що закінчується помилкою 429 чи 5xx, тепер триває довше (без
  `Retry-After` приблизно до 1,5 с, з `Retry-After: 30` на кожну відповідь — 3 запити й 60 с
  пауз), тож обмежуйте виклик дедлайном контексту; тести, що рахують запити до `ByLongID`,
  побачать три. Вимкнути: `jar.WithRetry(1, 0, 0)`; зробіть це, якщо повтори вже робить ваш
  `*http.Client`, бо спроби двох рівнів множаться. `Retry-After` довший за найдовшу паузу
  одразу дає помилку; те саме, якщо пауза закінчилася б не раніше за дедлайн контексту, а
  помилка, що перериває очікування (дедлайн чи скасування контексту), містить і причину, і
  останню відповідь банку. Не повторюються 404, `200` із `errCode`
  (зокрема `TMR`), інші статуси й збій з'єднання; `ByShortID` (`POST`) цей запис не
  охоплює, див. #410; `PayLink` нічого не надсилає. Після
  останньої спроби повертається та сама помилка, що й раніше (`*jar.APIError`, для 429 з
  `jar.ErrRateLimited`). Відповідь `ByLongID` зі статусом не 200, тіло якої обірвалося, тепер
  дає помилку з цим статусом (раніше `jar: read response body`), як у спільному клієнті.
  Нове експортоване ім'я: `jar.WithRetry`.

- **`jar`: `ByShortID` типово повторює відповіді 429 і 5xx, як `ByLongID` (#410).** Раніше
  `ByShortID`, `POST` до `send.monobank.ua`, надсилався один раз. Банк цей ендпоінт не
  документує; наскільки бачив SDK, він лише шукає банку, тож SDK вважає його читанням, а
  повтор безпечним. Тепер запит іде тим самим циклом, що й `ByLongID` (#395): 3 спроби
  разом із першою, базова пауза 500 мс, щонайбільше 30 с на паузу, з повагою до
  `Retry-After`, ті самі правила дедлайну й скасування контексту. Тіло запиту, невелике й
  незмінне, будується заново для кожної спроби. Це зміна поведінки: виклик, що закінчується помилкою 429 чи 5xx,
  тепер триває довше (без `Retry-After` приблизно до 1,5 с, з `Retry-After: 30` на кожну
  відповідь — 3 запити й 60 с пауз), тож обмежуйте виклик дедлайном контексту; тести, що
  рахують запити до `ByShortID`, побачать три. Вимкнути: `jar.WithRetry(1, 0, 0)`, та сама
  опція, що й для `ByLongID`; зробіть це, якщо повтори вже робить ваш `*http.Client`, бо
  спроби двох рівнів множаться. Не повторюються 404, відповідь «invalid alias», `200` із
  `errCode` (зокрема `TMR` і `7014`), інші статуси й збій з'єднання. Тіло відповіді не 200,
  що обірвалося, дає помилку з цим статусом (раніше `jar: read response body`); обірване тіло
  відповіді `200` і далі є помилкою читання. Після останньої спроби повертається та сама
  помилка, що й раніше (`*jar.APIError`, для 429 з `jar.ErrRateLimited`). Нових
  експортованих імен немає.

- **Увага: з `monobank.KeyedLimiter` виклики, що ділили одну корзину, тепер чекають
  незалежно (#453).** Усі виписки персонального API мають одну спільну корзину, кожен маршрут
  платежів — власну, `ClientInfo` та решта викликів лишаються з порожнім ключем. Явний
  `WithLimiterKey` має пріоритет. Якщо один `KeyedLimiter` обслуговує кілька токенів,
  задавайте окремий ключ на кожен токен.

- **`personal`: пауза між запитами діапазонної виписки рахується від кінця попереднього
  виклику (#382).** Раніше вона рахувалася від його початку, тож після повтору наступний
  запит міг піти раніше ніж за 60 с після останнього.

- **Увага: підписана подія без обов'язкових полів більше не доходить до `OnEvent` (#604).**
  - `webhook.Handler`: подія без `id`, `time`, `amount` чи `currencyCode` (а з `Accounts` і
    без рахунку) йде в `OnUnparsed`. Без цієї функції відповідь 200, як і раніше, а
    `OnError` отримує `ErrUnparsed`. Раніше `OnEvent` отримував порожні поля, а подія без
    рахунку вважалася чужою.
  - `acquiring.WebhookHandler`: стан без `invoiceId`, `status`, `amount` чи `ccy` йде в
    `OnUnparsed`, а без неї отримує 400. Раніше `OnEvent` отримував порожні поля.
  - `webhook.Handler`: тіло невідомого типу проходить дедуплікатор, а `OnUnknownType` працює
    на контексті з `EventTimeout`. Без `OnUnknownType` `OnError` отримує `ErrUnknownType`,
    а дедуплікатор не питають; з нею збій сховища йде в `OnError`, а відповідь лишається 200;
    раніше про таку подію ніхто не дізнавався.
  - `corporate.BankRequestHandler`: подія `StatementItem` без рахунку за заданого `Accounts`
    йде в `OnRequest`, а не в `OnOtherAccount`. Текст `ErrBankKeyIDMismatch` більше не містить
    надісланого `X-Key-Id`.
- **Увага: `acquiring.WebhookHandler` виконує стани одного інвойсу по черзі (#604),** також із
  `NoDedup`. Інші інвойси не чекають. Доставка чекає, доки триває її запит, а тоді отримує
  503. Черга діє в межах процесу й порядку не гарантує, тож `modifiedDate` звіряйте і далі.
- **Увага: `webhook.Handler` і `acquiring.WebhookHandler` дедуплікують за замовчуванням,
  як і новий `installment.CallbackHandler` (#383).** Якщо не задано `Dedup`, `DedupContext`
  чи `DedupClaim`, обробник бере власний `MemoryDeduper`, як і `business`: повторна доставка
  отримує 200 без `OnEvent` (а в `webhook` і без `OnUnparsed` та relay). Раніше без
  дедуплікатора `OnEvent` виконувався щоразу. Пам'ять своя в кожного обробника й процесу,
  а після перезапуску порожня, тож для продакшену й кількох реплік задайте постійне сховище.
  Дедуплікатор, який ви вже задали, діє, як і раніше. Нове поле `NoDedup` в опціях трьох
  обробників вимикає дедуплікацію; разом із дедуплікатором воно дає `ErrDedupConflict`.
  Типова місткість `MemoryDeduper` у цих пакетах більша, ніж 1024 ключі, див. #605. Збій
  сховища (помилка `Has` у `DedupContext` чи `Claim` у `DedupClaim`) дає 503, бо він
  тимчасовий; невідомий стан із `Claim` дає 500. У `business` і для `Record` у
  `webhook/relay` те саме, див. наступний пункт.

- За відповідями підтримки банку від 24.12.2026 і 30.12.2026 уточнено опис доставки
  вебхуків (#508). Для corp-api це до п’яти спроб з інтервалом чотири хвилини. Персональний
  вебхук після трьох невдалих доставок вимикається, і його треба зареєструвати знову.

- **`business.WebhookHandler` і `webhook/relay`: збій сховища дає 503, а не 500 (#391).**
  Помилка `Has` у `DedupContext` чи `Claim` у `DedupClaim` обробника платіжних вебхуків
  `business` і помилка `Has` у `relay.Options.Record` (її повертає `Forward`, а
  `webhook.Handler` з `Options.Relay` відповідає на неї) тепер дають 503: збій сховища
  тимчасовий, банк повторить доставку. Текст і заголовки відповіді ті самі, що були в 500;
  функції застосунку не викликаються, і подія не пересилається. Невідомий стан із `Claim`
  лишається 500, як і решта помилок `Forward`, крім `ErrShuttingDown` (503, як і раніше)
  та очікування паралельної доставки тієї самої події (503, див. наступний пункт),
  помилка `OnEvent` та `OnUnparsed`. Нових експортованих імен немає.

- **`webhook/relay`: очікування паралельної доставки тієї самої події дає 503, а не 500 (#398).**
  Коли контекст доставки закінчується, поки `Forward` чекає паралельну доставку тієї самої
  події, `webhook.Handler` з `Options.Relay` тепер відповідає 503, як і на власне таке
  очікування: воно тимчасове, банк повторить доставку. Текст (`relay failed`) і заголовки
  відповіді ті самі, що були в 500. Решта помилок `Forward` лишається 500, крім
  збою `Record` (#391), а `ErrShuttingDown` — 503. Нових експортованих імен немає.

- **`business`: помилка перевірок меж називається `ErrInvalidRequest` (#299, #324, #348, #353).**
  Так названо помилку цих перевірок (текст `business: invalid request`); назва
  `ErrInvalidPaymentRequest` до жодного релізу не потрапила.

- **Документація: ліміт виписки рахується на токен (#311).** За відповіддю підтримки
  monobank (грудень 2026) README і godoc більше не радять `KeyedLimiter` з корзиною на
  рахунок: для виписок потрібен один `Limiter` на токен. Поведінка не змінилася.

- **Документація `webhook/relay`: відповідь `503 BANK_UNAVAILABLE`.** Godoc
  `AccountCheck`, таблиця статусів і `ARCHITECTURE.md` кажуть, що така відповідь не
  рахується як невдалий credential, і уточнюють, коли relay звертається до банку: про
  токени, яких він не пам'ятає, не частіше ніж раз на 5 с на весь relay, а про токен,
  на який банк не зміг відповісти, лише після `Retry-After` (від 5 с до 5 хвилин).
  Поведінка не змінилася.

- **Несумісна зміна для власних реалізацій `corporate.API` (#164).** До інтерфейсу
  та клієнта додано `RegistrationCancel(ctx, pubkeyPEM)` для скасування заявки на
  реєстрацію компанії. Власні реалізації й моки мають додати цей метод. Запит
  надсилається один раз, без автоматичних повторів, навіть з `WithUnsafeRetries`.

- **Увага: `TransactionsRange` і `TransactionsRangeIter` у `personal` і `corporate` видають
  транзакції від найновішої до найстарішої (#381).** Раніше вікна по 31 добі йшли від
  найстарішого, і лише всередині вікна транзакції були від новіших. Код, що покладався на
  старі вікна спочатку, отримає протилежний порядок. Після помилки тепер бракує лише
  транзакцій із часом останньої отриманої чи старіших: повторіть виклик із тим самим `from`
  і з `to`, що дорівнює часу останньої (у `personal` не раніше ніж за 60 с), а повтори
  відкиньте за `ID`. Відповідь 400 `Value field 'to' out of bounds` після отриманих транзакцій
  означає, що досягнуто початку історії рахунку, і повтор не допоможе. `to`, що випереджає
  годинник клієнта більш ніж на годину, обрізається до цієї години, бо вікно з початком у
  майбутньому банк відхиляє. Якщо годинник клієнта відстає більш ніж на годину, новіші
  транзакції не повертаються, і помилки немає.

- **Увага: `to` раніше за `from` у `TransactionsRange` і `TransactionsRangeIter` тепер помилка
  (#381).** Вона відповідає новій `bank.ErrInvalidTimeRange`, запит не надсилається; ітератор
  видає її один раз. Те саме, коли `to` нульовий, а `from` у майбутньому. Раніше в обох
  випадках результат був порожній без помилки. Ту саму помилку дає `from`, що випереджає
  годинник клієнта більш ніж на годину; раніше запит надсилався, і банк відповідав 400.
  `to`, що дорівнює `from` з точністю до секунди, і далі повертає
  транзакції цієї секунди. Нове експортоване ім'я: `bank.ErrInvalidTimeRange`.

- **Несумісна зміна для власних реалізацій `personal.API` і `corporate.API` (#380).** До
  обох інтерфейсів і клієнтів додано `DeleteWebHook(ctx)`, що вимикає вебхук. Власні
  реалізації й моки мають додати цей метод. Запит той самий, який раніше надсилав
  `SetWebHook(ctx, "")`: `POST` з порожнім `webHookUrl`, як описує специфікація.

- **Увага: `SetWebHook` у `personal` і `corporate` відхиляє порожню адресу (#380).** Для
  порожнього рядка чи самих пробілів метод повертає наявну `ErrInvalidWebHook` свого
  пакета, запит не надсилається. Раніше порожній рядок вимикав вебхук. Код, що вимикав
  його через `SetWebHook(ctx, "")`, має викликати `DeleteWebHook(ctx)`. Решта перевірок
  адреси не змінилася.

- **Увага: `corporate.Client.Auth` і `AuthWithOptions` відхиляють порожнє право (#379).**
  Порожнє право або право із самих пробілів, одне чи серед інших, дає наявну
  `ErrInvalidPermissions` з номером елемента (з 1), запит не надсилається. Раніше таке
  значення випускалося, і якщо інших прав не було, запит ішов без заголовка
  `X-Permissions`, а за специфікацією це запит усіх прав компанії. Код, що передавав
  порожнє право, тепер отримає помилку. Щоб запитати всі права компанії, не передавайте
  прав узагалі: `Auth(ctx, callbackURL)`. Список без елементів, переданий як `perms...`,
  і далі означає всі права. Нових експортованих імен немає.

- **Увага: виписка з порожнім id рахунку відхиляється до надсилання (#401).**
  `personal.Client.Transactions`, `TransactionsRange` і `TransactionsRangeIter` та
  однойменні методи `corporate.Client` відхиляють порожній `accountID`:
  `personal.ErrEmptyID` (вона вже була для платежів) і нова `corporate.ErrEmptyID`;
  текст помилки закінчується на `: accountID`, запит не надсилається. Діапазон
  перевіряється вже після цього. Код, що передавав порожній id, тепер отримає помилку;
  раніше запит надсилався. Нове експортоване ім'я: `corporate.ErrEmptyID`.

- **Увага: `mcc.Code.Category` повертає іншу категорію для кодів 7210-7299, 7300-7399,
  7500-7599, 7600-7699 і 8100-8199 (#261).** Раніше 7210-7299 (пральні, перукарні,
  фотостудії, похоронні послуги) були `CategoryHotels`, а 7300-7399, 7500-7699 і
  8100-8199 — `CategoryUnknown`, хоча публічні списки кодів Visa і Mastercard їх
  містять. Тепер: 7210-7299 і 7600-7699 (ремонт) — `CategoryContracted`; 7300-7399
  (послуги для бізнесу) і 8100-8199 (юридичні послуги, 8111) — `CategoryProfessional`;
  7500-7599 (оренда транспорту, паркування, автосервіс) — `CategoryTransport`.
  7000-7209 лишаються `CategoryHotels`, 7400-7499 і 7700-7799 — `CategoryUnknown`
  (у публічних списках там порожньо), решта кодів без змін. Таблиця однакова з
  monobank-rs: фільтр `webhook/relay` за категоріями (`Filter.Categories`) читає
  її, тож обидва SDK мають давати одну категорію для кожного коду; це перевіряє
  тест із таблицею від Rust-реалізації. Хто фільтрує чи звітує за категорією, бачить
  новий результат: наприклад, фільтр `Hotels` більше не пропускає прання, а
  `Unknown` — паркування. Щоб лишити старий результат для окремих кодів, задайте ці
  коди в `Filter.MCC` замість `Categories`: поля фільтра поєднуються за «і», тож
  `Categories: Hotels` разом з `MCC: 7210-7299` не пропустить жодної події, ні 7011,
  ні 7210. Старі `Hotels` — це `MCC: []relay.MCCRange{{From: 3500, To: 3999}, {From: 7000, To: 7299}}`
  без `Categories`; суміш на кшталт «Groceries плюс старі Hotels» потребує всіх кодів
  діапазонами в `MCC` або другої цілі (`Target`) з окремим фільтром.
- **Увага: `CreateInvoice` не надсилає відʼємну суму (#252).** Відʼємний
  `CreateInvoiceRequest.Amount` тепер повертає `acquiring.ErrInvalidAmount` до
  створення запиту, як інші виклики, що рухають гроші. Нуль для перевірки картки
  (`PaymentVerification` разом із `saveCardData.saveCard: true`) лишається дозволеним
  і надсилається; для решти типів нуль розглянуто в наступному пункті.
- **Увага: `CreateInvoice` не надсилає суму, яка не підходить до типу платежу (#264).**
  Сума 0 для порожнього `PaymentType`, `PaymentDebit` і `PaymentHold`, а також будь-яка
  сума, крім 0, для `PaymentVerification` тепер повертають `acquiring.ErrInvalidAmount`
  до створення запиту: банк відхиляє нуль для debit і hold та ненульову суму для
  verification. Відʼємну суму SDK не надсилає для жодного типу. Рахунок
  `PaymentVerification` із сумою 0 надсилається, як і раніше, якщо він зберігає картку
  (`SaveCardData`, #425). Значення `PaymentType`, якого SDK не знає, як і раніше, перевіряється лише
  на відʼємну суму, бо банк може додати нові типи. Хто створював рахунок для debit чи
  hold із сумою 0 або для verification із ненульовою сумою, замість відповіді банку
  тепер отримує `ErrInvalidAmount`.
- **Увага: `acquiring` перевіряє суму до відправки в решті викликів, що рухають гроші
  (#171).** `PaymentDirect`, `SyncPayment`, `WalletPayment`, `SubscriptionCreate`,
  `POSTransactionCancel` і `POSTransactionCancelWithResponse` на суму 0 чи відʼємну
  повертають `acquiring.ErrInvalidAmount` і нічого не надсилають: документація не
  надає нулю на цих endpoint-ах жодного змісту. `SubscriptionEdit` відкидає відʼємний
  `RefundAmount`; нуль, як і раніше, не потрапляє в запит і означає «без повернення».
- **Увага: `PaymentDirect` і `WalletPayment` не надсилають `PaymentVerification`
  (#304).** Специфікація v2412 приймає для `paymentType` на `payment-direct` і
  `wallet/payment` лише `debit` чи `hold`. Тепер `PaymentType` зі значенням
  `PaymentVerification` повертає нову помилку `acquiring.ErrInvalidPaymentType` до
  створення запиту й нічого не надсилає; помилка містить назву поля й значення, а
  `errors.Is` працює. Це нова експортована назва, додавання до публічного API; решта
  значень, зокрема порожнє й невідоме SDK, надсилаються без змін, бо банк може
  додати нові. Хто передавав `PaymentVerification` в ці виклики, замість відповіді
  банку тепер отримує `ErrInvalidPaymentType`. Для перевірки картки є
  `CreateInvoice` з `PaymentVerification`. Інтерфейс `acquiring.API` не змінився.
- **Несумісна зміна для власних реалізацій `corporate.API` (#164).**
  До клієнта й інтерфейсу додано `RenameCancel(ctx)` для скасування запиту
  на зміну назви компанії. Оновіть власні реалізації та моки. Запит
  надсилається один раз, без автоматичних повторів, навіть з
  `WithUnsafeRetries`. Статуси запитів на зміну назви й прав мають типи
  `RenameStatus` і `PermissionRequestStatus` зі сталими для всіх значень
  специфікації, а `RenameRequestView.Cause` — тип `RenameCause` зі сталими для
  кодів невдачі (`noFopCard`, `notDirector`, `internal`; для схваленого й
  відхиленого запиту це вільний коментар оператора). `ProviderInfo.CanRename` —
  `*bool`, `nil` означає, що банк прапорця не надіслав.
- **Увага: `acquiring.WebhookHandlerOptions.MaxAge` відповідає 200, а не 401 (#604).** Стан,
  старший за `MaxAge`, не доходить до `OnEvent` і дедуплікатора, а `OnError` отримує
  `ErrWebhookStale`: повтор приніс би той самий стан. Стан без `modifiedDate` тепер
  обробляється, а `OnError` отримує `ErrWebhookNoTimestamp`. `VerifyWebhookFresh` не змінено.
- **`webhook.Handler` відповідає 200 на порожній POST ще до перевірки підпису (#204).**
  Так банк перевіряє адресу корпоративного вебхука (специфікація: «тестовий POST без
  тіла», 5 с), як уже робить `corporate.BankRequestHandler`; раніше обробник давав 401
  й писав в `OnError`. Тіло нульової довжини не доходить ні до `Parse`, ні до
  дедуплікатора, relay, `OnEvent`, `OnUnparsed` чи `OnError`, і ключ банку для нього не
  запитується. Тіло з пробілу чи `{}` не порожнє й, як раніше, потребує підпису; `GET` і
  інші методи відповідають як раніше, а перевірка вимкнення (503) лишається першою.
  `laravelmonobank` віддає особистий маршрут цим обробником, тож поводиться так само.
- **Увага: `acquiring.SyncPaymentRequest.MerchantPaymInfo` має тип
  `*acquiring.SyncMerchantPaymInfo` замість `*acquiring.MerchantPaymInfo`.**
  Специфікація `invoice/sync-payment` (ReDoc-сторінка й прихований
  машиночитний текст сторінки payment-direct на monobank.ua/api-docs) дає в
  `merchantPaymInfo` лише `reference` і `destination`, а `*MerchantPaymInfo`
  дозволяв надіслати ще кошик, знижки, коментар, пошту покупця й `metadata`,
  яких цей запит не описує. Новий `SyncMerchantPaymInfo` має тільки
  `Reference` і `Destination`. Що змінити в коді: замість `&acquiring.MerchantPaymInfo{Reference: …, Destination: …}`
  у `SyncPaymentRequest` писати `&acquiring.SyncMerchantPaymInfo{Reference: …,
  Destination: …}`, а решту полів (`BasketOrder`, `Discounts`, `Comment`,
  `CustomerEmails`, `Metadata`) з цього запиту прибрати. Для `CreateInvoice`,
  `PaymentDirect` і `WalletPayment` тип не змінився. Підпис
  `Client.SyncPayment` і інтерфейс `API` ті самі. Разом із цим `SyncPayment`
  більше не повертає `ErrTestMode` для клієнта в `ModeTest`: перевіряти
  split-рядки кошика в цьому запиті нема в чому.
- **Увага: `webhook.Handler` відповідає 200, а не 400, на підписану подію,
  яку `webhook.Parse` не розбирає (#195),** тож банк більше не вимикає
  вебхук через три такі події. Подія йде в новий необов'язковий
  `Options.OnUnparsed` як `*webhook.Unparsed`: сире тіло `Body` і причина
  `Reason` (шлях поля, що очікувалось і що прийшло, без значень із тіла).
  `nil` — 200, помилка — 500, і банк повторить доставку. Без `OnUnparsed`
  `OnError` отримує помилку з `webhook.ErrUnparsed`: причину й посилання на
  нову форму issue «Undocumented API behaviour»
  (`.github/ISSUE_TEMPLATE/undocumented.yml`, спільну з monobank-rs; вид
  `unparsed`, місце `webhook:statement`) із заповненими полями. Саме
  нічого не надсилається. `Unparsed.Message`, `Report` і `IssueURL` дають
  той самий текст програмно. Звіт містить версію SDK, платформу й версію Go,
  причину й тіло, де всі значення замінені на їхній JSON-тип, а ключі
  лишаються, лише якщо їх знає SDK; посилання коротше за 6 КіБ.
  Дедуплікатор бачить таку подію під ключем `sha256:<hex SHA-256 тіла>`.
  `Accounts` фільтрує й такі події, якщо рахунок читається з тіла: подія
  іншого рахунку отримує 200 без `OnUnparsed`, а `OnError` — помилку з
  `webhook.ErrUnparsedOtherAccount`; подія, рахунок якої не прочитати, йде в
  `OnUnparsed`. Подія невідомого типу з іншою формою `data` йде в
  `OnUnknownType`. Relay, як і раніше, пересилає її за тілом.
- **`acquiring.Client.DeleteCard` і `corporate.Client.SignatureCancel`
  надсилаються один раз, без автоматичних повторів,** зокрема з
  `monobank.WithUnsafeRetries`. Раніше `WithRetry` повторював їх як
  звичайний `DELETE`, і якщо банк виконав запит, а відповідь загубилась,
  повтор міг повернути помилку. Після таймауту чи 5xx стан перевіряйте
  через `Wallet` або `SignatureStatus`.
- **Увага: `personal.Client.SetWebHook` і `corporate.Client.SetWebHook`
  перевіряють адресу до відправки.** Вона має бути `https`, `http`
  дозволений лише для `localhost` і loopback-адрес, userinfo і фрагмент
  не дозволені. Інакше запит не надсилається, а метод повертає
  `ErrInsecureWebHook` (`http` на іншому хості) або `ErrInvalidWebHook`
  свого пакета; адреси в тексті помилки немає, бо в її шляху може бути
  секрет. Раніше банку йшов будь-який рядок.
- **Увага: `openbanking.Client.TestCertificateStatus` повертає сертифікат у
  PEM і тоді, коли банк надсилає його як base64 від PEM.** Опис поля в
  специфікації каже «PEM», а приклад — base64 від PEM; таке значення не
  приймав `NewMTLSHTTPClient`. PEM і значення, яке не є ні тим, ні іншим,
  повертаються без змін. Якщо ваш код сам декодував base64 з `Certificate`,
  приберіть це: поле вже містить PEM.
- **Несумісна зміна для власних реалізацій `corporate.API` (#164).**
  Клієнт та інтерфейс отримали `UpdateCompany(ctx, in)` для зміни контактів,
  логотипа й прав. Власні реалізації та моки мають додати цей метод. Логотип
  більший за `MaxUpdateLogoBytes` (100 КіБ) метод відхиляє з `ErrLogoTooLarge`
  і нічого не надсилає; текст `ErrLogoTooLarge` тепер «corporate: logo exceeds
  the size limit», бо помилку повертає й `Register`. Оновлення без жодного поля
  (`Email`, `Phone`, `Permissions` — `nil`, `Logo` порожній, `RemoveLogo` — `false`) і
  порожнє чи з самих пробілів `Permissions` метод відхиляє новою
  `corporate.ErrInvalidCompanyUpdate`, запит не надсилається: `Permissions` — це повний
  бажаний набір, зняті права діють одразу, тож за специфікацією порожнє значення зняло б
  усі права, і SDK не дає цього зробити випадково; щоб права лишилися як є, залиште
  `Permissions` рівним `nil`. Порядок перевірок: `nil` (`ErrNilRequest`), розмір і тип
  логотипа (`ErrLogoTooLarge`, `ErrLogoWrongType`), потім ця. Для `Email` і `Phone`
  оновлення специфікація формату не задає, тож явні порожні значення надсилаються.
  Пропорції логотипа (квадрат з точністю до 5 px) специфікація задає, але SDK їх не
  перевіряє. Нове експортоване ім'я: `corporate.ErrInvalidCompanyUpdate`.
- **Увага: `corporate.Client.Register` приймає логотип до 200 КіБ, а не до
  1 МіБ.** За специфікацією банк бере квадратний PNG або JPEG до 200 КБ.
  `corporate.MaxRegistrationLogoBytes` тепер `200 << 10`; на більший
  логотип метод повертає `ErrLogoTooLarge` і нічого не надсилає. Пропорції SDK не
  перевіряє.
- **`OnEvent` у `webhook.Handler` і `acquiring.WebhookHandler` та `OnRequest`
  у `corporate.BankRequestHandler` більше не скасовуються, коли банк розриває
  зʼєднання.** Банк чекає відповідь 5 с, а тоді закриває зʼєднання; раніше
  разом із ним скасовувався контекст обробника, і запис у базу обривався на
  півдорозі. Тепер контекст зберігає значення запиту, але закінчується лише
  через `EventTimeout` (за замовчуванням 30 с). Перевірка дедуплікатора (`Has`
  чи `Claim`) теж не скасовується разом із запитом і має власні 2 с, тож
  подію, яку обробник уже взяв, розрив не залишить ні записаною, ні
  звільненою. Оренда `ClaimDeduper` має бути довшою за `EventTimeout` плюс
  4 с (34 с за замовчуванням), з relay плюс 8 с (38 с). Обробник відповідає
  лише після `OnEvent`; при зупинці викличте `http.Server.Shutdown`, а потім
  `WaitForHandlers`. Корпоративний вебхук банк повторює одразу після 5 с без
  відповіді, а перший `OnRequest` тепер не переривається, тож
  `corporate.BankRequestHandler` пропускає до `OnRequest` події
  `StatementItem` з тим самим `statementItem.id` по одній: повтор чекає, поки
  перший `OnRequest` поверне результат, а якщо запит повтору закінчиться
  раніше, отримує 503, і банк надішле його знову. Це діє в межах одного
  процесу; на кількох репліках повтор може йти паралельно з першим
  `OnRequest`, тож дедуплікація в `OnRequest` має атомарно брати ключ перед
  дією (`INSERT … ON CONFLICT DO NOTHING`, Redis `SET NX`), а не спершу
  перевіряти, а потім позначати. `acquiring` з `Dedup` чи `DedupContext` на
  кількох репліках так само може виконати повтор на іншій репліці паралельно
  з першим `OnEvent`; цьому запобігає лише `DedupClaim` (#175, #188).
- **`webhook`: документація, README і `examples/webhook` показують вебхук на
  адресі з випадковим шляхом і приклад благодійного заходу «квиток за донат».**
  `examples/webhook` читає кінець адреси з `MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET`.
  У README і godoc `jar` дописано, що продавати через банку не варто.
- **Змінна секретної частини адреси вебхука в `examples/webhook`, README і godoc
  `webhook` тепер `MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET` (раніше
  `MONO_WEBHOOK_SECRET`) (#193).** Назва та сама, що в `laravelmonobank`: щонайменше
  32 літери, цифри, `-` або `_` (`openssl rand -hex 32`). Хто запускав приклад з
  `main`, нехай перейменує змінну в середовищі; бібліотеки це не стосується.
- **Чи можна повторити запит, тепер вирішується за ендпоінтом, а не лише
  за HTTP-методом.** Пакет позначає запит до ендпоінта, який небезпечно
  повторювати, і `Client.Do` надсилає такий запит один раз, хоч би що
  казали `WithRetry`, `WithUnsafeRetries` чи заголовок `Idempotency-Key`.
  Позначка внутрішня, публічного API не додано. Поки що так позначено
  лише `acquiring.Client.Receipt` з email, і його поведінка не змінилася:
  раніше його так само надсилали один раз, через копію клієнта з
  вимкненими повторами. Godoc `WithUnsafeRetries` тепер каже, що на такі
  методи він не діє.

- **Увага: `webhook.NewHandler` і `acquiring.NewWebhookHandler` більше
  не повертають помилку, коли ключ недоступний.** Конструктори лише
  перевіряють опції й не ходять у мережу: ключ завантажується на першому
  POST, якому він потрібен (один запит на всі одночасні перші запити,
  обмежений 3 с; після невдачі наступна спроба не раніше ніж через 5 с).
  Поки ключ недоступний, POST отримує 503, а помилка йде в `OnError`.
  GET, інші методи, завелике тіло й запит без `X-Sign` (401) обробляються
  без ключа. Ключ, щойно завантажений так, вважається свіжим, тож той
  самий запит не запитує його вдруге.

  Рекомендуємо викликати `Warm` одразу після конструктора: так, як і
  раніше, сервер не стартує без ключа, а запит ключа не забирає час із
  5 с, які Mono дає першій доставці:

  ```go
  h, err := webhook.NewHandler(ctx, opts)
  if err != nil {
      return err
  }
  if err := h.Warm(ctx); err != nil {
      return err
  }
  ```

  Аргумент `ctx` конструкторів лишився для сумісності й не
  використовується. `KeyID()` до завантаження ключа повертає `""`.

- **SDK не виконує переадресацій.** Endpoint-и monobank не
  переадресовують, тож відповідь 3xx тепер повертається як помилка:
  `monobank.APIError` (в `installment` — `installment.APIError`, у
  `jar` — `jar.APIError`) зі статусом 3xx. `monobank.WithHTTPClient`,
  `installment.WithHTTPClient`, `jar.WithHTTPClient` і
  `monobank.WithHTTPDoer` з `*http.Client` зберігають копію переданого
  клієнта з власним `CheckRedirect`; сам клієнт не змінюється.
  `monobank.WithRoundTripper` теж не вмикає переадресацій.
  `openbanking.NewMTLSHTTPClient` повертає клієнт без переадресацій.
  Для `monobank.WithHTTPDoer` з іншим типом, ніж `*http.Client`,
  політику переадресацій задає той, хто його передає.

- **Увага: порожнє тіло там, де очікується JSON, тепер помилка.**
  Раніше `Client.Do` на очікуваний статус (200, 201) з
  `Content-Length: 0` повертав `nil` і структуру з нульовими полями:
  наприклад, `business.Client.PreparePayment` повертав `&{ID:}` без
  помилки, а `openbanking.Client.CreatePayment` — порожню відповідь.
  Те саме порожнє тіло без `Content-Length` давало `io.EOF`. Тепер
  обидва випадки — помилка, що обгортає `monobank.ErrEmptyResponse`.
  Без змін: 204, відповідь на `HEAD`, методи без тіла відповіді
  (`v == nil`), а також режими `*[]byte` і `io.Writer`. У режимі
  `*[]byte` порожнє тіло тепер завжди записує порожній зріз; раніше з
  `Content-Length: 0` значення лишалося попереднім.
- **Шлях у базовому URL більше не відкидається.**
  `monobank.WithBaseURL("https://proxy.example/mono")` надсилає запит
  на `https://proxy.example/mono/personal/client-info`, а не на
  `https://proxy.example/personal/client-info`. Це для reverse proxy,
  що маршрутизує за префіксом і знімає його. `auth.Authorizer` бачить
  шлях без префікса, тож корпоративний підпис покриває той шлях, який
  отримує банк. Базовий URL без шляху чи зі шляхом `/` працює як
  раніше. Якщо ви передавали базовий URL зі шляхом, який досі
  ігнорувався (наприклад, `https://openbanking.mono.bank/ext` зі
  специфікації Open Banking), приберіть шлях: інакше `/ext`
  повториться двічі.
- **Вбудований HTTP-клієнт має таймаут 60 с на кожну спробу** (зʼєднання,
  запит і читання всієї відповіді). Раніше без дедлайну в контексті
  завислий запит чекав вічно. Власний `*http.Client` із
  `WithHTTPClient` чи `WithHTTPDoer` зберігає свій таймаут, зокрема
  нульовий; змінити лише таймаут:
  `monobank.WithHTTPClient(&http.Client{Timeout: d})`.
  `WithRoundTripper` теж отримує 60 с, якщо будує клієнт сам.
- **Тіло відповіді має межу.** Тіло з очікуваним статусом довше за
  64 МіБ — помилка, що обгортає `monobank.ErrResponseTooLarge`; межу
  змінює `WithMaxResponseSize`. З тіла помилки (`APIError.Body`)
  читаються перші 64 КіБ, а статус і `errors.Is` проти
  `ErrUnauthorized` тощо працюють як раніше. Проксі чи captive portal
  перед API більше не може змусити клієнт тримати в памʼяті сторінку
  будь-якого розміру.
- **`fmt` друкує типи з токенами, ключами й персональними даними
  замаскованими.** Кожен тип, що має `LogValue`, тепер має й `Format`:
  `%v`, `%+v`, `%#v`, `%s` та інші дієслова друкують те саме, що slog.
  Отже `fmt.Printf("%+v", x)` для `bank.Account`, `bank.Transaction`,
  DTO `business`, `openbanking` тощо показує маски замість IBAN, імен
  і РНОКПП. JSON цих типів не змінився.
  - `auth.Personal`, `business.TokenAuth`, `acquiring.TokenAuth`,
    `openbanking.MTLSConfig` і `*installment.Client` мають `String`,
    `GoString` і `Format`. `monobank.Client` з будь-яким авторизатором
    із `monobank.WithAuth` і клієнти `personal`, `business`,
    `acquiring`, `corporate`, `installment` при друку теж не показують
    токен чи ключ.
  - **Увага:** `json.Marshal` для `business.TokenAuth` і
    `acquiring.TokenAuth` дає `{"Token":"***"}`, а для
    `openbanking.MTLSConfig` пропускає `KeyPEM`. Токен чи ключ,
    збережений у JSON і прочитаний назад, втрачається: зберігайте їх
    окремо. Читання `Token` і `KeyPEM` з JSON працює як раніше.
  - Два значення `auth.NewPersonal` з тим самим токеном більше не рівні
    через `==` і не збігаються як ключі map.
  - Нові `LogValue` і `Format`: картки й токени в `acquiring`
    (`CardData`, `SyncCardData`, `ApplePayPayload`, `GooglePayPayload`,
    `WalletData`, `WalletCard`, `SubscriptionWalletData`, запити
    `PaymentDirectRequest`, `SyncPaymentRequest`,
    `WalletPaymentRequest`, відповіді `InvoiceStatusResponse`,
    `SubscriptionStatusResponse`): номер картки лишає останні 4
    цифри, термін дії, CVV, криптограми й токени приховано; підписанти
    й заявка на реєстрацію в `corporate`; відповіді й гарантійний лист
    в `installment` (а також телефон у `ValidateClientRequest` і
    `CreateOrderRequest`); `business.SalaryRegistryStatus`
    (`DeclineReason` — лише ознака й довжина); подія вебхука
    `webhook.Response` і `webhook.Data` (id рахунку — `***`,
    транзакція — як `bank.Transaction`).
  - `installment.ClientInfo` більше не показує останні 4 цифри ІНН і
    маскує імена так само, як решта SDK.
  - `clientId` у `bank.ClientInfo` і `bank.ManagedClient` тепер `***`
    (раніше показувався); `sendId` і id квитанцій, як і раніше, не
    показуються.
  - Тіла запитів не маскуються: це формат обміну з банком. Не
    серіалізуйте їх ні для чого, крім надсилання.
- **`corporate.TokenRequest`**: у журналах і при друку показується замаскованим, як
  інші типи пакета: ідентифікатор запиту як `***`, у посиланні лише схема й хост.
  JSON не змінився.
- **`corporate.SignatureCreateResponse` і `SignatureStatusResponse`**: у журналах і
  при друку ідентифікатор запиту показується як `***`, у посиланні `Deeplink` лише
  схема й хост, як в інших типах пакета. JSON не змінився.
- **`jar.APIError.Error()` не містить сирого тіла відповіді.** Текст
  помилки — статус, код і текст помилки від банку; тіло лишається в
  полі `Body`. Помилки мережі з `ByLongID` містять адресу з
  `/bank/jar/***` замість id банки; `errors.As` до `*url.Error` і
  `errors.Is` працюють як раніше. Помилки `jar.New`, `ByLongID` і
  `ByShortID` показують із базового URL лише схему й хост, без даних
  користувача, шляху й query; базовий URL, який не розбирається, — як
  `***`. Це стосується кожного рівня ланцюжка помилки, зокрема тексту
  помилок від власного `RoundTripper`. Власний тип помилки, текст якого
  містить URL запиту, замінюється в ланцюжку копією з очищеним текстом,
  тож `errors.As` до нього більше не доходить.
  - Так само лише схему й хост базового URL показують помилки
    `monobank.WithBaseURL` (`ErrInsecureBaseURL`),
    `monobank.Client.SetBaseURL` (`ErrInvalidURL`) і `installment.New`.
    У помилках мережі `installment` адреса запиту — схема й хост
    базового URL і шлях методу. Власний тип помилки, текст якого
    містить URL запиту, замінюється копією, як у `jar`; `errors.Is`,
    `errors.As` до `*url.Error` і `Timeout()` працюють як раніше.
- **`installment.APIError.Message` містить лише поле `message`
  відповіді.** Для JSON без нього `Message` порожнє, для відповіді не в
  JSON (сторінка шлюзу) — перші 64 байти одним рядком. Поля
  `StatusCode` і `TraceID` більше не беруться з тіла.
- **Увага: `installment.Money` читає суми з відповіді строго.** Раніше
  текст, який не є сумою, міг без помилки розібратися як інше число:
  `1.25e2` давало 1.26, `"1.-5"` — 0.95, `92233720368547758.08` —
  відʼємну суму. Тепер приймаються необовʼязковий мінус, цифри й
  необовʼязкова крапка з цифрами, JSON-числом або рядком; решта — помилка,
  що обгортає `installment.ErrInvalidMoney`, зокрема `+5`, `.5`, `1.`,
  експоненційний запис і значення поза межами int64. Суми більше не
  округлюються: ненульова цифра після другого знака (`1.005`) — помилка,
  а нулі (`1.500`) приймаються. `null` і `""` — нуль, як і раніше. Одна
  така сума робить помилкою всю відповідь, наприклад `DailyReport` цілком.
- **Увага: порожня відповідь `installment` більше не успіх.** Раніше 200
  чи 201 без тіла поверталися з нульовими полями: `CreateOrder` — з
  порожнім `OrderID`, `ValidateClient` — з `false`. Тепер це помилка, що
  обгортає `installment.ErrIncompleteResponse`. Так само `null`, порожній
  PDF, відповідь `CreateOrder` без `order_id`, `CreateQRCartWithResponse`
  без `id` та `OrderState`, `ConfirmOrder`, `RejectOrder` без `state`.
  `CancelQRCart` і застарілий `CreateQRCart` на вміст тіла, як і раніше,
  не зважають.

  `ErrIncompleteResponse` обгортає кожну помилку, що сталася після
  очікуваного статусу, зокрема обірване тіло, помилку читання, JSON, який
  не розбирається, завелике тіло (`ErrResponseTooLarge`) і хибну суму
  (`ErrInvalidMoney`); причина лишається доступною для `errors.Is` та
  `errors.As`. Банк у цих випадках міг уже виконати запит. Міг і після
  таймауту чи відповіді 5xx, де цієї помилки немає: відмова — це лише
  `installment.APIError` зі статусом 4xx. Що робити з невідомим
  результатом, описано в godoc `CreateOrder`, `ConfirmOrder`,
  `RejectOrder`, `ReturnOrder` і `CreateQRCartWithResponse`; зокрема,
  повторний `ReturnOrder` може повернути гроші двічі.
- **Відповідь `installment`, довша за межу, — помилка
  `installment.ErrResponseTooLarge`.** Раніше `GuaranteeLetterPDF`
  повертав перші 50 МіБ як успішний результат, а довший за 1 МіБ JSON
  обрізався й зазвичай давав `unexpected end of JSON input`. Межі для PDF
  і JSON ті самі, крім `DailyReport`: він тепер читається до 32 МіБ.

- **`Retry-After`, довший за `maxDelay`, зупиняє повтори.** Раніше
  `WithRetry` спав `maxDelay` (типово 30 с) і повторював запит, хоч
  сервер просив чекати довше: на `429` з `Retry-After: 60` чи
  `X-Rate-Limit-Retry-After-Seconds: 60` усі спроби (~90 с) закінчувалися
  тією самою помилкою. Тепер помилка повертається одразу, а пауза, яку
  просив сервер, є в новому полі `APIError.RetryAfter`. `Retry-After: 0`
  чи дата в минулому дають паузу щонайменше 50 мс, а не повтор без
  паузи.

- **Увага: `bank.Rates.Convert` повертає інші результати.** Раніше він
  не зважав на те, що у валют різна кількість знаків після коми; тепер
  результат у мінорних одиницях цільової валюти. Якщо ваш код виправляв
  результат сам, приберіть це, інакше сума виправиться двічі:

  - з JPY або KRW (0 знаків) у валюту з 2 знаками (UAH, USD, EUR тощо)
    результат у 100 разів більший, ніж раніше, у зворотному напрямку — у
    100 разів менший: 1000 JPY за курсом 0.2766 це 27660 копійок, раніше
    277;
  - з BHD, JOD, KWD, OMR або TND (3 знаки) у валюту з 2 знаками результат
    у 10 разів менший, у зворотному напрямку — у 10 разів більший: 1 KWD
    за курсом 135.5 це 13550 копійок, раніше 135500;
  - з JPY або KRW в одну з цих пʼяти валют результат у 1000 разів
    більший, у зворотному напрямку — у 1000 разів менший.

  Також курс тепер застосовується як десяткове число, а половина
  округлюється від нуля: 519 копійок за курсом продажу 41.52 це 13
  центів, раніше 12. Результат поза межами int64 — помилка з
  `money.ErrOverflow`, курс NaN або ±Inf — теж помилка.
- **Увага: знаки після коми для 19 валют тепер за ISO 4217** (List One
  від 2026-09-17). Раніше SDK рахував для них 2:

  - 0 знаків: BIF, CLP, DJF, GNF, ISK, KMF, PYG, RWF, UGX, UYI, VND, VUV,
    XAF, XOF, XPF;
  - 3 знаки: IQD, LYD;
  - 4 знаки: CLF, UYW.

  Для цих валют змінюється вивід `Money.String` і `Money.Major`, а
  `money.FromMajor`, `money.ParseMajor`, `bank.Rates.Convert`,
  `business.Account.BalanceMoney` і `business.BalancePoint.Money` рахують
  в інших мінорних одиницях: `operationAmount` 150000 у VND це 150000
  донгів, раніше 1500. Якщо ви зберігали мінорні одиниці, отримані з
  `FromMajor`, `ParseMajor` чи `Convert`, їх треба перерахувати.
- **`WithResponseHook`: помилка транспорту знає свій запит.** На
  помилці транспорту хук відповіді отримує обгортку над помилкою, яку
  повертає `Client.Do`, з методом `Request() *http.Request`: це запит
  тієї спроби, тож хук, що бачить кілька одночасних запитів, знає, чий
  це збій. `errors.Is` і `errors.As` працюють як раніше, текст той
  самий; а от пряме приведення типу в хуку (`err.(*url.Error)`) тепер не
  спрацює, використовуйте `errors.As`. Помилка, яку повертає
  `Client.Do`, і рішення про повтор не змінилися.

- **Увага: у рядку виписки (`bank.Transaction`) `Amount`, `Balance`,
  `CashbackAmount` і `CommissionRate` отримують `currencyCode` лише тоді,
  коли `amount == operationAmount` і не 0; інакше їхній `Code` — 0.
  `OperationAmount` отримує `currencyCode` завжди.** `currencyCode` —
  валюта операції (перевірено на живому API 2026-12-16; специфікація
  каже «валюта рахунку»), а `amount` і `balance` — у валюті рахунку, якої
  в рядку немає. Раніше всі грошові поля отримували `currencyCode`, тож
  сума валютної операції мала чужу валюту: оплата 1000 JPY з гривневої
  картки (`amount` −27660) виглядала як −27660 JPY, а `Rates.Convert`
  перетворював її приблизно на −7650 UAH замість −276.60. Нуль виключено,
  бо інакше перевірка картки на 0 USD позначила б гривневий баланс як USD.

  Це змінює й звичайні гривневі виписки: рядок із нульовими сумами або з
  різними `amount` і `operationAmount` (наприклад, через комісію) тепер
  без валюти. Код, що підсумовує `tx.Amount` від `money.New(0,
  currency.UAH)`, на такому рядку отримає від `Add` помилку `money: cannot
  add UAH + 0 — different currencies`; `Sub` так само повертає помилку,
  а `Equal` з гривневою сумою дає `false`. `Rates.Convert` для таких полів
  повертає `bank.ErrNoRate`, а `String` друкує код як «0». І навпаки:
  валютна операція, у якої обидві суми випадково рівні (1 євроцент з
  доларового рахунку), отримує валюту операції. Це стосується виписки
  `personal` і `corporate` та вебхука. Виправлення — ставити валюту
  рахунку після кожного отримання чи розбору рядків:

  ```go
  txs.SetAccountCurrency(acc.Currency) // або tx.SetAccountCurrency(...)
  ```

  Валюта рахунку не переживає кодування в JSON і назад: після
  повторного розбору `SetAccountCurrency` треба викликати знову. Так
  само `monobanktest.Server.WithStatement`: рядки-фікстури повертаються
  з валютою в `Amount`, `Balance`, `CashbackAmount` і `CommissionRate`
  лише тоді, коли `OperationAmount == Amount` і не 0; `Code`, заданий у
  фікстурі, не зберігається.

- **Увага: `currency.Code.String()`, а з ним `Money.String()`, повертає
  літерний код для всіх валют ISO 4217.** Раніше назву мали лише 17 валют,
  а решта друкувалися числовим кодом: `"704"`, тепер `"VND"`.

- **Увага: `acquiring` рахує total кошика за десятковою кількістю.**
  `NewBasketItem`, `BasketItem.Filled` і `Basket.AddItem` множать `qty`
  як десяткове число, яке пише `encoding/json` (0.285, а не двійкове
  0.28499999999999998), і округлюють половину вгору: 0.285 кг × 100
  тепер дає 29, а не 28, 0.145 × 100 — 15, а не 14. `BasketItem.Validate`
  приймає `Total`, округлений як вниз, так і вгору, бо документація
  правила округлення не називає; раніше правильний total
  відхилявся з `ErrBasketTotal`. Рядок, у якого `qty*sum` не вміщується
  в int64, і кошик, сума якого перейшла б int64, тепер помилка
  `ErrBasketOverflow`; раніше total мовчки ставав від'ємним.

- **Увага: `acquiring.Client.Statement` перевіряє період до запиту.**
  Нульовий `from`, `from` до 1970 року або `from` пізніше за ненульовий
  `to` дають помилку `ErrInvalidPeriod`, і запит не надсилається.
  Раніше нульовий `from` ішов у запит як `from=-62135596800`.

- **`acquiring.Client.Receipt` з email надсилається один раз.** Запит
  із email змушує банк надіслати лист, тож автоматичні повтори після
  5xx, 429 чи таймауту для нього вимкнено: повтор після відповіді, яку
  банк уже виконав, надсилав покупцеві другий лист. Після такої помилки
  лист міг піти; щоб отримати PDF, викличте `Receipt` без email. Без
  email повтори працюють, як і раніше.

- **`acquiring.Client.CancelInvoice` і `FinalizeInvoice` відхиляють
  від'ємний `Amount`** помилкою `ErrInvalidAmount`, нічого не
  надсилаючи; раніше запит ішов у банк. Нульовий `Amount`, як і
  раніше, не надсилається: для `cancel` це повне повернення. У
  документації методів описано, що означає кожен результат. Коротко:
  задавайте новий `ExtRef` кожній спробі повернення (банк не описує
  дедуплікації за ним, тож повтор він не робить безпечним); після
  таймауту чи 5xx не надсилайте запит повторно автоматично, а
  зачекайте й перевірте `InvoiceStatus` (статус записів з `ExtRef` усіх
  спроб цього повернення у `CancelList`; спроба в `processing` або
  невідома блокує нові повернення за рахунком; відсутність запису ще
  нічого не доводить, як і статус `hold` одразу після `finalize`);
  4xx, крім 408 і 429, означає відмову; відповідь без
  помилки зі статусом `failure` означає, що повернення не вдалося.

- **Увага: `acquiring.ReconcileStatement` порівнює валюту.** Якщо і в
  `LocalPayment.Amount`, і в рядку виписки є код валюти й вони різні,
  з'являється розбіжність `Reason: "currency"` (суми тоді не
  порівнюються). Раніше 100 USD локально збігалися зі 100 UAH у
  виписці. Якщо коду немає хоча б з одного боку, суми порівнюються, як
  і раніше, лише в мінімальних одиницях. `Mismatch.RemoteAmount` тепер завжди має
  `Code` валюти рядка.
- **Увага: `corporate.IsAuthPending` тепер true лише тоді, коли
  клієнт ще не підтвердив запит** (401 «X-Request-Id unauthorized»;
  давніше формулювання «Request is unauthorized yet» теж). Раніше будь-
  який 401 вважався очікуванням, тож цикл опитування `CheckAuth` після
  відмови клієнта крутився до дедлайну: банк не надсилає сповіщення про
  відмову, і 401 «X-Request-Id rejected» — єдиний її знак. Тепер на
  відмові, простроченому запиті й завершеному строці доступу цикл
  зупиняється з помилкою; причину повертає `corporate.AuthReasonOf`.
- **Несумісна зміна для власних реалізацій `corporate.API` (#164).**
  До клієнта й інтерфейсу додано `Rename(ctx, name)` для подання запиту
  на зміну назви компанії. Власні реалізації та моки мають додати цей метод.
  Запит надсилається один раз, без автоматичних повторів, навіть з
  `WithUnsafeRetries`.
- **Увага: в інтерфейс `corporate.API` додано метод `CheckAuthStatus`.**
  Власні реалізації інтерфейсу (моки) мають його додати.
- **`auth.NewCorpAuthMaker` перевіряє ключ і каже, що з ним не так.**
  Ключ іншої кривої (наприклад P-256, зокрема з явними параметрами
  кривої, `openssl ec -param_enc explicit`), нульовий скаляр і
  відкритий ключ, що не відповідає закритому, тепер відхиляються; ключ
  secp256k1 з явними параметрами завантажується, як і раніше. Раніше такий
  ключ завантажувався й підписував іншим ключем, ніж зареєстрований у
  банку. Помилка, як і раніше, відповідає `errors.Is(err,
  auth.ErrDecodePrivateKey)`, а тепер ще й `ErrNoPrivateKey`,
  `ErrInvalidEC` чи `ErrInvalidPrivateKey`; порівняння
  `err == auth.ErrDecodePrivateKey` більше не спрацьовує, і текст
  помилки тепер містить причину.
- **`corporate.Client.Auth` перевіряє права й адресу колбека до
  запиту.** Повтор літери в правах надсилається один раз
  (`NewPermissions(PermSt, PermSt)` давало `ss`, і банк відповідав 400);
  те саме робить `auth.CorpAuthMaker.NewPermissions`. Право `i` разом з
  іншими і право `j` (йому потрібні `sendIds` у тілі, яких `Auth` не
  надсилає) дають `corporate.ErrInvalidPermissions` без запиту — банк
  відхиляв їх із 400. Колбек без хоста (`https://`, `https:foo`) або не
  http(s) дає `ErrInvalidCallback`.
- **Увага: `corporate.Client.Register` повертає помилку
  `corporate.ErrRegistrationFailed`, коли банк відповідає 200 зі
  статусом `FAILED`.** За специфікацією це означає, що заявку не
  збережено, бо заявка з таким ключем уже існує; раніше метод повертав
  `&{Status:"FAILED"}` без помилки. Збережена заявка приходить зі
  статусом `Draft` (а не `New`, як писала документація SDK): її треба
  завершити й підписати договір у кабінеті https://api.monobank.ua/.

- **Несумісна зміна для власних реалізацій `corporate.API` (#164).**
  `RevokeGrant(ctx, requestID)` відкликає доступ компанії до даних клієнта.
  Метод додано до клієнта й інтерфейсу, тож оновіть свої реалізації та моки.
  Запит надсилається один раз, без автоматичних повторів, навіть з
  `WithUnsafeRetries`.

### Added

- **Новий пакет `webhook/relay`: фільтр подій для webhook relay (протокол
  `relay/1`, спільний з monobank-rs).** `relay.Filter` описує, які
  персональні вебхуки отримає програма: рахунки й банки, напрям
  (`relay.Credit`, `relay.Debit`), межі суми, коди валют, MCC і діапазони
  (`relay.MCCRange`), категорії `mcc.Category`, `hold`. `Filter.Validate`
  і `Filter.UnmarshalJSON` відмовляють у тому, у чому відмовляє протокол:
  невідоме поле чи інший регістр імені, повторений ключ, `null`, порожній
  список, `-0`, `1e2`, `100.0`, непарний сурогат UTF-16 (`\ud800`),
  значення поза межами. Описка ніколи не
  розширює те, що отримує програма. Подія фільтрується за тілом, яке
  надіслав банк: ключ, якого немає, іншого типу JSON, поза межами чи
  повторений у своєму об'єкті, не проходить лише фільтри, що його
  перевіряють; тіло без рядка `type` `StatementItem` проходить лише
  порожній фільтр (як у monobank-rs). Подію перевіряють лише на граматику
  JSON (RFC 8259): невалідний UTF-8, непарний сурогат, число, яке нічим
  не прочитати (`1e400`), чи глибока вкладеність у значенні, якого
  фільтр не читає, не заважають прочитати решту, а такий ключ сам
  вважається відсутнім.
- **Webhook relay: `webhook.Handler` пересилає перевірені події іншим
  програмам.** Нове поле `webhook.Options.Relay` (інтерфейс `webhook.Relay`,
  який реалізує лише `relay.New`; власне пересилання робіть в `OnEvent`) і
  `relay.Options`: цілі `relay.Target` з
  фільтром або функцією `Match`, рахунки (`Owner` читає client-info
  власника, `Accounts`, `AnyAccount`), запис уже пересланих подій
  (`Record`), `OnError`. Ціль отримує тіло й підпис банку без змін і сама
  перевіряє підпис. Відповідь банку не чекає на цілі; повтори через 60 і
  600 с (після помилки мережі, таймауту, 408, 429 і 500–599; відповідь
  600–999 не повторюється), до 4 доставок одночасно й 1024 у черзі
  на ціль, без редиректів і
  проксі з оточення; `X-Mono-Relay-Hops` проти петель. Повтор банку після
  помилки `OnEvent` не пересилається вдруге (ключ запису
  `relay|<рахунок>|<id>`, як у monobank-rs). `Options.Accounts`
  обробника не обмежує пересилання: relay має власне правило рахунків.
  `Relay.Shutdown(ctx)`
  відповідає банку 503 і доставляє чергу до дедлайну; це єдине місце в
  SDK, що запускає власні горутини. `Relay.Targets` показує лічильники.
  Подія, яку `webhook.Parse` не розбирає, теж пересилається за тілом, а
  банк, як і раніше, отримує 400. HTTP API relay (ключі, реєстрація цілей)
  буде в наступних версіях.
- **`webhook.Options.MaxEventAge`**: подія, старша за цей час, отримує 200
  і далі не обробляється (`webhook.ErrEventTooOld` в `OnError`), щоб
  перехоплену підписану подію не можна було повторити, коли дедуплікатор
  її вже забув. Типово вимкнено; з `Options.Relay` — 24 год
  (`webhook.DefaultMaxEventAge`). Новий `webhook.ErrShuttingDown`.
- **Список рахунків для обробників вебхуків: `webhook.Options.Accounts` і
  `corporate.BankRequestOptions.Accounts`.** До `OnEvent` / `OnRequest`
  доходять лише події по цих id рахунків і банок; решта отримує 200 (не код
  помилки, щоб банк не вимкнув вебхук) і йде в `OnOtherAccount`, якщо його
  задано: `func(ctx, *webhook.Response)` у `webhook`, `func(ctx, []byte)` у
  `corporate`. Перевірка йде після підпису й до дедуплікатора; у `corporate`
  фільтруються лише тіла з `"type": "StatementItem"`, а інші тіла й невідомі
  типи подій доходять до `OnRequest`. `nil` — як раніше, усі події; порожній список чи
  порожній id — помилка конструктора (`ErrInvalidAccounts`). Спільні картки
  й деякі банки мають id, яких немає в client-info, тож їх додають явно
  (#175).
- **`EventTimeout` у `webhook.Options`, `acquiring.WebhookHandlerOptions` і
  `corporate.BankRequestOptions`** обмежує `OnEvent` / `OnRequest`; 0 —
  30 с (див. «Changed») (#175).
- **Тестовий режим еквайрингу:
  `acquiring.New(token, acquiring.WithMode(acquiring.ModeTest))`.** Для
  тестового токена з https://api.monobank.ua/. Такий клієнт ще до
  відправки відмовляє викликам, які з тестовим токеном ідуть не так:
  `SplitReceivers`, `SplitReceiverByID`; `CreateInvoice`, `PaymentDirect`,
  `SyncPayment` і `WalletPayment`, якщо в кошику є рядок зі
  `SplitReceiverID` (за повідомленнями розробників, split на тестовому
  токені не вимикається); `Receipt` (банк не підтримує квитанції з
  тестовим токеном). Помилка обгортає `acquiring.ErrTestMode` і пояснює,
  як це перевірити. Split-виклики дозволяє
  `acquiring.WithSplitOnTestToken()`, для `Receipt` винятку немає.
  Запити до банку не змінюються, клієнт без `WithMode` працює, як раніше.
  Режим повертає `Client.Mode()` (в інтерфейс `acquiring.API` метод не
  додано), його видно при друку клієнта через `fmt` і в записах
  `monobank.WithLogger` (`mode=test`).
- **Перевірка підпису запитів банку в `corporate`:** `VerifyBankSignature`
  і `BankRequestHandler` (`NewBankRequestHandler`, `BankRequestOptions`)
  для подій corporate-вебхука. Специфікація (v261113) описує підпис для
  подій вебхука. Запит на `callbackUrl` monoKEP сюди не належить:
  специфікація не згадує підпису, співробітники monobank написали в чаті
  розробників 2026-12-14, що він не має `X-Key-Id` і `X-Sign`, а обробник
  відповідає 401 на запит без `X-Sign`. Для нього є
  `SignatureCallbackHandler`. За специфікацією
  (опис `GET /bank/sync`): `X-Key-Id` має збігатися з `serverKeyId`,
  `X-Sign` — base64 від 64 байтів `r||s` ECDSA secp256k1 над SHA-256
  сирого тіла. Обробник кешує ключ і перезапитує його, коли `X-Key-Id`
  змінився, як `webhook.Handler`; тіло він не розбирає, а передає
  перевіреним у `OnRequest`. POST без тіла (тестовий запит банку під час
  встановлення вебхука) отримує 200 без виклику `OnRequest`. Помилки:
  `ErrBankSignatureInvalid`, `ErrBankSignatureEncoding`,
  `ErrBankSignatureMissing`, `ErrBankKeyIDMismatch` (також коли
  `X-Key-Id` немає), `ErrBankPubKeyMissing`; ключ дає `BankKeyProvider`
  (`bank.Client` його реалізує).
- **`corporate.Settings` (#164)** читає всі 16 полів профілю компанії, зокрема
  контакти, статус заявки й запити на зміну прав та назви. `CanRename` —
  `*bool`: `nil` означає, що банк прапорець не надіслав. У fmt і slog
  видно лише статус та дозволені права.
- **`corporate.Client.AuthWithOptions` і `corporate.AuthOptions`** —
  запит доступу з правом `j` (банки): `AuthOptions.SendIDs` іде в тілі
  запиту як `sendIds`, як вимагає специфікація. Без `SendIDs` право `j`,
  як і раніше, повертає `ErrInvalidPermissions` без запиту; `SendIDs` з
  явно переданими правами без `j` теж. `Auth` не змінився. **Увага:**
  метод додано в інтерфейс `corporate.API`, тож власні реалізації
  (моки) треба доповнити.

- **`installment.ExtractPDF` дістає PDF із гарантійного листа.**
  `GuaranteeLetterPDF` повертає лист як є, а пісочниця банку надсилає
  його підписаним контейнером CMS SignedData (`.p7s`), який переглядач
  PDF не відкриває. `ExtractPDF` повертає PDF із контейнера (DER або BER)
  або сам лист, якщо це вже PDF. Підпис функція не перевіряє. Контейнер
  без PDF (відокремлений підпис) чи пошкоджений — помилка.
- **`acquiring.Client.CancelInvoicePartial` і `FinalizeInvoicePartial`**
  — часткове повернення і часткове списання холду. Сума обовʼязкова
  (`PartialCancelRequest.Amount`, `PartialFinalizeRequest.Amount`): на 0
  або відʼємну суму метод повертає `ErrInvalidAmount` і нічого не
  надсилає, тож помилка в розрахунку суми не перетворюється на повне
  повернення чи списання. `CancelInvoice` і `FinalizeInvoice` не
  змінилися: нульовий `Amount`, як і раніше, не надсилається, і для
  `cancel` це повне повернення. **Увага:** методи додано в інтерфейс
  `acquiring.API`, тож власні реалізації (моки) треба доповнити.
- **`Handler.Warm(ctx)` / `WebhookHandler.Warm(ctx)`** завантажують
  ключ, якщо його ще нема, і повертають помилку отримання; якщо ключ
  уже є, нічого не роблять. Пауза після невдалої спроби на `Warm` не
  діє. `Warm` працює поза бюджетом вебхука, тож його запит ключа
  обмежений дедлайном `ctx`, а без дедлайну — 10 с; вебхук, що прийшов
  тим часом, чекає на цей запит до 3 с від свого приходу.
- **`ContextDeduper` і поле `DedupContext`** в обох пакетах — дедуп для
  сховищ, виклики яких приймають контекст і можуть завершитися помилкою
  (Redis, SQL): `Has(ctx, key) (bool, error)`, `Add(ctx, key) error`.
  Помилка `Has` → 503 без виклику `OnEvent` (краще пізніший повтор, ніж
  повторна оплата), помилка `Add` після успішного `OnEvent` → 200 і
  `OnError`. `Add` виконується на контексті, який не скасовується разом
  із запитом, і обмежений 2 с. Після невдалого `Add` обробник памʼятає
  ключ (останні 1024 таких), тож наступні доставки цієї події в той
  самий процес, зокрема та, що вже чекає, підтверджуються без
  `OnEvent`; інші процеси й цей після перезапуску бачать лише сховище.
  Одночасні доставки серіалізуються так
  само, як із `Dedup`. Ціна: Mono повторює персональний вебхук через
  60 і 600 с, а тоді вимикає його, тож збій сховища на ~11 хвилин і
  довше може вимкнути вебхук. `Dedup` і `DedupContext` разом —
  помилка конструктора `ErrDedupConflict`.
- **`ClaimDeduper` і поле `DedupClaim`** в обох пакетах — дедуп для
  кількох реплік зі спільним сховищем: `Claim(ctx, key)` атомарно
  захоплює ключ і відповідає `ClaimAcquired`, `ClaimDone` чи
  `ClaimBusy`; далі обробник викликає `Complete` після успішного
  `OnEvent` або `Release` після помилки чи паніки (обидва на контексті,
  що не скасовується разом із запитом, до 2 с). `ClaimBusy` → 503 без
  `OnEvent`, помилка `Claim` → 503. Незавершене захоплення сховище має
  знімати саме після оренди (lease): довшої за `EventTimeout` плюс 4 с
  (34 с за замовчуванням), з relay плюс 8 с (38 с), і коротшої за 60 с. Більше ніж одне з `Dedup`,
  `DedupContext`, `DedupClaim` — помилка `ErrDedupConflict` (текст
  помилки змінено).

- **`monobank.WithMaxResponseSize(n)`** — найбільше тіло відповіді в
  байтах (типово 64 МіБ), і sentinel-помилки
  **`monobank.ErrResponseTooLarge`** та **`monobank.ErrEmptyResponse`**.

- **`APIError.RetryAfter`** — пауза, яку просив сервер у `Retry-After`
  чи `X-Rate-Limit-Retry-After-Seconds`, або 0.

- **`money.FromMajorChecked` і `Money.ScaleChecked`** — те саме, що
  `FromMajor` і `Scale`, але з помилкою замість обмеження результату:
  `ErrOverflow`, коли він не вміщується в int64, і окрема помилка для NaN
  та `0 × ±Inf`.
- **`Transaction.SetAccountCurrency` і `Transactions.SetAccountCurrency`**
  ставлять валюту рахунку в `Amount`, `Balance` і `CommissionRate` рядків
  виписки, зокрема тих, що отримали валюту операції за правилом рівних
  сум (див. «Changed»). `CashbackAmount` отримує валюту рахунку лише
  замість валюти операції за тим самим правилом, а без валюти так і
  лишається. Валюту беруть з `Account.Currency` у client-info.

- **`currency.Parse` і `currency.FromAlpha3` знають усі 178 кодів ISO 4217**
  (List One від 2026-09-17), раніше 17. Рядок виписки corp-api з `"VND"`
  отримує `Amount.Code` 704, а не 0; `openbanking.Amount.CurrencyCode` теж
  розпізнає ці валюти. `business.Account.BalanceMoneyChecked` і
  `business.BalancePoint.MoneyChecked` приймають кожну валюту, для якої
  List One вказує кількість знаків: VND без знаків, IQD з трьома.

- **`bank.ErrStatementOverflow` і `bank.StatementOverflowError`** —
  помилка виписки, коли в одній секунді 500 транзакцій чи більше (див.
  Fixed). Поле `Second` — секунда, яку не вдалося дочитати.

- **`installment.ErrIncompleteResponse` і `installment.ErrResponseTooLarge`**
  — sentinel-помилки: перша для відповіді з очікуваним статусом, з якої
  не вдалося отримати результат, друга для відповіді, довшої за межу.

- **`acquiring.LocalPayment.Refunded`** — сума повернень, відома
  мерчанту. Якщо поле задано (нульова сума теж рахується),
  `ReconcileStatement` порівнює його із сумою `cancelList` рядка й
  повідомляє розбіжність `Reason: "refund"` з полями
  `Mismatch.LocalRefunded` і `Mismatch.RemoteRefunded`. Так видно
  повернення, зроблені поза вашою системою. `nil` — повернення не
  порівнюються, як і раніше.
- **`acquiring.ErrInvalidAmount`, `acquiring.ErrInvalidPeriod` і
  `acquiring.ErrBasketOverflow`** — див. зміни вище.
- **`business.NewWebhookHandler` (#276)**: приймає платіжні вебхуки corp-api: перевіряє
  токен, час і підпис, відсіює повтори. Платіж отримує `OnEvent` (`WebhookEvent`, сума —
  `WebhookPayment.AmountMoney`), а підписану подію, яку SDK не зміг прочитати, —
  `OnUnparsed` (`UnparsedWebhook`). Чинні токени дає функція `Tokens`, секретів підпису може
  бути кілька на час заміни. Дедуплікація увімкнена, типово в пам'яті на 100 000 ключів; для
  спільного сховища є `DedupContext` і `DedupClaim`. Причини відмов: `ErrWebhookToken`,
  `ErrWebhookHeader`, `ErrWebhookVersion`, `ErrWebhookBadSignature`, `ErrWebhookStale`.
- **`business.NewTokenHandler` (#296)**: готовий токен-ендпоінт (`TokenURL`) для платіжних
  вебхуків corp-api. `TokenHandler` перевіряє `client_id` і `client_secret` банку та видає
  токен на 10 хвилин, а його метод `Tokens` передається в `WebhookHandlerOptions.Tokens`.
  Токени обчислюються з `TokenSecret`, а не зберігаються: вони чинні після перезапуску і в
  усіх екземплярів із тим самим секретом. `TokenSecret` має бути не коротший за 32 байти; на
  час заміни секрету в `TokenHandlerOptions.Credentials` (`TokenCredentials`) може бути
  кілька пар; у логах, `fmt` і `json.Marshal` їхні поля замасковані.
  Помилки: `ErrInvalidTokenHandler`, `ErrTokenRequest`, `ErrTokenCredentials`.
- **`monobanktest.BusinessTokenRequest` (#296)** будує запит до токен-ендпоінта так, як його
  надсилає банк.
- **`monobanktest.BusinessWebhookSigner` (#276)** підписує тестові запити так, як платіжний
  вебхук corp-api.
- **`business.Client.SaveWebhook(ctx, in)` (#164)** створює або замінює налаштування
  платіжного вебхука компанії. **Несумісна зміна** для власних реалізацій та моків
  `business.API` — до інтерфейсу додано `SaveWebhook`.
- **`business.Account.BalanceMoneyChecked()` і
  `business.BalancePoint.MoneyChecked(code)`** переводять баланс у
  копійки без округлення або повертають помилку: `business.ErrUnknownCurrency`
  для коду, якого немає в ISO 4217 або якому ISO 4217 не дає знаків після
  коми (XAU, XXX),
  помилку для балансу з більшою кількістю дробових цифр, ніж має валюта
  (`1.005` UAH), і `money.ErrOverflow` для балансу від 2^52 копійок
  (близько 45 трлн грн), де float64 уже не розрізняє сусідні суми.
- **`business.Client.SearchSalaryRegistryRecipients` (#164)** шукає всі виплати
  одержувача за ІПН чи документом у зарплатній відомості. **Несумісна зміна**
  для власних реалізацій і моків `business.API` — додайте новий метод.
- **`business.ErrStatementOrder`, `business.ErrStatementOverflow`,
  `business.StatementOverflowError` і `business.StatementMaxLimit`
  (500)** для `StatementAll` (див. Fixed).
- **`business.ErrOutcomeUnknown`** — помилка запиту, який попередня
  спроба могла вже виконати (див. Fixed).
- **`corporate.Client.CheckAuthStatus`** — `CheckAuth`, що повертає
  тіло відповіді 200: до коли діє доступ (`ValidUntil`) і чи клієнту
  запропоновано його продовжити (`ProlongStatus`,
  `ProlongWaitDecision`).
- **`corporate.AuthReasonOf` і тип `AuthReason`** — причина 401 для
  `X-Request-Id` (`AuthReasonPending`, `AuthReasonRejected`,
  `AuthReasonExpired`, `AuthReasonAccessPeriodExpired`,
  `AuthReasonPermissionDenied`); незадокументований опис повертається
  як є.
- **`auth.NewCorpAuthMaker` приймає ключ у форматі PKCS#8**
  («PRIVATE KEY», його пише `openssl genpkey`), а не лише SEC1.
- **Усі стани заявки на реєстрацію в `corporate`** за специфікацією:
  `RegistrationDraft`, `RegistrationWaitSigner`,
  `RegistrationWaitSignAs`, `RegistrationWaitSign`,
  `RegistrationSignRejected`, `RegistrationSignExpired`,
  `RegistrationCanceled` (на додачу до `New`, `Approved`, `Declined`),
  а також `RegistrationFailed`. **`RegistrationState.IsTerminal()`**
  каже, коли зупинити опитування `RegistrationStatus`: раніше цикл, що
  чекав `Approved` або `Declined`, не зупинявся на `SignRejected`,
  `SignExpired` і `Canceled`.
- **`bank.Account.HasBalance` і `HasCreditLimit`** кажуть, чи прийшли
  у відповіді `balance` і `creditLimit`. Корпоративне API надсилає їх
  лише з правами `s` або `f`; з `S` чи `F` (лише перелік IBAN) їх
  немає, а `Balance` тоді нульовий і не є даними. Раніше відсутній
  баланс не можна було відрізнити від нульового.

  **Увага:** розібрані рахунки, у відповіді яких були суми (зокрема всі
  рахунки особистого API), тепер мають `HasBalance` і `HasCreditLimit`
  рівні true, тож `reflect.DeepEqual` чи `assert.Equal` з літералом
  `bank.Account`, де ці поля не задані, більше не збігаються. Поля не
  переживають JSON туди й назад: кодування завжди пише `"balance"` і
  `"creditLimit"` (0, якщо їх не було), тож після повторного розбору
  обидва true.
- **`monobanktest.Server.WithClientInfoWithoutBalances`** — те саме, що
  `WithClientInfo`, але рахунки (зокрема в `managedClients`) приходять
  без `balance` і `creditLimit`, тож у тесті можна зімітувати рахунок,
  для якого `HasBalance` — false.
- **`bank.ClientInfo.IsAdult`** (`*bool`) — ознака повноліття з
  корпоративного `client-info`, лише з правом `A`. `nil` означає, що
  права немає, а не що клієнт неповнолітній; `false` — клієнту менше
  18 або дата народження невідома.
- **`corporate.SignatureCreateRequest.RedirectURL`** (`redirectUrl`) —
  куди перенаправити клієнта після підписання в monoКЕП. У логах
  маскується, як і `CallbackURL`.
- **Константи типів документа monoКЕП** `corporate.DocTypePDF`,
  `DocTypeDOC`, `DocTypeDOCX`, `DocTypeODT`, `DocTypeJSON`,
  `DocTypeXML`, `DocTypeHTML`, `DocTypePNG`, `DocTypeJPG`,
  `DocTypeJPEG`, `DocTypeOther` — значення, які дозволяє специфікація.
  Документація SDK називала `Document.Type` необов'язковим; за
  специфікацією поле обов'язкове, тож його треба задавати.
  `SignatureCreateRequest.OneSigner` у специфікації немає: SDK, як і
  раніше, надсилає `oneSigner` лише тоді, коли поле задане.

- **`openbanking.ErrOutcomeUnknown`** — помилка запиту, який попередня
  спроба могла вже виконати (див. Fixed).
- **`openbanking.NewMTLS(cfg, opts...)`** — клієнт, який отримує
  QWAC-сертифікат аргументом: без сертифіката чи ключа повертає
  `ErrNoClientCert` одразу, а не помилку TLS на першому виклику.
  Транспорт той самий, що будує `NewMTLSHTTPClient`, з таймаутом 30 с.
  `New` лишається для тестового видавця сертифікатів, якому сертифікат
  не потрібен, і для власного транспорту.

### Deprecated

- `acquiring.T2PStatusFailed` (#603): такого статусу немає в переліку специфікації. Невдала оплата має
  `T2PStatusRejected` або інший статус, відмінний від `T2PStatusSuccess`.

- **`acquiring`: чайові й співробітники (`Employees`, `Employee`, `EmployeeList`,
  `CreateInvoiceRequest.TipsEmployeeID`, `TipsInfo` і поле `tipsInfo` статусу
  інвойсу) позначено як застарілі.** Їх немає в специфікації v2412 і на порталі
  monobank.ua/api-docs, тож вони можуть перестати працювати. SDK їх не прибирає:
  наявний код і далі збирається, поведінка не змінилася. У нових проєктах на них не
  спирайтеся. Методу `Employees` позначення застарілого додано й до інтерфейсу
  `acquiring.API`.

- `corporate.HashGost` — специфікація (v261113) називає Gost застарілим
  («не використовуйте») і просить передавати `Dstu256`. Банк і далі читає
  `hashType`, якого немає в запиті, як Gost, тож у `Document.HashType`
  задавайте `HashDstu256`. Приклад `ExampleClient_SignatureCreate` тепер
  використовує геш ДСТУ 7564 із заданим `HashType`.

### Fixed

- Помилка relay (`relay/1`), наприклад `422 TARGET_ADDRESS_FORBIDDEN` на `personal.SetWebHook`, більше не дає
  попередження про недокументовану поведінку і не потрапляє в `OnReport`, якщо базову адресу клієнта
  `personal` задав застосунок (#715). Решта клієнтів повідомляє як раніше: relay обслуговує лише `personal`. Сама
  помилка виклику не змінилася.
- **`acquiring.SubscriptionPaymentsAll`: списання без дати на сторінці, яку банк повторює, не тримають обхід
  без кінця (#677).** Після десяти сторінок без нового рядка він закінчується помилкою.
- **`business.StatementAll`: рядки без придатного часу, що заповнили сторінку, не видаються за
  `StatementOverflowError` (#677).** Спершу приходять їхні `RowError`, а тоді помилка
  (`ErrStatementOrder`) зі справжньою причиною.
- **`bank.DrainWindow` і обхід виписки в `personal` та `corporate`: холд, сума якого стала 0 або була 0,
  не приходить двічі (#677).** 0 підходить до суми з будь-яким знаком, якщо `id` і час ті самі.
- **`webhook/relay`: подія, не переслана через лічильник `X-Mono-Relay-Hops`, пересилається, коли
  приходить знову з меншим (#699).** Один раз і без повторного виклику `OnEvent`. Relay пам’ятає
  останні 10 000 таких подій, лише в пам’яті процесу.
- **`corporate`, `personal` і `bank`: необов'язкове поле іншого типу JSON не губить усю відповідь
  (#666).** Текст і прапорці читаються як відсутні, код валюти — і числом, і текстом. Це
  стосується виписки, даних клієнта, банок, курсів, часу ключа банку, налаштувань компанії, стану
  підпису та `expiresAt` у `RevokeGrant`. **Увага:** рядок виписки, у якому не читається сума,
  баланс, комісія, кешбек чи код валюти, не повертається, а решта рядків приходить разом із
  помилкою `bank.ErrStatementRowsUnreadable`.
  Вебхуки читаються так само суворо, як і раніше.
- **`business`: зарплатний реєстр не губить ID через інше поле (#663).** `CreateSalaryRegistry` і
  `SubmitSalaryRegistryBatch` повертають результат з ID разом із помилкою, коли інше поле відповіді
  має не той тип або відповідь обірвалася після ID. `CreateTimestamp`, а також `UpdatedAt` у `SalaryRegistryStatus`, помилки більше не
  дають: число лишається текстом, решта типів — порожньо.
- `openbanking.Client.RequestTestCertificate` не вважає успіхом помилку власного транспорту чи
  лімітера застосунку, яка відповідає `monobank.ErrEmptyResponse` (#663).
- `openbanking` (#672): клієнтський сертифікат надсилається щоразу, коли сервер його просить, також
  коли в переліку центрів сервера немає того, хто його видав. `_links` іншої форми не робить
  відповідь 201 помилкою, а посилання звичайним текстом читається як адреса. Непотрібне поле іншого
  типу не губить списку рахунків чи балансів.
- `business.Client.StatementAll` віддає один раз холд, який закрився з іншою сумою між двома
  сторінками, розрізаними на його секунді: із сумою і статусом, які мав спершу. Операцію, про яку
  не можна сказати напевно, що це та сама, обхід віддає ще раз, а не губить (#663).
- Помилки, журнал і трейси `SubmitSalaryRegistryBatch` називають шлях
  `/ext/v2/payments/salary/registries`, а не шаблон Open Banking (#663). Так само свої шляхи мають
  `SearchContacts` (`/ext/v1/salary-contacts/search`) і `DeleteContactsBatch` (`…/batch`), а не
  `/ext/v1/salary-contacts/{id}`.
- `monobank.APIError`: порожній рядок в `errorCode` чи `errorDescription` не заступає заповнене
  поле, яке йде за ним: `errCode`, `errText` або `message`. Число в `errorDescription` лишається
  текстом, яким його записано (#663).
- **`laravelmonobank` відповідає 502 на кожну відповідь банку, яку SDK не зміг використати (#671):**
  порожню, `null`, не JSON, обірвану, без обовʼязкового поля, з полем іншого типу, завелику чи
  виписку, яку не можна прочитати до кінця. Раніше такі давали 500.
- **Помилка декодування називає поле так, як воно зветься в моделі SDK, і нічого не цитує з
  відповіді (#671),** також для типів, що читають себе самі. Де ключа відповіді в моделі немає, шлях
  закінчується на останньому відомому полі: `a value inside field "…" has another type`.
- **`webhook.Options`, `webhook.Handler`, `corporate.BankRequestOptions` і
  `corporate.BankRequestHandler` у `fmt` та `slog` показують кількість рахунків, а не їхні ID
  (#671),** як `relay.Options`.
- **`KeyedLimiter` у `fmt` та `slog` показує кількість ключів, а не самі ключі (#671).** Так само
  `MemoryDeduper` у `webhook`, `acquiring`, `business` та `installment`, а `acquiring.WebhookHandler`
  та `installment.CallbackHandler` показують лише свої налаштування.
- **Виправлення спільного клієнта (#665):**
  - паніка в хуку чи в логері більше не лишає тіло відповіді відкритим;
  - якщо наступну спробу не вдалося підготувати (авторизація, тіло, заголовок від хука), помилка
    містить і причину, і відповідь попередньої спроби: `errors.Is` та `errors.As` знаходять обидві;
  - текст помилки транспорту обрізається після 512 символів, як і в `APIError`; `errors.Is` та
    `errors.As` працюють, як раніше (також `jar` та `installment`);
  - відповідь 3xx з `Location`, який не розбирається, — це `*APIError` без повтору і без цього
    заголовка (також `jar` та `installment`);
  - `HTTPDoer`, що повернув відповідь без `Body` або не повернув нічого, і запит без `URL` більше не
    дають паніки;
  - тіло запиту закривається за будь-якої відмови;
  - чи повідомляє транспорт про свої з'єднання, перевіряється для кожного виклику, а не раз у `New`
    (також `jar` та `installment`).
- **`webhook/relay` з `Options.Owner` більше не губить запізнілих подій відомих рахунків (#669).**
  Коли від приходу події минуло понад 3 с (повільне тіло, очікування ключа банку), вона могла
  мовчки не переслатися. Тепер відомий рахунок не чекає ні на що, зокрема на читання client-info,
  яке триває. Нове читання не починається, коли від цих 3 с лишилося менше 0,5 с: воно лише
  забирало б єдину спробу на хвилину. Id, який client-info раз показав, лишається відомим, навіть
  якщо наступна відповідь його не містить. Під час зупинки relay подія невідомого рахунку отримує
  503, як і відомого, тож банк повторить її.
- **`webhook/relay`: до цілі, зареєстрованої через HTTP, перша адреса якої мовчить, relay
  з'єднується через наступну (#669):** за 300 мс, у межах часу однієї спроби. Те саме під час
  перевірки при реєстрації. Усі адреси, як і раніше, перевіряються до першого з'єднання.

- **`nil` замість контексту більше не дає паніки (#652).** Кожен метод клієнтів, що приймає
  контекст, а також `Limiter.Wait`, `KeyedLimiter.Wait` і `WaitKey`, `Warm` та `WaitForHandlers`
  обробників вебхуків і методи `relay.Relay` повертають помилку з текстом `net/http: nil Context` і
  нічого не надсилають (`Warm` і `WaitForHandlers` — коли є чого чекати). `Relay.Shutdown` тоді не
  зупиняє relay. `WithLimiterKey` і `openbanking.ContextWithRequestID` повертають `nil`, і помилку
  дає сам виклик.
- **`business`: ітератори більше не гублять рядків без помилки (#580).** `StatementAll` віддає всі
  операції й тоді, коли банк не включає одну з меж періоду, коли в операцій немає `id` і коли
  платіж та його реверс з однаковим `id` припали на межу сторінки. `ContactsAll` і
  `SearchContactsAll` без `hasMore` у відповіді просять наступну сторінку після повної, а
  контакт, що трапився на двох сторінках, віддають один раз.
- **`business`: `counterEdrpou` і `currencyCode` операції читаються й тоді, коли банк надсилає
  число (#580);** раніше через це не читалася вся сторінка виписки. Так само `balance` рахунку,
  надісланий рядком.
- Обхід виписки (`TransactionsRange`, `TransactionsRangeIter`, `bank.DrainWindow`) не губить рядків
  з однаковим або порожнім `id`, коли сторінка обривається посеред секунди, хоч би в якому
  порядку банк віддав цю секунду вдруге (#593). Повтором є однаковий рядок, інакше з тими самими
  `id` і сумою, інакше з тими самими `id` і знаком суми, бо холд може провестися з іншою сумою.
  Рядок без `id` порівнюється повністю, тож після проведення холду може прийти двічі.
- `personal.CreatePayment` повертає `PaymentID`, також коли `status` не читається або
  `paymentId` прийшов числом; `PaymentStatus` і `CancelPayment` теж читають такий `paymentId`;
  `counterEdrpou` числом і коди `mcc`, `originalMcc`,
  `currencyCode` текстом більше не ламають виписку (#593).

- Методи, що надсилають запит один раз (`acquiring.Client.CreateInvoice` та інші), з контекстом
  `nil` знову повертають помилку `net/http`, а не панікують (#583).

- `installment` читає правильні відповіді, які раніше давали помилку, і не панікує (#582):
  - `WithHTTPClient(nil)` лишає типовий клієнт;
  - `CreateOrder` приймає 200 з `order_id` так само, як 201; без `order_id` його помилка
    містить повідомлення банку;
  - число на місці тексту в даних гарантійного листа читається як текст, а сума, що не є точною
    сумою в копійках, не робить весь лист помилкою: її текст лишається в `InvoiceAmountRaw`,
    `CreditAmountRaw` чи `CustomerPayAmountRaw`, а сама сума дорівнює нулю;
  - суми у формі з експонентою (`1E+3`) читаються точно; `commission_percent` може бути рядком;
  - помилка про нечитану відповідь або callback називає поле (`orders[2].commission`), а не його
    значення;
  - відповідь 405 від `CallbackHandler` має заголовок `Allow: POST`; `Accept` запиту PDF називає
    і JSON, у якому приходять помилки.
- `installment` (#672):
  - callback і відповіді, де `message` чи інше непотрібне поле має інший тип, читаються без нього;
    `order_sub_state`, що не є текстом, порожній;
  - `CreateOrder` і `CreateQRCartWithResponse` повертають ID, прочитаний до обриву відповіді, разом
    із помилкою;
  - порожній документ поруч із заповненим не потрапляє в текст для підпису гарантійного листа.

- `webhook/relay` повідомляє `OnError` про події з черги цілі, які після зміни фільтра цілі
  чи scope ключа більше не проходять (#575): зазвичай одне повідомлення на зміну з id цілі,
  кількістю подій і причиною. Раніше їх було видно лише в `TargetStatus.Dropped`. Повідомлення
  надходить, коли в цілі не лишилося подій у черзі й у дорозі, а якщо вона весь час зайнята,
  то з першою спробою, що закінчиться через 605 с або пізніше після першої такої втрати. Якщо
  фільтр знову розширено до повторної спроби, подію буде надіслано.

- `webhook/relay` остаточно обирає цілі тоді, коли ставить подію в чергу (#568). Під час
  зміни адреси подія потрапляє в чергу рівно однієї з двох адрес. Якщо після очікування
  подія вже нікому не потрібна, її не записано як передану, тож повторну доставку буде
  передано. `OnError` отримує одне повідомлення про кожну непорожню чергу, відкинуту через
  видалення чи призупинення цілі або відкликання чи завершення строку дії ключа: id цілі,
  кількість подій і причину. Чергу ключа, строк дії якого минув, відкинуто, щойно настає час
  доставки, навіть якщо ключів і цілей ніхто не змінює. Якщо саме тоді зберігається новий
  строк дії, доставка чекає на збереження і черга лишається. Окреме повідомлення отримує
  подія, яку вже надсилали в мить закриття цілі, якщо спроба не вдалася й повтору не буде.
  «У чергу однієї з двох адрес» не означає «доставлено»: те, що стара адреса не встигла
  отримати до збереження нової, відкинуто з повідомленням. `AdoptExisting` викликає
  `OnError` після завершення, тож у ньому можна знову викликати `AdoptExisting`.

- `webhook/relay` зберігає події під час запису відкликання ключа або видалення цілі
  й відновлює доставку в разі помилки запису (#475). Межі черг діють і під час запису.
  Доставка, яку вже взяли, але ще не почали надсилати, повертається на своє місце в черзі.
  Запит `GET /relay/v1/events/next`, що вже чекає, під час запису подій не отримує. Якщо
  його час вийде раніше, відповідь 204, і її курсор не підтверджує ці події.

- `Client.Do` відхиляє недопустимі заголовки до транспорту. Помилковий POST більше не вважається надісланим. Помилка про значення називає заголовок і не цитує значення. `relay.AccountCheck` окремо повідомляє про некоректні User-Agent і базову адресу (#522).

- **`webhook/relay`: `AdoptExisting` скасовує додану ціль, коли запит не надсилався (#438).**
  Якщо клієнт сам відхилив виклик `SetWebHook` (адреса `http`, хибний базовий URL чи опція,
  збій обмежувача частоти, зокрема коли контекст завершився під час його очікування), ціль
  прибирається або повертається до попереднього стану, як після відповіді 4xx, а помилка каже
  `nothing was sent` і не радить викликати `AdoptExisting` ще раз. Раніше такий результат
  вважався невідомим і ціль лишалася. Після передання запиту HTTP-клієнту все без змін: таймаут,
  5xx, помилка DNS чи з'єднання лишають результат невідомим.
  Помилки `Client.Do`, `personal.SetWebHook` і `SetWebHookWithFilter` не змінилися. Власний
  `relay.WebhookClient` дає `nothing was sent`, лише коли передає свій контекст у
  `personal.Client` і повертає його помилку (як є або через один `%w`); інакше, як і раніше,
  результат невідомий для всього, крім 4xx. Нових експортованих імен немає.
- **`webhook/relay`: `AdoptExisting` вважає 4xx відмовою, лише коли відхилено кожну спробу (#450).**
  З `WithUnsafeRetries` клієнт може надіслати `SetWebHook` кілька разів. Якщо перед 4xx була
  спроба з іншим результатом (5xx, 429), вона могла спрацювати, тож результат тепер
  невідомий: ціль лишається, а помилка радить викликати `AdoptExisting` ще раз. Раніше ціль
  прибиралася. Те саме, коли власний `relay.WebhookClient` кілька разів викликає
  `personal.Client` з отриманим контекстом. Без повторів результат змінюється з відмови на
  невідомий ще у двох випадках: власний `HTTPDoer` повертає `*monobank.APIError` як помилку
  транспорту; власний `Authorizer` сам надсилає `POST` через клієнт SDK з контекстом запиту
  (наприклад, по токен), а `SetWebHook` після цього отримує 4xx. В інших випадках без
  повторів поведінка та сама. Помилки `Client.Do` не змінилися. Документація
  `relay.WebhookClient` тепер каже, яку помилку повертати реалізації, що надсилає виклик
  кількома шляхами або не передає контекст далі. Нових експортованих імен немає.

- **`openbanking`: у логах від `InitiationOptions.TPPRedirectURI` видно лише схему, хост і порт
  (#449).** `LogValue` і друк через `fmt` раніше показували адресу повністю. Тепер шлях, запит і
  фрагмент замінено на `/***`, дані користувача перед хостом пропущено, від адреси власної схеми
  застосунку лишається тільки схема (`myapp://***`), а адреса, яка не розбирається, — це `***`. Порожнє значення лишається порожнім.
  Банку адреса, як і раніше, надсилається повністю.
- **`webhook/relay`: назва невідомого поля в тексті помилки екранована за правилами JSON
  (#402, #492, #500).** В `errText` відповідей `400 BAD_REQUEST` і `400 BAD_FILTER`, а також у
  помилці `relay.Filter.UnmarshalJSON` керівний символ тепер записано як `\u0001`, а не `\x01`
  (у `BAD_REQUEST` так само робить monobank-rs). Символи, які не відображаються самі, записано
  як `\uXXXX` (малі шістнадцяткові цифри, чотири знаки; символ вище U+FFFF — парою сурогатів,
  як `\udb40\udc01` для U+E0001): DEL і керівні символи C1 (U+0080–U+009F), U+2028 і U+2029,
  символи нульової ширини, керівні символи напрямку тексту, селектори варіантів, символи-теги
  та інші з Default_Ignorable_Code_Point, а також U+FFF9–U+FFFB. Це набір, який
  `internal/banktext` екранує в тексті помилок банку; його узгоджено з monobank-rs
  (monobank-rs#362, #368). Текст лишається коректним JSON, однозначним і в одному рядку.
  Українські літери, U+00A0 і самі емодзі лишаються як є, а U+FE0F і U+200D усередині емодзі
  (вибір зображення, послідовності зі з'єднувачем) екрановано. Коди помилок, решта тексту й
  обрізання назви до 64 символів не змінилися.
  Документацію доповнено: шлях із хибним `%`-екрануванням (`/relay/v1/%zz`) `net/http`
  відхиляє сам, без `X-Mono-Relay`: у HTTP/1.1 відповіддю `400` звичайним текстом, у HTTP/2
  скиданням потоку.
- **`jar`: назву банки, опис та ім'я власника замасковано в логах і `fmt` (#452).** `jar.Info` і
  `jar.SendInfo` отримали методи `LogValue` і `Format`: у `slog` та з кожним дієсловом `fmt`, що
  форматує значення (`%v`, `%+v`, `%#v`, `%s`…), видно id, суми, ціль, валюту (якщо вона є)
  і статус, а від назви, опису, імені власника й зображень лишається тільки ознака, що їх
  задано (`titleSet:true`). Якщо ви показували банку користувачеві через `%v`, беріть
  потрібні поля напряму. JSON не змінився.
- **`business`, `installment`: відповідь без стану чи без даних запису тепер помилка
  (#407).** `business.PaymentState` і `PaymentStateByReference` без `state` та
  `SalaryRegistryStatus` без `status` (`{}`, `null`, порожнє значення) повертають помилку,
  що обгортає наявну `monobank.ErrEmptyResponse`; раніше був порожній стан без помилки, який
  під час опитування скидався на «ще не готово». Без `id` платежу, `updatedAt` чи
  `declineReason` відповідь і далі приймається. `installment.OrderData` і `OrderInfo`, у
  відповіді яких немає жодного відомого поля заявки (`{}`), та `DailyReport` без списку
  `orders` (зокрема `null`) або з операцією без `order_id` повертають
  `installment.ErrIncompleteResponse`; порожній список `orders` лишається звітом за день без
  операцій. Заявка без `store_order_id`, але з іншими полями, приймається.
  `SubmitSalaryRegistryBatch` і `FinalizeSalaryRegistry` з `RegistryReference` із самих
  пробільних символів повертають наявну `business.ErrEmptyRegistryReference`, запит не
  надсилається. Код і тестові заглушки, що покладалися на відповідь `{}`, тепер отримають
  помилку. Нових експортованих імен немає.
- **`business`, `installment`: відповідь без значення, заради якого зроблено виклик, тепер
  помилка (#399).** `business.PreparePayment`, `CreateSalaryRegistry` і
  `SubmitSalaryRegistryBatch` на `{}`, `null` чи порожній `id` повертають помилку
  `business: the response has no id`, що обгортає наявну `monobank.ErrEmptyResponse`, як і
  для порожнього тіла; раніше був порожній `ID` без помилки. Запит банк міг уже виконати.
  Повтор із тим самим ключем безпечний, але може дати ту саму відповідь: платіж тоді
  знаходить `PaymentStateByReference` за `ExternalReference`, а для пакета відомості `id`
  далі не потрібен, бо наступні пакети, `FinalizeSalaryRegistry` і
  `SearchSalaryRegistryRecipients` працюють за `RegistryReference`. `installment.ValidateClient` і
  `ValidateClientLegacy` без `found` та `CheckPaid` без `fully_paid` повертають
  `installment.ErrIncompleteResponse`; раніше був `false` без помилки.
  `bank_can_return_money_to_card` лишається необов'язковим (без нього `false`).
  `SubmitSalaryRegistryBatch` з порожнім `RegistryReference`, обов'язковим за специфікацією,
  повертає наявну `business.ErrEmptyRegistryReference`, запит не надсилається; ця перевірка
  остання, після ключа, розміру пакета й сум. Код і тестові заглушки, що покладалися на
  відповідь `{}` або на пакет без `RegistryReference`, тепер отримають помилку. Нових експортованих імен немає.
- **`business`, `installment`: значення з самих пробільних символів у відповіді тепер вважається
  відсутнім (#420).** `{"id":"  "}` чи `{"state":" "}` дає ту саму помилку, що й відповідь
  без цього поля: `monobank.ErrEmptyResponse` для `id`, `state` і `status` у викликах
  `business` (`PreparePayment`, `PaymentState`, `PaymentStateByReference`,
  `CreateSalaryRegistry`, `SalaryRegistryStatus`, `SubmitSalaryRegistryBatch`) і
  `installment.ErrIncompleteResponse` для `order_id` (`CreateOrder`, `DailyReport`), `id`
  (`CreateQRCartWithResponse`), `state` (`OrderState`, `ConfirmOrder`, `RejectOrder`) і
  для `OrderData` та `OrderInfo`, якщо інших полів заявки немає. Раніше таке значення
  поверталося як справжнє. Значення з пробілами навколо тексту повертається без змін. Нових
  експортованих імен немає.
- **`acquiring.AsAPIError` і `openbanking.Messages`: текст помилки не губиться, коли поле
  коду в тілі не рядок (#388).** В `acquiring` число в `errCode` потрапляє в `Code` як текст,
  яким його записано (`1001` дає `"1001"`, тож `acquiring.Code` повертає
  `acquiring.CodeBadRequest1001`); `null`, об'єкт, масив і булеве значення залишають `Code`
  порожнім. `Text` зберігається в усіх цих випадках, а `errText` не рядок залишає порожнім
  лише `Text`, не `Code` (раніше обидва поля були порожні). Тож `Is*` за кодами
  `acquiring` упізнають і числовий код: це видно на неочікуваному статусі, наприклад
  HTTP 500 з `{"errCode":1004}` дає `IsNotFound`. В `openbanking` запис
  `apiClientMessages`, у якого поле має інший тип, більше не дає `nil` для всього списку:
  число в `code` потрапляє в `Code` як текст, а `category`, `text` чи `code` іншого типу
  залишають порожнім лише це поле. Запис, що не є об'єктом, пропускається, решта списку
  зберігається (список без жодного об'єкта дає порожній список, не `nil`). Тіло, що не є повним JSON-об'єктом, і `apiClientMessages`, що не список,
  як і раніше, дають порожній результат. Нових експортованих імен немає.
- **`openbanking.Messages` читає й `tppMessages` (#466).** Стандарт Berlin Group називає
  список повідомлень про помилку `tppMessages`, а специфікація банку — `apiClientMessages`.
  Раніше SDK читав лише другий, тож для тіла з `tppMessages` результат був `nil`. Тепер
  повертаються записи `apiClientMessages`, якщо серед них є хоч один об'єкт, інакше — записи
  `tppMessages`; списки не об'єднуються. Правила читання полів ті самі для обох. Назви двох
  полів тепер порівнюються з урахуванням регістру, а з повторених значень поля береться
  останнє, як у Rust SDK. Нових експортованих імен немає.
- **`openbanking.Client.Transactions`: одна хибна дата не ламає всієї сторінки (#400).**
  `bookingDate` чи `transactionDateTime`, що не розбирається або має інший тип, лишає
  порожнім тільки це поле (`IsZero`), а решта рядка й інші рядки читаються як завжди. Раніше
  `Transactions` повертав помилку на всю сторінку. Для цього `Transaction` і
  `CardTransactionDetails` мають власний `UnmarshalJSON`. Структура, що вбудовує один із цих
  типів, успадковує цей метод, тож власні додаткові поля має розбирати сама: без цього вони
  лишаються порожніми. Тип `Date` сам по собі, зокрема
  `Consent.ValidTo`, хибну дату відхиляє, як і раніше.
- **`monobank.APIError`: опис помилки не губиться, коли `errorCode` у відповіді не рядок (#377).**
  Число в `errorCode` потрапляє в `ErrorCode` як текст, яким його записано (`1001` дає
  `"1001"`, `1e3` дає `"1e3"`); `null`, об'єкт, масив і булеве значення залишають `ErrorCode`
  порожнім. `ErrorDescription` у всіх цих випадках зберігається, тож текст помилки показує
  його, а не сире тіло. Так само `ErrorCode` зберігається, коли `errorDescription` не рядок
  (раніше обидва поля були порожні). Тіло, що не є повним JSON-об'єктом, як і раніше, дає
  порожні поля. Нових експортованих імен немає.
- **`webhook/relay`: запит до банку для перевірки токена власника рахунку завершується, навіть
  коли клієнт relay вже від'єднався (#365).** Відповідь банку і його `Retry-After` relay
  зберігає для наступних перевірок, а `OnError` отримує те, що справді відповів банк. Відмову
  банку relay рахує як невдалу спробу так само, як для клієнта, що дочекався. Запит триває
  щонайбільше 5 с, як і раніше.
- **`webhook`, `acquiring`, `installment`: ключ події, який не вдалося записати, обробник
  запам'ятовує до виклику `OnError` (#293).** Якщо `OnEvent` (чи `webhook.Options.OnUnparsed`)
  виконався, а `Add` або `Complete` дедуплікатора повернув помилку, повторна доставка в цей
  процес отримує 200 без повторного виклику, навіть коли `OnError` панікує.
- **`Client.Do` застосовує правила повторів POST і на рівні транспорту.** POST або PATCH
  без `Idempotency-Key` (чи `X-Idempotency-Key`) і без `WithUnsafeRetries` транспорт
  `net/http` теж не повторює. У такого запиту з тілом `GetBody` дорівнює `nil`, це може
  помітити власний `RoundTripper`. Те саме правило діє в `installment`.
- **`webhook/relay`: сторінка блокування від банку не відхиляє токен власника рахунку (#279).**
  `403` з HTML-сторінкою або іншим тілом, що не є JSON, на перевірку `relay.AccountCheck`
  означає, що банк недоступний: relay відповідає `503 BANK_UNAVAILABLE` з `Retry-After`,
  не запам'ятовує відмову, не рахує спробу невдалою і повідомляє в `OnError`. `401`, а також
  `403` з JSON чи без тіла, як і раніше, відхиляють токен.
- **`webhook/relay`: перевірка токена власника рахунку не використовує обмежувач запитів
  застосунку (#280).** `monobank.WithRateLimiter` у `relay.AccountCheck.Options` ігнорується:
  перевірка не чекає на запити застосунку й не витрачає їхній ліміт. Виняток: якщо задано
  `Options.Owner`, навіть разом із `ClientID`, то доки `clientId` власника невідомий,
  перевірка спершу читає його клієнтом `Owner` і чекає на обмежувач цього клієнта. Власне
  обмеження relay, одна перевірка на 5 с, не змінилося.
- **`webhook/relay`: після сторінки блокування від банку перевірка токенів власника рахунку
  робить паузу.** Доки не мине `Retry-After` банку (від 5 с до 5 хвилин), relay не перевіряє
  в банку жодного токена. Збережена відповідь про токен діє й під час паузи, а перевірка,
  для якої потрібен банк, одразу отримує `503 BANK_UNAVAILABLE` із часом, що лишився, у
  `Retry-After`. Невдалою спробою це не рахується, а прийняті токени relay пам'ятає й далі.
- **`webhook/relay`: значення, яке не може бути токеном монобанку, відхиляється з `403` без
  запиту до банку.** Це значення, довше за 128 байтів або із символом поза набором
  `A-Z a-z 0-9 - _ . ~ + / =`. Воно рахується невдалою спробою, як і токен, який відхилив
  банк. Relay-ключів і admin-секрету це не стосується.
- **`acquiring.Client.Statement`: незвичне `metadata` в одному рядку не ламає всієї
  виписки (#170).** Раніше `metadata`, що не є обʼєктом рядків (`""`, `[]`,
  `{"a":1}`), давало помилку декодування на всю виписку. Тепер у такого рядка
  `StatementInvoice.Metadata` дорівнює `nil`, а решта рядка й інші рядки читаються як
  завжди. Тип поля не змінився.
- **`webhook/relay`: префікс у формі IPv4-mapped у `TrustedProxies` тепер діє (#278).**
  `::ffff:10.0.0.0/104` у `relay.APIOptions` означає те саме, що `10.0.0.0/8`. Раніше такий
  префікс не збігався з жодною адресою, і `X-Forwarded-For` від цього проксі не читався.
  IPv4-mapped префікс, коротший за `/96`, `relay.New` відхиляє з `ErrInvalidAPIOptions`, як і
  IPv6-префікс, що охоплює весь цей діапазон (`::/0`): жодному IPv4-проксі він не відповідає.
- **`webhook/relay`: `Shutdown` більше не чекає на `OnError`, який викликав `Forward` через
  повну чергу (#340).** Раніше `Shutdown` чекав, доки такий `OnError` повернеться, навіть
  після завершення свого контексту, а `OnError`, що сам викликав `Shutdown`, не повертався.
  Набір і порядок повідомлень не змінилися, але таке повідомлення може надійти вже після
  повернення `Shutdown`. На `OnError`, викликаний із доставки,
  `Shutdown` чекає, як і раніше; це описано в документації `Options.OnError` і `Shutdown`.
- **`webhook/relay`: `OnError` більше не затримує інші події та перевірки токена власника
  рахунку (#349).** Повідомлення про client-info власника і про перевірку токена надходять
  після звільнення блокувань, тож повільний `OnError` затримує лише той виклик, який
  повідомляє, і повторну доставку тієї самої події, а сам `OnError` може звертатися до того
  самого relay. Набір, порядок і текст повідомлень не змінилися.
- **`webhook.MemoryDeduper` і `acquiring.MemoryDeduper`: нульове значення готове до роботи (#220).**
  `&MemoryDeduper{}` без `NewMemoryDeduper` писав у непроініціалізований список і
  панікував у `Add` уже після `OnEvent`: з'єднання обривалось, ключ лишався незаписаним,
  і кожен повтор запускав `OnEvent` знову. Тепер список створюється при першому `Add`
  (місткість 100 000, як в `installment`); найдавніше використаний ключ забувається, коли
  їх більше за місткість, і повторна доставка з ним знову запустить `OnEvent`.
  Документація (README, ARCHITECTURE, godoc `DedupClaim` у `webhook` і `acquiring`) уточнює: помилка
  `OnEvent` звільняє ключ `DedupClaim` і дає 500, а паніка звільняє його й іде далі як
  паніка обробника. Публічний API не змінився.
- **`null` у полі часу більше не ламає розбір (#218).** `bank.Transaction`
  (`time`), `bank.Rate` (`date`) і `business.StatementItem` (`time`,
  `completedTime`) читають `null` як відсутнє значення, нуль `time.Time`, а не
  як помилку `epoch.Seconds`. Жодна специфікація `null` тут не дозволяє: у
  схемах personal і corp-api нема списку обовʼязкових полів, а схема corporate
  Open API вважає `time` і `date` обовʼязковими. Подія вебхука з
  `"time":null` доходить до `OnEvent`, а не до `OnUnparsed`. Якщо час потрібен,
  перевіряйте `Time.IsZero()`. `bank.DrainWindow`, а з ним
  `TransactionsRange` та ітератори `personal` і `corporate`, повертає помилку
  на рядок виписки без часу: раніше такий рядок мовчки пропускався або достроково
  завершував вікно. `""`, рядок і дріб, як і раніше, помилка. Додано метод
  `(*bank.Rate).UnmarshalJSON`: `Decoder.DisallowUnknownFields` на `Rate` більше
  не діє, невідоме поле ігнорується.
- **`acquiring.Client.Receipt` з email не надсилається двічі й через `net/http`
  (#186).** Власні повтори клієнта для нього вже вимкнено, але `http.Transport`
  сам надсилає `GET` ще раз, якщо перевикористане keep-alive з'єднання обірвалося
  до першого байта відповіді. Банк міг уже прочитати запит, і покупцеві
  приходили б два листи. Тепер запит, позначений «один раз», іде на дріт не
  більше одного разу зі своїм `http.Client` і `Transport`: після обриву виклик
  повертає помилку. Звичайні запити повторюються, як і раніше. Зміна не діє на
  `RoundTripper` викликача, який підміняє тіло чи `GetBody` запиту (наприклад,
  щоб підписати або залогувати його), і на власний шар повторів викликача
  (`WithHTTPDoer`, `RoundTripper` з повторами): вони можуть повторити запит самі.
  Публічного API не додано.

  Ціна зміни — HTTP/2, яким типовий клієнт говорить із банком. Там Go повторює
  лише запит, який за протоколом сервер не обробляв (відхилений потік,
  `GOAWAY`); позначений запит у таких рідкісних випадках тепер повертає
  помилку з текстом «cannot retry … define Request.GetBody». Цю пораду тут
  виконати не можна: `GetBody` якраз дозволив би повтор. Читайте помилку, як
  будь-яку для позначеного запиту: якщо вона прийшла після запису запиту, дія
  могла виконатися. Повтор Go 1.26 після скидання потоку HTTP/2 з
  `PROTOCOL_ERROR`, який сервер міг уже обробити, цією зміною теж закрито.

- **`jar.Client.ByLongID` і `ByShortID` не повертають банку за відповідь 200, у якій
  `errCode` не рядок (#216).** Раніше таке тіло декодувалось як банка.
  Число тепер є кодом (див. #486 у «Changed»), а `true` та
  обʼєкт чи масив зі значенням усередині дають помилку `jar: errCode is neither a string nor a number: …` з
  `*jar.APIError` (статус 200, порожній `ErrCode`: код невідомий, сире тіло в `Body`,
  значення поля в тексті помилки немає). Це не `jar.ErrRateLimited` і не
  `jar.ErrNotFound`, навіть коли повторений ключ починався з `TMR`. Для відповідей
  4xx/5xx `ErrCode` за такого значення теж порожній; `429` і далі
  `jar.ErrRateLimited` за статусом. `errCode: null` помилкою не є, як і `errCode: ""`,
  `false`, `{}` та `[]`: це «коду немає». Тіло без `errCode` декодується, як і раніше.
- **`laravelmonobank.Monobank` тримає секрети адрес вебхуків за вказівником,**
  як `auth.Personal` тримає токен. Тож `Monobank` у неекспортованому полі іншої
  структури, у `fmt.Errorf("%w", …)` чи з `%p` друкує на їхньому місці адресу, а
  не текст, як і з будь-яким іншим дієсловом.

- **`corporate.ErrInvalidCallback` і `corporate.ErrInsecureCallback`
  повертаються зі сталим текстом.** `errors.Is` працює як раніше.

- **`mcc.Code(5295).Category()` повертає `mcc.CategoryRetail`,** а не
  `mcc.CategoryHealth`: код випадково стояв серед винятків «здоров'я».
- **`openbanking.CardTransactionDetails.MCCCode` читає код лише з рівно
  чотирьох цифр,** як описує специфікація. Раніше `"12"`, `"007"` і `"+123"`
  ставали кодами 12, 7 і 123; тепер це `mcc.Code(0)`.
- **`examples/openbanking` звертається до staging-хоста
  (`openbanking.BaseURLStage`),** для якого банк видає тестовий сертифікат.
  Раніше приклад створював згоду й читав рахунки на хості видавця тестових
  сертифікатів.
- **`scripts/check-spec-drift.py` читає corporate-специфікацію з
  `https://api.monobank.ua/docs/corporate.json`:** сторінка
  `corporate.html` більше не містить специфікації у вигляді стану ReDoc,
  і скрипт завершувався помилкою. Відбитки corporate (v261113) і corp-api
  у `testdata/spec-checksums.json` оновлено після звірки пакетів
  `corporate` і `business` з новими специфікаціями.
- **`money.ParseMajor` для рядка з двома крапками (`"1.2.3"`) повертає
  `is not a valid amount`,** а не `has more than 2 fractional digits`.
  `currency.Parse("+980")` більше не приймає код зі знаком: цифровий код
  ISO 4217 складається лише з цифр.
- **`jar.ErrNotFound` спрацьовує в `ByLongID` для банки, якої не
  існує.** `api.monobank.ua` відповідає на таку банку не 404, а 400 з
  `errCode` `DEFAULT_ERROR` і `errText` `invalid alias`. Тепер для неї
  `errors.Is(err, jar.ErrNotFound)` істинне, а `errors.As` до
  `*jar.APIError`, як і раніше, дає відповідь банку. Інші 400 не
  змінилися. `ByShortID` для короткого id без банки й далі повертає
  `*jar.APIError` з `ErrCode == "7014"`, а не `ErrNotFound`: цей код банк
  описує як тимчасову помилку («спробуйте пізніше»), і відрізнити
  відсутню банку від збою за ним не можна.
  Текст `Error()` помилки для відсутньої банки тепер починається з
  `jar: not found: `; порівнюйте через `errors.Is`.
- **Документація `installment.Client.ReturnOrder` описує поле `status`.**
  Специфікація документує лише `OK`. Метод поля не перевіряє: відповідь
  200 повертається без помилки за будь-якого `status`. Інше значення
  варто вважати невідомим результатом. Порада, що робити з невідомим
  результатом, виправлена: автоматично не повторювати (повтор може
  повернути гроші двічі). Записи `ReverseList` не мають
  `store_return_id`, тож звіряти їхню кількість і суми зі своїми
  поверненнями; якщо повторювати, то з тим самим `StoreReturnID`.
- **Пауза з `Retry-After` читається правильно ще у двох випадках.**
  Непридатне значення `Retry-After` (наприклад, `soon`) більше не ховає
  `X-Rate-Limit-Retry-After-Seconds`, а число секунд, яке не вміщається
  в `int` (`99999999999999999999`), обмежується 24 годинами, як інші
  завеликі значення. Раніше обидва випадки вважалися відповіддю без
  підказки: `WithRetry` повторював за звичайним backoff, а
  `APIError.RetryAfter` був 0.

- **`installment.Client.VerifyCallback` потребує клієнта, створеного
  через `installment.New`.** Клієнт без секрету (`nil`, нульове значення,
  `new(installment.Client)`) відхиляє кожен callback з помилкою, яка
  відповідає і `ErrCallbackSignatureMismatch`, і `ErrEmptySecret`.
- **`installment.Client.Sign` на клієнті без секрету підписує випадковим
  ключем.** Клієнт, створений не через `installment.New` (`nil`, нульове
  значення, `new(installment.Client)`), підписує ключем, який генерується
  один раз за запуск програми; `nil`-клієнт підписує так само. Підпис
  клієнта з `New` не змінився.

- **`installment.ParseCallback` не приймає неповний callback.** Раніше
  `{}`, `null` і тіло без `order_id` чи `state` розбиралися без помилки в
  `OrderStateInfo` з порожніми полями. Тепер таке тіло, як і JSON, який
  не розбирається, — помилка, що обгортає
  `installment.ErrIncompleteResponse`.

- **`bank.ManagedClient` приймає `tin` і як рядок, і як число.**
  Специфікація описує `managedClients[].tin` як рядок, але в прикладі
  дає число `1234567890`; раніше таке число ламало розбір усього
  `ClientInfo`. Число зберігається в `TIN` так, як записане.

- **Списки `bank` у логах.** `Accounts`, `Jars`, `Transactions` і
  `ManagedClients` у `slog` тепер група з ключами `0`, `1`, … Раніше
  `slog.NewJSONHandler` писав їх як `[{}]`, тобто без жодного поля;
  `TextHandler` тепер пише `v.0.id=acc-1` замість одного рядка в
  квадратних дужках. Порожній список, як і будь-яка порожня група, у
  запис не потрапляє.

- **`bank.Rates.Convert` повертає помилку на відʼємний курс**, як на NaN
  і ±Inf. Раніше результат виходив із протилежним знаком і без помилки:
  1 USD за курсом -41.5 ставав -41.50 UAH.

- **Рахунок без балансу логується без балансу.** Раніше `slog` і `fmt`
  для `bank.Account`, розібраного з відповіді без `balance`, писали
  `balance=0.00 UAH`, ніби на рахунку нуль. Тепер нульовий баланс
  пишеться лише тоді, коли `HasBalance` — true, зокрема й для рахунків,
  зібраних у коді; ненульовий пишеться, як і раніше.

- **`acquiring.Client.PollInvoice` повертає `ErrPollTimeout`, коли
  час вийшов посеред запиту.** Раніше, якщо `Timeout` чи дедлайн
  контексту спрацьовував під час запиту статусу, поверталася сира
  помилка `context deadline exceeded` і `nil` замість останнього
  статусу. Тепер у обох випадках, у паузі й під час запиту, помилка
  обгортає `ErrPollTimeout` і `context.DeadlineExceeded`, а поруч
  повертається останній отриманий статус. Скасування контексту, як і
  раніше, повертає `ctx.Err()`, тепер теж з останнім статусом.

- **`acquiring.Client.PollInvoice` повертає `ErrPollTimeout`, коли rate
  limiter відмовляється чекати довше за дедлайн.** `*rate.Limiter` з
  `golang.org/x/time` робить це одразу, ще до того, як контекст сплив;
  раніше поверталися його помилка і `nil` замість останнього статусу.
  Тепер помилка обгортає `ErrPollTimeout`, `context.DeadlineExceeded` і
  помилку лімітера.

- **`acquiring.Client.CancelInvoice` і `FinalizeInvoice` з порожнім
  `InvoiceID` повертають `ErrEmptyID` і нічого не надсилають.** Раніше
  запит ішов у банк, а той відповідав 400. Текст `acquiring.ErrNilRequest`
  тепер має префікс пакета: `acquiring: request body is nil`.

- **`installment.Client.GuaranteeLetterPDF` перевіряє, що отримав лист.**
  Банк повертає PDF або PDF, підписаний у конверті CMS (DER SignedData);
  метод віддає і те, і те як є. Раніше за лист приймалося будь-яке
  непорожнє тіло зі статусом 200, зокрема HTML-сторінка проксі чи шлюзу.
  Тепер тіло, яке не починається ні як PDF, ні як такий конверт, —
  помилка, що обгортає `installment.ErrIncompleteResponse`.

- **`money.ParseMajor` повертає `ErrOverflow`, коли сума не вміщується в
  int64.** Раніше частина таких рядків давала хибне число без помилки:
  `"100000000000000000"` UAH ставало відʼємною сумою. Найменше значення
  int64 у валюті без дробової частини (`"-9223372036854775808"` JPY)
  тепер розбирається. Рядок, який водночас завеликий і містить зайві
  символи, дає помилку формату, а не `ErrOverflow`.
- **Помилки `money.ParseMajor` показують рядок зі знаком.** Раніше на
  `"-1.005"` UAH помилка формату називала `"1.005"`, а на `"-"` — `""`.
- **`money.FromMajor` і `money.UAH` округлюють половину за десятковим
  записом.** `FromMajor(1.005, currency.UAH)` тепер 101, раніше 100. Сума
  поза межами int64, зокрема ±Inf, дає `math.MaxInt64` або
  `math.MinInt64` зі збереженням знака, а NaN дає 0; раніше результат
  для них не був визначений.
- **`Money.Scale` не губить молодші розряди великих сум і не
  переповнюється.** Множник до 8 значущих цифр застосовується як
  десяткове число: 100 копійок × 0.145 тепер 15, раніше 14. Результат
  поза межами int64 обмежується `math.MaxInt64` або `math.MinInt64`, NaN
  дає 0. Дробові множники з більшою кількістю цифр (як `1/rate`) на сумах
  до 2^53 і результатах до 2^52 рахуються як раніше.
- **`Money.String` друкує великі суми точно.** Раніше сума форматувалася
  через float64: 9007199254740993 копійки виходили як
  `90071992547409.92 UAH`, тепер `90071992547409.93 UAH`.
- **`installment.MoneyFromMajor` округлює половину за десятковим
  записом**, як `money.FromMajor`: `MoneyFromMajor(1.005)` тепер 1.01,
  раніше 1.00, а `MoneyFromMajor(0.285)` — 0.29, раніше 0.28.
- **`installment.NewMoney` і `installment.Money.String` на межах int64.**
  `NewMoney` обмежує результат `math.MaxInt64` або `math.MinInt64` замість
  переповнення. `String` для `math.MinInt64` дає `-92233720368547758.08`;
  раніше — `--92233720368547758.-8`, і `json.Marshal` такої суми
  завершувався помилкою.
- **`installment.APIError.Message` обмежене й для JSON.** Поле `message`
  обрізається після 1024 байтів. Тіло, схоже на JSON, яке не розбирається
  (обірване або з `message` не рядком), дає порожнє `Message`, а не свої
  перші 64 байти. Відповідь з помилкою на запит PDF читається до 1 МіБ, а
  не до 50 МіБ.
- **Помилки читання й розбору тіла відповіді показують URL так само, як
  помилки транспорту.** У `monobank.Client.Do` помилки
  `read response body`, `copy response body` і `decode response`
  проходять те саме очищення значень запиту, а в `installment` помилки
  `read response body` (і ті, що обгортають `ErrIncompleteResponse`)
  показують базовий URL лише як схему й хост. `errors.Is` на
  `ErrResponseTooLarge`, `ErrEmptyResponse`, `ErrIncompleteResponse` і
  причину помилки працює як раніше.
- **`jar.WithHTTPClient(nil)` більше не призводить до паніки** на першому
  запиті. `nil` ігнорується, як у `monobank.WithHTTPClient`: лишається
  попередній клієнт, а без нього — стандартний.
- **Помилка читання тіла відповіді в `jar` показує URL так само, як інші
  помилки запиту.** `ByLongID` і `ByShortID` повертають
  `jar: read response body: …` з базовим URL лише як схема й хост (у
  `ByLongID` — `/bank/jar/***` замість id банки), на кожному рівні
  ланцюжка.
- **`jar.Client.ByShortID` повертає помилку на відповідь 200 з `errCode`
  без `errText`.** Раніше `{"errCode":"NOT_FOUND"}` повертався як успіх із
  порожньою `SendInfo`. Тепер будь-який непорожній `errCode` — це
  `*jar.APIError` зі статусом 200; порожній `errCode` помилкою не є.

- **`jar` не повертає порожню банку замість помилки.** `ByLongID` тепер
  теж вважає відповідь 200 з непорожнім `errCode` помилкою. І обидва
  методи вважають помилкою відповідь 200 без жодного з основних полів
  банки, як-от `{}` чи `null`: `jarId`, `amount`, `goal`, `title`,
  `ownerName`, `currency` у `ByLongID` та `extJarId`, `longJarId`,
  `jarAmount`, `jarGoal` у `ByShortID`. Раніше
  поверталася банка з нульовою сумою. `errors.As` до `*jar.APIError`
  працює, `StatusCode` — 200.

Стосується `webhook.Handler` і `acquiring.WebhookHandler`.

- **Пауза між запитами ключа діє після кожної спроби.** Наступна
  спроба можлива через 5 с після попередньої, успішної чи ні. Пауза
  рахується від будь-якого запиту ключа, зокрема першого лінивого
  завантаження чи `Warm`.
- **Спільне отримання ключа не залежить від запиту, що його почав.**
  Запит ключа відʼєднаний від скасування цього запиту й обмежений 3 с
  (Mono дає на всю відповідь вебхука 5 с), а кожен запит перестає
  чекати, щойно закінчився його власний контекст. Провайдер ключа, що
  не зважає на контекст, не тримає запити довше за цю межу; якщо він
  так і не повертається, одночасно таких викликів буде не більше 4, а
  далі ключ не запитується, доки один із них не завершиться. Паніка в
  провайдері повертається як помилка отримання ключа.
- **Одночасні доставки однієї події виконуються по черзі.** Якщо
  задано дедуплікатор, доставки з тим самим ключем у межах одного
  процесу йдуть одна за одною: друга чекає, тоді знову перевіряє дедуп
  (якщо її контекст закінчився раніше — 503, і Mono доставить її
  пізніше); якщо `OnEvent` першої завершився помилкою, друга виконує
  його сама. Між кількома процесами чи репліками це не діє, для них є
  `DedupClaim` (див. Added).
- **Перевірка ключем, отриманим після приходу запиту.** Підпис, що не
  перевірився ключем із кешу, отримує 401 лише тоді, коли його не
  перевірив і ключ, отриманий уже після приходу цього запиту (для
  персональних вебхуків — коли `X-Key-Id` відрізняється від ключа в
  кеші). Якщо такого ключа ще не можна отримати (5 с після будь-якого
  запиту ключа, зокрема одразу після `Warm`, чи помилка отримання),
  відповідь — 503, і Mono доставить подію ще раз. Тож одразу після
  `Warm` запит із неправильним підписом отримує 503, а не 401.
- **`OnError` отримує кожен відхилений POST**: без `X-Sign`, з
  неправильним підписом (`ErrBadSignature`, `ErrBadSignatureEncoding`),
  із завеликим тілом (`*http.MaxBytesError`), а в `acquiring` ще й
  застарілий чи без дати при `MaxAge` (`ErrWebhookStale`,
  `ErrWebhookNoTimestamp`). Тіло в помилку не потрапляє. Якщо `OnError`
  пише в лог, записів може стати більше.
- **`acquiring`: новий ключ дедупу.** Обробник дедуплікує доставку за
  `invoiceId` і SHA-256 перевіреного тіла (`<invoiceId>|<hex>`): повторна
  доставка повторює тіло байт у байт. `DedupKey(inv)` тепер
  `invoiceId|modifiedDate|status|walletData.status` і для порожнього
  `invoiceId` повертає `""`. Ключі, записані раніше в persistent-сховище,
  мають старий формат: доставка події, обробленої до оновлення, після
  нього може дійти до `OnEvent` ще раз.
- **`acquiring`: документація повторних доставок.** Сторінки Mono
  кажуть то «до 3» спроб, то «до 3 повторів» і не дають інтервалів,
  тож godoc більше не називає точного числа. `MaxAge` міряє
  `modifiedDate` (час зміни інвойсу, а не надсилання вебхука), тож
  рекомендовано лишати його вимкненим; приклади більше його не
  вмикають.
- **`webhook`: подія з порожнім `Transaction.ID` більше не
  записується в дедуплікатор** (`Dedup.Add("")`), як і в `acquiring`.

Стосується всіх клієнтів SDK і `otelmonobank`.

- **Помилки й логи показують шаблон маршруту замість URL запиту.**
  `APIError.Error()`, помилки транспорту з `Client.Do` і запис Warn
  `monobank: http error` містять шаблон, наприклад
  `/personal/statement/{account}/{from}/{to}`, без query. Це стосується
  й тексту помилок від власного `RoundTripper` чи `HTTPDoer`, на
  кожному рівні ланцюжка помилки. Повний URL лишається в полі
  `APIError.URL`: якщо ваш код розбирав текст `Error()`, беріть URL
  звідти. Помилка транспорту й далі `*url.Error` (з шаблоном у полі
  `URL`), а `errors.Is` для помилок контексту, `errors.As` для
  `*net.OpError` і `Timeout()` працюють як раніше. Власний тип помилки,
  текст якого містить URL запиту, замінюється в ланцюжку копією з
  очищеним текстом, тож `errors.As` до нього більше не доходить.
  Записи Debug мають шлях, але не query.
- **`otelmonobank`: span-и містять шаблон маршруту.** `http.url` і
  `http.target` мають шаблон шляху без query, а текст для
  `RecordError` і `SetStatus` показує URL так само.
- **Кожна спроба підписується заново, після очікування лімітера.**
  Раніше `Client.Do` викликав `auth.Authorizer` один раз, до
  `WithRateLimiter` і до всіх повторів, а `corporate` підписував запит
  ще до `Client.Do`. Запит, що чекав на лімітер чи повторювався, ішов зі
  старими `X-Time` і `X-Sign`, і після ~10 хв банк відповідав 400.
  Тепер авторизатор викликається на кожній спробі, перед надсиланням;
  власний `auth.Authorizer` теж викликається стільки разів, скільки є
  спроб. Він отримує той самий запит із заголовками попередньої спроби,
  тож має бути ідемпотентним і використовувати `Header.Set`, а не
  `Header.Add`, інакше повтор надішле дублікати значень.
- **`KeyedLimiter` більше не скидає ліміт, видаляючи корзину.** Корзина,
  що простояла `idleTTL`, видалялася, навіть якщо ще не наповнилася, і
  наступний виклик отримував повну: з `NewKeyedLimiter(time.Minute, 1,
  time.Second)` другий `WaitKey` за 2,5 с повертався одразу. Так само
  могла зникнути корзина, на якій хтось чекав. Тепер корзина
  видаляється лише повною і без тих, хто чекає.
- **Документація `WithUnsafeRetries`**: `Idempotency-Key` документує
  лише corp-api (`PreparePayment`, `CreateSalaryRegistry`,
  `SubmitSalaryRegistryBatch`), а не «кожен endpoint, де це має сенс».
- **`otelmonobank`: span-и більше не губляться й не плутаються між
  запитами** ([#55](https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/55)).
  Раніше span не закривався, коли `*http.Client` мав `Timeout` (тобто
  майже завжди) або `HTTPDoer` повертав відповідь з іншим запитом
  (переадресація), а помилку транспорту отримував span останнього
  запиту, хоч би якої горутини він був. Тепер span кожної спроби лежить
  у контексті запиту: хук відповіді знаходить його через
  `resp.Request`, а на помилці транспорту через запит, який дає помилка
  (див. `WithResponseHook` вище), тож кожен span закривається одразу і
  зі своєю помилкою. Для цього потрібен кореневий модуль із цією зміною.

  Хук запиту замінює контекст `*http.Request`, переданого в
  `Client.Do`: після виклику `req.Context()` містить уже закритий span
  останньої спроби, і span, створений із цього контексту, буде його
  дочірнім. Span-и транспорту (наприклад, `otelhttp`) тепер теж дочірні
  до span-а спроби.

Стосується `TransactionsRange` і `TransactionsRangeIter` у `personal` і
`corporate` та `bank.DrainWindow`.

- **Останній запит діапазону більше не має `from == to`.** Діапазон на
  секунду довший за 31 добу (чи кратне їй) або коротший за секунду
  закінчувався запитом `/0/1702678401/1702678401`, на який банк
  відповідає 400 `Value 'to' must be greater than 'from'`, і весь виклик
  падав. Тепер межі рахуються в цілих секундах Unix, вікно ніколи не
  буває в одну секунду, а діапазон в одну секунду запитується як
  `[from-1, from]`. **Помітна зміна:** `to`, що дорівнює `from` (з
  точністю до секунди), тепер повертає транзакції цієї секунди, а не
  порожній результат.
  Транзакції з `time` поза запитаним вікном пропускаються: банк їх не
  повертає, але фейковий сервер у ваших тестах, що віддає той самий
  список на будь-яке вікно (як `monobanktest.WithStatement`), тепер
  дасть кожну транзакцію діапазону рівно раз, а ті, що поза ним, не
  дасть зовсім.
- **`DrainWindow` не залежить від порядку рядків у відповіді.** Повну
  сторінку (500 рядків) продовжували від її останнього рядка як
  найстарішого. Corporate-специфікація каже не покладатися на порядок;
  зі сторінками, де спершу старіші, той самий запит повторювався
  безкінечно, а ті самі 499 транзакцій видавалися знову й знову. Тепер
  найстаріший рядок визначається за `time`, `to` переноситься на його
  секунду, а повтори відкидаються за id лише в цій секунді. Транзакції
  кожного вікна видаються від новіших до старіших, хоч би в якому
  порядку їх надіслав банк.
- **500 транзакцій чи більше в одній секунді — тепер помилка.** Раніше
  виклик завершувався успішно, хоча транзакції цієї секунди понад 500
  губилися. API не має курсора всередині секунди, тож тепер повертається
  `*bank.StatementOverflowError` (`errors.Is(err,
  bank.ErrStatementOverflow)`); транзакції, які вдалося отримати,
  видаються, а `TransactionsRange` повертає їх разом із помилкою.
- **`TransactionsRangeIter` з нульовим `to` бере поточний час на кожному
  проході.** Ітератор записував «зараз» у захоплений параметр під час
  першого `range`, тож наступний `range` по тій самій послідовності
  запитував виписку лише до того старого моменту й пропускав новіші
  транзакції.
- **Транзакції, новіші за `to`, не рахуються за повну сторінку.** Фейковий
  сервер у тестах, що не зважає на `to` (як
  `monobanktest.WithStatement`), із 500 транзакціями чи більше давав
  `*bank.StatementOverflowError` про секунду, в якій транзакція одна.
  Якщо такий сервер віддає рівно 500 транзакцій, виписка завершується
  помилкою: відповідь могла бути обрізана, і старіші транзакції вікна
  не прийшли.

Стосується `business` ([#61](https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/61)).

- **`StatementAll` гортає виписку від старих операцій, як описує
  специфікація, і не губить рядків.** Ітератор просить `direction=DOWN`
  («спочатку старі») і продовжує від секунди найновішої операції
  сторінки. Раніше він угадував порядок зі сторінки, а коли сторінка
  його не показувала (усі рядки в одній секунді або `pageSize = 1`),
  вважав, що спочатку нові: з 25 операцій виходила 1 (`pageSize = 1`)
  або 10 (12 операцій у першій секунді вікна), без помилки. **Помітна
  зміна:** сторінка, де час спадає (сервер віддає спочатку нові), тепер
  дає помилку з `ErrStatementOrder`, і ітератор зупиняється. Операції
  видаються від старих до нових.
- **Секунда, де операцій більше, ніж сторінка, читається повністю.**
  Повна сторінка в межах однієї секунди запитується ще раз із лімітом
  500, тож сплеск до 500 операцій в одній секунді (наприклад, виплата
  зарплати) коштує один додатковий запит. Раніше решта такої секунди
  тихо пропускалася. Якщо в секунді 500 операцій чи більше, решту не
  отримати (API не має зсуву всередині секунди): після операцій, які
  вдалося отримати, ітератор видає `*StatementOverflowError`
  (`errors.Is(err, ErrStatementOverflow)`) із цією секундою. Цикл, що
  зупиняється на помилці, зупиняє ітератор; цикл, що йде далі,
  отримує решту вікна з наступної секунди.
- **`pageSize` понад 500 у `StatementAll` надсилається як 500**
  (`StatementMaxLimit`, найбільший `limit` за специфікацією). Раніше
  банк, що обмежує сторінку 500 рядками, віддавав неповну, на погляд
  ітератора, сторінку, і той зупинявся без помилки, не дочитавши вікно.
- **Межі виписки рахуються в цілих секундах.** `StatementAll` більше не
  надсилає запит із `from == to`, на який банк відповідає 400: вікно в
  межах однієї секунди запитується як `[from, from+1]`, а рядки після
  `to` відкидаються. **Помітна зміна:** `from == to` (з точністю до
  секунди) тепер дає операції цієї секунди, а не порожній результат.
  `Statement` з `to` в тій самій секунді, що й `from`, повертає
  `ErrInvalidTimeRange` без запиту, а не 400 від банку.
- **Текст `business.ErrNilRequest`, `corporate.ErrNilRequest` і
  `corporate.ErrEmptyAuthMaker` має префікс пакета:**
  `business: request body is nil`, `corporate: request body is nil` і
  `corporate: authMaker is nil`. `errors.Is` працює, як і раніше.
- **Повторений `DELETE` більше не перетворює успіх на 404.** З
  увімкненими повторами (`WithRetry`) перша спроба могла видалити
  ресурс, а проксі відповісти 502 чи 504; повтор отримував 404, і
  виклик повертав помилку. Тепер 404 на повторній спробі —
  успіх для `DeleteContact`, `DeletePayslips` і `DeleteImport` (ресурсу
  нема в будь-якому разі), а для `DeleteContactsBatch` — помилка, що
  обгортає і `ErrOutcomeUnknown`, і 404 `APIError`: невідомо, чи
  контакти видалила попередня спроба, чи якогось id не було, тож
  перевірте їх. 404 на першій спробі — як і раніше, помилка.
- **Списки в логах.** `Accounts`, `Contacts`, `SalaryRecipients`,
  `StatementItems`, `BatchAttributes`, `BatchEmployees` і
  `FailedEmployees` у `slog` тепер група з ключами `0`, `1`, … Раніше
  `slog.NewJSONHandler` писав їх як `[{}]`, тобто без жодного поля;
  `TextHandler` тепер пише `v.0.iban=UA***6001` замість одного рядка в
  квадратних дужках. Порожній список, як і будь-яка порожня група, у
  запис не потрапляє.
- **Списки `corporate` у логах.** `Document.Signers` і `Documents` у
  `SignatureCreateRequest` та `SignatureStatusResponse` у `slog` тепер
  група з ключами `0`, `1`, … Раніше `slog.NewJSONHandler` писав їх як
  `[{}]`, тобто без жодного поля; `TextHandler` тепер пише
  `v.signers.0.date=…` замість одного рядка в квадратних дужках.
  Порожній список, як і будь-яка порожня група, у запис не потрапляє.
  `company` у логах маскується, як `name`.
- **`Account.BalanceMoney` і `BalancePoint.Money` округлюють половину за
  десятковим записом**, як `money.FromMajor`: баланс 1.005 UAH тепер 101
  копійка, раніше 100. Баланс поза межами int64, зокрема ±Inf, дає
  `math.MaxInt64` або `math.MinInt64` зі збереженням знака, а NaN дає 0;
  раніше результат для них не був визначений.

Стосується `openbanking` ([#64](https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/64)).

- **Списки в логах.** `AccountList` і `TransactionList` у `slog` тепер
  група з ключами `0`, `1`, … Раніше `slog.NewJSONHandler` писав їх як
  `[{}]`, тобто без жодного поля; `TextHandler` тепер пише
  `v.0.resourceId=acc-1` замість одного рядка в квадратних дужках.
  Порожній список, як і будь-яка порожня група, у запис не потрапляє.
- **`openbanking.NewDate` відкидає час, як і обіцяла документація.**
  Раніше `Date` зберігала `time.Time` без змін: дві дати 2026-01-01 о
  10:00 і о 23:00 не були рівні, а `Time()` повертав 10:00. Тепер
  `NewDate` і розбір JSON дають північ UTC цього дня, тож `==` порівнює
  дні, а `Time()` повертає північ UTC (раніше — сам `t`). День читайте
  з `d.String()` або `d.Time().UTC()` і не переводьте `Time()` в іншу
  зону: західніше від UTC північ UTC — ще попередній день. Значення в
  запиті не змінилося: день, як і раніше, береться в зоні самого `t`.
  Специфікація не називає часової зони для `validTo`, `dateFrom` і
  `dateTo`, тож серверу в UTC, якому потрібен київський день, варто
  передавати `time.Now().In(kyiv)` — приклад у документації `Date`.
- **Повторений `DELETE` більше не перетворює успішне скасування на
  помилку.** З увімкненими повторами (`WithRetry`) перша спроба
  `CancelPayment` чи `RevokeConsent` могла скасувати платіж або
  відкликати згоду, а шлюз відповісти 502; повтор отримував 400, і
  виклик повертав помилку, хоча платіж уже скасовано. Тепер після 4xx на
  повторній спробі SDK читає статус (`PaymentStatus` чи `ConsentStatus`):
  `CANC` чи `terminatedByTpp` — успіх, інший статус — 4xx банку, як і
  раніше, а якщо статус прочитати не вдалося — помилка, що обгортає
  `ErrOutcomeUnknown`, 4xx `APIError` і помилку читання. 4xx на першій
  спробі — як і раніше, помилка без читання статусу.
- **Помилка власного транспорту з типізованим nil (`*url.Error`,
  `*net.OpError` тощо) або з `Error()` чи `Unwrap()`, що панікує.**
  `monobank.Client.Do` повертає таку помилку свого `http.RoundTripper`
  чи `HTTPDoer` без паніки: на місці nil у тексті `<nil>`, а замість
  тексту, який не вдалося прочитати, —
  `error text unavailable: Error method panicked`. Рівень, чий
  `Unwrap()` панікує, нічого не обгортає, а його `Timeout()` і
  `Temporary()` повертають `false`, якщо панікують. Так само поводяться
  помилки для спанів в `otelmonobank` і помилки запитів `jar` та
  `installment`: у них кожен рівень ланцюжка друкується (`%v`, `%+v`,
  `%s`, `%q`, `%#v`) лише з текстом, з якого прибрано значення запиту, а
  типізованого nil `*url.Error` у ланцюжку немає.
- **Текст помилки запиту не містить ім'я користувача й пароль з URL.**
  Якщо базова адреса має userinfo (`https://user:pass@host`), помилка
  `monobank.Client.Do` і помилка на спані `otelmonobank` показують URL
  без неї для будь-якого шляху, зокрема без ідентифікаторів і query.
  Поза URL userinfo замінюється на `[redacted]` лише перед `@`
  (`user:pass@`, `user:xxxxx@`, `user:***@`), тож ім'я на кшталт `api`
  не змінює решту тексту; пароль від 4 байтів замінюється й окремо.
- **`acquiring`: документація більше не каже, що вебхук `expired` не надходить
  ніколи (#302).** Поточна специфікація (v2412) каже, що `expired` надсилається
  для холду, який не фіналізували до завершення строку дії (перед ним приходить
  `processing`), і для неоплаченого рахунку, створеного із `saveCardData` (може
  запізнитися до 30 секунд). Для інших неоплачених рахунків вебхука `expired`
  немає, статус треба опитувати, тож `PollInvoice` і далі потрібен. Godoc
  `ParseWebhook`, `PollInvoice` і пакета та обидва README це уточнюють.
  `ParseWebhook` і `WebhookHandler` статус не фільтрують: події `expired`
  доходять до `OnEvent`, що тепер перевіряють тести. Поведінка не змінилася.
- **`business`: причина відмови вебхука називає справжній тип поля й у тілі, вкладеному
  глибше за 10 000 рівнів (#313).** `UnparsedWebhook.Reason` для поля неправильного типу
  в такому тілі раніше мала `got a value of another kind`. Тепер вона називає `an array`,
  `an object` або `a string`, як для будь-якого іншого тіла.

- **Обидва README більше не кажуть, що `WithRateLimiter` викликає `Wait` один раз на запит
  (#274).** `Wait` викликається перед кожною спробою, включно з повтором після `429` чи
  5xx, і кожна спроба бере з лімітера один токен. Так було з v1.3.0, а godoc
  `WithRateLimiter`, `ARCHITECTURE.md` і тест `TestWithRateLimiter_CalledPerRetryAttempt`
  це вже казали. Запис v1.1.0 нижче описує поведінку того часу. Поведінка не змінилася.
- **`acquiring.WithCMS`: заголовки `X-Cms` і `X-Cms-Version` надсилаються й на
  `invoice/sync-payment` (#378).** Специфікація (v2412) називає їх на чотирьох операціях:
  `invoice/create`, `invoice/payment-direct`, `wallet/payment` і `invoice/sync-payment`.
  SDK додавав їх лише на перші три, тож `SyncPayment` не називав CMS-модуль. Тепер
  `SyncPayment` надсилає їх, коли задано `WithCMS`; на решту шляхів заголовки, як і раніше,
  не додаються. Нових експортованих імен немає.

## [2.3.0] — 2026-11-16

Повна звірка всіх пакетів з документацією станом на 2026-11-16:
corp-api (нова ревізія без зміни версії `1.0.2`), corporate `v260831`,
personal `v250818`, Open Banking `2026.11.10` (була `2026.09.18`),
специфікація Покупки Частинами з порталу monobank.ua/api-docs (раніше
не відстежувалась) і сторінки еквайрингу на тому ж порталі — ReDoc
еквайрингу (`v2410`) не містить підписок, monopay, спліту, POS і T2P.
Неоднозначні місця документації не вгадувались: поведінку збережено,
а коментарі цитують, що саме сказано і що лишається неперевіреним.

Нові методи додано в інтерфейси `acquiring.API` і `installment.API`:
власні реалізації (моки) треба доповнити.

### Added

- **`acquiring`: деталі спліт-отримувача.** [Client.SplitReceiverByID]
  (`GET /split-receiver/get-by-id`) повертає отримувача в будь-якому
  статусі разом з IBAN (`SplitReceiverDetails`, `SplitReceiverStatus`).
- **`acquiring`: POS-повернення з відповіддю і статусом.**
  `POSTransactionCancelWithResponse` повертає `status` / `tranId` і
  надсилає обовʼязковий `Accept-Language` (поле `Language`, типово
  `uk`). `POSTransactionCancelStatus` — `GET
  /pos-transaction-cancel/status` (`POSRefundStatus`).
- **`acquiring`: поля спліту й агентської комісії.**
  `CancelItem.SplitReceiverID` (обовʼязковий для часткового повернення
  за схемою розщеплення), `StatementInvoice.AgentFee` і
  `SplitReceiverList` (`StatementSplitReceiver`) — раніше губилися при
  декодуванні виписки.
- **`acquiring`: `WalletPaymentRequest.GToken` / `AToken`** для сирих
  токенів Google Pay / Apple Pay через `wallet/payment`; `CardToken`
  більше не надсилається порожнім. Опція `WithCMS(name, version)` —
  заголовки `X-Cms` / `X-Cms-Version`.
- **`acquiring`: константи `Code*` для всіх задокументованих кодів
  помилок** і нові значення T2P: `T2PReverse`,
  `T2PStatusTxpDoesNotAnswer`, `T2PStatusTransactionNotCompleted`.
- **`installment`: `CreateQRCartWithResponse`** повертає `id` кошика з
  відповіді 201 (`QRCartIdentifierResponse`) — це `order_id` для
  `OrderState` і зіставлення колбеків.
- **`installment`: перевірка підпису гарантійного листа.**
  `OrderData.SignedString()` збирає рядок, на який банк накладає
  `sign`; суми беруться з нових `InvoiceAmountRaw`, `CreditAmountRaw`,
  `CustomerPayAmountRaw` у тому вигляді, як прийшли. Константа
  `SubConfirmTimeExpired` (`FAIL/CONFIRM_TIME_EXPIRED`).
- **`business`: `additionalPurpose` у зарплатних відомостях.**
  `SalaryRecipient.AdditionalPurpose`,
  `SalaryRegistryType.AdditionalPurposeAllowed` і
  `ErrCodeSalaryAdditionalPurposeNotSupported`. Статуси `RegistryFailed`
  / `RegistrySucceeded` і методи `RegistryStatus.Terminal()` /
  `Failed()`, які приймають і старі значення.
- **`corporate`: `IsAuthPending`** — за специфікацією очікування
  підтвердження в `CheckAuth` — це 401 «Request is unauthorized yet»;
  `SignatureStatusResponse.RequestID`.
- **`WithStatementPacing` / `DefaultStatementPacing`** — пауза між
  запитами діапазонних виписок `personal` (типово 60 с, `0` вимикає).
- **`jar.APIError.ErrorDescription` і `Body`.**

### Changed

- **`otelmonobank/v1.0.2`** вимагає SDK `v2.2.0` (було `v2.0.2`) і
  `go.opentelemetry.io/otel` `v1.47.0`. Споживачі submodule, які не
  вимагають SDK явно, отримають виправлення з 2.1.0 і 2.2.0 лише з
  цим тегом.
- **`golang.org/x/sync`** оновлено до `v0.25.0`.
- **`personal`: діапазонні виписки тримають ліміт «1 раз у 60
  секунд».** `TransactionsRange` / `TransactionsRangeIter` чекають між
  своїми запитами (враховуючи `ctx`), тож квартал займає кілька хвилин
  замість `429` на другому запиті.
- **`personal`, `corporate`: нульовий `to` означає «до зараз».**
  `Transactions` пропускає сегмент `{to}` (раніше надсилав
  `-62135596800`), а `TransactionsRange` / `TransactionsRangeIter`
  беруть поточний час замість порожнього результату. На помилці
  `TransactionsRange` повертає вже отримані транзакції разом з нею.
- **`corporate`: `Auth` приймає порожній `callbackURL`** — `X-Callback`
  за специфікацією необовʼязковий; тоді підтвердження відстежується
  через `CheckAuth`.
- **`acquiring`: предикати помилок покривають усі задокументовані
  коди.** `IsNotFound` / `IsBadRequest` / `IsInternalError` спрацьовують
  за HTTP-статусом або будь-яким кодом, який документація наводить для
  нього (`1004`, `WRONG_CANCEL_AMOUNT`, `CANCEL_NOT_AVAILABLE`…).
- **`acquiring`: `Basket`** приймає позиції із `sum = 0`, а `Build` не
  звіряє суму з рахунком, коли є знижки.
- **`business`: `StatementAll` не залежить від порядку сторінок.**
  Специфікація описує `DOWN` як «спочатку старі», протилежно до
  припущення SDK; ітератор визначає порядок із самих сторінок, а після
  секунди, що не вмістилася в сторінку, читає решту вікна замість
  зупинки.
- **`installment`: `available_parts_count`** приймається і числом, і
  рядком.
- **`scripts/check-spec-drift.py`** читає Redoc 3 (`__redoc_definition`
  — ob.mono.bank перейшов на нього, і перевірка Open Banking падала) і
  відстежує специфікацію Покупки Частинами через портал. Pin-и в
  `testdata/spec-checksums.json` оновлено.

### Deprecated

- `acquiring.Client.POSTransactionCancel` — відкидає `tranId`; на заміну
  `POSTransactionCancelWithResponse`.
- `installment.Client.CreateQRCart` — відкидає `id` кошика; на заміну
  `CreateQRCartWithResponse`.
- `business.RegistryFail` / `RegistryPaymentsDone` — специфікація
  більше не документує ці значення (тепер `FAILED` / `SUCCEEDED`).

### Fixed

- **`acquiring`: спліт-отримувачі розбиралися з порожнім ID.**
  `SplitReceiver` читав `splitReceiverId` / `okpo`, а API повертає `id`
  / `edrpou`.
- **`jar`: помилки у форматі `{errorDescription}` або не-JSON** більше
  не втрачають текст.
- **Документація звірена зі специфікаціями в усіх пакетах.** Серед
  іншого: колбек `corporate.Auth` — GET з `X-Request-Id`, а не POST;
  ліміт призначення платежу Open Banking — 420 символів, а не 140;
  `OT` у `CreditorIDType` — закордонний паспорт; вікно виписки — 31
  доба + 1 година; `/bank/currency` варто кешувати щонайменше 5 хвилин;
  графік повторів вебхука еквайрингу не задокументований; формат і
  підпис колбеків підписок не описані, а `endDate` описано суперечливо;
  T2P-статуси `*_not_completed` фінальні; stage Покупки Частинами має
  спільні тестові дані. Прибрано твердження, яких немає в документації
  (ліміт 500 рядків як «задокументований», підпис персональних
  вебхуків, «порожній URL відписує» тощо).

## [2.2.0] — 2026-10-15

Специфікація corp-api (`client-specification.yaml`) змінилася після
звірки 2026-09-22, хоча версія лишилась `1.0.2`. Стару копію ніде не
збережено, тож пакет `business` звірено з новою повністю; pin у
`testdata/spec-checksums.json` оновлено.

### Added

- **`business`: пакетне завантаження зарплатних відомостей.**
  [Client.SubmitSalaryRegistryBatch] — `POST
  /ext/v2/payments/salary/registries` — вантажить до 1000 одержувачів
  за виклик (до 100 000 на відомість), пакети звʼязуються
  `registryReference`, який обирає клієнт. Потрібен `Idempotency-Key`.
  [Client.FinalizeSalaryRegistry] — `.../finalize` — завершує
  відомість. Нові статуси [RegistryAPILoading] і [RegistryAdded],
  сентинели [ErrBatchSize] і [ErrEmptyRegistryReference]. Методи додано
  в інтерфейс [API]: власні реалізації (моки) треба доповнити.
- **`APIError.ErrorCode`** — машинний код помилки з поля `errorCode`,
  який документує corp-api. Раніше він був доступний лише через
  повторний розбір `Body`.

### Changed

- **`business.SalaryRecipient.FullName` тепер `omitempty`.** У
  пакетному завантаженні імʼя необовʼязкове; v1-ендпоінт порожнє імʼя
  відхиляє так само, як і раніше.

### Fixed

- **`business`: [Client.Operation] шукає за будь-яким із двох
  ідентифікаторів.** Специфікація вимагає `id` лише без
  `externalReference` і навпаки, а SDK завжди слав обидва — пошук за
  одним ішов із порожнім другим параметром. Тепер шлеться лише
  заданий; якщо порожні обидва — [ErrOperationRefRequired] до запиту.
- **Підказку corp-api про очікування на 429 ігнорували.** corp-api шле
  `X-Rate-Limit-Retry-After-Seconds`, а не `Retry-After`, тож ретрай
  відкочувався до сліпого експоненційного бекофу. Тепер заголовок
  читається, коли `Retry-After` немає.

### Known issues

- **`business`: напрям виписки в специфікації описано навпаки.**
  Специфікація позначає `direction` як застарілий і пише «UP — спочатку
  нові, DOWN — спочатку старі», тоді як SDK (і [Client.StatementAll],
  що гортає назад від `to`) розраховує, що DOWN віддає спочатку нові.
  Поведінку не змінено: на живому API це ще не перевірено. Додано
  інтеграційний тест `TestIntegration_Statement_directionOrder`, який
  це покаже.

### CI

- `setup-go` бере найсвіжіший патч Go (`check-latest`): кешований на
  раннері go1.26.8 валив `govulncheck` на дев'яти вразливостях stdlib,
  виправлених у go1.26.9.
- Dependabot більше не відкриває дублікати PR для OpenTelemetry: для
  кореня otel ігнорується (через `go.work` він бачив вимоги
  `otelmonobank`), у `/otelmonobank` оновлення згруповано.

### Dependencies

- `golang.org/x/sync` `v0.23.0 → v0.24.0`.
- `go.opentelemetry.io/otel`, `go.opentelemetry.io/otel/trace`
  (`otelmonobank`) `v1.46.0 → v1.47.0`.

## [2.1.0] — 2026-09-22

Актуалізація покриття API за офіційними доками monobank і новий пакет
`openbanking`. Публічний API лише розширено: жодного експортованого
символу не видалено й не перейменовано.

Звірено 2026-09-22 з ReDoc-специфікаціями personal `v250818`,
acquiring `v2410`, corporate `v260831`, Open Banking `2026.09.18`,
corp-api `1.0.2` і сайтом `monobank.ua/api-docs`. Усі пʼять
машинночитаних специфікацій тепер запінено за вмістом — див. розділ
про перевірку дрейфу. Сайт доків не пінимо: схем відповідей він не
рендерить на сервері, тож звіряти там нічого.

> **Оновіть тулчейн до Go 1.26** перед оновленням SDK — мінімальна
> версія піднята (деталі в розділі Changed).

### Added

- **Новий пакет `openbanking` — monobank Open Banking (PSD2 /
  Berlin Group), 17 операцій.** Згоди на доступ до рахунків
  (`/v2/consents/account-access`), інформація про рахунки
  (`/v2/accounts`, баланси, транзакції), ініціювання платежів
  (`/v2/payments/{paymentProduct}`) з окремим флоу авторизації, плюс
  дві sandbox-операції видачі тестового сертифіката. Окремий хост
  `openbanking.mono.bank`, автентифікація **лише mTLS** (QWAC-сертифікат
  у TLS-рукостисканні) — токена немає; хелпери
  [NewMTLSHTTPClient] / [NewMTLSHTTPClientFromFiles] будують
  готовий `*http.Client` для [monobank.WithHTTPClient]. Пакет
  побудований на спільному ядрі [monobank.Client], тож ретраї,
  ліміти, хуки, OpenTelemetry і `errors.Is` із сентинелами працюють
  так само, як у решті SDK. DTO редагують персональні дані в логах
  (IBAN, ПІБ, РНОКПП/ЄДРПОУ, призначення платежу) за тими ж правилами,
  що й `bank`, включно з обгортками на зрізах і структурах-контейнерах;
  `MTLSConfig` не пускає в лог приватний ключ QWAC.

  Це **не** заміна пакета `business` (`corp-api.monobank.ua`,
  `/ext/v1`, один `X-Token`) — інший продукт, для third-party-
  провайдерів зі згодами клієнта.

- **`acquiring`: повернення за POS-транзакцією.** [Client.POSTransactionCancel]
  — `POST /api/merchant/pos-transaction-cancel`. Продаж на фізичному
  POS-терміналі не проходив через `CreateInvoice`, тож `CancelInvoice`
  до нього не дістається — повернення адресується за RRN оригінальної
  операції. Часткові повернення дозволені.
- **`acquiring`: статус T2P-платежу.** [Client.T2PPaymentStatus] —
  `GET /api/merchant/t2p/terminal/payment/external/status` за
  `externalPaymentId`. Доки прямо кажуть, що тіло відповіді ідентичне
  payload вебхука `callbackSuccess`/`callbackFail` — саме щоб
  інтегратор міг не піднімати власний сервер для вебхуків. Пошук
  обмежений останніми 90 днями.

  > Набір значень статусу в доках суперечливий: проза таблиці називає
  > `failed`, а приклад поруч — `rejected`. SDK оголошує всі варіанти
  > і зберігає невідомі як є; не покладайтесь на одну константу
  > невдачі. Так само `cardMask` у таблиці написаний як `Visa`, а в
  > прикладі — `visa`: порівнюйте без урахування регістру.
- **`installment`: QR-кошик.** [Client.CreateQRCart] і
  [Client.CancelQRCart] — `POST /api/v1/qr/cart` та
  `/api/v1/qr/cart/cancel`. Кошик чіпляється до QR-коду магазину,
  який клієнт сканує в застосунку. На відміну від `CreateOrder`,
  запит не містить ні телефону клієнта, ні переліку програм.
- **`bank.ClientInfo.ManagedClients`** — перелік клієнтів, які надали
  бухгалтеру доступ до своїх ФОП-рахунків. Події по цих рахунках банк
  НЕ надсилає, їх треба опитувати.
- **`business`: фактичний платник у бюджетних платежах.**
  [PaymentRequest.UltimateDebit] (`{id, name}`) — без нього бюджетний
  платіж не сформувати; для звичайних платежів банк поле ігнорує, тож
  воно вказівник і в payload не потрапляє. Симетрично
  [StatementItem.UltimateDebit] (`{name, idCode}`) — ці дані раніше
  мовчки губилися при розборі виписки. Різні імена полів на дроті
  (`id` проти `idCode`), тому це два типи, а не один.
- **`corporate.Document.HashType`** — вибір алгоритму гешування
  документа для monoКЕП: [HashGost] (ГОСТ 34.311-95, застосовується
  за замовчуванням) або [HashDstu256] (ДСТУ 7564 «Купина-256»).
  Раніше ДСТУ був недосяжний.

### Fixed

- **`business`: успішне видалення розрахункових листів поверталося як
  помилка.** [Client.DeletePayslips] і [Client.DeleteImport] чекали
  HTTP 200, а офіційна специфікація (`client-specification.yaml`
  v1.0.2) для обох операцій документує **204** і 200 не описує взагалі
  — тобто виклик, що фактично спрацював, віддавав `*APIError`. Тепер
  приймається 204 (і 200 теж — тіла там немає в будь-якому разі).
- **`business`: payroll-дані повністю потрапляли в лог.** Пакет не мав
  редагування взагалі, хоча несе найчутливіші дані SDK: ПІБ
  співробітників, ІНН, серії й номери документів, IBAN, PAN, суми
  зарплат і рядки розрахункових листів. `slog.Any` виводив усе це
  дослівно. Додано `LogValue` на 20+ типів разом із обгортками на
  зрізах і контейнерах; закріплено тестом на 25 випадків.

  Побічний ефект: [Client.Accounts] тепер повертає [Accounts], а
  [Client.Statement] — [StatementItems] замість голих зрізів (саме
  іменований тип і дає редагування). Присвоєння в обидва боки з
  `[]Account` / `[]StatementItem` лишається валідним, тож наявний код
  компілюється без змін.
- **`bank`: виписка й банки повністю потрапляли в лог.**
  `Transaction`/`Transactions` і `Jar`/`Jars` не мали `LogValue`, тож
  `slog.Any` виводив призначення платежу, IBAN і ЄДРПОУ контрагента,
  його ім'я та назви банок дослівно. Закрито тим самим набором
  редакторів, що й решта пакета.
- **`openbanking`: голий сегмент `.` або `..` в ідентифікаторі
  перебудовував запит.** `url.PathEscape` не чіпає крапку, а
  резолвінг відносно базового URL згортає dot-сегменти — тож
  `RevokeConsent(ctx, "..")` слав `DELETE /ext/v2/consents/` замість
  адресованого ресурсу. Такі значення тепер відхиляються з
  [ErrEmptyID] до відправлення. Ідентифікатори зі слешами
  екранувалися коректно і раніше.
- **`bank`: логування зрізу рахунків зливало IBAN у відкритий лог.**
  `slog` не «дотягується» крізь зріз до `LogValue` елемента, тож
  `slog.Any("accounts", info.Accounts)` друкував `Account` як сирі
  структури — повні IBAN-и і маски карток, попри наявний
  `Account.LogValue`. Додано `LogValue` на рівні колекцій
  ([Accounts] і новий [ManagedClients]); для `ManagedClients` це
  критичніше, бо там ще й ПІБ та РНОКПП третьої особи. Редагування
  через `ClientInfo` працювало коректно і раніше — текла лише пряма
  передача зрізу. Закріплено тестом `TestCollections_LogValue`.

### Deprecated

- **[Client.GuaranteeLetterData]** (`installment`) — офіційні доки
  позначили `/api/order/data/for/guarantee/letter` як застарілий.
  Використовуйте [Client.GuaranteeLetterDataV2].

### Changed

- **Додано інтеграційні тести для нових ендпоінтів.** Досі жоден із
  них не викликався по-справжньому — усе покриття було на `httptest`,
  тобто перевіряло, що SDK шле те, що ми ж і вирішили. Тепер є 18
  тестів під тегом `integration` для `acquiring`, `installment`,
  `business` і `openbanking`; кожен скіпається без своїх змінних, тож
  звичайний `go test ./...` не зачіпає. Виклики, що рухають гроші або
  видаляють дані, потребують окремого явного опт-іну понад креденшали.
  Найцінніші з них: перевірка mTLS-рукостискання без QWAC, звірка
  реальної відповіді T2P із нашою структурою і підтвердження 204 на
  видаленні розрахункових листів.
- **Додано щотижневу перевірку дрейфу специфікацій**
  (`scripts/check-spec-drift.py` + воркфлоу `Spec drift`). Усі пʼять
  опублікованих специфікацій monobank запінено за вмістом у
  `testdata/spec-checksums.json`; зміна будь-якої валить джоб. Саме
  непомічений дрейф і призвів до багу з 204 вище. Для ReDoc-сторінок
  хешується витягнутий OpenAPI-документ, а не HTML, щоб зміни обгортки
  не давали хибних спрацювань.
- Посилання на доки в `acquiring` переведено зі застарілого дзеркала
  `api.monobank.ua/docs/acquiring.html` (спек `v2410`, у ньому немає
  subscription/monopay/split/t2p) на актуальний
  `monobank.ua/api-docs/acquiring/*` — 18 посилань. Два
  (`employee/list`, `invoice/sync-payment`) свідомо лишено на старому
  дзеркалі: на новому сайті сторінок для них немає.
- **Мінімальний тулчейн: Go 1.25 → Go 1.26.** `golang.org/x/sync` v0.23.0
  вимагає `go 1.26.0`, тож обидва модулі (кореневий і `otelmonobank`),
  `go.work` і CI піднято на 1.26. Споживачам на Go 1.25 треба оновити
  тулчейн — версію `2.0.x` це не зачіпає. Матрицю CI звужено до `1.26.x`.

### Dependencies

- `golang.org/x/sync` `v0.22.0 → v0.23.0`.

## [2.0.2] — 2026-09-01

Патч обслуговування: переповнення int64 у розборі `Retry-After`,
оновлення залежностей і CI-екшенів, виправлення security-політики,
яка відстала від реальних версій. Публічний API незмінний щодо `2.0.1`.

### Fixed

- **`Retry-After` з великим значенням у секундах переповнював int64 і
  мовчки скасовував 24-годинну стелю.** `time.Duration(secs) *
  time.Second` для `secs` більших за ~9.2e9 (`Retry-After: 9227000000`)
  загортався в **відʼємну** тривалість, і перевірка стелі
  `d > maxRetryAfter` її не ловила. Відʼємне значення далі читалося
  як `noRetryAfter`, тобто підказка сервера просто зникала — замість
  обіцяного в документації клампу до 24 годин застосовувався звичайний
  експоненційний backoff. Тепер клампимо **до** множення.

  Помилка не «залипала» у тісний цикл ретраїв (відкат був на backoff,
  а не на нульову затримку), але контракт `parseRetryAfter` порушувався
  на вході, який повністю контролює сервер або проксі. Знайдено
  `FuzzParseRetryAfter`; вхід додано в seed-корпус
  (`testdata/fuzz/FuzzParseRetryAfter/`), плюс табличні кейси на стелю
  і на переповнення — раніше 24-годинний кламп не покривався жодним
  тестом.

- **`otelmonobank/go.mod` тягнув кореневий модуль `v2.0.0`** — версію з
  поламаним `Metadata` (див.
  [2.0.1](https://github.com/OlexiyOdarchuk/go-monobank-sdk/releases/tag/v2.0.1)).
  Споживачі submodule, які не вимагали SDK явно, отримували саме її.
  Оновлено до `v2.0.2` і випущено як `otelmonobank/v1.0.1` — без окремого
  тега submodule це виправлення до споживачів не доходить.

- **`CHANGELOG.md`: посилання-дифф на `[2.0.1]` було відсутнє**, а
  `[Unreleased]` вказував на `v2.0.0...HEAD`. Обидва виправлено.

### Security

- **`SECURITY.md`: таблиця підтримуваних версій була застаріла.**
  Вона вказувала `0.1.x` ✅ / `< 0.1` ❌ — тобто після `v1.0.0` і `v2.0.0`
  політика формально не покривала **жодної** реально випущеної версії.
  Виправлено на `2.0.x`; додано явні рядки про `1.x` і `< 1.0`.
- **Залежності оновлено**: `golang.org/x/sync` `0.21.0 → 0.22.0`,
  `github.com/stretchr/testify` `1.11.1 → 1.12.1` (тягне
  `go.yaml.in/yaml/v3 v3.0.5` замість `gopkg.in/yaml.v3 v3.0.1`),
  `go.opentelemetry.io/otel` і `otel/trace` `1.44.0 → 1.46.0`
  (в `otelmonobank`). `govulncheck` не показує **жодної** відомої
  вразливості в дереві залежностей SDK — ні в кореневому модулі, ні в
  submodule.
- **CI-екшени перепінено**: `actions/checkout` `v7.0.0 → v7.0.1`,
  `actions/setup-go` `v6.5.0 → v7.0.0`. Пін по commit-SHA збережено —
  захист від перезапису тегів у сторонніх екшенах.

> **Про CVE стандартної бібліотеки.** Усі знахідки `govulncheck` для цього
> репозиторію — вразливості **stdlib Go**, а не залежностей SDK. Вони
> закриваються оновленням тулчейна на боці споживача (на момент релізу —
> Go `1.26.6`+ або свіжий патч гілки `1.25`), і жоден реліз SDK їх
> закрити не може. `go.mod` навмисно лишає `go 1.25.0` — підняття
> мінімального тулчейна в патч-релізі зламало б збірки на Go 1.25.

## [2.0.1] — 2026-07-03

### Fixed

- **`MerchantPaymInfo.Metadata` та `StatementInvoice.Metadata`: `map[string]any`
  → `map[string]string`.** monobank приймає в `merchantPaymInfo.metadata` ЛИШЕ
  рядкові значення; будь-яке число чи bool API відхиляв із
  `INVALID_MERCHANT_PAYM_INFO` («cannot unmarshal number into … metadata of type
  string»), тобто `invoice/create` з непорожнім `Metadata` падав **ЗАВЖДИ**.
  Тип виправлено на `map[string]string` (запит і відповідь). Міграція: числові
  кореляційні id приводьте до рядка (`strconv.Itoa`/`FormatInt`) перед додаванням.

## [2.0.0] — 2026-07-02

Вирівнювання SDK з чинною документацією monobank після звірки всіх
п'яти API-секцій поле-в-поле — плюс перехід на `/v2` шлях модуля
(вимога Go для major-версій).

### ⚠️ Migration з v1.x

**Шлях імпорту** тепер містить `/v2`:

```bash
go get github.com/OlexiyOdarchuk/go-monobank-sdk/v2
```

```go
import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
```

**Перейменовані / змінені символи** (заміни при апгрейді):

| v1.x | v2.0.0 |
|---|---|
| `business.StatementItem.CurrencyAlpha3` | `business.StatementItem.CurrencyCode` |
| `installment.CreateAdditionalParams.NDS` (`Money`) | `*Money` — передавайте `&nds` |
| `installment.CreateAdditionalParams.ExtInitialSum` (`Money`) | `*Money` |
| `installment.ReturnAdditionalParams.NDS` (`Money`) | `*Money` |
| `acquiring.StatementInvoice.PaymentScheme` (`string`) | typed `acquiring.PaymentScheme` |
| `bank.Account.CashbackType` (`string`) | typed `bank.CashbackType` |

Решта змін — адитивні (нижче), коду не ламають.

### Changed

- **`business.StatementItem`: поле `CurrencyAlpha3` → `CurrencyCode`.**
  corp-api шле `currencyCode` непослідовно — у дикому вигляді як alpha-3
  (`"UAH"`), а в специфікації як числовий код (`"980"`). `UnmarshalJSON`
  тепер розбирає **обидва** формати через новий `currency.Parse`, тож
  `Amount.Code` заповнюється незалежно від того, що віддав банк.
- **`installment.CreateAdditionalParams.NDS` / `.ExtInitialSum` та
  `installment.ReturnAdditionalParams.NDS`: `Money` → `*Money`.**
  `Money` — структура, тож `omitempty` на ній не діяв і в запит завжди
  летіло хибне `"0.00"`, якого продавець не задавав. Вказівник дозволяє
  справді опустити незадане значення.
- **`acquiring.WalletPaymentRequest.InitiationKind`: прибрано
  `omitempty`.** Поле обовʼязкове для `wallet/payment` за специфікацією —
  раніше його можна було мовчки не надіслати.
- **`acquiring.StatementInvoice.PaymentScheme`: `string` → typed
  `acquiring.PaymentScheme`** (`SchemeFull` / `SchemeBNPLParts4` /
  `SchemeBNPLLater30`). За офіційною докою `paymentScheme` живе саме на
  рядку виписки, а не в `paymentInfo` статусу.
- **`bank.Account.CashbackType`: `string` → typed `bank.CashbackType`**
  (`CashbackNone` / `CashbackUAH` / `CashbackMiles`).

### Added

- **`acquiring` `invoice/create`** — відсутні поля документації:
  `SuccessURL` (`successUrl`) та `FailURL` (`failUrl`) — окремі адреси
  повернення для успіху/невдачі; `DisplayType` (`displayType`) + тип
  `DisplayType`/`DisplayIframe`; `WithAppURL` (`withAppUrl`);
  `CreateInvoiceResponse.AppURL` (`appUrl`) — universal-link у застосунок
  monobank (підтверджено на живому API на test- і prod-токені).
- **`acquiring`** — `MerchantPaymInfo.Metadata` та `StatementInvoice.Metadata`
  (`metadata`), `BasketItem.SplitReceiverID` (`splitReceiverId`).
- **`acquiring` enum-значення** — `PaymentVerification` (`"verification"`),
  `SourceVchasnoKasa` (`"vchasnokasa"`).
- **`acquiring` підписки** — `AmountMoney()` на `SubscriptionStatusResponse`,
  `SubscriptionPayment` і `SubscriptionListItem` (типізована `money.Money`
  замість голого `int64`).
- **`bank`** — `ClientInfo.Permissions` (`permissions`),
  `Transaction.CounterName` (`counterName`); зручні пошуки в графі
  client-info: `Accounts.ByID` / `ByIBAN` / `ByCurrency`, `Jars.ByID`,
  `ClientInfo.Account` / `Jar`.
- **`currency.Parse`** — резолвить валюту-рядок як alpha-3 (`"UAH"`) або
  числовий код (`"980"`).
- **`installment`** — `OrderState.IsTerminal()` / `IsSuccess()`,
  `ParseCallback` (типізований розбір тіла колбека в пару до
  `VerifyCallback`); enum `SourceCheckout` / `SourceMarketplace`.
- **`jar`** — `Info.Money()` / `GoalMoney()` (типізована `money.Money`,
  як у `bank.Jar`).
- **`acquiring.Adjustment.Tax`** (`tax`) — вирівняно з `BasketItem.Tax`.
- **`corporate.Settings.ID`** (`id`) — ідентифікатор компанії з
  `/personal/corp/settings`.

### Fixed

- **installment: хибне `"0.00"` для `nds` / `ext_initial_sum`** більше не
  потрапляє в тіло запиту `order/create` та `order/return` (див. `*Money`
  вище).

## [1.4.1] — 2026-06-25

Багфікс виписки: вікна з понад 500 транзакцій більше не губляться.

### Fixed

- **Виписка тепер добирає вікна понад 500 транзакцій.** Mono віддає
  максимум 500 рядків на відповідь (newest-first, без offset-курсора) —
  ліміт описаний в офіційній специфікації `/personal/statement`. Раніше
  `TransactionsRange` / `TransactionsRangeIter` (`personal` і `corporate`)
  різали період лише на 31-денні вікна й тихо губили транзакції, якщо в
  одному вікні їх було понад 500. Тепер повне вікно добирається повторними
  запитами з переанкоруванням `to` на найстарішу секунду й дедупом за id —
  той самий safe-на-однакову-секунду підхід, що вже застосований у
  `business.Client.StatementAll` (зсув `to` на цілу секунду губив би рядки,
  що ділять межову секунду).

### Added

- **`bank.DrainWindow`** / **`bank.StatementFetcher`** /
  **`bank.StatementMaxRows`** — спільний хелпер, що обходить
  500-рядковий ліміт виписки (використовується `personal` і `corporate`).

## [1.4.0] — 2026-06-23

Серверні «батарейки» для еквайрингу, UAH-конструктори для `money` та
генератор підписаних вебхуків для тестів. Усі зміни адитивні — жодного
breaking-у в наявних підписах.

### Added

- **`acquiring.NewWebhookHandler`** — готовий `http.Handler` для
  acquiring-вебхуків (аналог `webhook.NewHandler`): верифікація `X-Sign`,
  автооновлення публічного ключа при ротації (throttle + `singleflight`),
  опційна freshness-перевірка (`WebhookHandlerOptions.MaxAge`),
  парсинг та pluggable дедуплікація. Разом із ним — інтерфейс `Deduper`,
  in-memory `NewMemoryDeduper` (LRU) і `DedupKey` за парою
  `(invoiceId, modifiedDate)`.
- **`acquiring` реконсіляція** — `Client.PollInvoice` опитує статус
  інвойсу до термінального стану (єдиний спосіб побачити `expired`, по
  якому вебхук не приходить; `PollOptions.TreatHoldAsTerminal` для
  auth-then-capture), `ReconcileStatement` робить diff виписки проти
  локальних записів (`LocalPayment` → `Reconciliation`), плюс
  `InvoiceStatus.IsTerminal`.
- **`acquiring` basket-білдер** — `NewBasketItem` / `NewBasket` з
  валідацією (обовʼязковий `code`, `total == qty*sum`),
  `BasketItem.Validate`, `Basket.Build` звіряє суму кошика з amount
  інвойсу; набір `BasketOption` для фіскальних полів.
- **`acquiring` типізовані помилки** — `APIError` (`errCode`/`errText`)
  з константами (`CodeBadRequest`, `CodeNotFound`, `CodeTooManyRequests`…),
  `AsAPIError`, `Code` та предикати `IsBadRequest`/`IsForbidden`/
  `IsNotFound`/`IsTooManyRequests`/`IsInternalError`; зберігають
  `monobank`-sentinel-и через `Unwrap`.
- **`acquiring` lifecycle підписок** — `ClassifyCharge` /
  `ClassifySubscription` зводять сирі статуси до `SubscriptionHealth`
  (`HealthActive`/`HealthChargeFailed`/`HealthWalletDead`/`HealthCancelled`)
  з хелперами `GraceEligible`/`Terminal`/`RetainAccess` для grace-логіки.
- **`money.UAH` / `money.FromMajor` / `money.ParseMajor`** — конструктори
  з мажорних одиниць (гривні → копійки) без плутанини «×100»; `ParseMajor`
  парсить десятковий рядок ціломатематично (без float-похибки `0.10`).
- **`monobanktest.NewAcquiringWebhookSigner`** + builder
  `Server.WithAcquiringPubKey` — генератор підписаного тіла вебхука
  (ECDSA P-256) для інтеграційних тестів верифікації без реального банку.

### Changed

- **golangci-lint** — конфіг мігровано на формат v2 (`version: "2"`,
  `linters.settings`, `goimports` у секції `formatters`); виправлено
  застарілий `local-prefixes`. Виключення налаштовані під специфіку
  репо (британське `cancelled` — це wire-значення Mono; навмисна
  overflow-математика в `money`; secp256k1 для ECDSA-interop).
- **internal** — параметр `max` у `backoff()` і змінну `max` у
  `webhook.NewHandler` перейменовано, щоб не затіняти вбудований `max`
  (Go 1.21+); орфографія коментарів зведена до US-English.

## [1.3.1] — 2026-06-22

Проміжний patch-реліз: hardening за CodeQL-алертами, оновлення тулчейну
й залежностей. Жодних змін публічного API.

### Security

- **CodeQL «Log entries created from user input»** — у прикладах
  (`examples/personal`, `examples/webhook`, `examples/acquiring`,
  `examples/business`, `examples/corporate`) рядки помилок тепер
  санітизуються від CR/LF (`\r`/`\n`) перед записом у лог, щоб
  виключити log-injection/forging. Стосується лише демо-коду; сам SDK
  логів з user input не пише.

### Changed

- **`go.mod`** — `go`-директива піднята з `1.23` до `1.25.0` (узгоджено
  з `go.work` і вимогами `otelmonobank`/`golang.org/x/sync`). CI-матриця
  скорочена до `1.25.x`/`1.26.x`; крок тесту `otelmonobank` і
  codecov-upload більше не гейтяться окремими версіями.
- **README** — прибрано згадку, що godoc «українською» (формулювання
  не відповідало стану документації).
- **`auth.TestPermission_typedStringSemantics`** — перевірка типу через
  `assert.IsType` замість compile-time-присвоєння.

### Dependencies

- `golang.org/x/sync` 0.10.0 → 0.21.0.
- `otelmonobank`: `go.opentelemetry.io/otel`(`/trace`) 1.43.0 → 1.44.0.
- CI: `actions/checkout` 6.0.2 → 7.0.0, `codecov/codecov-action`
  6.0.0 → 7.0.0.

## [1.3.0] — 2026-05-14

Повний прохід багфіксів за результатами code review, фокус на correctness/security/data-loss. Багато breaking changes у тому, як обробляються помилки конфігурації (раніше `panic` чи silent default, тепер `(*T, error)`).

### Added

- **`acquiring.VerifyWebhookFresh(pub, body, xSign, maxAge)`** — sign-then-freshness check. Парсить `modifiedDate` з payload і відкидає bodies старіші за `maxAge`. Sentinel-помилки: `ErrWebhookStale`, `ErrWebhookNoTimestamp`. Тримає замовчування поведінки `VerifyWebhook`; обирай Fresh-варіант, якщо хочеш bound-у на replay window.
- **`installment.Money`** — типована UAH-сума (int64 kopecks, exact decimal MarshalJSON/UnmarshalJSON). Конструктори: `NewMoney(hr, kop)`, `MoneyFromKopecks`, `MoneyFromMajor`. Без float64 у hot path → жодних втрат точності.
- **`installment.WithInsecureBaseURL(bool)`** — opt-out для нової перевірки https-only. Mirror того, що в monobank.
- **`jar.WithInsecureBaseURL(bool)`** — те саме для jar.
- **`corporate.Client.AllowInsecureCallback(bool)`** — opt-out для нової перевірки X-Callback https-only.
- **`bank.ClientInfo.LogValue`/`bank.Account.LogValue`** — slog redaction (ПІБ → перша літера + ***, IBAN → country + last4, card masks → **** + last4).
- **`installment.ClientInfo.LogValue`** — те саме для legacy /api/client/validate response (FirstName/LastName/MiddleName/INN).
- **`monobank.Client.ChainRequestHook`/`ChainResponseHook`** — додають hook поверх існуючих (попередній викликається першим). Використано в otelmonobank для cooperative composition із додатковими application hooks.
- **`acquiring.ErrEmptyID`** — sentinel для валідації path-параметрів у `InvoiceStatus/RemoveInvoice/Receipt/FiscalChecks/QRDetails/QRResetAmount/DeleteCard/SubscriptionRemove/SubscriptionStatus/MonoPayKeyDelete`.
- **`installment.{ErrEmptyOrderID, ErrEmptyDate, ErrEmptyPhone, ErrInvalidPhone, ErrEmptyStoreID, ErrEmptySecret, ErrInsecureBaseURL, ErrCallbackBadLength}`** — sentinel-помилки.
- **`business.{ErrIdempotencyKeyRequired, ErrInvalidTimeRange}`** — sentinels.
- **`corporate.{ErrInsecureCallback, ErrInvalidCallback, ErrLogoTooLarge, SignatureRequestTTL, MaxRegistrationLogoBytes}`** — sentinels + конст.
- **`auth.ErrEmptyToken`** — повертається з `Personal.SetAuth` при порожньому токені.
- **`currency.Code.MinorPerMajor()`** — `10^Decimals`. Додано alpha-3 для BHD/JOD/KWD/OMR/TND (3 decimals), KRW (0 decimals).
- **`monobanktest.ErrorWithCode(status, code, msg)`** — error-Responder, що шле і `errCode`, і `errorDescription`.
- Regression-тести для всіх CRITICAL/HIGH фіксів + новий fuzz `FuzzMoney_UnmarshalJSON` для installment.Money.

### Changed (breaking)

- **`installment.New(storeID, secret, ...)`** тепер повертає `(*Client, error)`. Помилки: `ErrEmptyStoreID`, `ErrEmptySecret`, `ErrInsecureBaseURL` (для http:// non-loopback baseURL без opt-out).
- **`jar.New(...)`** тепер повертає `(*Client, error)`. Відхиляє `http://` non-loopback baseURL з `ErrInsecureBaseURL`; opt-out — `jar.WithInsecureBaseURL(true)`.
- **`business.NewIdempotencyKey()`** тепер повертає `(string, error)`. Раніше `panic` при `crypto/rand` failure — найгірший варіант для banking SDK.
- **`money.Money.Mul(n)`** тепер повертає `(Money, error)` з `ErrOverflow`. Silent wrap на `MaxInt64 * 2` був data-corruption surface.
- **`money.Money.Add/Sub`** перевіряють signed overflow і повертають `ErrOverflow` при перетині границі int64. Виходи з `bits.Add64`/`Sub64`.
- **`installment.{TotalSum, Sum, Returns.Amount, Bank.CreditAmount, Reverse.Sum, ...}`**: всі float64-money поля переведено на `installment.Money`. Це масштабна зміна signature — для callers потрібно конвертувати числа через `installment.NewMoney(hr, kop)` або `MoneyFromMajor()`.
- **`acquiring.TipsInfo.Amount`** змінено з `int` на `int64` (32-bit overflow guard).
- **`installment.VerifyCallback`** тепер повертає `ErrCallbackBadLength` для wrong-length header (раніше — той самий `ErrCallbackSignatureMismatch`). Дозволяє telemetry розрізняти malformed-request від forgery.
- **`monobank.WithBaseURL`** loopback-перевірка тепер через `net.IP.IsLoopback` (вся 127.0.0.0/8, не лише 127.0.0.1).
- **`monobank.WithRateLimiter` semantics**: limiter.Wait тепер на КОЖНУ attempt (включно з retry), а не один раз на logical Do(). Раніше burst retry після 5xx пробивав limiter.
- **`monobank.Client.Close`** має pointer receiver (consistency з SetBaseURL, ChainRequestHook).
- **`webhook/signature.go`** — verification path єдиний через `ecdsa.VerifyASN1`; trailing-bytes after DER signature тепер відхиляються (ECDSA malleability fix).

### Fixed

- **CRITICAL `webhook/signature.go`** — ECDSA signature malleability через trailing bytes у ASN.1 DER signature.
- **CRITICAL `personal/corporate` pagination** — boundary-second duplicate (`cursor = end` без +1s) у TransactionsRange + streaming iterator.
- **CRITICAL `business.Client.StatementAll`** — silent data loss коли всі items на одній секунді і page заповнений; new seen-IDs dedup із loop-guard.
- **CRITICAL `business.Client.Statement`** — `from.IsZero()` тепер відхиляється з `ErrInvalidTimeRange` (раніше URL містив Unix=-6795364578, year -290308).
- **CRITICAL installment validators** — empty `orderID`/`date`/`phone`/`storeID`/`secret` тепер ловляться локально замість того, щоб HMAC-підписувати поганий запит і шукати opaque-400 від bank.
- **HIGH-SECURITY `corporate/auth.Client.Auth`** — `X-Callback` тепер валідується (http://+non-loopback відхиляється з `ErrInsecureCallback`).
- **HIGH-SECURITY `auth/corporate.go`** — `ecdsa.SignASN1` замість deprecated `ecdsa.Sign + asn1.Marshal`. Godoc-блок про clock-skew.
- **HIGH-SECURITY `auth/personal.go`** — порожній token тепер `ErrEmptyToken` (fail-fast на першому Do замість generic 403 від bank).
- **HIGH-SECURITY `monobank.Client.Do`** — JSON-decode тепер drain-ить решту тіла через `io.Copy(io.Discard, resp.Body)` для keepalive-reuse.
- **HIGH-SECURITY option-order independence** — `WithInsecureBaseURL` працює незалежно від позиції в opts (two-pass apply).
- **HIGH-SECURITY installment per-endpoint limits** — `MaxJSONResponseBytes = 1 MiB`, `MaxPDFResponseBytes = 50 MiB` замість єдиного 50 MiB cap.
- **HIGH-DATA `retry.backoff`** — equal jitter (d/2 + rand(d/2)) із 50ms absolute floor. Раніше full-jitter дозволяв `delay = 0` після 5xx, що еквівалентно tight retry loop.
- **HIGH-DATA `retry.parseRetryAfter`** — clamp до 24h. Adversarial proxy не може wedge-нути connection pool на дні.
- **HIGH-DATA `business.Account.BalanceMoney`/`BalancePoint.Money`** — currency-aware decimals (JPY=0, BHD/JOD/KWD/OMR/TND=3) замість hardcoded *100.
- **HIGH-DATA `mcc.Code.Category`** — `3000-3499` Transport (airlines + car rental), `3500-3999` Hotels (лоджинг). `5912/5122/8011/8021/...` через `healthMCC` override → Health (раніше Retail/Professional).
- **HIGH-DATA `bank.Transaction.{MCCCode, OriginalMCCCode}`** — MCC outside 1..9999 повертає `Code(0)` (→ CategoryUnknown).
- **HIGH-DATA `corporate.{SignatureStatus, SignatureCancel}`** — URI build через `url.URL{Path, RawQuery: url.Values.Encode()}` (robust до baseURL із query).
- **HIGH-DATA `monobank.Client.SetBaseURL`** — parse error тепер записується в `optErr` (surface на першому Do), а не silently keeps old value.
- **MEDIUM business idempotency** — `PreparePayment`/`CreateSalaryRegistry` відхиляють empty `Idempotency-Key` з `ErrIdempotencyKeyRequired`.
- **MEDIUM webhook empty-ID dedup** — Transaction.ID == "" тепер reports error + acks 200 (раніше OnEvent на кожен retry).
- **MEDIUM monobanktest** — `HandlePrefix` longest-match-wins; idempotent `Close()` через `sync.Once`; in-flight requests після Close ігноруються (race-free cleanup).
- **MEDIUM otelmonobank** — span store не тече при `resp == nil` або retry; `http.status_code` тепер `attribute.Int`; `http.url` redacts query; hooks chain.
- **MEDIUM jar/jar.go** — `SendInfo.UnmarshalJSON` через single decode pass; error detection вимагає `errCode`+`errText` обидва (раніше match на будь-який JSON з `errCode`).
- **MEDIUM acquiring** — `SubscriptionList` і `SubscriptionPayments` date params normalised to UTC; `TokenAuth` sets `Accept`; `WalletPaymentRequest.InitiationKind` `omitempty`.

### Removed

- Hardcoded sandbox credentials у `examples/installment/main.go` (`test_store_with_confirm`/`secret_98765432--123-123`). Тепер `log.Fatal` із інструкцією, якщо env пусті.

### Known limitations

- `acquiring.types.go` `InvoiceStatusResponse.UnmarshalJSON` перезаписує `Code` на `Fee/AgentFee`. Для cross-border транзакцій валюта Fee теоретично може відрізнятись від основної; задокументовано як deferred — потрібен real-world reproducer від Mono.
- `business.Operation(id, externalReference)` приймає два `string` — компілятор не страхує від плутанини. Типовані aliases `OperationID`/`ExternalRef` залишені до major release.
- `acquiring.Tax []int` — типована обгортка `TaxRate int` зі константами потребує довідника валідних значень від Mono support; відкладено.

## [1.2.0] — 2026-05-14

DX і security-quality life. Перші додатки, які не закривають баг із
v1.1.x-аудиту, а навмисне піднімають планку SDK ближче до того, що
очікують від professional libraries: ідентифікація через User-Agent,
автоматична редакція токенів у логах, явний Close для звільнення
фонових ресурсів, заборона insecure base URL за замовчуванням.

Source-incompatible: `WithBaseURL` із http://-URL на не-loopback-хост
тепер повертає `ErrInsecureBaseURL` замість тихого warn. Старе
поводження повертається опцією `WithInsecureBaseURL(true)`.

### Added

- **`User-Agent`**: SDK шле `go-monobank-sdk/vX.Y.Z (linux; go1.26.2)`
  на кожному запиті. Версія дістається з `runtime/debug.ReadBuildInfo`,
  тож автоматично відповідає реально лінкованому модулю. Mono матиме
  змогу розрізняти твій сервіс у support-кейсах і fraud-моніторингу.
- **`WithUserAgent(string)`**: перевизначи дефолтний UA, наприклад
  щоб додати ім'я свого сервісу попереду. Експортовано `UserAgent()`
  на випадок, якщо хочеш зберегти SDK-частину.
- **`Client.Close() error` + у всіх підпакетах** (`personal`,
  `corporate`, `business`, `acquiring`, `bank`): зупиняє sweeper
  `KeyedLimiter`-а та інші майбутні фонові ресурси. Реалізує
  `io.Closer`. Безпечно викликати на клієнті без лімітера.
- **`WithInsecureBaseURL(bool)`**: opt-in bypass для нової
  захисної перевірки. Корисно для MITM-проксі дебагу (mitmproxy,
  burp) або staging-середовищ за VPN-ом.
- **`ErrInsecureBaseURL` sentinel**: для `errors.Is`-перевірок.
- **Token redaction через `slog.LogValuer`**: `auth.Personal`,
  `business.TokenAuth`, `acquiring.TokenAuth`, `auth.CorpAuthMaker`,
  `installment.Client` тепер рендеряться як `***`, коли ти
  передаєш їх у slog-виклик. До цього сирий токен/секрет
  потрапляв у логи в людиночитаному вигляді.

### Changed (breaking)

- `WithBaseURL("http://...")` для не-loopback-хоста повертає
  `ErrInsecureBaseURL` з першого `Client.Do`. До v1.2 була лише
  warn-логування — деплой із staging-конфігом у прод проходив тихо.
  Якщо ти свідомо хочеш http (MITM-debug, internal staging) —
  оберни у `WithInsecureBaseURL(true)`.

### Migration з v1.1.x

```go
// Якщо ти раніше робив http://-staging для тестів — додай явну опцію:
cli := personal.New(token,
    monobank.WithInsecureBaseURL(true), // має бути ДО WithBaseURL
    monobank.WithBaseURL("http://staging.example.com"),
)

// Рекомендований патерн (новий):
cli := personal.New(token, monobank.WithRateLimiter(klim))
defer cli.Close() // звільнить sweeper KeyedLimiter-а
```

## [1.1.3] — 2026-05-14

Production-readiness polish. Жодних змін поведінки коду — лише
посилення тестів, CI та документації. v1.1.2 продовжує працювати; цей
реліз обовʼязковий лише якщо ти хочеш повну Migration-секцію у
CHANGELOG-у або стабільніше CI-покриття race-prone-шляхів.

### Added

- CI: новий job `race-stress (10x)` — `go test -count=10 -race`
  на одній Go-версії. Спіймав би singleflight-рейс, який раніше
  виявився тільки під `-count=20` локально.
- CHANGELOG: повний розділ «Migration з v1.0.0» під v1.1.0 із
  before/after-прикладами для Currency / Status / Permission /
  KeyedLimiter / POST-retry змін.
- `RELEASING.md`: посилений чек-лист — README-sync, retract-семантика,
  обовʼязкове очікування CI перед тегом.
- Root `doc.go`: явно перераховує `WithUnsafeRetries`,
  `RateLimiter` / `KeyedLimiter`, `WithLimiterKey`, sentinel-помилки.
- Doc-warning у `installment.WithBaseURL` / `jar.WithAPIBaseURL` /
  `WithSendBaseURL`: тільки https у production (ці пакети не мають
  slog-логера, тож runtime-warn неможливий).
- Тести: `TestMajor_precisionForCommonAmounts` /
  `TestMajor_extremeValues` (money) і
  `TestKeyedLimiter_EvictionUnderConcurrentLoad` — фіксують поведінку,
  яку дотепер ніщо явно не перевіряло.

## [1.1.2] — 2026-05-14

Documentation hot-fix v1.1.1: README мав застарілі приклади
(`Ccy: 980`, 2-аргументний `NewKeyedLimiter`), які буквально не
компілювалися на v1.1.x, а нові фічі (`WithUnsafeRetries`, sentinel-
помилки, `MaxBodyBytes`, currency-aware Money, iterator-и) у
документацію не потрапили. v1.1.1 retract-нутий разом із v1.1.0.

### Fixed

- README.md / README.en.md: оновлено acquiring-приклад (`Currency:`
  замість видаленого `Ccy:`), `KeyedLimiter`-приклад (3-аргументна
  сигнатура + `defer Stop()`), business endpoint count (23, не 17).
- Усі `// Регресія X:` префікси в тестах прибрані — це були посилання
  на сесійні tracking-ID, які стариіють із часом.

### Added

- README-секції: `WithUnsafeRetries`, sentinel-помилки
  (`monobank.ErrUnauthorized` etc), `Options.MaxBodyBytes`,
  `singleflight`-throttle на refresh ключа, currency-aware
  `Money.Major` / `String`, `currency.Code.Decimals()`, повний
  перелік `iter.Seq2`-пагінаторів.
- Нові godoc Example-функції: `ExampleErrUnauthorized`,
  `ExampleWithUnsafeRetries`.

### Retracted

- v1.1.1 — документація розходилася з кодом.
- v1.1.0 — не збиралася на Go 1.23/1.24 (вже retract-нутий у v1.1.1).

## [1.1.1] — 2026-05-14

Hot-fix v1.1.0: модуль не збирався на Go 1.23/1.24 (через x/sync@v0.20
що вимагає Go 1.25). v1.1.0 retract-нутий у go.mod.

### Fixed

- Downgrade `golang.org/x/sync` v0.20.0 → v0.10.0 — підтримка Go 1.23
  у відповідності з директивою `go` модуля.
- Race у `webhook.Handler.refreshCoalesced` (виявлений через
  `go test -count=20 -race`): між моментом, коли singleflight
  завершував першу refresh-функцію, і моментом оновлення
  `lastRefreshAt`, могла прослизнути друга хвиля горутин і викликати
  ще один `/bank/sync`. Тепер double-check `lastRefreshAt` всередині
  singleflight-callback гарантує ≤2 виклики ServerKey() при
  N конкурентних webhook-ах з невідомим X-Key-Id.
- `gofmt` після `sed`-renames у v1.1.0 (CI блокувався).

### Added

- Регресійні тести для всіх v1.1.0 fixes: H1 (MaxBytesReader → 413),
  H3 (singleflight + 50-goroutine stress), H5 (VerifyCallback
  fast-path), M2 (off-curve point + wrong length/prefix), L4 (P-384
  rejection), M7 (PathEscape з spec-символами), M8 (JPY 0 decimals),
  M9 (204 No Content + Content-Length: 0), L7 (errors.Is sentinels +
  errors.As chain), L2 (insecure baseURL helper), C2 (shouldRetry
  matrix), L8 (StatementAll / SubscriptionListAll / Payments
  iterators), L6b (typed Permission).

### Retracted

- v1.1.0 — не збиралася на Go 1.23/1.24.

## [1.1.0] — 2026-05-14

Реліз із виправленнями знайденими у повному code review v1.0.0:
runtime-баги retry/limiter-стеку, DoS-векторів у webhook/installment/jar
+ публічна type-cleanup. Часом source-incompatible — оновлення з v1.0.0
вимагає реімпорту, але v1.0.0 ще ніхто не використовував.

### Migration з v1.0.0

Рекомендую переходити одразу на v1.1.2 (v1.1.0/v1.1.1 retracted).
Source-incompatible зміни:

**Currency**: усі int-поля `Ccy` (acquiring) і `CurrencyCode` (bank)
перейменовані на `Currency` з типом `currency.Code`:

```go
// До v1.0.0:
req := acquiring.CreateInvoiceRequest{Amount: 10000, Ccy: 980}
acc.CurrencyCode == 980

// Починаючи з v1.1.0:
req := acquiring.CreateInvoiceRequest{Amount: 10000, Currency: 980}
// або типобезпечно: Currency: currency.UAH
acc.Currency == currency.UAH
```

В `business.StatementItem` поле `CurrencyCode string` (alpha-3
рядок) перейменоване на `CurrencyAlpha3 string` — щоб різниця між
int-Currency у решті SDK і string-Currency у business кидалася в
очі.

**Status enums**: сирі `string`-статуси в acquiring перейменовані
на типізовані `acquiring.ProcessingStatus`:

```go
// До:
if resp.Status == "success" { ... }
// Після:
if resp.Status == acquiring.StatusSuccess { ... }
```

Aналогічно `WalletData.Status` → `acquiring.WalletStatus` із
константами `WalletNew/Created/Failed`.

**Permission**: `auth.PermSt/PermPI/PermFOP` тепер типу
`auth.Permission`. Сигнатура `corporate.Client.Auth` і
`CorpAuthMaker.NewPermissions` приймає `...auth.Permission`. З
константами все працює без змін; зламається лише там, де ти
передавав сирий рядок:

```go
cli.Auth(ctx, url, "s", "p")        // зламається
cli.Auth(ctx, url, auth.PermSt, auth.PermPI) // ок
```

**KeyedLimiter**: тепер 3-аргументний — додано `idleTTL` для
eviction. Завжди викликай `Stop()` для long-running сервісів:

```go
// До:
klim := monobank.NewKeyedLimiter(time.Minute, 1)

// Після:
klim := monobank.NewKeyedLimiter(time.Minute, 1, 10*time.Minute)
defer klim.Stop()
// Або без eviction (як раніше): NewKeyedLimiter(every, burst, 0)
```

**Retry POST**: до v1.1.0 будь-який POST/PATCH ретраївся на 5xx —
це могло створити дублікати на 502/504 від балансера. Тепер вони
ретраяться ТІЛЬКИ за наявності заголовка `Idempotency-Key`. Якщо
твій код покладався на старе поводження, увімкни
`monobank.WithUnsafeRetries(true)`. `business.PreparePayment` і
`CreateSalaryRegistry` уже додають `Idempotency-Key` автоматично.

### Fixed (critical)

- **Retry POST з body тепер працює.** До цього `client.Do` не
  скидав `req.Body` між спробами; будь-який `acquiring.CreateInvoice`,
  `personal.SetWebHook` чи `business.PreparePayment`, що тригернув
  ретрай на 5xx/429, надсилав другий запит із порожнім тілом і
  отримував "400 Bad Request". Тепер тіло один раз буферується через
  `req.GetBody`. Регресійний тест: `TestClient_Do_retriesPreserveBody`.
- **POST без `Idempotency-Key` більше не ретраїться автоматично.**
  Раніше 502/504 від балансера після того, як upstream уже обробив
  запит, створював дублікат операції. Тепер POST/PATCH ретраяться
  тільки за наявності `Idempotency-Key`. Поведінку відновлюй через
  нову опцію `monobank.WithUnsafeRetries(true)`.
- **`KeyedLimiter` більше не тече памʼяттю.** Дефолтний eviction
  через TTL+sweeper. Сигнатура `NewKeyedLimiter` тепер приймає
  третій параметр `idleTTL`; передавай 0 для коротких CLI, розумний
  TTL (~10× за `every`) для long-running сервісів. Виклик
  `Stop()` зупиняє sweeper-горутину.
- **`backoff` більше не панікує при високих attempts.** До цього
  `WithRetry(40, 500ms, 30s)` падав із `rand.Int63n: invalid argument`
  через int64-overflow на 35-й спробі.

### Fixed (high — DoS hardening)

- **Webhook handler обмежує body 1 MiB за замовчуванням** (
  `webhook.Options.MaxBodyBytes`). Без цього атакуючий міг
  OOM-нути сервіс, надіславши гігабайтне тіло.
- **Webhook ServerKey refresh** тепер через
  `golang.org/x/sync/singleflight` + 30 с дросель. Без цього
  атакуючий, що знає публічний URL вебхуку, амплифікував DoS на
  `/bank/sync` 1:1, вичерпуючи ліміт Mono і провалюючи реальні
  ротації ключа.
- **`installment` і `jar` body обмежений** через `io.LimitReader`
  (50 MiB для PDF, 1 MiB для JSON).
- **`installment.VerifyCallback` має fast-path** на довжину підпису
  до обчислення HMAC — без цього атакуючий з гігабайтним body +
  порожнім signature зʼїдав CPU.
- **Webhook handler nil-key захист.** `Handler{}` без `NewHandler`
  тепер віддає 503 замість NPE.

### Fixed (medium / low)

- `bank.serverkey`: валідація точки на кривій через
  `secp256k1.ParsePubKey` (захист від MITM-injected off-curve key).
- `acquiring.ParsePubKey`: явне відхилення не-P-256 кривих.
- `auth`: deprecated `elliptic.Marshal` замінено на нативний
  `secp256k1.SerializeUncompressed`.
- `personal.Transactions`/`corporate.Transactions`: `url.PathEscape`
  для accountID — як уже є в `business`.
- `parseRetryAfter` повертає `-1` для відсутнього header-а — щоб
  відрізняти від явного `0` (миттєвий повтор).
- `client.Do` коректно обробляє 204 No Content і `Content-Length: 0`
  — без `io.EOF` як помилки декоду.
- `math/rand` → `math/rand/v2` у backoff (без глобального мутекса).
- `WithBaseURL` логує warn при не-https + не-localhost (token у
  cleartext — майже завжди помилка конфігурації).
- README виправлено: dedup-ключ — `event.Data.Transaction.ID` (а не
  неіснуюче `Response.UID`); business має 23 endpoint-и (не 17).

### Added

- `monobank.RateLimiter` sentinel-помилки: `ErrUnauthorized`,
  `ErrForbidden`, `ErrNotFound`, `ErrTooManyRequests`. `APIError.Is`
  робить `errors.Is(err, monobank.ErrUnauthorized)` валідним.
- `monobank.WithUnsafeRetries(bool)` — opt-in повернення старої
  поведінки ретраю POST без `Idempotency-Key`.
- `currency.Code.Decimals()` метод; `Money.Major`/`Money.String`
  тепер currency-aware (JPY=0, інші 2 знаки).
- `business.StatementAll`, `acquiring.SubscriptionListAll`,
  `acquiring.SubscriptionPaymentsAll` — `iter.Seq2`-пагінатори.
- `golang.org/x/sync` — нова залежність (singleflight у webhook).

### Changed (BREAKING — source-incompatible)

- `bank.Account.CurrencyCode int` → `Currency currency.Code`. Те саме
  для `bank.Jar`, `bank.Transaction`. Wire-формат (`json:"currencyCode"`)
  не змінюється.
- `acquiring.*` усі поля `Ccy int` → `Currency currency.Code` (
  `CreateInvoiceRequest`, `InvoiceStatusResponse`, `PaymentDirectResponse`,
  `WalletPaymentRequest`, `CancelOp`, `QRDetails`, `StatementInvoice`,
  `StatementRefund`, `SubscriptionCreateRequest`,
  `SubscriptionStatusResponse`, `SubscriptionPayment`, `SyncPaymentRequest`).
- `business.StatementItem.CurrencyCode string` → `CurrencyAlpha3 string`
  (експліцитно, що це alpha-3, на відміну від інших Currency-полів).
- `acquiring`: `WalletData.Status string` → `WalletStatus`;
  `CancelOp.Status` / `CancelResponse.Status` /
  `FinalizeResponse.Status` / `PaymentDirectResponse.Status` /
  `StatementInvoice.Status` → `ProcessingStatus` (типізовані enum-и).
- `auth.Permission` тепер typed `string` замість сирого; `PermSt`,
  `PermPI`, `PermFOP` — `Permission`-консти. Сигнатура
  `corporate.Client.Auth(...permissions ...auth.Permission)`,
  `auth.CorpAuthMakerAPI.NewPermissions(...auth.Permission)`.
- `monobank.NewKeyedLimiter(every, burst)` →
  `NewKeyedLimiter(every, burst, idleTTL)`. Передавай `0` для
  колишньої поведінки без eviction.



Перший стабільний реліз. Публічний API зафіксовано: подальші мінорні
версії додають функціональність без ламань; breaking-зміни вимагатимуть
`v2.0.0` (з `/v2` у шляху імпорту).

Об'єднує всі зміни з невипущеного `v0.1.1` і подальшої роботи поверх
`v0.1.0`.

### Added

#### Throttling та обробка помилок
- `monobank.RateLimiter` — інтерфейс клієнтського throttle із сигнатурою
  `Wait(ctx) error`, сумісною з `*golang.org/x/time/rate.Limiter`.
- `monobank.NewLimiter(every, burst)` — вбудований token-bucket без
  додаткових залежностей. Один токен витрачається на логічний `Do`
  (а не на кожну спробу retry).
- `monobank.WithRateLimiter(RateLimiter)` — опція клієнта.
- `monobank.KeyedLimiter` — per-key token bucket для endpoint-ів, ліміт
  яких може рахуватися окремо на ключ (наприклад, на рахунок для
  `/personal/statement/{account}/…`; специфікація одиницю ліміту не
  вказує). Реалізує `RateLimiter`; ключ береться з контексту через
  `monobank.WithLimiterKey`.
- `monobank.WithLimiterKey(ctx, key)` — context helper для прокидання
  ключа в `KeyedLimiter`.
- `APIError.ErrorDescription` — розпарсене значення поля `errorDescription`
  з JSON-тіла відповідей Mono (personal/corporate/business/acquiring).
  Сирі байти лишаються в `APIError.Body`.

#### Тестування і якість
- Fuzz-тести для парсерів і верифікаторів підпису:
  `parseErrorDescription`, `parseRetryAfter`, `webhook.Parse`,
  `webhook.Verify`, `money.Money.UnmarshalJSON`, `acquiring.ParsePubKey`,
  `acquiring.ParseWebhook`. Запуск — `go test -fuzz=Fuzz... -fuzztime=30s`.
- Бенчмарки гарячих шляхів: `Limiter.Wait`/`KeyedLimiter.Wait`,
  `parseErrorDescription`, `bank.Transaction.UnmarshalJSON`,
  `money.Money.{Add,Scale,String}`, `webhook.{Verify,Parse}`. Запуск —
  `go test -bench=. -benchmem ./...`.
- `bank/integration_test.go` (`//go:build integration`) — smoke-тести
  `Rates` і `ServerKey` проти живого `api.monobank.ua`.
- Godoc `Example`-функції для root (`NewLimiter`, `NewKeyedLimiter`,
  `APIError`), `bank` (`Rates`, `Rates.Convert`, `ServerKey`), `jar`
  (`ByLongID`, `ByShortID`), `installment` (`New`, `VerifyCallback`),
  `money` (`New`, `Add`, `MarshalJSON`) — рендеряться інлайн на
  pkg.go.dev поруч із сигнатурами.

#### CI / security / dev-tooling
- `.github/workflows/codeql.yaml` — per-push і weekly CodeQL
  (security-and-quality query suite); знахідки в Security tab.
- govulncheck-job у `ci.yaml` — сканує root і `otelmonobank` на CVE
  у stdlib і залежностях.
- `.github/workflows/integration.yaml` — щотижневий cron + ручний
  `workflow_dispatch` для інтеграційних тестів (поза основним PR-pipeline).
- `.github/workflows/release.yaml` — на push тегу `v*` створює GitHub
  Release з body, витягнутим із відповідної секції `CHANGELOG.md`.
- `.github/CODEOWNERS`, `.github/dependabot.yml`,
  `.github/ISSUE_TEMPLATE/` (bug + feature + config),
  `.github/PULL_REQUEST_TEMPLATE.md`.
- `Makefile` із загальними dev-таргетами: `test`/`test-race`/`test-all`/
  `cover`/`cover-html`/`bench`/`fuzz`/`fuzz-all`/`lint`/`fmt`/`vet`/`tidy`/
  `integration`/`ci`. `make help` (default) — список усіх.
- `go.work` — workspace для одночасної розробки кореня + `otelmonobank`.
- `CONTRIBUTING.md`, `RELEASING.md`, `SECURITY.md`.
- Англомовний `README.en.md` із language switcher на верху обох README.
- `.editorconfig` і `.gitattributes` (eol=lf, Linguist-виключення).

### Changed

- `APIError.Error()` тепер показує чисте `ErrorDescription` замість сирого
  JSON, коли воно доступне. Статус-код, метод, URL — без змін.
- Усі GitHub Actions запіновано на SHA (а не теги): захист від
  компрометації переписаного тегу. Версія коментується поряд (`# v6.0.2`),
  тож dependabot автоматично оновлює і SHA, і коментар.
- CI-workflow-и тепер мають `concurrency` блок із
  `cancel-in-progress: true` — на нових пушах в PR старіші прогони
  кенселяться, економить CI-хвилини.
- `.codecov.yml` — patch threshold піднятий з 75% до 80%; додано
  виключення `**/*_test.go` і `monobanktest/**` з обчислення покриття.
- `flake.nix` — прибрано `export GOFLAGS="-mod=mod"`, що конфліктував
  із workspace-режимом (`go.work`).

### Fixed

- Деflake `auth.TestCorpSuite/Test_sign`: тест чекав фіксовану довжину
  base64 (96 символів), але ASN.1 DER підпис ECDSA — змінної довжини
  (8-72 байт), тож ~1% запусків падало. Тепер декодуємо і перевіряємо
  структуру через `asn1.Unmarshal`.

## [0.1.0] — 2026-05-13

Перший публічний реліз.

### Added

- Кореневий `monobank.Client` із підтримкою `context.Context`, кастомного
  `*http.Client` / `HTTPDoer`, retry з експонентним backoff і повагою до
  `Retry-After`, slog-логування, request/response hooks.
- Підпакети: `personal`, `corporate` (з monoКЕП), `business` (corp-api),
  `acquiring` (інвойси, QR, wallet, subscriptions, monopay-keys, split,
  T2P), `installment` (Покупка частинами), `jar` (публічні банки),
  `bank` (публічні endpoint-и), `auth` (Personal/Corp/Public + ECDSA),
  `currency` (ISO 4217), `mcc` (ISO 18245), `money` (типізовані суми).
- `webhook` — ECDSA-верифікація, парсинг, готовий `http.Handler` з
  дедуплікацією і автооновленням `ServerKey`.
- `otelmonobank` — OpenTelemetry-інструментація як окремий submodule.
- `monobanktest` — мок-сервер на `httptest.Server` із fluent-builder-ами.
- Пагінатори через `iter.Seq2` (Go 1.23+).

[Unreleased]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v2.3.0...HEAD
[2.3.0]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v2.2.0...v2.3.0
[2.2.0]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v2.1.0...v2.2.0
[2.1.0]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v2.0.2...v2.1.0
[2.0.2]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v2.0.1...v2.0.2
[2.0.1]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v2.0.0...v2.0.1
[2.0.0]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v1.4.1...v2.0.0
[1.4.1]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v1.4.0...v1.4.1
[1.4.0]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v1.3.1...v1.4.0
[1.3.1]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v1.3.0...v1.3.1
[1.3.0]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v1.2.0...v1.3.0
[1.2.0]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v1.1.3...v1.2.0
[1.1.3]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v1.1.2...v1.1.3
[1.1.2]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v1.1.1...v1.1.2
[1.1.1]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v1.1.0...v1.1.1
[1.1.0]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/compare/v0.1.0...v1.0.0
[0.1.0]: https://github.com/OlexiyOdarchuk/go-monobank-sdk/releases/tag/v0.1.0
