# Changelog

Усі помітні зміни в `go-monobank-sdk` фіксуються в цьому файлі.

Формат — [Keep a Changelog](https://keepachangelog.com/uk/1.1.0/);
версіонування — [SemVer](https://semver.org/lang/uk/).

## [Unreleased]

### Changed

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
  `monobank.APIError` (в `installment` — `installment.APIError`) зі
  статусом 3xx. `monobank.WithHTTPClient`, `installment.WithHTTPClient`
  і `monobank.WithHTTPDoer` з `*http.Client` зберігають копію
  переданого клієнта з власним `CheckRedirect`; сам клієнт не
  змінюється. `monobank.WithRoundTripper` теж не вмикає переадресацій.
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
    `SubscriptionStatusResponse`): номер картки лишає перші 6 і останні
    4 цифри, термін дії, CVV, криптограми й токени приховано; підписанти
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
- **`jar.APIError.Error()` не містить сирого тіла відповіді.** Текст
  помилки — статус, код і текст помилки від банку; тіло лишається в
  полі `Body`. Помилки мережі з `ByLongID` містять адресу з
  `/bank/jar/***` замість id банки; `errors.As` до `*url.Error` і
  `errors.Is` працюють як раніше.
- **`installment.APIError.Message` містить лише поле `message`
  відповіді.** Для JSON без нього `Message` порожнє, для відповіді не в
  JSON (сторінка шлюзу) — перші 64 байти одним рядком. Поля
  `StatusCode` і `TraceID` більше не беруться з тіла.

- **`Retry-After`, довший за `maxDelay`, зупиняє повтори.** Раніше
  `WithRetry` спав `maxDelay` (типово 30 с) і повторював запит, хоч
  сервер просив чекати довше: на `429` з `Retry-After: 60` чи
  `X-Rate-Limit-Retry-After-Seconds: 60` усі спроби (~90 с) закінчувалися
  тією самою помилкою. Тепер помилка повертається одразу, а пауза, яку
  просив сервер, є в новому полі `APIError.RetryAfter`. `Retry-After: 0`
  чи дата в минулому дають паузу щонайменше 50 мс, а не повтор без
  паузи.

### Added

- **`Handler.Warm(ctx)` / `WebhookHandler.Warm(ctx)`** завантажують
  ключ, якщо його ще нема, і повертають помилку отримання; якщо ключ
  уже є, нічого не роблять. Пауза після невдалої спроби на `Warm` не
  діє. `Warm` працює поза бюджетом вебхука, тож його запит ключа
  обмежений дедлайном `ctx`, а без дедлайну — 10 с; вебхук, що прийшов
  тим часом, чекає на цей запит не довше 3 с.
- **`ContextDeduper` і поле `DedupContext`** в обох пакетах — дедуп для
  сховищ, виклики яких приймають контекст і можуть завершитися помилкою
  (Redis, SQL): `Has(ctx, key) (bool, error)`, `Add(ctx, key) error`.
  Помилка `Has` → 500 без виклику `OnEvent` (краще пізніший повтор, ніж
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
  `OnEvent`, помилка `Claim` → 500. Незавершене захоплення сховище має
  знімати саме після оренди (lease) — рекомендовано десятки секунд. Більше ніж одне з `Dedup`,
  `DedupContext`, `DedupClaim` — помилка `ErrDedupConflict` (текст
  помилки змінено).

- **`monobank.WithMaxResponseSize(n)`** — найбільше тіло відповіді в
  байтах (типово 64 МіБ), і sentinel-помилки
  **`monobank.ErrResponseTooLarge`** та **`monobank.ErrEmptyResponse`**.

- **`APIError.RetryAfter`** — пауза, яку просив сервер у `Retry-After`
  чи `X-Rate-Limit-Retry-After-Seconds`, або 0.

### Fixed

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
- `monobank.KeyedLimiter` — per-key token bucket для endpoint-ів із
  per-account/per-resource лімітами (наприклад,
  `/personal/statement/{account}/…`). Реалізує `RateLimiter`; ключ
  береться з контексту через `monobank.WithLimiterKey`.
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
