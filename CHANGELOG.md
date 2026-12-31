# Changelog

Усі помітні зміни в `go-monobank-sdk` фіксуються в цьому файлі.

Формат — [Keep a Changelog](https://keepachangelog.com/uk/1.1.0/);
версіонування — [SemVer](https://semver.org/lang/uk/).

## [Unreleased]

Головне в цьому випуску:

- **безпечні для повтору запити повторюються самі**, а помилка запису каже, чи
  могла операція виконатися (`monobank.MayHaveBeenDone`, `monobank.NotSent`);
- **запити й відповіді перевіряються за специфікаціями банку**: замість
  порожнього результату приходить помилка;
- **обробники вебхуків** дедуплікують події типово, не обривають `OnEvent` і
  є тепер також для `corporate`, `business` та `installment`;
- **нові можливості:** платежі з особистої картки, керування доступами й
  профілем компанії в `corporate`, часткові повернення, підпис monopay і
  тестовий режим в `acquiring`, посилання на банку з сумою;
- **нові пакети:** `webhook/relay` пересилає події вебхука кільком програмам,
  `undocumented` налаштовує звіти про незадокументовану поведінку API,
  `laravelmonobank` — модуль для Laravel Go.

### Що перевірити, оновлюючись із 2.3.0

Подробиці — в розділах нижче, під назвою того самого пакета.

#### Усі клієнти

- **Повтори ввімкнено типово.** Безпечні для повтору запити йдуть до
  3 разів після 429, 5xx (крім 501 і 505) і мережевої помилки. Обмежте
  виклик дедлайном контексту. Якщо повторює ваш `*http.Client` чи
  `HTTPDoer`, вимкніть повтори SDK: `monobank.WithRetry(1, 0, 0)`, у
  `installment` і `jar` — їхній `WithRetry`. Тести, що рахують запити,
  побачать три; так само з `WithRetry(0, …)`, де було чотири (#382, #583,
  #587, #395).
- **Коли `Retry-After` довший за `maxDelay`**, помилка приходить одразу, без
  решти спроб. Паузу дає `APIError.RetryAfter`.
- **`WithRetry` і `WithUnsafeRetries` не повторюють викликів, що надсилаються
  один раз**, як-от `CancelInvoice`, `CreateInvoice` чи `DeleteCard`. Після
  429 чи 5xx перевірте стан операції. Решту записів повторюють лише власні
  повтори SDK (#577, #665).
- **`errors.As` та `errors.Is` замість приведення типу і `==`.** Помилки
  записів, лімітера й транспорту тепер можуть бути обгорнуті, тож
  `err.(*monobank.APIError)`, `err == context.Canceled` і
  `os.IsTimeout(err)` можуть не спрацювати (#601, #633).
- **Відповідь зі статусом 2xx може бути помилкою**: з кодом чи описом
  помилки, порожня, `null`, без обовʼязкового поля, з повтореним полем.
  Помилка й для відповіді, довшої за 64 МіБ (`WithMaxResponseSize`).
  Інколи разом із помилкою приходить і результат, тож перевіряйте `err`,
  а не результат на `nil`. Доповніть відповіді фейкових серверів у тестах
  (#593, #596, #600, #602, #633, #663, #677).
- **Нечитний рядок списку** дає помилку `*monobank.RowError`, а решта
  рядків приходить. Щоб обхід ітератора йшов далі, робіть після неї
  `continue` (#677).
- **Шлях у базовій адресі більше не відкидається.** Приберіть зайвий, як-от
  `/ext` з адреси Open Banking.
- **Базова адреса й токен перевіряються до запиту.** Токен, прочитаний із
  файлу, обріжте через `strings.TrimSpace` (#600).
- **Перенаправлення не виконуються**: 3xx — це `APIError`.
- **Текст запиту має бути в UTF-8**, інакше помилка без запиту (#662).
- **Тайм-аут — 60 с на спробу** у стандартному HTTP-клієнті (раніше у
  спільного клієнта не було жодного, в `openbanking` (`DefaultTimeout`) та
  `installment` — 30 с, у `jar` — 15 с). Для довших викликів задайте свій
  `*http.Client`; у нього тайм-аут ваш, зокрема нульовий (#601).
- **Текст помилок і рядки журналу інші**: шаблон маршруту замість адреси зі
  значеннями, без тіла відповіді. Якщо ви розбирали `Error()`, беріть поля
  `URL`, `Body`, `ErrorCode`, `ErrorDescription`. `ErrorCode` тепер
  заповнений і для помилок `acquiring` (#429, #587, #600).
- **SDK пише записи рівня Warn у `slog.Default()`**, коли відповідь банку чи
  подія не збігається з його документацією, навіть якщо логера ви не
  задавали. Інший логер задає `undocumented.Configure` (#606).
- **`fmt` друкує маску** замість токенів, ключів і персональних даних.
  Потрібне поле виводьте окремо. `json.Marshal` теж маскує токен у
  `business.TokenAuth` і `acquiring.TokenAuth` та пропускає `KeyPEM` в
  `openbanking.MTLSConfig`: зберігайте їх окремо.
- **Структура, у яку вбудовано тип SDK, отримує його нові методи.** Тримайте
  тип SDK у полі з імʼям, а помилку повертайте з `Unwrap` (#523, #600, #630):
  - `fmt` і `slog` друкують лише вбудований тип, замаскованим, без решти
    полів;
  - з `bank.ManagedClient`, `bank.Rate`, `openbanking.Transaction` і
    `openbanking.CardTransactionDetails` ваші власні поля не читаються з JSON;
  - з `APIError` (`monobank`, `installment`, `jar`), `TokenAuth` і
    `openbanking.MTLSConfig` вони не пишуться в JSON.
- **`auth.Authorizer` викликається перед кожною спробою.** Власна реалізація
  має ставити заголовки через `Header.Set`, а не `Header.Add`.
- **Хук `WithRequestHook` отримує новий запит у кожній спробі**: зміни з
  попередньої спроби в нього не переходять (#665).
- **`Limiter` одразу відмовляє**, якщо черга не дійде до дедлайну контексту.
  Цикл без власної паузи тепер не чекає в лімітері (#601).
- **`KeyedLimiter` без явного `WithLimiterKey`** ділить виклики на кілька
  черг. Якщо він обслуговує кілька токенів, задавайте ключ на кожен токен
  (#453).
- **Код валюти — від 1 до 999.** Вигадані коди в тестах, як-от 7777,
  замініть (#690).
- **Структури без назв полів у літералах** (`monobank.APIError{…}`,
  `corporate.Settings{…}` та інші) перестануть компілюватися там, де
  зʼявилися нові поля. Додайте назви полів. Те саме з `reflect.DeepEqual` і
  `assert.Equal` на `bank.Account`, `bank.Jar` чи `bank.ClientInfo`: нові
  поля мають значення.
- **Методи, додані в інтерфейси.** Допишіть їх у власні реалізації й моки:
  - `personal.API`: `CreatePayment`, `PaymentStatus`, `CancelPayment`,
    `SetWebHookWithFilter`, `DeleteWebHook`;
  - `corporate.API`: `AuthWithOptions`, `CheckAuthStatus`, `Grants`,
    `GrantsIter`, `RevokeGrant`, `MonoID`, `Rename`, `RenameCancel`,
    `UpdateCompany`, `RegistrationCancel`, `DeleteWebHook`;
  - `business.API`: `SaveWebhook`, `SearchSalaryRegistryRecipients`;
  - `acquiring.API`: `CancelInvoicePartial`, `FinalizeInvoicePartial`.

#### Обробники вебхуків (`webhook`, `acquiring`)

- **Дедуплікація ввімкнена типово**, у памʼяті процесу. Для кількох реплік і
  для захисту після перезапуску задайте постійне сховище; вимкнути —
  `NoDedup` (#383).
- **Конструктор більше не завантажує ключ банку**, тож не повертає помилки,
  коли ключ недоступний. Викличте після нього `Warm(ctx)`, якщо сервер не
  має стартувати без ключа.
- **Контекст `OnEvent` не скасовується, коли банк закрив зʼєднання**: він
  діє `EventTimeout`, типово 30 с. Під час зупинки викличте
  `http.Server.Shutdown`, а потім `WaitForHandlers` (#631).
- **Оновіть тести й моніторинг, які звіряють статуси відповідей.** Запит без
  придатного підпису отримує 401 ще до читання тіла, повільне тіло — 408,
  хибний підпис одразу після запиту ключа і доставка без ключа банку — 503,
  порожній POST на адресу `webhook` — 200 (#204, #605, #699).
- **Подія без обовʼязкових полів, із повтореним ключем чи кодом валюти поза
  1–999 не доходить до `OnEvent`**: вона йде в `OnUnparsed` (#604, #656,
  #690).
- **`webhook.Parse` і `acquiring.ParseWebhook`, викликані напряму**, теж
  повертають помилку для повтореного ключа й коду валюти поза 1–999 (#656,
  #690).
- **Одночасні доставки однієї події, а в `acquiring` стани одного інвойсу,
  виконуються по черзі** в межах процесу (#604).
- **`webhook.Handler`: подія, яку не вдалося розібрати, отримує 200**, а не
  400. Задайте `OnUnparsed` або стежте за `webhook.ErrUnparsed` в `OnError`
  (#195).
- **`acquiring.WebhookHandler`: застаріла подія за `MaxAge` отримує 200**, а
  подія без дати доходить до `OnEvent`; `GET` отримує 405. Ключ
  дедуплікації став іншим: після оновлення подія, записана старою версією,
  може виконатися ще раз.
- **`OnError` викликається частіше**: для кожного відхиленого POST і для події
  невідомого типу, якщо для неї немає функції (#604).

#### `money`, `currency`, `mcc`

- **Кількість знаків після коми тепер за ISO 4217** ще для 19 валют (VND,
  CLP, ISK, IQD та інших, список нижче). Збережені мінорні одиниці цих
  валют, отримані з `FromMajor`, `ParseMajor` чи `Convert`, перерахуйте.
- **`Code.String()` і `Money.String()` друкують літерний код для всіх
  валют**: `VND` замість `704`.
- **`FromMajor`, `UAH` і `Scale` округлюють половину за десятковим записом**:
  `FromMajor(1.005, currency.UAH)` — це 1.01, а було 1.00.
- **`ParseMajor` приймає `"1.500"` у гривнях**, а завелика сума — помилка
  `ErrOverflow` (#594).
- **`currency.Parse` не приймає `"1000"` і `"+980"`**, зате знає всі коди
  ISO 4217 (#594, #690).
- **`mcc.Code.Category` дає інші категорії** для 5295, 7210–7299, 7300–7399,
  7500–7699 і 8100–8199. Перевірте фільтри й звіти за категоріями (#261).

#### `bank`

- **Валюта сум у рядку виписки.** `Amount`, `Balance`, `CashbackAmount` і
  `CommissionRate` часто приходять без валюти (`Code` дорівнює 0).
  Викликайте `txs.SetAccountCurrency(acc.Currency)` після кожного отримання
  чи розбору рядків, інакше `Money.Add` поверне помилку про різні валюти.
- **`Rates.Convert` зважає на кількість знаків валют.** Якщо ваш код
  виправляв результат для JPY, KRW, KWD тощо сам, приберіть це. Без курсу
  пари він рахує через гривню, а не повертає `ErrNoRate`. Половина
  округлюється від нуля, а відʼємний курс — помилка (#593).
- **500 транзакцій чи більше в одній секунді — помилка**
  `ErrStatementOverflow`, також у виписках `personal` і `corporate`.
- **`ServerKey.ServerTime` без часу у відповіді — нульовий `time.Time`**, а не
  1970 рік: перевіряйте `IsZero()` (#593).

#### `personal`, `corporate`

- **`TransactionsRange` і `TransactionsRangeIter` видають транзакції від
  найновішої до найстарішої.** Раніше вікна по 31 добі йшли від
  найстарішого. Перевірте код, що покладався на порядок або продовжував
  читання після помилки (#381).
- **`to` раніше за `from` і порожній чи нульовий `from` — помилка**
  `bank.ErrInvalidTimeRange`, а не порожній результат. Для всієї історії
  передайте дату, раніше за яку рахунку не було (#381, #666).
- **`to`, що дорівнює `from`, дає транзакції цієї секунди**, а не порожній
  результат. Транзакції поза запитаним періодом пропускаються: врахуйте це у
  фейкових серверах.
- **`Transactions` не приймає періоду, довшого за 2 682 000 с** (#593).
- **`SetWebHook` перевіряє адресу** і не приймає порожньої. Щоб вимкнути
  вебхук, викличте `DeleteWebHook` (#380).
- **Порожній ідентифікатор рахунку — помилка `ErrEmptyID`** (#401).

#### `corporate`, `auth`

- **`IsAuthPending` — `true` лише поки клієнт не підтвердив запит.** Цикл
  опитування `CheckAuth` тепер зупиняється на відмові; причину дає
  `AuthReasonOf`.
- **`CheckAuth` підтверджує доступ лише за відповіддю зі специфікації**:
  порожнім обʼєктом JSON або обʼєктом з `validUntil` чи `prolongStatus`
  (#666).
- **`Auth` не приймає порожнього права, `i` разом з іншими та `j`.** Для
  всіх прав компанії не передавайте жодного; для `j` є `AuthWithOptions`
  (#379).
- **`Register`**: логотип до 200 КіБ (`MaxRegistrationLogoBytes` змінилася
  з 1 МіБ) і лише PNG чи JPEG; поля перевіряються за межами специфікації;
  відповідь `FAILED` — помилка `ErrRegistrationFailed` (#353, #428).
- **`SignatureCreate` вимагає `Name`, `Type` і `HashType` кожного документа**, а
  `CallbackURL` з `http` поза localhost відхиляє (#596).
- **`requestID` порожній, із пробілами на краях чи з керівними символами —
  `ErrEmptyID`** (#596).
- **`RegistrationStatus` повторюється типово**, як читання (#596).
- **`auth.NewCorpAuthMaker` суворіше читає файл ключа.** Перевірте завантаження
  ключа до розгортання; якщо він не читається, експортуйте його ще раз і
  звірте `KeyID`. Помилку порівнюйте через `errors.Is` (#413, #424, #433,
  #434).
- **`auth.CorpAuthMaker` більше не можна порівнювати через `==`**, а два
  значення `auth.NewPersonal` з тим самим токеном не рівні й не збігаються як
  ключі `map`.
- **`corporate.New` повертає `ErrEmptyAuthMaker`** для `*auth.CorpAuthMaker`, що
  дорівнює `nil` (#666).

#### `acquiring`

- **`SyncPaymentRequest.MerchantPaymInfo` має новий тип**
  `*acquiring.SyncMerchantPaymInfo` лише з `Reference` і `Destination`.
  Замініть тип у літералі, а решту полів приберіть.
- **`ReconcileStatement` звіряє ще валюту й повернення.** Заповніть
  `LocalPayment.Refunded`, інакше кожне повернення у виписці дає
  розбіжність `refund`, а `Clean()` — `false` (#602, #640).
- **Запити перевіряються до надсилання.** Зокрема, сума має бути більшою за
  0 (для `PaymentVerification` — рівно 0), `FinalizeInvoice` вимагає суму,
  `Destination` і `Comment` — до 280 символів. Помилки: `ErrInvalidAmount`,
  `ErrInvalidRequest` та інші, перелік нижче (#171, #252, #264, #425, #603).
- **`PollInvoice` перечікує 408, 429 і 5xx** до свого дедлайну. Задайте
  `Timeout` або дедлайн контексту, а помилку перевіряйте через
  `errors.Is(err, acquiring.ErrPollTimeout)` (#602).
- **`ClassifySubscription` дає `HealthAwaitingFirstPayment`** для активної
  підписки без оплат. Додайте цей стан у `switch` (#515).
- **`ClassifyCharge` для успішного списання з гаманцем `WalletFailed` дає
  `HealthActive`**, а було `HealthWalletDead` (#515).
- **`NewBasketItem`, `Filled` і `AddItem` округлюють за десятковою
  кількістю**: 0.285 × 100 — це 29, а було 28.
- **`Statement` і списки повертають прочитані рядки разом із помилкою**, а обхід
  підписок і списань закінчується помилкою, якщо сторінка не та, яку просили
  (#602, #655).
- **Оплату звіряйте за `invoiceId`**, який повернув `CreateInvoice`, а також за
  сумою й валютою (#699).

#### `business`

- **`PreparePayment`: `Currency` має бути `"980"`**, а не `"UAH"` (#581).
- **IBAN, ІПН, дати, довжини, UUID перевіряються до надсилання**
  (`ErrInvalidRequest`). Ключ ідемпотентності зарплатних реєстрів має бути
  UUID: виклики, розпочаті з іншим ключем, завершіть до оновлення (#375,
  #678).
- **`StatementAll`**: `pageSize` 0 означає 500, а не 10; `to` раніше за
  `from` — помилка; `from`, що дорівнює `to`, дає операції цієї секунди
  (#580).
- **`StatementAll` чекає сторінок від старих операцій до нових.** Сторінка,
  де спершу новіші, — помилка `ErrStatementOrder`; перевірте фейкові сервери
  в тестах.
- **Видалення типово повторюються**, а 404 на повторну спробу —
  успіх. Якщо результат невідомий, приходить `ErrOutcomeUnknown`: перевірте
  стан, перш ніж діяти далі (#587).
- **`BalanceMoney` і `BalancePoint.Money` округлюють половину за десятковим
  записом**: 1.005 UAH — це 101 копійка, а було 100.

#### `installment`

- **`CreateOrder`, `CreateQRCart` та інші методи перевіряють поля до
  надсилання.** Найчастіше це зачепить формат телефону (`+380501234567`),
  `ResultCallback` не на `https`, більше ніж один елемент
  `AvailablePrograms` і `StoreOrderID` QR-кошика не у форматі UUID (#440,
  #447, #474, #672).
- **`ReturnOrder` зі статусом, відмінним від `OK`, — помилка.** Банк міг
  прийняти повернення, тож не повторюйте його автоматично (#672).
- **`APIError.Message` містить лише поле `message`**, а не все тіло.
- **`Money` не приймає `1.005`, `+5`, `.5` і порожнього рядка** у JSON:
  `ErrInvalidMoney` замість округлення чи нуля.
- **`MoneyFromMajor` округлює половину за десятковим записом**: 1.005 — це
  1.01, а було 1.00.
- **`ParseCallback` повертає помилку** для колбека без `order_id` чи `state` і
  з повтореним ключем (#656).
- **Відповідь, довша за межу, — `ErrResponseTooLarge`**, а не обрізаний
  результат.
- **`User-Agent` тепер SDK**, а не `Go-http-client`, також у `jar`. Якщо ваш
  `Transport` ставить свій лише за відсутності заголовка, перейдіть на
  `WithUserAgentPrefix` (#485).

#### `openbanking`

- **Запити перевіряються за специфікацією до надсилання.**
  Зокрема, `X-Request-ID` — лише UUID, адреса клієнта — IPv4, валюта —
  `"UAH"`, `BookingStatus` і `PaymentProduct` — константи пакета (#427,
  #448, #476).
- **Після 201 з непридатною відповіддю приходить `*AcceptedError`.** Обʼєкт
  може існувати: не повторюйте виклик (#589).
- **Заявки на тестовий сертифікат надсилає клієнт з `NewSandbox`**, а не з
  `New` (#590).
- **`TestCertificateStatus` повертає сертифікат у PEM.** Приберіть власне
  декодування base64.
- **`NewDate(t).Time()` — північ UTC дня `t`**, а не сам `t`.
- **`Accounts` і `Balances` пропускають нечитний рядок** і повертають решту
  разом із `ErrUnreadableRow`, а хибна дата в `Transactions` лишається
  порожньою без помилки (#400, #672).
- **`CardTransactionDetails.MCCCode` — 0 для коду не з чотирьох цифр.**
- **`CancelPayment` і `RevokeConsent` типово повторюються** і можуть зробити ще
  один запит, щоб прочитати стан. Якщо його не прочитано —
  `ErrOutcomeUnknown` (#587).

#### `jar`

- **`APIError.ErrCode` заповнений і для числового коду**, а неповна відповідь
  — помилка. `ErrNotFound` і новий `ErrRateLimited` перевіряйте через
  `errors.Is` (#172, #486, #594).
- **`ByShortID` приймає лише ідентифікатор**, а не ціле посилання: його дістає
  `ParseShareLink` (#594).
- **`User-Agent` тепер SDK**, див. `installment` (#485).
- **`jar.Client` більше не можна порівнювати через `==`.**

#### `otelmonobank`

- **Успішний спан не має статусу `Ok`, а вид спана — `Client`.** Змініть
  панелі та сповіщення, що рахують спани за цими ознаками (#671).
- **Назви спана й атрибутів — зі стабільної специфікації OpenTelemetry**,
  старих більше немає: замість `http.method` тепер `http.request.method`,
  замість `http.status_code` — `http.response.status_code`. Змініть запити,
  панелі, сповіщення й правила семплювання за таблицею в розділі «Changed»
  (#685).
- **Адреса в спані — без значень запиту**: шаблон маршруту в `url.template`
  і `REDACTED` замість значень в `url.full` (#587, #685).

### Added

#### Спільний клієнт (`monobank`)

- **`NotSent(err)`** — `true`, лише коли запит точно не дійшов до банку: SDK
  відмовив йому сам, він не дочекався черги в лімітері або не вдалося
  зʼєднатися (останнє відомо лише зі стандартним транспортом). Працює з
  помилками всіх пакетів (#601).
- **`MayHaveBeenDone(err)`** — `true`, коли банк міг виконати операцію,
  попри помилку: відповідь загубилася, не встигла чи непридатна, 408 або
  5xx; також коли остання спроба дістала 4xx, а попередня могла виконатися.
  Для читань — `false`. Працює з помилками всіх пакетів, також обгорнутими
  й обʼєднаними через `errors.Join` (#676).
- **`RowError`** — помилка одного рядка списку: `Index` (номер від 0) і
  `Err`. `errors.As` знаходить її, лише коли бракує тільки таких рядків
  (#677).
- **`APIError.RetryAfter`** — пауза, яку просив сервер у `Retry-After` чи
  `X-Rate-Limit-Retry-After-Seconds`, або 0. **`APIError.TraceID`** —
  заголовок `Trace-Id` для звернення до підтримки банку. Методи
  `IsEdgeBlock` та `IsVPNBlocked` впізнають блокування адреси на межі мережі
  банку (403 зі сторінкою замість JSON) і відмову `VPN_BLOCKED` (#600).
- **`WithMaxResponseSize(n)`** — найбільше тіло відповіді, типово 64 МіБ, і
  помилки `ErrResponseTooLarge` та `ErrEmptyResponse`.
- **`WithUserAgentPrefix`** додає частину застосунку перед `User-Agent` SDK:
  `acme/1.2.3 go-monobank-sdk/…`. Непридатне значення дає
  `ErrInvalidUserAgent` на кожному виклику, і нічого не надсилається (#501).

#### `undocumented` (новий пакет)

- **Попередження про незадокументовану поведінку API.** Клієнти й обробники
  вебхуків пишуть у лог (рівень Warn, раз на процес для кожної поведінки)
  про відповідь чи подію, яка не декодується, має невідоме значення enum,
  незадокументований статус або не має потрібного поля. Результати
  викликів і відповіді банку від цього не змінюються (#606).
- **`undocumented.Configure`** налаштовує це для всього процесу:
  `Config.Logger` — куди писати (типово `slog.Default()`), `Config.OnReport`
  передає кожен звіт (`Report`, `Kind`) вашому коду, `Config.Autoreport` —
  згода застосунку надсилати звіти на сервер супровідника SDK, щонайбільше
  20 на годину. Звіт містить лише назви й типи JSON, без значень. Типово
  нічого не надсилається; звіти про вебхуки `business` і колбеки
  `installment` не надсилаються ніколи (#606, #707).
- З `OnReport` або `Autoreport` SDK повідомляє й про поля, яких немає в його
  моделях (`undocumented.NewField`): місце й тип, без назви поля (#606).
- Помилки relay на адресі, яку задав застосунок для `personal`, таких
  попереджень не дають (#715).

#### Обробники вебхуків

- **`Warm(ctx)`** у `webhook.Handler` та `acquiring.WebhookHandler`
  завантажує ключ банку, якщо його ще немає, і повертає помилку. Без
  дедлайну в `ctx` діє межа 10 с.
- **`WaitForHandlers(ctx)`** в усіх обробниках чекає, доки завершаться події,
  що вже обробляються. Викликайте його після `http.Server.Shutdown` (#631).
- **`EventTimeout`** обмежує функцію застосунку (`OnEvent` тощо), 0 означає
  30 с. **`BodyTimeout`** обмежує читання тіла, 0 означає 10 с, відʼємне
  значення вимикає власну межу обробника (#175, #521, #646).
- **Дедуплікація зі сховищем, спільним для реплік.** Крім `Dedup`, обробники
  мають:
  - `DedupContext` (`ContextDeduper`): `Has` і `Add` з контекстом і
    помилкою, для Redis чи SQL;
  - `DedupClaim` (`ClaimDeduper`): `Claim` атомарно бере ключ
    (`ClaimAcquired`, `ClaimDone`, `ClaimBusy`), далі обробник викликає
    `Complete` або `Release`. Лише він не дає двом реплікам виконати одну
    подію паралельно (#175, #188);
  - `DedupToken` (`TokenDeduper`): те саме з токеном, тож сховище не звільнить
    ключ, який уже взяла інша репліка (#605);
  - `NoDedup` вимикає дедуплікацію (#383).

  Більше ніж одне з них — помилка `ErrDedupConflict`. Кожен виклик сховища
  має до 2 с. Збій `Has` чи `Claim` дає 503, збій `Add` після успішного
  `OnEvent` — 200 і `OnError`. Оренда ключа для `DedupClaim` і `DedupToken`
  має бути довшою за `EventTimeout` плюс 4 с (34 с типово), з relay — плюс
  8 с (38 с), і коротшою за 60 с (#631).

#### `webhook`

- **`Options.Relay`** пересилає перевірені події іншим програмам, див.
  `webhook/relay`.
- **`Options.OnUnparsed`** отримує підписану подію, яку SDK не може
  прочитати: `*webhook.Unparsed` із сирим `Body`, причиною `Reason` і
  методами `Message`, `Report`, `IssueURL`. `nil` — відповідь 200, помилка —
  500, і банк доставить подію знову (#195).
- **`Options.OnPayment`** отримує кінцевий стан платежу, створеного в
  `personal` без `callbackUrl` (#604).
- **`Options.OnUnknownEvent`** — те саме, що `OnUnknownType`, але може
  повернути помилку: тоді відповідь 500. Обидві разом —
  `ErrUnknownTypeConflict` (#604).
- **`Options.Accounts`** обмежує події списком рахунків і банок. Решта
  отримує 200 і йде в `OnOtherAccount`, якщо його задано. Порожній список чи
  порожній ідентифікатор — `ErrInvalidAccounts`. Спільні картки й деякі
  банки мають ідентифікатори, яких немає в client-info, тож додавайте їх
  явно (#175).
- **`Options.MaxEventAge`**: подія, старша за цей час, отримує 200 і далі не
  обробляється, а `OnError` отримує `ErrEventTooOld`. Типово вимкнено; з
  `Options.Relay` — 24 год (`DefaultMaxEventAge`).

#### `money`, `currency`

- **`money.FromMajorChecked` і `Money.ScaleChecked`** — те саме, що
  `FromMajor` і `Scale`, але з помилкою, коли результат не вміщується в
  int64 (`ErrOverflow`) або вхід — NaN.
- **`currency.Parse` і `FromAlpha3` знають усі 178 кодів ISO 4217** (раніше
  17) і вилучені від 2017 року: `BYR`, `MRO`, `STD`, `VEF`, `CUC`, `HRK`,
  `SLL`, `ZWL`, `BGN`. `ANG` читається як 532 і друкується як `XCG` (#594).

#### `bank`

- **`Transaction.SetAccountCurrency` і `Transactions.SetAccountCurrency`**
  ставлять валюту рахунку в суми рядків виписки, див. «Changed».
- **`ErrStatementOverflow` і `StatementOverflowError`**: в одній секунді 500
  транзакцій чи більше, і решту прочитати не можна. Поле `Second` — ця
  секунда.
- **`ErrStatementRowsUnreadable`**: частину рядків виписки не вдалося
  прочитати, решта приходить разом із помилкою (#666, #677).
- **`ErrInvalidTimeRange`** — непридатний період виписки (#381).
- **`Account.HasBalance`, `Account.HasCreditLimit` і `Jar.HasBalance`**
  кажуть, чи були ці суми у відповіді. Корпоративне API надсилає їх не з
  усіма правами. Кодування в JSON завжди пише суми, тож після повторного
  розбору `Account.HasBalance` і `HasCreditLimit` — `true` (#593).
- **`ClientInfo.IsAdult`** (`*bool`) — ознака повноліття, лише з правом `A`.
  `nil` означає, що права немає; `false` — менше 18 або дата народження
  невідома.
- **`Rates.Pair`** знаходить рядок курсу пари (#593).
- **Типи рахунків `Rebuilding`, `ATB` і `MadeInUkraine`** (#203).

#### `auth`

- **`NewCorpAuthMaker` приймає ключ у форматі PKCS#8** (`PRIVATE KEY`, його
  пише `openssl genpkey`), а не лише SEC1 (#424, #462).
- **Константи прав** `PermAccountList` (`S`), `PermFOPList` (`F`), `PermJar`
  (`j`), `PermAdult` (`A`) і `PermMonoID` (`d`) (#319).
- **`ErrInvalidToken`**: токен має пробіл чи перенос рядка на краях або
  символ, який не можна надіслати в заголовку (#600).

#### `personal`

- **Платежі з особистої картки: `CreatePayment`, `PaymentStatus`,
  `CancelPayment`** (#249, #593). `CreatePayment` і `CancelPayment`
  надсилаються один раз. `CreatePayment` після тайм-ауту, 5xx чи нечитної
  відповіді можна повторити з тим самим `ExternalID`. До надсилання
  перевіряються:
  - сума (`ErrInvalidPaymentAmount`) і `ExternalID` до 50 символів
    (`ErrInvalidExternalID`);
  - отримувач (`ErrInvalidReceiver`): реквізити лише одного виду, IBAN, код,
    картка чи телефон у форматах специфікації;
  - призначення, 3–420 символів (`ErrInvalidPurpose`);
  - `CallbackURL` (`ErrInvalidCallback`, `ErrInsecureCallback`).

  `PaymentCreateRequest.Account` вибирає рахунок списання; без нього вибирає
  банк.
- **`DeleteWebHook`** вимикає вебхук (#380).
- **`SetWebHookWithFilter`** реєструє вебхук на relay разом із фільтром подій
  (наприклад, `relay.Filter`, перетворений на JSON). Сам банк фільтра не
  знає (#404).

#### `corporate`

- **`BankRequestHandler`** (`NewBankRequestHandler`) приймає події
  корпоративного вебхука: перевіряє `X-Key-Id` і `X-Sign`, дедуплікує за
  `statementItem.id` і передає сире тіло в `OnRequest`. Порожній POST,
  яким банк перевіряє адресу, отримує 200. `Accounts` обмежує події
  рахунками. Для власного сервера є `VerifyBankSignature` (#175, #604).
- **`SignatureCallbackHandler`** (`NewSignatureCallbackHandler`) приймає
  сповіщення monoКЕП на `callbackUrl` і передає в `OnRequestID` лише
  неперевірений `requestId`: специфікація не згадує підпису цих сповіщень.
  Стан власних запитів читайте через `SignatureStatus`. Сповіщення може не
  надійти, тож опитуйте стан і без нього (#321).
- **`AuthWithOptions`** — запит доступу з `AuthOptions`: `SendIDs` для права
  `j`, `DisableDeeplink`, щоб клієнт не повертався до застосунку компанії
  (#164).
- **`CheckAuthStatus`** — `CheckAuth`, що повертає тіло відповіді: до коли діє
  доступ (`ValidUntil`) і чи клієнту запропоновано його продовжити
  (`ProlongStatus`). Якщо ці поля не вдалося прочитати —
  `ErrAccessStatusUnreadable` (#666).
- **`AuthReasonOf`** називає причину 401 для `X-Request-Id`: очікує, відхилено,
  прострочено, строк доступу минув, немає права. **`KeyReasonOf`** — причину
  403 щодо ключа (#596).
- **`Grants` і `GrantsIter`** читають чинні доступи компанії. `GrantsIter`
  іде по сторінках і тримається 10 запитів на хвилину. `ExpiresAt`,
  що дорівнює `nil`, — безстроковий доступ; дату, яку не вдалося прочитати,
  видно в `ExpiresAtText` (#596, #625). **`RevokeGrant`** відкликає доступ і
  надсилається один раз (#164).
- **`MonoID`** читає дані клієнта для права `d`. Без жодного поля monoID —
  `ErrNoMonoIDData`: перевірте права доступу (#596).
- **Профіль компанії (#164):** `UpdateCompany` змінює контакти, логотип (до
  100 КіБ, `MaxUpdateLogoBytes`) і права, `Rename` і `RenameCancel` подають і
  скасовують зміну назви, `RegistrationCancel` скасовує заявку. Останні три
  надсилаються один раз. `UpdateCompanyRequest.Permissions` — повний бажаний
  набір прав; щоб лишити їх як є, не задавайте поля. `Rename` і
  `RenameCancel` перевіряють стан заявки у відповіді й повертають помилку
  разом із результатом (#666, #695).
- **`Settings` має всі 16 полів профілю**, зокрема контакти, статус заявки,
  запити на зміну прав і назви. `HasPermission` каже, чи було у відповіді
  поле `permission`; `CanRename`, що дорівнює `nil`, — банк прапорця не
  надіслав (#164, #666).
- **Усі стани заявки** (`RegistrationDraft` … `RegistrationCanceled`,
  `RegistrationFailed`) і `RegistrationState.IsTerminal()`, який каже, коли
  зупинити опитування.
- **monoКЕП:** `SignatureStatusResponse.IsSigned` (кожен підписант має `tin`
  і `signature`) та `IsFinished`, `SignatureCreateRequest.RedirectURL`,
  константи `DocType*` (#596, #695).
- **`DeleteWebHook`** вимикає вебхук (#380).

#### `acquiring`

- **`CancelInvoicePartial` і `FinalizeInvoicePartial`** — часткове повернення
  і часткове списання холду з обовʼязковою сумою: 0 чи відʼємна —
  `ErrInvalidAmount`, а не повне повернення.
- **Тестовий режим `WithMode(ModeTest)`** для тестового токена з
  https://api.monobank.ua/: клієнт відмовляє (`ErrTestMode`) викликам зі
  спліт-отримувачами й `Receipt`, які з таким токеном ідуть не так.
  `WithSplitOnTestToken()` дозволяє спліт. Режим повертає `Client.Mode()`.
- **Підпис замовлення для кнопки monopay (#306).** `SignMonoPayOrder` підписує
  JSON замовлення ключем P-256 і повертає `MonoPaySignedOrder` для
  `window.MonoPay.init`; `ParseMonoPayPrivateKey` читає ключ із PEM. Помилки:
  `ErrInvalidMonoPayKey`, `ErrInvalidMonoPayPayload`,
  `ErrInvalidMonoPayRequestID`. На живому банку підпис не перевірено (#364,
  #369).
- **`WebhookHandlerOptions.OnUnparsed`** отримує підписаний стан, який SDK не
  може прочитати (`UnparsedWebhook`). Без нього відповідь 400 і
  `ErrWebhookUnparsed` в `OnError` (#604).
- **`ClassifyChargeWithPaid`** враховує кількість успішних списань;
  `HealthAwaitingFirstPayment` — підписка активна, але оплат ще не було
  (#515).
- **`LocalPayment.Refunded`**, `Mismatch.LocalRefunded` і
  `Mismatch.RemoteRefunded` — сума повернень для звірки виписки.
- **Дати як `time.Time`**: `ExpiresAtTime` ключів monopay,
  `CreateTimeParsed` і `ModifyTimeParsed` скасування POS, `StartDateTime`,
  `EndDateTime`, `NextChargeDateTime`, `CreatedTime` підписок,
  `ChargedAtTime` списання (#426).
- `PaymentDirectResponse.ErrCode` — код невдалої оплати (#633);
  `FiscalCheck.SplitReceiverID` — отримувач розщепленого платежу (#303);
  константи `POSLanguage*` і `QRAmount*` (#603).

#### `business`

- **`NewWebhookHandler`** приймає платіжні вебхуки corp-api: перевіряє токен,
  час і підпис та відсіює повтори. `OnEvent` отримує `WebhookEvent` (сума —
  `WebhookPayment.AmountMoney`), `OnUnparsed` — подію, яку SDK не може
  прочитати. Секретів підпису може бути кілька на час заміни (#276).
- **`NewTokenHandler`** — готова адреса видачі токенів (`TokenURL`) для цих
  вебхуків. Токен діє 10 хвилин і чинний у всіх екземплярах із тим самим
  `TokenSecret` (від 32 байтів). Метод `Tokens` передайте в
  `WebhookHandlerOptions.Tokens`. Після заміни секрету тримайте стару пару
  щонайменше 30 хвилин (#296).
- **`SaveWebhook`** створює або замінює налаштування цього вебхука (#164).
- **`SearchSalaryRegistryRecipients`** шукає виплати одержувача за ІПН чи
  документом у зарплатній відомості; повторюється, як читання (#164, #507).
- **`Account.BalanceMoneyChecked` і `BalancePoint.MoneyChecked`** переводять
  баланс у мінорні одиниці без округлення або повертають помилку, зокрема
  `ErrUnknownCurrency`.
- **`ErrInvalidRequest`** — запит поза межами специфікації;
  **`ErrOutcomeUnknown`** — запит могла вже виконати попередня спроба;
  `ErrStatementOrder`, `ErrStatementOverflow`, `StatementOverflowError` і
  `StatementMaxLimit` (500) — для `StatementAll` (#299).
- **Константи `ErrCode*`** для кодів помилок `SaveWebhook` і
  `SearchSalaryRegistryRecipients` (#318, #354).

#### `installment`

- **`NewCallbackHandler`** — готовий `http.Handler` для колбеків: перевіряє
  підпис, дедуплікує за `order_id|state|order_sub_state` і передає
  `*OrderStateInfo` в `OnEvent`. Перед дією читайте стан через
  `OrderState` (#191, #198).
- **`WithRetry`** змінює або вимикає повтори викликів, що лише читають;
  `APIError` має поля `RetryAfter` і `Route` (#583).
- **`OrderStateInfo.IsPaid`** — чи покупка відбулася (`SUCCESS` з `ACTIVE` або
  `DONE`; самого `SUCCESS` замало, його має й повернуте замовлення).
  `IsWaitingForStoreConfirm` — замовлення чекає на підтвердження магазину
  (#582, #672).
- **`ExtractPDF`** дістає PDF із гарантійного листа, підписаного контейнером
  CMS (`.p7s`). Підпису не перевіряє.
- **`ErrIncompleteResponse`** — статус очікуваний, але результату з відповіді
  не отримати; **`ErrResponseTooLarge`** — відповідь довша за межу.
- **`WithUserAgentPrefix`**, як у спільному клієнті, також у `jar` (#485,
  #501).
- `APIError` (також у `jar`) відповідає `monobank.ErrUnauthorized`,
  `ErrForbidden`, `ErrNotFound` і `ErrTooManyRequests` за статусом (#672).

#### `openbanking`

- **`NewMTLS(cfg, opts...)`** — клієнт із QWAC-сертифікатом; без сертифіката
  чи ключа одразу повертає `ErrNoClientCert`. **`NewSandbox`** — клієнт для
  заявок на тестовий сертифікат (#590).
- **`TransactionsAll`** — ітератор за всіма сторінками виписки; повторений
  курсор — `ErrRepeatedPage` (#590).
- **`AccountReport.Pending`** — непроведені рядки виписки. Назву списку взято
  зі стандарту Berlin Group; на живому банку не перевірено (#400).
- **`TransactionStatus.IsFinal` та `IsDebited`, `SCAStatus.IsFinal`,
  `ConsentStatus.IsValid` та `IsFinal`** кажуть, коли припинити опитування і
  чи списано кошти (#427, #590).
- `SCAApproach` і `Location` у відповідях на створення; `Amount.Money` — точна
  сума в `money.Money` або `false` (#590).
- Помилки: `ErrInvalidRequest`, `AcceptedError`, `ErrUnreadablePageLink`,
  `ErrUnreadableRow`, `ErrOutcomeUnknown` (#427, #587, #589, #672).

#### `jar`

- **`PayLink(jarID, amount, comment)`** будує посилання на банку з підставленими
  сумою й коментарем, без запиту до банку. Параметри посилання банк не
  документує. Банка — для зборів; приймати на неї оплату за товари чи послуги
  неофіційно, і це регулює НБУ (#173).
- **`ParseShareLink`** дістає короткий id з посилання на банку, інакше
  `ErrInvalidShareLink` (#594).
- **`ErrRateLimited`** — банк відповів 429 або кодом `TMR` (#172).
- **`WithRetry`** змінює або вимикає повтори обох пошуків (#395, #410).
- **Нові поля** `Info.Description`, `Closed`, `HasClosed` і
  `SendInfo.OwnerName`, `Currency`, `HasJarAmount` (#594).

#### `webhook/relay` (новий пакет)

Банк тримає одну адресу вебхука на токен. Relay пересилає події, які перевірив
`webhook.Handler`, кільком програмам. Протокол `relay/1` спільний із
monobank-rs.

- **Підключення:** `relay.New(relay.Options{…})` і
  `webhook.Options.Relay`. Ціль (`Target`) отримує тіло й підпис банку без
  змін і сама перевіряє підпис; відповідь банку не чекає на цілі.
- **Чиї події:** рахунки й банки власника (`Options.Owner` читає client-info
  не частіше ніж раз на хвилину), список `Accounts` або всі (`AnyAccount`).
  Хоч одне з них обовʼязкове. Про подію, рахунок якої не вдалося
  визначити вчасно, повідомляє `OnError` (#669, #683).
- **Фільтр `relay.Filter`:** рахунки, напрям, межі суми, валюти, MCC, категорії,
  `hold`; у коді ще `Target.Match`. Помилка у фільтрі — відмова, а не ширший
  фільтр. Події, які SDK не може прочитати, теж пересилаються, якщо фільтр
  не перевіряє пошкодженого поля.
- **Доставка:** 2xx — доставлено; після помилки мережі, 408, 429 і 5xx —
  повтори через 60 і 600 с; до 4 доставок одночасно й 1024 у черзі на ціль.
  Черга — в памʼяті. Після помилки `OnEvent` повтор банку не пересилається
  вдруге; щоб це діяло й після перезапуску, задайте `Options.Record`. `Has`
  сховища має до 2 с, а разом із перевіркою дедуплікатора — до 4 с від
  приходу події (#391, #398, #631, #705).
- **HTTP API (`Options.API`, `Relay.APIHandler`)** з relay-ключами,
  admin-секретом (`NewSecret`) і, за бажанням, токеном власника рахунку
  (`AccountCheck`). Програма з `personal.Client`, спрямованим на relay,
  ставить свій вебхук так само, як у банку. Ключі в коді: `IssueKey`,
  `Keys`, `UpdateKey`, `RevokeKey`. Ціль, що не приймає подій довше за
  `APIOptions.FailureTTL` (типово доба, щонайменше три різні події),
  видаляється; ціль на паузі — ні. Таблиця відповідей — у документації
  пакета (#182, #183, #279, #280, #575, #669, #683).
- **Програма може сама забирати події**: `GET /relay/v1/events/next` з
  курсором. Події чекають у памʼяті: до 1024 на ключ і до
  `APIOptions.MaxPullBytes` (64 МіБ) разом. `webhook.NewHandler` відхиляє
  relay, у якого ця межа менша за `MaxBodyBytes` обробника (#461, #699).
- **`AdoptExisting`** додає наявний вебхук банку як ціль і ставить relay на
  його місце; `BankWebhookPointsHere` перевіряє, чи банк надсилає події на
  relay. Якщо невідомо, чи банк змінив адресу, помилка каже про це, ціль
  лишається, а `monobank.MayHaveBeenDone` — `true` (#438, #450, #702).
- **Файл стану `APIOptions.StateFile`** містить повні адреси цілей: зберігайте
  його як секрет. Каталог має існувати. Файлом володіє один relay:
  `New` блокує `<StateFile>.lock`, чекає до 30 с і повертає
  `ErrStateFileInUse`. Під час оновлення спершу зупиняйте старий процес, тоді
  запускайте новий (#708, #712, #718).
- **Зупинка:** `Relay.Shutdown(ctx)` перед `http.Server.Shutdown`: нові події
  отримують 503, а черга доставляється до дедлайну. Приклад —
  `examples/relay-charity`.

#### `laravelmonobank` (новий модуль)

- **Пакет для [Laravel Go](https://github.com/laravel/go-framework)**, окремий
  модуль `github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank`: Go 1.27,
  Laravel Go v0.7.0. `laravelmonobank.New()` у `laravel.Options.Packages`
  створює клієнти зі змінних `MONOBANK_*`, перевіряє їх на старті й
  відповідає 502, коли відповідь банку непридатна (#671).
- **Маршрути вебхуків** personal і еквайрингу — на адресах із секретом
  (`MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET`,
  `MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET`); шлях для реєстрації дають
  `PersonalWebhookPath` і `AcquiringWebhookPath`, а при друку секрет
  приховано. `POST /webhooks/monobank/installment` і
  `POST /webhooks/monobank/business` вмикаються, коли задано їхній `OnEvent`
  (#193, #297).
- **`Monobank.WaitForHandlers(ctx)`** — для застосунку за власним
  `http.Server`. Під сервером Laravel задайте `SERVER_SHUTDOWN_TIMEOUT=45`
  (#638).

#### `monobanktest`

- `NewPersonalWebhookSigner` і `NewBusinessWebhookSigner` підписують тестові
  вебхуки так, як банк; ключ віддає `Server.WithPersonalWebhookKey`.
  `BusinessTokenRequest` будує запит до адреси видачі токенів (#276, #296,
  #670).
- `CaptureReports` передає тесту звіти про незадокументовану поведінку (#606).
- `Server.WithPaymentCreate`, `WithPaymentStatus`, `WithPaymentCancel` і
  `WithClientInfoWithoutBalances` (#249).

#### Інше

- **[Agent Skill для Go](skills/monobank/SKILL.md)**: поради щодо інтеграції
  SDK і приклади з тестами, архів `monobank-skill.zip` у релізах (#76).

### Changed

#### Спільний клієнт (`monobank`)

- **Увага: типові повтори.** `GET`, `HEAD`, `PUT`, `DELETE`, `OPTIONS`, а
  також `POST` і `PATCH` із заголовком `Idempotency-Key` клієнт повторює
  сам: 3 спроби разом із першою, базова пауза 500 мс, щонайбільше 30 с на
  паузу. Раніше без `WithRetry` запит ішов один раз (#382).
  - Привід для повтору — 429 і 5xx, крім 501 і 505 (#690).
  - Після розриву зʼєднання, тайм-ауту спроби чи обірваної відповіді
    повторюються `GET`, `HEAD`, `OPTIONS`, запити з `Idempotency-Key`, а з
    видалень — ті, що названі нижче в `business` та `openbanking` (#587).
  - Якщо зʼєднатися не вдалося зовсім, повторюється будь-який запит, також
    запис без ключа; для записів — лише зі стандартним транспортом (#587).
  - `WithRetry(1, 0, 0)` вимикає повтори, `WithRetry(0, …)` дає 3 спроби, а
    не 4.
  - Якщо `Retry-After` довший за `maxDelay` або пауза не вміщується в
    дедлайн контексту, помилка приходить одразу, з паузою в
    `APIError.RetryAfter`. Помилка дедлайну містить і останню відповідь
    банку. `Retry-After: 0` дає паузу 50 мс.
  - Виклик, що закінчується помилкою, триває довше: зазвичай до 1,5 с, а з
    лімітером «1 запит на хвилину» — до 2–3 хвилин.
- **Увага: `WithUnsafeRetries` не діє на виклики, що рухають гроші.** Вони
  надсилаються один раз: в `acquiring` — `CreateInvoice`, `CancelInvoice`,
  `FinalizeInvoice`, `RemoveInvoice`, `PaymentDirect`, `SyncPayment`,
  `WalletPayment`, `POSTransactionCancel`,
  `POSTransactionCancelWithResponse`, `QRResetAmount`, `SubscriptionCreate`,
  `SubscriptionEdit`, `SubscriptionRemove`; в `openbanking` —
  `CreatePayment`, `StartPaymentAuthorisation`. Після 429 чи 5xx перевірте
  стан операції, перш ніж повторювати. Те саме для методів, чий godoc каже,
  що запит надсилається один раз (#577).
- **Увага: помилка запису каже, що операція могла виконатися** — після
  втраченої чи непридатної відповіді, 408 і 5xx, а також після 4xx, якщо
  попередня спроба того самого виклику могла виконатися. `*APIError` і
  `*url.Error` тоді всередині обгортки: діставайте їх через `errors.As`.
  Виклик з `Idempotency-Key` повторюйте з тим самим ключем (#587, #633).
- Запис, зокрема видалення, повторюють лише власні повтори SDK, і кожна спроба
  порахована (#665).
- **Увага: `errCode`, `errorCode` або `errorDescription` у відповіді 2xx —
  помилка** `*APIError` з цим кодом чи текстом, навіть якщо решта полів на
  місці (в `installment` — `ErrIncompleteResponse`). `null`, порожній рядок,
  `false` і порожні список чи обʼєкт помилкою не є. Винятки — методи
  `acquiring`, названі нижче (лише `errCode`). Якщо поруч є ідентифікатор
  створеного, результат приходить разом із помилкою. `Client.Do` з вашим
  типом дає таку помилку, лише коли тип не може показати це поле (#633,
  #663).
- **Увага: порожнє тіло, `null` і зайві дані після JSON — помилка.** Для
  перших двох — `ErrEmptyResponse`. Раніше порожнє тіло давало структуру з
  нульовими полями без помилки (#600).
- **Увага: поле, яке SDK читає і яке прийшло двічі в одному обʼєкті, —
  помилка** з назвою поля, без значень. Регістр літер не має значення. У
  списку це втрачений рядок, решта приходить (#677).
- **Увага: одне правило для нечитних рядків списку.** Метод повертає
  прочитані рядки разом із помилкою, у якій `errors.As` знаходить
  `*RowError`. Ітератор віддає `RowError` окремо й іде далі; будь-яка інша
  помилка — кінець обходу, крім `StatementOverflowError` у
  `business.StatementAll`. Не переносьте позначку «прочитано до» за такий
  рядок (#677).
- **Увага: текст запиту не в UTF-8 — помилка**, і нічого не надсилається.
  Перевіряється тіло на будь-якій глибині, шлях і параметри; помилка називає
  поле (#662).
- **Увага: базова адреса зберігає свій шлях.**
  `WithBaseURL("https://proxy.example/mono")` надсилає запит на
  `https://proxy.example/mono/personal/client-info`. Підпис `corporate`
  покриває шлях без цього префікса.
- **Увага: базова адреса без схеми чи хоста, з логіном, query, fragment або
  непридатним портом — `ErrInvalidURL`**; порожній токен —
  `auth.ErrEmptyToken`. Логін до власного проксі задавайте через
  `WithRequestHook` і `r.SetBasicAuth`. Адреса запиту для `Client.Do` — лише
  шлях (#600).
- **Увага: клієнт не йде за перенаправленнями**: відповідь 3xx — `APIError`.
  Переданий `*http.Client` копіюється і сам не змінюється. Так само в
  `installment` та `jar`.
- **Вбудований HTTP-клієнт має тайм-аут 60 с на кожну спробу** і 10 с на
  зʼєднання. Клієнт із `WithHTTPClient` чи `WithHTTPDoer` зберігає свій.
- **Відповідь довша за 64 МіБ — помилка `ErrResponseTooLarge`** (див.
  `WithMaxResponseSize`); з тіла помилки читаються перші 64 КіБ.
- **Увага: текст `APIError`** — статус, метод, шаблон маршруту, код і опис від
  банку, без тіла. `%#v`, `slog` і `encoding/json` показують те саме.
  Повна адреса — в полі `URL`, тіло — в `Body`. Помилка декодування називає
  поле, а не його значення; помилки транспорту, журнал рівня Debug і спани
  показують шаблон `/personal/statement/{account}/{from}/{to}` без query.
  Текст банку екрановано, щоб він лишався в одному рядку і читався в логах
  (#587, #600, #671). Власний тип помилки транспорту, текст якого містить
  адресу запиту, замінюється копією з шаблоном, тож `errors.As` до нього не
  доходить.
- **`APIError.ErrorCode` читає й `errCode`, `ErrorDescription` — також
  `errText` і `message`.** Непорожній `ErrorCode` більше не означає, що
  помилка прийшла від corp-api. Код має щонайбільше 512 символів, число
  лишається текстом, яким його записано (#377, #429, #441, #600, #663).
- **Увага: кожна спроба має власний запит.** Зміни з `WithRequestHook` не
  переходять у наступну спробу, а `Client.Do` не змінює переданий запит, лише
  закриває його тіло (#665).
- **Увага: помилка транспорту в `WithResponseHook` — обгортка** з методом
  `Request() *http.Request`: запит тієї спроби. Замість `err.(*url.Error)`
  використовуйте `errors.As`.
- **Увага: `Limiter` обслуговує виклики в порядку черги й одразу відмовляє**
  тому, чия черга не дійде до дедлайну контексту. Помилка відповідає
  `context.DeadlineExceeded`, хоч `ctx.Err()` ще `nil` (#601).
- **Увага: `KeyedLimiter` має типові ключі.** Усі виписки `personal` мають
  спільну чергу, кожен маршрут платежів — свою, виклики `openbanking` щодо
  рахунків — чергу на кожну згоду; решта — порожній ключ. Явний
  `WithLimiterKey` має пріоритет (#453, #590).
- **Увага: `WithUserAgent`** ігнорує значення із самих пробілів, а значення з
  керівним символом, крім табуляції, дає `ErrInvalidUserAgent` на кожному
  виклику (#501).
- **Увага: `fmt` друкує типи з токенами, ключами й персональними даними
  замаскованими**, з будь-яким дієсловом і так само, як `slog`. У масках від
  імені видно першу літеру й `***`, від адреси — схему, хост і порт, а замість
  ідентифікатора рахунку й `clientId` — `***`. JSON
  запитів і відповідей не змінився (#449, #463, #464, #503, #504, #505, #523,
  #671).
- Текст помилок показує базову адресу без логіна й пароля.
- `Accept: application/json` надсилається завжди, `Content-Type` — лише з
  тілом (#600).
- Дата в `Retry-After` відлічується від `Date` тієї самої відповіді (#665).
- Документація: за відповіддю підтримки банку ліміт виписок рахується на токен,
  а не на рахунок. Беріть для них один `Limiter` на токен (#311).

#### Обробники вебхуків (`webhook`, `acquiring`)

- **Увага: дедуплікація типово ввімкнена.** Повторна доставка отримує 200 без
  `OnEvent`. Ключі живуть у памʼяті процесу: `MemoryDeduper` памʼятає
  100 000 ключів (раніше 1024), це приблизно 13–25 МБ. Якщо він забув ключ,
  використаний менш ніж 11 хвилин тому (`webhook`) чи 20 хвилин
  (`acquiring`), `OnError` отримає помилку (#383, #605).
- **Увага: ключ банку завантажується на першому POST, якому він потрібен**, а
  не в конструкторі; `ctx` конструктора не використовується, `KeyID()` до
  завантаження повертає `""`. Щоб сервер, як і раніше, не стартував без
  ключа:

  ```go
  h, err := webhook.NewHandler(ctx, opts)
  if err != nil {
      return err
  }
  if err := h.Warm(ctx); err != nil {
      return err
  }
  ```

  Доставка чекає на ключ до 3 с від свого приходу, далі отримує 503, а
  розпочатий запит ключа триває. Новий запит ключа — через 30 с після
  успішного й через 5 с після невдалого. Запит ключа не займає місця в
  лімітері клієнта (#586, #605).
- **Увага: контекст `OnEvent` не скасовується разом із запитом банку**, а
  діє `EventTimeout`, типово 30 с (#175, #188).
- **Увага: інші статуси відповідей** (#605, #699):
  - спершу перевіряється заголовок підпису, потім читається тіло: без
    придатного заголовка — 401 за будь-якого тіла;
  - 401 на хибний підпис — лише коли його перевірено ключем, отриманим
    недавно; одразу після запиту ключа, зокрема після `Warm`, — 503;
  - обірване тіло й перевищений `BodyTimeout` — 408, завелике тіло — 413;
  - кожна відповідь 405 має `Allow`; `acquiring` відповідає 405 на `GET`,
    `webhook` — 200 на `HEAD`.

  Відповідь, дана до читання тіла, закриває зʼєднання.
- **Увага: подія без обовʼязкових полів іде в `OnUnparsed`**, а не в
  `OnEvent`: у `webhook` — без `id`, `time`, `amount` чи `currencyCode` (з
  `Accounts` і без рахунку), в `acquiring` — без `invoiceId`, `status`,
  `amount` чи `ccy`. Так само подія з ключем, повтореним у будь-якому обʼєкті,
  і з кодом валюти поза 1–999 (#604, #656, #690).
- Одночасні доставки однієї події в межах процесу виконуються по черзі.
- **`OnError` отримує кожен відхилений POST**: без підпису, з хибним
  підписом, із завеликим тілом. Паніка в `OnError` не змінює відповіді банку
  (#605).

#### `webhook`

- **Увага: 200 замість 400 на підписану подію, яку `webhook.Parse` не
  розбирає.** Після трьох невдалих доставок поспіль банк вимикає персональний
  вебхук; тепер такі події його не вимикають. Без `OnUnparsed` помилку з
  `ErrUnparsed` отримує `OnError` (#195, #508).
- Порожній POST отримує 200 до перевірки підпису: так банк перевіряє адресу
  корпоративного вебхука (#204).
- Подія невідомого типу проходить дедуплікатор, а без `OnUnknownType` та
  `OnUnknownEvent` `OnError` отримує `ErrUnknownType` (#604).

#### `money`, `currency`, `mcc`

- **Увага: кількість знаків після коми за ISO 4217 для 19 валют**, де SDK
  рахував 2:
  - 0 знаків: BIF, CLP, DJF, GNF, ISK, KMF, PYG, RWF, UGX, UYI, VND, VUV, XAF,
    XOF, XPF;
  - 3 знаки: IQD, LYD;
  - 4 знаки: CLF, UYW.

  Це змінює `Money.String`, `Money.Major`, `FromMajor`, `ParseMajor`,
  `bank.Rates.Convert` і перерахунок сум у `business`: `operationAmount`
  150000 у VND — це 150000 донгів, а не 1500.
- **Увага: `currency.Code.String()` і `Money.String()` мають літерний код для
  всіх валют ISO 4217**, а не лише для 17, і для вилучених, як-от `HRK`
  (#594).
- **Увага: код валюти — від 1 до 999.** `currency.Parse` відмовляє `"1000"` і
  `"+980"`. Нечитний код у відповіді — помилка рядка чи виклику, а 0 означає
  «валюти нема» (#690).
- `money.ParseMajor` приймає зайві нулі в кінці дробової частини: `"1.500"` у
  гривнях — це 1.50 (#594).
- **Увага: інші категорії MCC (#261):** 7210–7299 і 7600–7699 —
  `CategoryContracted`, 7300–7399 і 8100–8199 — `CategoryProfessional`,
  7500–7599 — `CategoryTransport`, 5295 — `CategoryRetail`.

#### `bank`

- **Увага: валюта сум у `bank.Transaction`.** `currencyCode` у рядку —
  валюта операції, а `amount` і `balance` — у валюті рахунку, якої в рядку
  немає. Тому `Amount`, `Balance`, `CashbackAmount` і `CommissionRate`
  отримують `currencyCode` лише тоді, коли `amount == operationAmount` і не
  0; інакше їхній `Code` — 0. `OperationAmount` отримує його завжди. Раніше
  оплата 1000 JPY з гривневої картки мала `Amount` −27660 JPY.

  Без валюти лишаються й деякі гривневі рядки, наприклад з комісією:
  `Money.Add` з гривнею тоді повертає помилку, а `Rates.Convert` —
  `ErrNoRate`. Ставте валюту рахунку після кожного отримання чи розбору
  рядків, зокрема з власного JSON і у вебхуку:

  ```go
  txs.SetAccountCurrency(acc.Currency) // або tx.SetAccountCurrency(...)
  ```
- **Увага: `Rates.Convert`** повертає суму в мінорних одиницях цільової
  валюти: 1000 JPY за курсом 0.2766 — це 27660 копійок, а не 277. Курс
  застосовується як десяткове число, половина округлюється від нуля. Без
  курсу пари рахує через гривню; це оцінка, а не курс банку (#593).
- **Увага: `DrainWindow`** повертає `ErrInvalidTimeRange` для `to` раніше за
  `from` і для `from`, не пізнішого за 1970-01-01 (#392, #666).
- `ServerKey.ServerTime` без часу у відповіді — нульовий `time.Time` (#593).

#### `personal`, `corporate`

- **Увага: `TransactionsRange` і `TransactionsRangeIter` ідуть від найновіших
  транзакцій до найстаріших** через усі вікна. Після помилки бракує лише
  транзакцій із часом останньої отриманої чи старіших: повторіть виклик із
  тим самим `from` і `to`, що дорівнює цьому часу (в `personal` не раніше ніж
  за 60 с), а повтори відкиньте. 400 `Value field 'to' out of bounds` після
  отриманих рядків може означати початок історії рахунку (#381).
- **Увага: період виписки перевіряється до запиту.** `to` раніше за `from`,
  `from` у майбутньому чи не пізніший за 1970-01-01, а в `Transactions` також
  період, довший за 2 682 000 с, — `bank.ErrInvalidTimeRange`. `to`, що
  випереджає годинник клієнта більш ніж на годину, обрізається до цієї
  години (#381, #593, #666).
- `to`, що дорівнює `from` з точністю до секунди, повертає транзакції цієї
  секунди, а не порожній результат.
- **Увага: `SetWebHook` перевіряє адресу.** Потрібен `https`; `http` — лише
  для localhost і loopback (`ErrInsecureWebHook`). Логін, фрагмент, пробіли,
  `\`, невидимі символи в хості й сегменти `.` та `..` у шляху — це
  `ErrInvalidWebHook`. Незвичне імʼя хоста можна задати у формі `xn--`.
  Порожня адреса теж помилка: для вимкнення є `DeleteWebHook` (#380, #593,
  #620, #635). Тіло відповіді 200, що не є JSON, — помилка, яка каже, що
  операція могла виконатися (#666).
- **Увага: порожній `accountID` — `ErrEmptyID`** до запиту (#401, #524).
- **Увага: неповні відповіді — помилка**, що відповідає
  `monobank.ErrEmptyResponse`: `null` замість виписки, дані клієнта без
  `clientId` (лише `personal`), ключ банку без `serverKeyId`. У тестах із
  `monobanktest.Server.WithClientInfo` задайте `ID` (#593).
- `personal`: пауза між запитами діапазонної виписки рахується від кінця
  попереднього виклику (#382).

#### `corporate`, `auth`

- **Увага: `IsAuthPending` — `true` лише для 401 про ще не підтверджений
  запит.** Відмова, прострочений запит і завершений строк доступу очікуванням
  більше не вважаються.
- **Увага: `CheckAuth` повертає `nil` лише для порожнього обʼєкта JSON або
  обʼєкта з `validUntil` чи `prolongStatus`**; будь-яке інше тіло відповіді
  200 — помилка (#666).
- **Увага: `Auth` перевіряє права й адресу колбека.** Порожнє право, не
  латинська літера, `i` разом з іншими і `j` — `ErrInvalidPermissions`;
  повтор літери надсилається один раз. `X-Callback` без хоста, з пробілами,
  логіном, фрагментом чи символами не з ASCII — `ErrInvalidCallback` (#379,
  #596).
- **Увага: `Register`** (#353, #428, #596):
  - логотип — PNG чи JPEG до 200 КіБ: `ErrLogoTooLarge`, `ErrLogoWrongType`;
  - `name` до 200 символів, `description` до 94, `contactPerson` до 100,
    `phone` із 10 чи 12 цифр: `ErrInvalidRegistration`;
  - відповідь 200 зі статусом `FAILED` — `ErrRegistrationFailed`;
  - ключ у заявці має бути тим, яким підписує клієнт
    (`ErrPublicKeyMismatch`); без нього SDK підставляє цей ключ. Так само в
    `RegistrationStatus`. `X-Key-Id` у цих запитах не надсилається.

  Збережена заявка має статус `Draft`: її треба завершити в кабінеті
  https://api.monobank.ua/.
- **Увага: `SignatureCreate` перевіряє запит** (`ErrInvalidSignatureRequest`):
  від 1 до 10 документів, у кожного `Name`, `Type`, `HashType` і
  шістнадцятковий `Hash`; `CallbackURL` — `https`, `http` поза localhost лише
  з `AllowInsecureCallback(true)` (#596).
- **Увага: `requestID` порожній, із пробілами на краях чи з керівними
  символами — `ErrEmptyID`** в усіх викликах (#596).
- **Увага: `Auth`, `Register`, `SignatureCreate` і `SignatureCancel`
  надсилаються один раз**, також із `WithUnsafeRetries`.
  `RegistrationStatus` повторюється, як читання (#596).
- **Увага: неповна відповідь — помилка**: без `id` у `GetSettings`,
  `permissions` у `ClientInfo`, `status` у `RegistrationStatus`, `requestId`
  чи статусу документа в `SignatureStatus`. `SignatureStatus` з іншим
  ідентифікатором, ніж у запиті, — теж (#596, #666).
- **Увага: `corporate.New` не приймає `*auth.CorpAuthMaker`, що дорівнює
  `nil`** (`ErrEmptyAuthMaker`) (#666).
- Тексти `ErrNilRequest`, `ErrEmptyAuthMaker`, `ErrLogoTooLarge` та
  `ErrInvalidCallback` змінилися; порівнюйте через `errors.Is`.
- **Увага: `auth.NewCorpAuthMaker` суворіше читає ключ.** Помилка відповідає
  `ErrDecodePrivateKey`, каже, що не так, і порівнюється через `errors.Is`.
  Відхиляються:
  - ключ не на secp256k1, нульовий або з відкритим ключем, що не
    відповідає приватному;
  - незашифрований ключ, у PEM якого лишилися рядки `Proc-Type` і `DEK-Info`:
    приберіть їх. Для зашифрованого текст помилки містить команду для
    розшифрування (#434);
  - кілька приватних ключів в одному PEM (#424);
  - зайві чи пошкоджені елементи в ключі та байти після нього (#413, #433).

  Ключі, записані `openssl`, працюють, як і раніше. Файл `EC PRIVATE KEY`
  (`old.pem`), який перестав читатися, можна переписати, і `KeyID` лишиться
  тим самим:

  ```sh
  d=$(sed -n '/BEGIN EC PRIVATE KEY/,/END EC PRIVATE KEY/p' old.pem |
    openssl asn1parse | sed -n '/OCTET STRING/{s/.*://p;q}')
  printf '302e0201010420%sa00706052b8104000a' "$d" | xxd -r -p |
    openssl ec -inform DER -out new.pem
  unset d
  ```

  Видаляйте `old.pem` лише після того, як `new.pem` завантажився. Для
  `PRIVATE KEY` (PKCS#8) ці команди не підходять: експортуйте ключ ще раз.

#### `acquiring`

- **Увага: `SyncPaymentRequest.MerchantPaymInfo` має тип
  `*SyncMerchantPaymInfo`**: специфікація `invoice/sync-payment` приймає
  лише `reference` і `destination`.
- **Увага: запити перевіряються до надсилання.** Помилка називає поле, а не
  значення; порівнюйте через `errors.Is` (#454).
  - `ErrInvalidAmount`: сума 0 чи відʼємна для `debit`, `hold`,
    `PaymentDirect`, `SyncPayment`, `WalletPayment`, `SubscriptionCreate`,
    `POSTransactionCancel`, `FinalizeInvoice`; ненульова для
    `PaymentVerification`; відʼємна для `CancelInvoice` і
    `SubscriptionEdit`. `CancelInvoice` із сумою 0, як і раніше, — повне
    повернення (#171, #252, #264, #603);
  - `ErrDestinationTooLong`, `ErrCommentTooLong` (280 символів),
    `ErrTooManyMetadata` (10 записів), `ErrInvalidDiscount`,
    `ErrSaveCardRequired` (для `PaymentVerification`), `ErrEmptyRedirectURL`
    (для `InitClient`) (#425);
  - `ErrInvalidPaymentType`: `PaymentVerification` у `PaymentDirect` і
    `WalletPayment` (#304);
  - `ErrInvalidRequest`: не рівно одне джерело оплати, непридатні дані
    картки, `Interval` підписки не у формі `1d`, `2w`, `1m`, `1y`, відʼємні
    `Currency`, `Validity`, `Limit` чи `Page` (#603, #664, #681);
  - `ErrEmptyID`: порожній чи пробільний ідентифікатор або токен картки
    (#563);
  - `ErrInvalidPeriod`: `Statement` з нульовим `from` або `from` пізніше за
    `to`.
- **Увага: відповідь без ідентифікатора, статусу чи списку — помилка**, разом
  із прочитаним. Після запису вона каже, що операція могла виконатися. Так
  само відповідь про інший рахунок, підписку, платіж чи ключ, ніж просили, і
  тіло не в JSON у відповіді на видалення (#602, #664, #681).
- **`errCode` поруч із даними** в `InvoiceStatus`, `PollInvoice`,
  `SyncPayment`, `PaymentDirect` і `WalletPayment` пояснює невдалу оплату й
  помилкою не є. Без `invoiceId` це відмова банку: `*monobank.APIError` з
  цим кодом (#633, #711).
- **Увага: списки повертають прочитані рядки разом із помилкою.**
  `SubscriptionListAll` і `SubscriptionPaymentsAll` закінчуються помилкою,
  якщо банк віддав не ту сторінку або далі можуть бути ще, і не віддають рядка
  вдруге (#602, #655, #664, #677). Не передавайте в `ReconcileStatement`
  виписку, яка прийшла з помилкою.
- **Увага: `PollInvoice` опитує далі після 408, 429, 5xx (крім 501 і 505) і
  мережевої помилки.** Коли час вийшов, повертає `ErrPollTimeout` з останньою
  невдачею всередині й останній відомий стан, також якщо це сталося посеред
  запиту. Без спільної версії TLS закінчує одразу (#602, #677, #690).
- **Увага: `ReconcileStatement`** (#602, #640, #681):
  - різні валюти — розбіжність `currency`;
  - повернення звіряються завжди — розбіжність `refund`; `Refunded`, що
    дорівнює `nil`, означає, що ви не знаєте про жодне;
  - кілька рядків одного рахунку зводяться: `success` пояснює `failure` і
    старіші `hold` та `processing`, ще один `success` — розбіжність `extra`;
  - локальний `reversed` збігається з `success`, якщо повернуто всю суму.
- **Увага: `ClassifySubscription`** для активної підписки без оплат дає
  `HealthAwaitingFirstPayment`, а `ClassifyCharge` для успішного списання з
  гаманцем `WalletFailed` — `HealthActive`, а не `HealthWalletDead` (#515).
- **Увага: сума рядка кошика рахується за десятковою кількістю**, половина
  округлюється вгору: 0.285 × 100 — це 29, а не 28. `BasketItem.Validate`
  приймає обидва округлення; переповнення — `ErrBasketOverflow`.
- **Увага: `Receipt` з адресою пошти, `DeleteCard`, `MonoPayKeyImport` і
  `MonoPayKeyDelete` надсилаються один раз** (#186, #603).
- **Увага: `WebhookHandler`**:
  - `MaxAge`: застарілий стан отримує 200 і йде в `OnError`
    (`ErrWebhookStale`), стан без дати обробляється, а `OnError` отримує
    `ErrWebhookNoTimestamp`; дата в році 1 означає, що дати немає (#604, #664);
  - стани одного інвойсу виконуються по черзі, також із `NoDedup` (#604);
  - ключ дедуплікації — `invoiceId` і SHA-256 тіла; `DedupKey(inv)` —
    `invoiceId|modifiedDate|status|walletData.status`;
  - `cancelList` із записом `null` чи без статусу йде в `OnUnparsed` (#664).
- `ccy`, порожній чи 0 там, де він необовʼязковий, означає, що валюти немає
  (#660).
- `WithCMS` додає заголовки й до `SyncPayment` (#378).
- `APIError.Code` має щонайбільше 512 символів, як і `jar.APIError.ErrCode`;
  тексти банку в `Error()` екрановано (#472, #473).
- Документацію звірено зі специфікацією v2412: холди, повернення, чеки,
  вебхук `expired`, як визначити, що оплата відбулася. Рахунок в EUR чи USD
  може повернутися в гривнях: про це повідомляли в чаті розробників
  monobank, у специфікаціях цього немає (#205, #302, #305, #337, #664,
  #699).

#### `business`

- **Увага: запити перевіряються до надсилання.** Помилка `ErrInvalidRequest`
  називає поле і номер рядка (з 1), а не значення; один неправильний рядок
  зупиняє весь реєстр (#299, #324, #348, #353, #360, #375, #581, #678):
  - форма IBAN; `INN` — 10 цифр; без керівних символів;
  - `PreparePayment`: `Currency` лише `"980"`, `Destination` 6–420 символів,
    `Amount` від 1 до 10000000000, ключ ідемпотентності 3–256 символів;
  - `CreateSalaryRegistry` і `SubmitSalaryRegistryBatch`: обовʼязкові поля,
    дати `YYYY-MM-DD`, людина — або `INN`, або документ;
  - `Contacts`, `SearchContacts` і `Statement`: `limit` до 500; пошук від 3
    символів;
  - розрахункові листи: період `YYYY-MM`, 1–1000 співробітників;
  - ідентифікатори контактів і реєстрів та ключ ідемпотентності реєстрів —
    UUID (`NewIdempotencyKey` підходить);
  - порожній або пробільний ідентифікатор рахунку, платежу чи листа (#524,
    #563).
- **Увага: неповна відповідь — помилка**, що відповідає
  `monobank.ErrEmptyResponse`: без `id`, стану, суми, балансу, валюти рахунку
  чи списку; значення із самих пробілів — теж. `PayslipPDF` має починатися з
  `%PDF-`. Після запису помилка каже, що операція могла виконатися, а
  прочитаний `id` приходить поруч (#399, #407, #420, #580, #663, #678).
- **Увага: `StatementAll`** іде від старих операцій до нових; сторінка в
  іншому порядку — `ErrStatementOrder`. `pageSize` 0 і понад 500 означає 500.
  `to` раніше за `from` — `bank.ErrInvalidTimeRange` (#580).
- **Увага: видалення повторюються й після втраченої відповіді.** 404 на
  повторну спробу — успіх для `DeleteContact`, `DeletePayslips` і
  `DeleteImport`; якщо результат невідомий, а для `DeleteContactsBatch`
  завжди, — помилка з `ErrOutcomeUnknown` (#587).
- `ContactsAll` і `SearchContactsAll` закінчуються помилкою, якщо банк повторює
  сторінку або обіцяє ще контакти, а нових немає. Не видаляйте контактів
  усередині циклу (#580, #663, #678).
- Текст `ErrNilRequest` має префікс пакета; порівнюйте через `errors.Is`.

#### `installment`

- **Повтори читань типово ввімкнено**: до 3 спроб, як у спільному клієнті.
  Виклики, що створюють або змінюють, надсилаються один раз (#583, #690).
- **Увага: `CreateOrder` перевіряє запит до надсилання** (#300, #447, #474,
  #672):
  - `StoreOrderID` 1–64 символи; `ClientPhone` і `SellerPhone` — `+` і до 15
    цифр;
  - `TotalSum` від 1 грн, `Sum` товару від 0,01 грн, `Count` від 1
    (`ErrBelowMinimum`);
  - `Invoice` з номером, справжньою датою і `SourceInternet` або
    `SourceStore`;
  - рівно один елемент `AvailablePrograms`, кількість платежів 3–25; кілька
    варіантів — в одному елементі;
  - хоча б один товар, назва до 500 символів;
  - `ResultCallback` — `https`; для розробки є
    `WithInsecureResultCallback(true)`.
- **Увага: QR-кошик**: `StoreOrderID` — UUID, `ResultCallback` і `QRID`
  обовʼязкові (#440).
- **Увага: інші перевірки:** порожній чи пробільний номер замовлення в усіх
  методах, `StoreReturnID` і сума від 1 грн у `ReturnOrder`, справжня дата
  `YYYY-MM-DD` у `DailyReport` (`ErrInvalidDate`), рахунок гарантійного листа
  (#481, #496, #497, #518).
- **Увага: `New` перевіряє налаштування**: `ErrInvalidBaseURL`,
  `ErrInvalidStoreID`, пробільний секрет — `ErrEmptySecret` (#582).
- **Увага: `ErrIncompleteResponse`, коли у відповіді немає того, заради чого
  зроблено виклик**: порожнє тіло, немає `order_id`, `state`, `found`,
  `fully_paid`, списку `orders`, інший `order_id`, статус `ReturnOrder` не
  `OK`. Після запису банк міг його виконати: прочитайте стан замовлення, перш
  ніж повторювати. Операції `DailyReport` без придатної суми пропускаються з
  помилкою: не підсумовуйте такий результат (#399, #407, #420, #582, #672).
- **Увага: `Money` читає суми строго й без округлення**: `1.005`, `+5`, `.5` і
  порожній рядок — `ErrInvalidMoney`; `1.500` і `1E+3` приймаються.
- **Увага: `APIError.Message`** — лише поле `message`, повністю; для відповіді
  не в JSON — перші 64 байти. `Error()` екранує текст і обрізає його до 512
  символів (#484, #502).
- **Відповідь, довша за межу, — `ErrResponseTooLarge`**, а не обрізаний
  результат: 50 МіБ для PDF, 32 МіБ для `DailyReport`, 1 МіБ для решти.
- Клієнта створюйте через `installment.New`: методи `Sign` і `VerifyCallback`
  працюють із його секретом.
- `CreateOrder` надсилає `type` завжди, типово `payment_installments` (#520).
- `installment` і `jar` надсилають `User-Agent` SDK замість `Go-http-client`.
  Якщо `Transport` ставить свій заголовок лише тоді, коли його немає,
  перейдіть на `WithUserAgentPrefix` (#485).

#### `openbanking`

- **Увага: запити перевіряються за специфікацією** (`ErrInvalidRequest`,
  запит не надсилається) (#427, #448, #476, #589):
  - сума більша за нуль, з крапкою і до трьох знаків; валюта — три великі
    латинські літери;
  - IBAN без пробілів; `Creditor.Name` 1–140 символів; `CreditorID` у формі
    свого типу; призначення — один рядок до 420 символів;
  - `TPPRedirectURI` — абсолютний URI лише з дозволених символів ASCII; решту
    кодуйте (`%20`), хост — `xn--`;
  - `PSU.IPAddress` — IPv4. Для IPv6 в `Accounts`, `Balances` і `Transactions`
    залиште поле порожнім;
  - `X-Request-ID` — UUID; `Rights` не порожні; `FrequencyPerDay` від 1;
    `ValidTo` задано;
  - порожній чи пробільний ідентифікатор — `ErrEmptyID`, згода —
    `ErrMissingConsentID` (#497, #518).
- **Увага: неповна відповідь — помилка**, що відповідає
  `monobank.ErrEmptyResponse`. Якщо після 201 відповіддю не можна
  скористатися, `CreateConsent`, `CreatePayment`, обидві `Start…Authorisation`
  і `RequestTestCertificate` повертають `*AcceptedError` разом із прочитаним.
  Перевіряйте цю помилку першою і не повторюйте виклику (#589, #672).
- **Увага: `Accounts` і `Balances` пропускають нечитний рядок** з помилкою
  `ErrUnreadableRow`. Необовʼязкове поле іншого типу чи хибна дата в
  `Transactions` лишається порожнім і сторінки не ламає (#400, #589, #672).
- **Увага: `CreateConsent` і `StartConsentAuthorisation` надсилаються один
  раз**, також із `WithUnsafeRetries` (#589).
- **Увага: `RevokeConsent` і `CancelPayment`** повторюються й після втраченої
  відповіді. Якщо повторна спроба дістала 4xx, SDK читає стан: скасовано —
  успіх, інший стан — 4xx банку, стан не прочитано — `ErrOutcomeUnknown`
  (#587).
- **Увага: сертифікати.** `RequestTestCertificate` працює лише з клієнтом для
  пісочниці й приймає один запит на сертифікат у PEM або його base64 з ключем
  ECDSA. `TestCertificateStatus` повертає сертифікат у PEM і повторюється, як
  читання; `approved` без сертифіката — помилка (#590, #672).
- Код і текст першого повідомлення банку є в `APIError.ErrorCode` і
  `ErrorDescription`. `Messages` читає й `tppMessages`, а числовий код — як
  текст (#388, #466, #589).
- `CardTransactionDetails.MCCCode` читає код лише з чотирьох цифр, інакше 0.
- `NewDate` дає північ UTC свого дня, тож дати можна порівнювати через `==`.
  День читайте з `d.String()`
  ([#64](https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/64)).
- Клієнтський сертифікат надсилається щоразу, коли сервер його просить (#672).
- `Transaction` і `CardTransactionDetails` мають власний `UnmarshalJSON`:
  структура, що їх вбудовує, має розбирати свої поля сама (#400).
- У логах від ідентифікатора згоди видно останні 4 символи, від посилань —
  лише схему, хост і порт (#449, #693).

#### `jar`

- **`ByLongID` і `ByShortID` повторюють** 429, 5xx (крім 501 і 505) і мережеві
  помилки: 3 спроби, як у спільному клієнті; вимкнути —
  `jar.WithRetry(1, 0, 0)` (#395, #410, #587, #690).
- **Увага: відповідь 200 з `errCode` або без основних полів — помилка**, а не
  порожня банка: у `ByLongID` без `jarId`, `amount` чи `currency`, у
  `ByShortID` без придатного ідентифікатора банки (#594, #672).
- **Увага: `APIError.ErrCode` зберігає й числовий код** текстом, яким його
  записано; код `TMR` — `ErrRateLimited`. Для `true`, обʼєкта чи масиву код
  порожній, але це теж помилка (#216, #486).
- **Увага: ідентифікатори перевіряються до запиту**: порожній чи пробільний —
  `ErrEmptyJarID` або `ErrEmptyClientID`, не з латинських літер і цифр у
  `ByShortID` — `ErrInvalidClientID` (#524, #594).
- **Увага: базова адреса без схеми чи хоста — `ErrInvalidBaseURL`** (#600).
- `ErrNotFound` спрацьовує в `ByLongID` і для відповіді 400 «invalid alias».
  Для `ByShortID` банка, якої немає, — це `ErrCode` `7014`.
- `Error()` не містить тіла відповіді, а адресу показує без ідентифікатора
  банки. `Info` і `SendInfo` у логах маскують назву, опис та імʼя (#452).
- Необовʼязкове поле іншого типу лишається порожнім, а не ламає відповідь
  (#600).

#### `otelmonobank` (проти `otelmonobank/v1.0.2`)

- **Увага: вид спана — `Client`, а статус успішного — `Unset`**, як радить
  специфікація OpenTelemetry. `Error` — для збою звʼязку і HTTP-статусу від
  400; відмова банку з `errCode` у відповіді 200 статусу не змінює (#671).
- **Увага: назви спана й атрибутів — зі специфікації OpenTelemetry для
  HTTP-клієнтів**, без старих поруч (#685). Усі, крім `url.template`, у ній
  стабільні:

  | `otelmonobank/v1.0.2` | Тепер |
  |---|---|
  | назва спана `monobank HTTP GET` | `GET /personal/statement/{account}/{from}/{to}` |
  | `http.method` | `http.request.method`; для методу поза специфікацією — `_OTHER`, а сам метод у `http.request.method_original` |
  | `http.url` (адреса зі значеннями, без query) | `url.full`: адреса без query, замість значень — `REDACTED` |
  | `http.target` (шлях зі значеннями) | `url.template`: шаблон маршруту |
  | `http.status_code` | `http.response.status_code` |
  | — | `server.address`, `server.port` |
  | — | `error.type`: HTTP-статус від 400 або `timeout`, `dns_error`, `tls_error`, `connection_error`, `_OTHER` |
  | — | `http.request.resend_count`: номер повтору, від 1 |
  | опис статусу `Not Found` | порожній: причину називає `http.response.status_code` |
- **Запит, скасований через контекст, — не помилка спана**: статус лишається
  `Unset`, `error.type` немає. Дедлайн, що минув, — `timeout` (#685).
- Значень запиту немає ні в назві спана, ні в атрибутах, ні в тексті помилки
  (#587).
- `go.opentelemetry.io/otel` оновлено до `v1.48.0`.

### Deprecated

#### `corporate`

- `HashGost`: специфікація просить передавати `HashDstu256`. Без `hashType`
  банк вважає геш застарілим Gost, тож задавайте `Document.HashType`.

#### `acquiring`

- `T2PStatusFailed`: такого статусу немає в специфікації; невдала оплата має
  `T2PStatusRejected` або інший, відмінний від `T2PStatusSuccess` (#603).
- `Employees`, `Employee`, `EmployeeList`, `CreateInvoiceRequest.TipsEmployeeID`
  і `TipsInfo`: чайових і співробітників немає в специфікації v2412, тож вони
  можуть перестати працювати (#305).

### Fixed

#### Спільний клієнт (`monobank`)

- **Кожна спроба підписується заново, після очікування лімітера**, тож
  `X-Time` і `X-Sign` у `corporate` не застарівають.
- `nil` замість контексту дає помилку `net/http: nil Context`, а не паніку
  (#652).
- Непридатний `Retry-After` не ховає `X-Rate-Limit-Retry-After-Seconds`, а
  завелике число секунд обмежується 24 годинами.
- `KeyedLimiter` видаляє чергу, що простояла, лише коли її ліміт відновився
  і на ній ніхто не чекає.
- Недопустимі заголовки `Client.Do` відхиляє до транспорту (#522).
- `Client.Do` не панікує на `HTTPDoer` без відповіді чи без `Body`, запиті
  без `URL`, помилці транспорту з типізованим `nil`. Паніка в хуку не лишає
  тіла відповіді відкритим, а тіло запиту закривається за будь-якої відмови
  (#665).
- Маркер порядку байтів (BOM) на початку відповіді пропускається (#711).
- Списки в `slog` пишуться групою з ключами `0`, `1`, …, а не як `[{}]`.
- Метод, що повертає лише помилку й очікує 200, приймає і 204 (#587).

#### Обробники вебхуків

- `&MemoryDeduper{}` без конструктора готовий до роботи й не панікує (#220).
- Ключ події, який не вдалося записати в сховище, обробник памʼятає сам, тож
  повторна доставка в цей процес не виконує `OnEvent` удруге (#293).
- `webhook`: подія з порожнім `id` не записується в дедуплікатор.

#### `money`

- `ParseMajor` повертає `ErrOverflow`, коли сума не вміщується в int64: раніше
  `"100000000000000000"` UAH ставало відʼємною сумою. Помилки показують рядок
  зі знаком, а `"1.2.3"` — `is not a valid amount`.
- `FromMajor`, `UAH` і `Scale` округлюють половину за десятковим записом:
  `FromMajor(1.005, currency.UAH)` — 101, `100 × 0.145` — 15. Результат поза
  int64 обмежується його межами, NaN дає 0.
- `Money.String` друкує великі суми точно.

#### Виписки (`bank`, `personal`, `corporate`)

- **500 транзакцій чи більше в одній секунді — помилка**
  `ErrStatementOverflow` замість мовчазної втрати решти; отримані транзакції
  приходять разом із нею.
- **Обхід виписки не залежить від порядку рядків у відповіді** й не губить та
  не дублює рядків з однаковим чи порожнім `id` і холдів, що провелися з
  іншою сумою, також 0 (#593, #677). Рядок без `id` після проведення холду
  може прийти двічі.
- Останній запит діапазону не має `from == to`, на що банк відповідав 400.
  Транзакції поза запитаним вікном пропускаються.
- `TransactionsRangeIter` з нульовим `to` бере поточний час на кожному
  проході.
- Необовʼязкове поле іншого типу JSON не губить усю відповідь. Рядок
  виписки, у якому не читається сума, баланс чи код валюти, пропускається з
  `ErrStatementRowsUnreadable` (#593, #666).
- `null` у полях часу `Transaction`, `Rate` і `business.StatementItem`
  читається як нульовий час (#218). `ManagedClient.TIN` приймає рядок і
  число.
- `Rates.Convert` повертає помилку на відʼємний курс, NaN і ±Inf.
- У логах рахунок і банка без балансу у відповіді не показують нуль (#593).

#### `acquiring`

- Нечитні необовʼязкові поля одного рядка, зокрема незвичне `metadata`, не
  ламають усієї виписки (#170, #602).
- `AsAPIError` читає числовий `errCode` і не губить `errText`, коли код не
  рядок (#388).
- `CancelInvoice` і `FinalizeInvoice` з порожнім `InvoiceID` повертають
  `ErrEmptyID`.
- Безкоштовний рядок кошика надсилається з `"total":0` (#603).

#### `business`

- **`StatementAll` не губить операцій**, коли кілька припадають на одну
  секунду, не мають `id` або мають однаковий. Секунда читається повністю, до
  500 операцій; більше — `StatementOverflowError`, після якої цикл може йти
  далі. Холд, що змінився між сторінками, може прийти двічі (#580, #663,
  #677, [#61](https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/61)).
- `counterEdrpou`, `currencyCode` числом і `balance` рядком читаються (#580).
- `BalanceMoney` і `BalancePoint.Money` округлюють половину за десятковим
  записом: 1.005 UAH — це 101 копійка.
- `ContactsAll` і `SearchContactsAll` віддають контакт з двох сторінок один раз
  (#580).

#### `installment`

- `ParseCallback` не приймає колбек без `order_id` чи `state` і з повтореним
  ключем (#656).
- `GuaranteeLetterPDF` перевіряє, що отримав PDF або PDF у контейнері CMS.
- `MoneyFromMajor` округлює половину за десятковим записом; `NewMoney` і
  `Money.String` правильно працюють на межах int64.
- `CreateOrder` приймає 200 з `order_id` так само, як 201; числа на місці
  тексту в даних гарантійного листа читаються (#582).
- `WithHTTPClient(nil)` лишає типовий клієнт, також у `jar` (#582).

#### `otelmonobank` (проти `otelmonobank/v1.0.2`)

- **Кожен спан закривається зі своєю помилкою**, також із `Timeout` у
  `*http.Client` і за одночасних запитів. Спани транспорту, як-от `otelhttp`,
  — дочірні до спана спроби. Потрібен кореневий модуль із цього випуску
  ([#55](https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/55)).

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
