# go-monobank-sdk

🇺🇦 Українська · [🇬🇧 English](README.en.md)

[![Go Reference](https://pkg.go.dev/badge/github.com/OlexiyOdarchuk/go-monobank-sdk/v2.svg)](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)
[![CI](https://github.com/OlexiyOdarchuk/go-monobank-sdk/actions/workflows/ci.yaml/badge.svg)](https://github.com/OlexiyOdarchuk/go-monobank-sdk/actions/workflows/ci.yaml)
[![codecov](https://codecov.io/gh/OlexiyOdarchuk/go-monobank-sdk/branch/main/graph/badge.svg)](https://codecov.io/gh/OlexiyOdarchuk/go-monobank-sdk)
[![Go Report Card](https://goreportcard.com/badge/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)](https://goreportcard.com/report/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)
[![MIT License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Повноцінний Go SDK для всіх публічних API monobank: **personal**, **corporate**
(з monoКЕП), **business** (corp-api для юр. осіб), **acquiring** (еквайринг із
subscriptions / monopay-keys / split-receivers / T2P), **installment** (Покупка
частинами) та **jar** (публічні банки). Поза самими клієнтами SDK містить
серверні helper-и, без яких безпечно приймати webhook-и доводилось би писати
самотужки — верифікація ECDSA-підпису, готовий `http.Handler`, дедуплікація
ретраїв, HMAC-SHA256 для ПЧ-callback, типізовані enum-и MCC та валют, утиліти
для тестування.

> Стартував як форк [vtopc/go-monobank](https://github.com/vtopc/go-monobank);
> розрісся, бо upstream свідомо лишається тонкою обгорткою лише над Open API.
> Тут ви знайдете все, чого там нема.

## Встановлення

```bash
go get github.com/OlexiyOdarchuk/go-monobank-sdk/v2
```

Потрібен Go 1.26+ (пагінатори використовують `iter.Seq2`; мінімум 1.26
задає `go 1.26.0` у `go.mod`).

## Робота з ШІ

[Agent Skill для Go](skills/monobank/SKILL.md) містить правила роботи з грошима,
лімітами та вебхуками й пʼять тестів без доступу до банку. Завантажте
`monobank-skill.zip` зі сторінки [релізу](https://github.com/OlexiyOdarchuk/go-monobank-sdk/releases),
версія якого збігається з версією SDK у вашому проєкті, і розпакуйте в корені
проєкту

```sh
mkdir -p .agents/skills && unzip -o monobank-skill.zip -d .agents/skills
```

Для Claude Code замініть обидва входження `.agents` на `.claude`.
Архів містить один каталог `monobank`, розпакування перезаписує однойменні файли.
Для оновлення збережіть локальні правки й замініть каталог `monobank` цілком.
Архів додається лише до релізів, що містять Skill, а такого релізу ще немає.
До наступного релізу Skill описує API, якого немає у v2.3.0, тож застосунок на
v2.3.0 теж має взяти SDK з `main`
(`go get github.com/OlexiyOdarchuk/go-monobank-sdk/v2@main`) або дочекатися релізу.

Щоб скористатися версією в розробці (`main`), виконайте в корені свого проєкту

```sh
mkdir -p .agents/skills && curl -fsSL https://github.com/OlexiyOdarchuk/go-monobank-sdk/archive/refs/heads/main.tar.gz | tar -xz -C .agents/skills --strip-components=2 go-monobank-sdk-main/skills/monobank
```

Для Claude Code замініть обидва входження `.agents` на `.claude`.
Команда перезаписує однойменні файли.

Якщо інструмент читає лише `AGENTS.md`, додайте до нього ці рядки після встановлення

```md
For monobank integrations in Go, read .agents/skills/monobank/SKILL.md.
Use the matching guide in .agents/skills/monobank/references/.
Check signatures against the installed SDK with go doc.
See https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2 and https://monobank.ishawyha.dev/go/ (currently the README).
Test offline with monobanktest and keep real credentials out of fixtures.
```

## Покриття API

Покрито всі шість публічних API monobank. Офіційного API для банок немає
(підтримка monobank, грудень 2026), тож `jar` спирається на публічну сторінку
банки й два community-документовані ендпоінти. Внутрішній mobile-API публічної
специфікації не має — поза скоупом.

| API | Специфікація | Підпакет | Endpoints |
|---|---|---|---|
| Open API — personal (X-Token) | [api.monobank.ua/docs](https://api.monobank.ua/docs/) | `personal` | 6 + 2 у `bank` |
| Open API — corporate (ECDSA) + monoКЕП | [api-docs/providers](https://monobank.ua/api-docs/providers) | `corporate` | 17 |
| corp-api для юр. осіб | [corp-api.monobank.ua](https://corp-api.monobank.ua/) | `business` | 27 з 27 |
| Acquiring (`/api/merchant/*`) | [api-docs/acquiring](https://monobank.ua/api-docs/acquiring) | `acquiring` | 33 |
| Покупка частинами (HMAC-SHA256) | [api-docs/chast](https://monobank.ua/api-docs/chast) | `installment` | 16 |
| Open Banking (PSD2, mTLS) | [ob.mono.bank](https://ob.mono.bank/) | `openbanking` | 17 |
| JAR / банки (community) | [community docs](https://github.com/andrew-demb/monobank-api-community-docs) | `jar` | 2 |

## Структура пакетів

```
go-monobank-sdk/
├── (root)          базовий HTTP-транспорт: Client, Option, retry, hooks
├── auth/           Authorizer + Personal/Corporate/Public + monoКЕП хелпери
├── bank/           публічні endpoint-и (Rates, ServerKey) + спільні типи
│                   (ClientInfo, Account, Jar, Transaction) + Rates.Convert
├── personal/       Personal Open API (X-Token)
├── corporate/      Corporate Open API (ECDSA) + monoКЕП
├── business/       corp-api.monobank.ua — 27 з 27 endpoint-ів
├── acquiring/      /api/merchant/* — 33 endpoint-и (інвойси, QR, wallet,
│                   subscriptions, monopay-keys, split, T2P, POS) +
│                   ECDSA-верифікація webhook
├── installment/    «Покупка частинами» (u2.monobank.com.ua) — 16 endpoint-ів,
│                   HMAC-SHA256 підпис тіла, VerifyCallback, CallbackHandler
├── openbanking/    Open Banking PSD2 (openbanking.mono.bank) — 17 endpoint-ів:
│                   згоди, рахунки, платежі; автентифікація лише mTLS (QWAC)
├── jar/            публічні банки: /bank/jar/{id} + send.monobank.ua/api/handler
├── webhook/        Verify, Parse, http.Handler, Deduper для personal webhook
│   └── relay/      пересилання подій іншим програмам (relay/1) + Filter
├── monobanktest/   фейковий monobank-сервер + білдери для тестування
├── money/          типізована грошова сума з валютою + арифметика
├── currency/       ISO 4217 числовий код + alpha-3 ім'я
├── mcc/            ISO 18245 enum + Category (Groceries, Fuel, Restaurants…)
├── otelmonobank/   (окремий sub-module) OpenTelemetry-інтеграція
└── laravelmonobank/ (окремий sub-module, Go 1.27) пакет для Laravel Go
```

Кожен підпакет імпортується незалежно — беріть рівно те, що потрібно.

## Швидкий старт: Personal API

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"
    "time"

    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func main() {
    cli := personal.New(os.Getenv("MONO_TOKEN"))
    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    defer cancel()

    info, err := cli.ClientInfo(ctx)
    if err != nil {
        log.Fatal(err)
    }
    for _, a := range info.Accounts {
        fmt.Println(a.IBAN, a.Balance)
    }

    // Зручні пошуки в графі client-info: info.Account(id),
    // info.Accounts.ByIBAN(iban), info.Accounts.ByCurrency(currency.UAH),
    // info.Jar(id) — замість ручного циклу по зрізах.

    // Виписка за період > 31 дня автоматично розбивається на сторінки.
    to := time.Now()
    from := to.Add(-90 * 24 * time.Hour)
    // Рядок виписки містить лише валюту операції. SDK ставить її в Amount
    // і Balance, лише коли amount == operationAmount і не 0; інакше Code 0.
    // Валютна операція з випадково рівними сумами отримає валюту операції,
    // тож надійніше взяти валюту з рахунку:
    acc := info.Accounts[0]
    for tx, err := range cli.TransactionsRangeIter(ctx, acc.AccountID, from, to) {
        if err != nil {
            log.Fatal(err)
        }
        tx.SetAccountCurrency(acc.Currency)
        fmt.Println(tx.Time, tx.Description, tx.Amount, tx.MCCCode().Category())
    }
}
```

Токен — на <https://api.monobank.ua/>.

### Платежі з особистої картки

Увімкніть платежі для токена в [кабінеті monobank](https://api.monobank.ua/).
Без дозволу всі три методи повертають HTTP 403. Виклик `CreatePayment`
надсилає запит на підтвердження в застосунок. Нижче сума становить 150 грн.
Задайте унікальний `orderID`, номер отримувача `phone` і призначення `purpose`.

```go
created, err := cli.CreatePayment(ctx, personal.PaymentCreateRequest{
    ExternalID: orderID,
    Receiver:   personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: phone},
    Amount:     money.New(15000, currency.UAH),
    Purpose:    purpose,
})
if err != nil {
    return err
}
status, err := cli.PaymentStatus(ctx, created.PaymentID)
if err != nil {
    return err
}
fmt.Println(status.Status)
```

Щоб вибрати гривневий рахунок списання, передайте в `PaymentCreateRequest.Account`
його `AccountID` з `ClientInfo`. Без цього поля картку вибирає банк. З рахунку ФОП
можна переказати кошти лише на власну картку через `PaymentReceiverCard`.
Призначення такого платежу має містити щонайменше 6 символів.

Отримувача й призначення перевірено до запиту: `personal.ErrInvalidReceiver` (реквізити лише
одного виду; IBAN — UA і 27 цифр; картка — 13–19 цифр із правильною контрольною; телефон —
`0XXXXXXXXX` або `380XXXXXXXXX`) і `personal.ErrInvalidPurpose` (3–420 символів).

Якщо `CallbackURL` пропустити, банк надішле фінальний статус на вебхук
токена, якщо він налаштований. Для `webhook.Handler`, що обробляє `StatementItem`, укажіть
окрему HTTPS-адресу в `CallbackURL`. Тіло сповіщення має формат
`personal.PaymentStatus`; підпису для нього специфікація не описує. Перед
виконанням замовлення перевірте статус через `cli.PaymentStatus` за
збереженим ідентифікатором.

Збережіть `created.PaymentID`. Поки платіж очікує підтвердження, його можна
скасувати через `cli.CancelPayment(ctx, created.PaymentID)`. Після помилки не повторюйте
скасування, а прочитайте `cli.PaymentStatus`. За статусу
`personal.PaymentPartiallyCompleted` перевірте `status.Legs` для кожної картки.

`CreatePayment` надсилає запит один раз, навіть із `WithUnsafeRetries`. Після
таймауту, 5xx або відповіді, яку не вдалося прочитати чи в якій немає `paymentId`, платіж міг бути створений.
Повторіть виклик із тим самим `ExternalID`: протягом 24 годин банк відхиляє
повторний `externalId`, тож другого платежу не буде. Відповідь 4xx на повтор
відхиляє лише сам повтор: перший запит міг створити платіж, тож не беріть через неї
новий `ExternalID`.

Для тестів замість реального платежу використовуйте `monobanktest.NewServer(t)`
з `WithPaymentCreate`, `WithPaymentStatus` і `WithPaymentCancel`. Кожен метод
приймає `monobanktest.JSON(...)` або `monobanktest.Error(...)` з відповіддю банку.

## Швидкий старт: Webhook (приймати події)

В обробниках вебхуків, callback, токенів і API relay поле `BodyTimeout` обмежує
читання всього тіла запиту. Нуль означає типові 10 с, від’ємне значення вимикає
власний ліміт. Після таймауту, а у приймачів запитів банку й на обірване тіло, відповідь 408. Задайте `ReadHeaderTimeout` і
`ReadTimeout` сервера. Дедлайн від `ReadTimeout` не подовжується лише тоді, коли
`ReadTimeout` не довший за ліміт обробника. Інакше обробник починає відлік заново з
читання тіла, а дедлайн, який встановив middleware, замінює.
Щоб завжди зберігати наявний дедлайн, задайте від’ємний `BodyTimeout`.
Якщо обгортка приховує `SetReadDeadline` і не реалізує
`Unwrap() http.ResponseWriter`, читання обмежує лише `ReadTimeout` сервера.

```go
package main

import (
    "context"
    "log"
    "net/http"
    "os"
    "regexp"

    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

func main() {
    keys := bank.New() // KeyProvider — тягне публічний ключ /bank/sync і кешує
    // Остання частина адреси вебхука: щонайменше 32 літери, цифри, "-" або "_",
    // які знаєте тільки ви й банк: openssl rand -hex 32
    secret := os.Getenv("MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET")
    if !regexp.MustCompile(`^[A-Za-z0-9_-]{32,}$`).MatchString(secret) {
        log.Fatal("MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET: щонайменше 32 літери, цифри, - або _")
    }

    h, err := webhook.NewHandler(context.Background(), webhook.Options{
        Keys: keys,
        OnEvent: func(_ context.Context, e *webhook.Response) error {
            // Транзакція друкується замаскованою: без опису, коментаря
            // й контрагента.
            log.Printf("транзакція %v", e.Data.Transaction)
            return nil
        },
    })
    if err != nil {
        log.Fatal(err)
    }
    // NewHandler не ходить у мережу: ключ завантажився б на першому POST.
    // Warm (рекомендовано) завантажує його одразу: сервер не стартує без
    // доступу до банку, а перша доставка не витрачає свої 5 с на ключ.
    if err := h.Warm(context.Background()); err != nil {
        log.Fatal(err)
    }

    http.Handle("/webhook/"+secret, h)
    log.Fatal(http.ListenAndServe(":8080", nil))
}
```

Ця коротка програма на SIGTERM зупиняється одразу. У продакшені дайте подіям,
що вже обробляються, завершитися, як у [`examples/webhook`](examples/webhook):

- на SIGTERM викличте `http.Server.Shutdown`, а потім `WaitForHandlers`
  обробника, з одним контекстом на обидва, на 10 с довшим за `EventTimeout`
  (типово 30 с). `WaitForHandlers` чекає на події, що вже обробляються: по HTTP/2
  `Shutdown` не чекає на ту, з’єднання якої банк уже закрив. Якщо є relay,
  перед ними викличте `Relay.Shutdown` з власним таймаутом;
- після першого сигналу викличте `stop` від `signal.NotifyContext`, щоб другий
  сигнал завершив процес одразу;
- задайте контейнеру час на зупинку, більший за суму обох таймаутів.
  Типових значень замало: Docker дає 10 с (`docker stop --timeout`,
  `stop_grace_period`), Kubernetes — 30 с (`terminationGracePeriodSeconds`).

Підписатись на URL — один раз: `personal.New(token).SetWebHook(ctx, "https://example.com/webhook/"+secret)`.
Вимкнути вебхук: `DeleteWebHook(ctx)`; порожню адресу `SetWebHook` відхиляє.

`webhook.Handler` сам:
- завантажує ключ через `Keys.ServerKey` на першому POST, якому він
  потрібен (або у `Warm`), і автоматично рефрешить при ротації (`X-Key-Id`
  у заголовку перестав збігатися); поки ключ недоступний, відповідає 503,
- відповідає 200 на порожній POST (тіло нульової довжини, яким банк перевіряє
  адресу корпоративного вебхука) ще до перевірки підпису й нічого не викликає: ні
  `OnEvent`, ні дедуплікатор, ні relay, ні `OnError`; тіло з пробілу чи `{}` не
  порожнє, і його підпис перевіряється як завжди,
- спершу перевіряє, що `X-Sign` є і має форму підпису, і лише тоді читає тіло:
  інакше відповідає 401, а відповідь, дана до читання тіла, закриває
  зʼєднання (так само зі своїми заголовками роблять обробники corporate, еквайрингу,
  business і Покупки частинами),
- перевіряє ECDSA-підпис у `X-Sign`,
- парсить payload у типізований `Response`,
- якщо задано `Accounts`, пропускає до `OnEvent` лише події по цих рахунках
  і банках; решта отримує 200 і йде в `OnOtherAccount`,
- підписану подію, яку SDK не може розібрати (поле не того типу чи тіло не
  JSON) або в якій бракує id, часу, суми чи валюти, віддає сирою в
  `OnUnparsed` разом із причиною й готовим посиланням на issue, а без
  `OnUnparsed` відповідає 200 і передає причину й посилання в `OnError` (звіт
  перед надсиланням прочитайте); задайте хоча б одну з цих функцій, бо без
  обох від такої події не лишиться сліду,
- відсіює повторні доставки, щоб Mono-ретраї не виконали ваш callback двічі:
  типово в памʼяті цього процесу (100 000 подій), а для продакшену задайте
  `Dedup`, `DedupContext`, `DedupClaim` чи `DedupToken` з постійним сховищем,
- виконує `OnEvent` на контексті, який не скасовується, коли банк розриває
  зʼєднання через 5 с, а обмежений `EventTimeout` (типово 30 с), тож запис у
  базу доходить до кінця й потрапляє в дедуплікатор,
- повертає 200/401/405/408/413/500/503 відповідно до результату.

Правильний підпис означає, що подію сформував monobank, але не те, що вона
призначена вашому серверу. Тому дайте банку адресу, яку неможливо вгадати: з
випадковим шматком у шляху, як у прикладі вище. Не публікуйте її (і не пишіть
у журнали доступу), а якщо вона кудись потрапила, поставте нову через `SetWebHook`.

Щоб обробник пропускав лише потрібні рахунки, перелічіть їх у
`Options.Accounts`. Беріть id із client-info, але допишіть ті, яких там немає:
події приходять і по картці, якою з вами поділилися, і по допоміжних банках.

### Благодійний захід: квиток за донат

Якщо подія має щось запустити, звірте те, від чого це залежить. Квиток на
благодійний захід за донат від 500 ₴ залежить від банки, суми й коментаря:

```go
OnEvent: func(ctx context.Context, e *webhook.Response) error {
    t := e.Data.Transaction
    // jarID — id гривневої банки збору, сума в копійках.
    if e.Data.AccountID != jarID || t.Amount.Minor < 500_00 {
        return nil // це не донат за квиток
    }
    // У коментарі код учасника. IssueTicket видає квиток один раз на t.ID
    // і пам'ятає це в базі: та сама подія може прийти вдруге.
    return tickets.IssueTicket(ctx, t.ID, t.Comment)
},
```

Щоб учасник не вводив суму й код вручну, `jar.PayLink` будує посилання, яке
відкриває банку з уже підставленими сумою й коментарем (кодом учасника):

```go
// shortID — id з посилання на банку, send.monobank.ua/jar/<shortID>.
link, err := jar.PayLink(shortID, money.New(500_00, currency.UAH), code)
// https://send.monobank.ua/jar/<shortID>?a=500&t=%6B%37%71…
```

Параметри `a` і `t` банк не документує, сторінка може змінитися. Вона зводить
адресу до нижнього регістру, тому коментар записано байт у байт як `%XX`:
великі літери в ньому зберігаються. Суму поза межами банки (на перевірених
10–29 999 ₴) сторінка ігнорує, а `PayLink` цього не перевіряє, бо межі свої в
кожної банки. Учасник може змінити обидва поля: підтверджуйте донат за подією
банки, а не за посиланням.

> Банка — для зборів. Приймати на неї оплату за товари чи послуги — неофіційний
> спосіб, а приймання платежів регулює НБУ. Так робити не варто, а якщо робите,
> це на вашій совісті. Для продажів є [еквайринг](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring).

## Швидкий старт: Corporate API (ECDSA)

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
)

func main() {
    privPEM, err := os.ReadFile("mono-corp.key")
    if err != nil {
        log.Fatal(err)
    }
    maker, err := auth.NewCorpAuthMaker(privPEM)
    if err != nil {
        log.Fatal(err)
    }
    cli, err := corporate.New(maker)
    if err != nil {
        log.Fatal(err)
    }

    ctx := context.Background()
    tok, err := cli.Auth(ctx, "https://yourapp/cb", auth.PermSt, auth.PermPI)
    if err != nil {
        log.Fatal(err)
    }
    // → редіректнути користувача на tok.AcceptURL,
    //    потім поллити cli.CheckAuth(ctx, tok.RequestID).
    fmt.Println("Покажіть клієнту це посилання:", tok.AcceptURL)
}
```

`cli.Grants(ctx, 0, "")` повертає першу сторінку чинних доступів компанії.
Поки `page.NextCursor != nil`, наступну сторінку можна отримати через
`cli.Grants(ctx, 0, *page.NextCursor)`. Банк дозволяє 10 запитів на хвилину на ключ.
Рахується кожен HTTP-запит, разом з автоматичними повторами SDK. Усі сторінки читає
`for grant, err := range cli.GrantsIter(ctx)`: він сам чекає, щоб не перевищити ліміт.
Безстроковий лише доступ, у якого `ExpiresAt` дорівнює `nil`. Якщо він не `nil`, але `IsZero()`,
кінець невідомий: `ExpiresAtText` має текст, який не вдалося прочитати, або порожній, якщо банк
не надіслав поля.
`ErrGrantsUnreadable` каже, що якийсь рядок пропущено; решта доступів читається, а `GrantsIter` іде далі.
Збережіть повний `RequestID` під час авторизації. Для відкликання доступу
через `RevokeGrant` маски зі списку недостатньо.

Для доступу з правом `auth.PermMonoID` викличте `cli.MonoID(ctx, requestID)`.
Банк погоджує це право окремо. Якщо доступ його не має, метод повертає
`corporate.ErrNoMonoIDData`. Повернений `MonoIDInfo` приховує дані у `fmt`
та `slog`. JSON містить відкриті персональні дані, тому не записуйте його в логи.

Підпакет `corporate` також покриває monoКЕП — електронні підписи документів
у мобільному додатку: `cli.SignatureCreate / SignatureStatus / SignatureCancel`.
`IsSigned` повторює стан, який назвав банк, і дає `false`, якщо в підписанта немає `tin` чи
`signature`; сам підпис SDK не перевіряє.

`cli.Rename` подає заявку на нову назву компанії, `cli.RenameCancel` її скасовує. Якщо
відповідь не показує відкритої (чи, відповідно, скасованої) заявки, це помилка, а
результат повертається разом із нею. Коли текст помилки каже, що зміну могло бути
подано чи скасовано, перевірте `RenameRequest` у `cli.GetSettings`. Прочитайте
`RenameRequest.Status` від `cli.Rename` і без помилки: `approved` та невідомий SDK статус помилкою не є, а
невідомий може означати відмову.

Події корпоративного вебхука приймає `corporate.NewBankRequestHandler`: перевіряє
підпис і віддає сире тіло в `OnRequest`. Повтор події він типово відсіює за
`statementItem.id` у пам'яті процесу й відповідає на нього 200; для постійного сховища
задайте `Dedup`, `DedupContext` чи `DedupClaim`, а `NoDedup` дедуплікацію вимикає.

Для `CallbackURL` змонтуйте `corporate.NewSignatureCallbackHandler` на окремому
шляху з випадковим сегментом. Специфікація (v261113) не згадує підпису цього
запиту; співробітники monobank написали в чаті розробників 2026-12-14, що він не
має `X-Key-Id` і `X-Sign`. Обробник передає лише неперевірений `requestId`, а
повтори й паралельні виклики не об'єднує. Ігноруйте ID, яких ви не отримали від
`SignatureCreate`, а для своїх прочитайте стан через `SignatureStatus` перед
будь-якою дією. Сповіщення може не надійти, тож опитуйте стан і без нього, поки
запит чинний (72 години).

## Швидкий старт: Business API (юр. особи)

```go
import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"

cli := business.New(os.Getenv("MONO_BUSINESS_TOKEN"))
accs, err := cli.Accounts(ctx)
if err != nil { return err }

key, err := business.NewIdempotencyKey() // UUID v4
if err != nil { return err }
out, err := cli.PreparePayment(ctx, key, &business.PaymentRequest{...})
if err != nil { return err }
```

`PreparePayment`, `CreateSalaryRegistry` і `SubmitSalaryRegistryBatch` приймають
`Idempotency-Key` — генеруйте його через `business.NewIdempotencyKey()` один раз на
платіж, реєстр чи частину реєстру, а не на кожну спробу. Повтор із тим самим
ключем гарантовано безпечний — банк віддасть ту саму відповідь, не дублюючи
операцію. Порожній ключ відхиляється локально (`ErrIdempotencyKeyRequired`),
бо банк потрактує відсутність ключа як «дедуп не треба» і створить дубль.
Для зарплатних реєстрів (`CreateSalaryRegistry`, `SubmitSalaryRegistryBatch`)
ключ має бути UUID, а `id` у `SalaryRegistryStatus` і непорожній `RegistryID` у
`SearchSalaryRegistryRecipients` теж: інше значення відхиляється локально
(`ErrInvalidRequest`), запит не надсилається. Так само відхиляються IBAN не за
формою (для `UA` — 29 символів), ІПН не з 10 цифр, керівні символи та код і назва
отримувача, переплутані місцями. Виняток — `AdditionalInfo`: його шаблон у специфікації
дозволяє керівні символи, крім переносу рядка, тож вони надсилаються як є.

### Вебхуки про платежі

Банк надсилає події про платежі компанії на адресу, яку ви зареєстрували через
`Client.SaveWebhook`. Приймає й перевіряє їх `business.NewWebhookHandler`:

```go
// Токен-ендпоінт: банк надсилає сюди Login і TokenSecret та отримує токен
// доступу на 10 хвилин. Це ті самі тексти, які ви передали в SaveWebhook.
tokens, err := business.NewTokenHandler(business.TokenHandlerOptions{
    Credentials: []business.TokenCredentials{{
        Login:       os.Getenv("MONO_BUSINESS_WEBHOOK_LOGIN"),
        TokenSecret: os.Getenv("MONO_BUSINESS_TOKEN_SECRET"), // щонайменше 32 байти
    }},
    OnError: func(err error) { log.Printf("business token: %v", err) },
})
if err != nil {
    log.Fatal(err)
}

// storage — умовна назва вашого сховища: у SDK його немає.
h, err := business.NewWebhookHandler(business.WebhookHandlerOptions{
    // Той самий SigningSecret, який ви передали в SaveWebhook.
    SigningSecrets: []string{os.Getenv("MONO_BUSINESS_SIGNING_SECRET")},
    // Чинні токени, які видав токен-ендпоінт.
    Tokens: tokens.Tokens,
    // Банк чекає відповідь 15 с і після 200 подію не повторює: покладіть роботу
    // в чергу чи базу й повертайте nil, коли подія в безпеці.
    OnEvent: func(ctx context.Context, e *business.WebhookEvent) error {
        // Сума приходить десятковим числом у гривнях, напрям каже Type.
        // AmountMoney дає копійки.
        amount, err := e.Payment.AmountMoney()
        if err != nil {
            // Повтор доставки дасть ту саму помилку: збережіть подію, щоб на
            // неї глянула людина.
            log.Printf("платіж %q (%s): сума: %v", e.Payment.ID, e.Type, err)
            return storage.SaveEvent(ctx, e)
        }
        // Друкуйте лише потрібне: у події є ще імʼя й IBAN контрагента.
        log.Printf("платіж %q: %s, %s", e.Payment.ID, e.Type, amount)
        return nil
    },
    // Підписана подія, яку SDK не може прочитати. Збережіть u.Body: після 200
    // банк її не повторить. u.Message() має причину й посилання на issue в
    // репозиторії SDK зі звітом u.Report(); нічого не надсилається автоматично.
    OnUnparsed: func(ctx context.Context, u *business.UnparsedWebhook) error {
        log.Print(u.Message())
        return storage.Save(ctx, u.DedupKey(), u.Body)
    },
    OnError: func(err error) { log.Printf("business webhook: %v", err) },
})
if err != nil {
    log.Fatal(err)
}
http.Handle("/webhooks/monobank-business/token", tokens)
http.Handle("/webhooks/monobank-business", h)
```

Порядок такий: банк викликає токен-ендпоінт (`TokenURL`) під час `SaveWebhook`
і може надіслати події одразу після нього. Тому спершу запустіть обидва
обробники, і лише тоді викличте `SaveWebhook`. Обидві адреси мають бути `https`
без редіректів: банк їх не виконує. Задайте `ReadHeaderTimeout` і `ReadTimeout`
у `http.Server`.

Токени не зберігаються, а обчислюються з `TokenSecret` і поточної хвилини, тож
виданий токен чинний і після перезапуску, і в інших екземплярів із тим самим
секретом. Тримайте годинники екземплярів синхронізованими. Щоб замінити секрет:

1. Додайте нову пару в `Credentials` поруч зі старою в усіх екземплярах. Якщо
   змінюється і секрет підпису, додайте новий у `SigningSecrets` поруч зі старим.
2. Дочекайтеся, поки жодна доставка не чекає на повтор: 30 хвилин після цього
   оновлення всі екземпляри працювали, а кожна доставка отримала відповідь за
   15 с і не 3xx, 408, 429 чи 5xx. Тоді викличте `SaveWebhook` з новими
   значеннями. Якщо секрет підпису не змінюється, передайте поточний.
3. Якщо `SaveWebhook` повернув помилку, залиште старі значення і викличте його
   ще раз: старі налаштування можуть досі діяти. Після успіху зачекайте ще
   щонайменше 30 хвилин, а тоді приберіть стару пару і старий секрет підпису з
   усіх екземплярів.
4. Звірте виписку з платежами, отриманими від часу перед заміною: подія, яку
   банк перестав надсилати, є лише там.

Стара пара не подовжує дії вже виданого токена: щонайбільше за 12 хвилин його
буде відхилено, а повтор, що отримав 401, більше не прийде. Вона лишається, бо
банк ще може попросити токен зі старою парою.

30 хвилин — це запас, а не число від банку: п'ять спроб (підтримка банку) з
інтервалом 4–5 хвилин займають 16–20 хвилин, а специфікація не гарантує ні
інтервалу, ні кількості. Документація не каже, чи має повтор новий токен, тому
крок 2 важливий. Якщо секрет витік, не чекайте ні в кроці 2, ні в кроці 3:
викличте `SaveWebhook`, щойно нові значення є в усіх екземплярах, приберіть старі
одразу після його успіху і покладіться на виписку.

Якщо токен-ендпоінт у вас власний, передайте в `Tokens` функцію, що повертає
всі видані ним непрострочені токени; вона викликається на кожну доставку.

Сума: у виписці `amount` — ціле число в копійках зі знаком, а у вебхуку —
десяткове число в гривнях (`1500.00` — це 1500 грн), і напрям платежу каже
`WebhookEvent.Type`, а не знак. Для розрахунків беріть
`WebhookPayment.AmountMoney()`. Рахуйте гроші отриманими, лише коли `Type` —
`payment.incoming`, `Payment.Status` — `DONE`, а `Payment.Reverse` — `false`.

Доставка — щонайменше раз, тож `OnEvent` має бути безпечним для повтору.
Дедуплікація ввімкнена за замовчуванням і тримається в памʼяті процесу (до 100 000
ключів): після перезапуску вона порожня, а між екземплярами не спільна. Для
продакшену задайте `Dedup`, `DedupContext` або `DedupClaim` зі сховищем, яке
переживає перезапуск. Якщо екземплярів кілька, беріть `DedupClaim`: з двома
іншими два екземпляри все ще можуть обробити одну подію одночасно.

За відповіддю підтримки банку від 24.12.2026, банк робить до 5 спроб з
інтервалом 4 хвилини, ігнорує `Retry-After` і припиняє надсилання після зміни
токена; якого саме токена, підтримка не уточнила. `X-Bank-Delivery-Id`
унікальний для кожної спроби. Переказ між рахунками однієї компанії дає дві
події. Відповідь про `reverse` неоднозначна, тому обробляйте сторно окремо.
Версія підпису одна, про нову повідомлять заздалегідь. У призначенні платежу
підтримка радить уникати переносів рядка. Одиниці довжини й допустимість
порожнього рядка залишилися без відповіді.

Банк повторює доставку лише після таймауту, помилки зʼєднання, 3xx, 408, 429 і
5xx; будь-яка інша відмова 4xx остаточна: подія не прийде знову, і шукати її
треба у виписці. Ні інтервалу, ні кількості спроб специфікація не гарантує. На
помилку з `OnEvent` обробник відповідає 500, і банк повторює доставку. Для
тестів без банку є `monobanktest.NewBusinessWebhookSigner`: він підписує запит
так, як це робить банк, а `monobanktest.BusinessTokenRequest` будує запит до
токен-ендпоінта. Робочий приклад —
[`examples/business-webhook`](examples/business-webhook); він же показує, як
зупинити сервер на SIGTERM. Задайте контейнеру час на зупинку, більший за його
40 с: типових 10 с у Docker і 30 с у Kubernetes замало.

## Швидкий старт: Acquiring (еквайринг)

```go
import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"

cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

inv, err := cli.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{
    Amount:   10000,           // копійки → 100.00 грн
    Currency: currency.UAH,    // або просто 980
    MerchantPaymInfo: &acquiring.MerchantPaymInfo{
        Reference:   "order-42-1", // новий для кожної спроби оплати
        Destination: "Замовлення №42",
    },
    Validity:    600,
    PaymentType: acquiring.PaymentDebit,
    SuccessURL:  "https://shop.example/pay/ok",   // окремі адреси повернення для
    FailURL:     "https://shop.example/pay/fail", // успіху/невдачі (редірект вмикає
                                                  // підтримка monobank за запитом)
    WithAppURL:  true,                            // ← попросити ще й deep link у застосунок
})
if err != nil { return err }
// → клієнту віддаєте inv.PageURL (веб) або inv.AppURL (застосунок monobank);
//   статус — через webhook або InvoiceStatus. Редірект — ненадійний індикатор
//   оплати; істину беріть з webHookUrl.
```

```go
// Верифікація acquiring webhook (ECDSA-SHA256, ASN.1 DER).
// Поле `key` із /api/merchant/pubkey — це base64(PEM(SPKI)).
keyResp, err := cli.PubKey(ctx)
if err != nil {
    http.Error(w, "key unavailable", 500)
    return
}
pub, err := keyResp.Public() // або acquiring.ParsePubKey([]byte(keyResp.Key))
if err != nil {
    http.Error(w, "bad key", 500)
    return
}
if err := acquiring.VerifyWebhook(pub, body, r.Header.Get("X-Sign")); err != nil {
    http.Error(w, "bad signature", 400)
    return
}

// Mono може доставити те саме тіло кілька разів. Дедуплікуйте persistent
// за invoiceId і SHA-256 перевіреного тіла (повтор повторює тіло байт у
// байт), а стани впорядковуйте за modifiedDate. acquiring.DedupKey(event) —
// для коду, що має лише розібраний стан.
// Перш ніж вважати замовлення оплаченим, звірте event.InvoiceID з тим, який
// повернув ваш CreateInvoice, а event.Amount і event.Currency — із
// замовленням: самого reference замало.
event, err := acquiring.ParseWebhook(body)
if err != nil {
    http.Error(w, "bad body", 400)
    return
}
sum := sha256.Sum256(body) // crypto/sha256, encoding/hex
dedupKey := event.InvoiceID + "|" + hex.EncodeToString(sum[:])
// VerifyWebhookFresh додає перевірку віку modifiedDate; краще її не
// вмикати: modifiedDate — час зміни інвойсу, а не надсилання вебхука.
```

Оплати й повернення з невідомим результатом:

Виклики, що списують, повертають, фіналізують, створюють чи закривають рахунок,
клієнт надсилає один раз, хоч би які параметри повторів задано. Повторити їх
може лише власний шар повторів (`RoundTripper`, `WithHTTPDoer`, проксі). Якщо у
вас є такий шар, будь-яка помилка після надсилання означає «невідомо», а ні 4xx,
ні відповідь `failure`, ні запис `failure` не закриває спроби: переходьте до
правила 4.

1. **Одна відкрита спроба.** Перед новим списанням за замовлення кожен
   попередній рахунок, ID якого ви знаєте, має бути закритий: `failure`,
   `expired`, `reversed`, якщо повернено всю суму (складіть записи `success` у
   `CancelList`), або інвалідований через `RemoveInvoice` і після цього не
   `processing`, `hold` чи `success`. Рахунок у `created` ще можуть оплатити.
   Про `failure` документація цього не каже, тож викличте `RemoveInvoice` і для
   нього, якщо покупець має його сторінку, а тоді знову перевірте статус.
2. **Втрачена відповідь** (немає відповіді, 408, 5xx) означає «невідомо», а
   не «не вдалося»: `monobank.MayHaveBeenDone(err)` дорівнює `true`. Виняток — `monobank.NotSent(err)` дорівнює `true`: запит точно
   не дійшов до банку, цю спробу закрито. Давайте кожній спробі новий
   `Reference`, збережений разом із замовленням до надсилання. Перегляньте всі рядки з цим `Reference` у
   `Statement` від часу перед першою спробою дотепер, з тим `code`, з яким
   створено рахунок; для QR-каси спершу прочитайте `QRDetails`, інакше жодне з
   двох читань не покаже оплати, зробленої між ними. `success` доводить оплату,
   якщо в рядку також сума й валюта цієї спроби та ID рахунку, коли він відомий;
   за `hold` і `processing` стежать за ID рахунку, `failure` закриває спробу,
   лише якщо її `Reference` надіслано один раз. Нічого не знайдено або читання
   не вдалося: досі невідомо, не списуйте знову, перевірте пізніше, далі
   правило 4.
3. **Повернення.** Давайте кожній спробі повернення власний новий `ExtRef`,
   збережений до надсилання разом із вашим ID цього повернення. Шукайте в
   `CancelList` з `InvoiceStatus` усі його спроби. Запис `success` для будь-якої
   з них: повернення зроблено, більше нічого за ним не надсилайте. `processing`:
   чекайте. Надсилайте нову спробу, лише коли кожна попередня не вдалася:
   отримала власну відповідь зі статусом `failure` або 4xx, крім 408, або
   має запис `failure` зі своїм `ExtRef`, якщо цей `ExtRef` надіслано один раз.
   Банк не описує дедуплікації за `ExtRef`. Спроба в `processing` або та, про
   яку з цього нічого не відомо, блокує будь-яке нове повернення за цим
   рахунком, зокрема часткове: перевірте пізніше; якщо лишається невідомою, далі
   правило 4.
4. **Вихід.** Спробу, що лишається невідомою, перевіряє людина в кабінеті
   мерчанта або через підтримку банку. Запишіть відповідь: тоді спроба
   вважається виконаною або невдалою. Виняток: після втраченої відповіді на
   `CreateInvoice` без `QrID` можна створити новий рахунок, бо покупець не
   отримав `PageURL` загубленого. Це не стосується `PaymentDirect`,
   `WalletPayment` і `SyncPayment`: вони списують одразу.

Така сама обережність потрібна для `SubscriptionEdit` з `RefundAmount > 0`:
після втрати відповіді результат невідомий. `SubscriptionStatus` показує, чи
підписку скасовано, але не показує, чи зроблено повернення. Не робіть
повернення ще раз, доки банк не підтвердить результат.

Відповідь 200 без потрібного поля чи списку або про інший рахунок, підписку чи ключ, ніж
просили, теж дає помилку, `errors.Is` знаходить у ній `monobank.ErrEmptyResponse`. Для запису (рахунок, списання, повернення) вона
каже, що операцію могло бути виконано: це втрачена відповідь, правила ті самі.
Так само, якщо відповідь обірвалася посередині або каже про помилку (див. нижче). `Statement`,
`SubscriptionList`, `SubscriptionPayments` і `Wallet` пропускають рядок без
потрібного поля (ID, статусу, суми, валюти) й повертають решту разом із помилкою; так
само `InvoiceStatus` з історією повернень. Така відповідь неповна.

Відповідь 200 з `errCode`, `errorCode` або `errorDescription` — це помилка в кожному пакеті,
навіть якщо поруч є дані: `errCode` дає `acquiring.Code(err)`, а якщо поруч є ID створеного, то разом із помилкою приходить і
результат. Виняток — `InvoiceStatus`, `SyncPayment`, `PaymentDirect` і `WalletPayment`: там
`errCode` у відповіді пояснює невдалу оплату. Але для списання, повернення чи іншого запису результат після неї
лишається невідомим, і діють правила вище: нову спробу вона не дозволяє.

Перш ніж вирішити, що замовлення оплачене або не оплачене:

- **Виписка.** Статусу для повернення немає: воно є лише в `CancelList` рядка,
  тож перевірте його перед відправленням товару.
- **QR-каса.** Рахунок ваш, якщо `InvoiceStatus` показує ваш `Reference`, суму
  й валюту; не скидайте суми чужого. Документація не каже, що після `QRResetAmount` рахунок
  не можна оплатити, тож закрийте і його (правило 1). Після `ORDER_IN_PROGRESS`
  не створюйте іншого рахунку, стежте за цим `InvoiceID`.
- **3-D Secure.** У відповіді `PaymentDirect` і `WalletPayment` спершу
  перевірте `Status`: `success` і `failure` кінцеві. Відправляйте покупця на
  `TDSUrl`, лише якщо `Status` дорівнює `processing` і `TDSUrl` не порожній;
  інакше, поки статус не кінцевий, викликайте `PollInvoice`. Документація не
  каже, чи може `TDSUrl` прийти з кінцевим статусом.
- **`SyncPayment`.** Запит не має `webHookUrl`, тож не чекайте на вебхук:
  прочитайте `Status` у відповіді, а поки він не кінцевий, викликайте
  `PollInvoice`. Оплата — лише `success`. На `hold` `PollInvoice` зупиняється
  тільки з `TreatHoldAsTerminal`.
- **Підписки.** Якщо список списань порожній, спершу спробуйте раніший
  `DateFrom`. Потім передайте `""` як статус списання в
  `ClassifyChargeWithPaid`: якщо `Summary.TotalPaid` не менший за 1, результат —
  `HealthUnknown`, який не забирає доступу, або `HealthWalletDead`.
  `TotalPaid` рахує всі списання за весь час, тож не показує, що поточний
  період оплачено. Після скасування рахуйте оплачений період від останнього
  успішного списання. Документація не задає порядку списань, а сторінка за
  замовчуванням містить 20, тож прочитайте всі сторінки через
  `SubscriptionPaymentsAll` і порівняйте `ChargedAt`. Якщо це списання ви
  повернули, його період уже не оплачений.

Покриті сценарії: одношагова оплата (debit), auth-then-capture (hold +
`FinalizeInvoice` із сумою; часткове списання холду — `FinalizeInvoicePartial`),
рекурент через токенізовані картки, регулярні платежі
(`SubscriptionCreate/Edit/Remove/Status/List/Payments`), QR-каси,
повернення (повне — `CancelInvoice`, часткове — `CancelInvoicePartial`;
обидва `*Partial` на суму 0 повертають `ErrInvalidAmount` і нічого не
надсилають), фіскальні чеки, період-виписка для звірки, прямі PAN-потоки
(для мерчантів з PCI DSS scope), monopay-кнопка (`MonoPayKeyImport/Delete/List`,
підпис замовлення — `SignMonoPayOrder`),
розщеплення платежів (`SplitReceivers`), T2P-термінали (`Terminals`,
`T2PPaymentStatus`), повернення за POS-транзакцією
(`POSTransactionCancelWithResponse`, `POSTransactionCancelStatus`).

## Швидкий старт: Installment («Покупка частинами»)

```go
import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"

cli, err := installment.New(
    os.Getenv("CHAST_STORE_ID"),
    os.Getenv("CHAST_SECRET"),
    installment.WithBaseURL(installment.BaseURLSandbox),
)
if err != nil { return err } // ErrEmptyStoreID / ErrEmptySecret / ErrInvalidBaseURL / …

order, err := cli.CreateOrder(ctx, &installment.CreateOrderRequest{
    StoreOrderID: "ORD-001",
    ClientPhone:  "+380501234561",                // ...1 = sandbox-успіх
    TotalSum:     installment.NewMoney(2499, 99), // 2499.99 UAH (типована Money)
    Invoice: installment.CreateOrderInvoice{
        Number: "INV-001", Date: "2026-05-13",
        Source: installment.SourceInternet,
    },
    AvailablePrograms: []installment.Program{{AvailablePartsCount: []int{3, 6}}},
    Products: []installment.Product{
        {Name: "Кит-набір", Count: 1, Sum: installment.NewMoney(2499, 99)},
    },
    ResultCallback: "https://shop/api/chast/cb",
})
if err != nil { return err }
// → poll cli.OrderState(ctx, order.OrderID) до WAITING_FOR_STORE_CONFIRM
// → видали товар → cli.ConfirmOrder(ctx, order.OrderID)
```

Якщо `Program.Type` порожній, `CreateOrder` надсилає `"type":"payment_installments"`.
Непорожнє значення передає без змін. Саму структуру запиту метод не змінює.
За специфікацією поле не використовується. Значення надсилається за
замовчуванням для сумісності.

Підпис тіла рахується автоматично (HMAC-SHA256 з вашим store-secret).
Для вхідного callback від банку — `cli.VerifyCallback(body, signatureHeader)`.
Невалідна довжина підпису → `ErrCallbackBadLength`; невалідний MAC →
`ErrCallbackSignatureMismatch` — окремі sentinel-и для security-телеметрії.
Тіло callback розбирається типізовано: `installment.ParseCallback(body)` →
`*OrderStateInfo`. `info.State.IsTerminal()` каже, чи стан фінальний, а `info.IsPaid()` — чи
покупка відбулася: `SUCCESS` із `ACTIVE` або `DONE`. Самого `SUCCESS` замало: його має й
повернуте замовлення (`SUCCESS/RETURNED`).

Готовий `http.Handler` для адреси з `result_callback` —
`installment.NewCallbackHandler`: він обмежує розмір тіла, перевіряє підпис на
сирому тілі, розбирає callback і передає його в `OnEvent` (помилка → 500, інакше
200). Callback-и одного `order_id` обробляються по одному, а `ctx` в `OnEvent` не
скасовується, коли банк розриває з'єднання (межа — `EventTimeout`, 30 с). Дедуплікація
ввімкнена за замовчуванням, у пам'яті цього процесу; для постійного сховища задайте
`Dedup`, `DedupContext` або `DedupClaim`, як в еквайрингу, а `NoDedup` її вимикає. Ключ —
`order_id|state|order_sub_state` (`installment.DedupKey`). Повторний callback отримує
200 без `OnEvent`; помилка `OnEvent` звільняє ключ і дає 500, бо ключ, що лишився
записаним після збою, відповів би на повторний callback 200 без обробки. Паніка
`OnEvent` теж звільняє ключ, а тоді йде далі як паніка обробника (`net/http` обриває
з'єднання без відповіді). Без
постійного дедуплікатора записуйте цей ключ у тій самій транзакції, що й роботу, або
видаляйте, коли робота не вдалася. Дедуплікатор не захищає від повтору чужого запиту:
підпис не покриває часу, а дедуплікатор у пам'яті забуває ключі після перезапуску й
найстаріший ключ, коли їх більше за місткість (типово 100 000), тож повторний callback
може знову запустити `OnEvent`. Callback —
лише підказка: прочитайте стан через
`OrderState`, на `WAITING_FOR_STORE_CONFIRM` видайте товар (один раз на `order_id`) і
тоді викличте `ConfirmOrder`, як у схемі зі специфікації. Товар із QR-кошика видають на
`SUCCESS/ACTIVE`, без `ConfirmOrder`. Якщо `ConfirmOrder` повернув
помилку, перевірте замовлення через `OrderState` ще раз. Замовлення, callback якого не
прийшов, теж перевіряйте через `OrderState`.

```go
h, err := installment.NewCallbackHandler(installment.CallbackHandlerOptions{
    Client:  cli,
    OnEvent: func(ctx context.Context, info *installment.OrderStateInfo) error {
        return orders.QueueCheck(ctx, info.OrderID) // ваша черга
    },
    // Dedup, DedupContext чи DedupClaim — постійне сховище; типово — пам'ять процесу
})
if err != nil { return err }
http.Handle("POST /api/chast/cb", h)
```

Усі money-поля installment (`TotalSum`, `Sum`, `Reverse.Sum`, `Commission`,
`CreditAmount` тощо) — це `installment.Money` із exact-decimal JSON
serializer (int64 копійок всередині, MarshalJSON через рядкову арифметику).
float64 на парсингу/серіалізації не з'являється — `0.10`/`0.20`/`0.30`
round-trip точно.

## Швидкий старт: Jar (банки)

```go
import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"

cli, err := jar.New()
if err != nil { return err }

// 1) Якщо знаєш longJarId (з URL віджета; тут умовний) — одразу /bank/jar/{id}:
info, err := cli.ByLongID(ctx, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
if err != nil { return err }
fmt.Println(info.Title, info.Money(), "/", info.GoalMoney())

// 2) Якщо є тільки share-посилання:
id, err := jar.ParseShareLink("https://send.monobank.ua/jar/AAAAAAAAAA")
if err != nil { return err }
short, err := cli.ByShortID(ctx, id)
if err != nil { return err }
// → short.LongJarID можна закешувати й далі ходити в ByLongID
```

Обидва ендпоінти без авторизації, read-only. Ліміти на `send.monobank.ua`
суворіші — кешуй `LongJarID` і ходи лише в `ByLongID` для регулярних оновлень.

`ByLongID` повертає помилку, якщо у відповіді немає `jarId`, `amount` чи `currency`.
`ByShortID` повертає помилку, якщо ID у відповіді порожній, і повертає відповідь без балансу: тоді `HasJarAmount` дорівнює `false`, а
`JarAmount` — 0.

`ByLongID` і `ByShortID` самі повторюють запит після 429, 5xx (крім 501 і 505) або мережевої помилки: 3 спроби разом із
першою, базова пауза 500 мс, щонайбільше 30 с, з повагою до `Retry-After`, як і в решти
клієнтів SDK. `ByShortID` — `POST`; банк його не документує, а SDK вважає його читанням, тож запит
може піти більше ніж раз. Обмежуйте виклик дедлайном контексту.
`jar.WithRetry(attempts, base, max)` змінює числа, `jar.WithRetry(1, 0, 0)` вимикає повтори.

> Банка — для зборів. Приймати на неї оплату за товари чи послуги — неофіційний
> спосіб, а приймання платежів регулює НБУ. Так робити не варто, а якщо робите,
> це на вашій совісті. Для продажів є [еквайринг](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring).

## Можливості

### Базовий клієнт ([root])

- `monobank.New(opts...)` — `*http.Client`, `HTTPDoer`, base URL, retry,
  auth, slog-логер, request/response hooks, клієнтський rate limiter.
- Вбудований `*http.Client` має таймаут 60 с на кожну спробу, з них до 10 с на
  зʼєднання; так само в `installment`, `jar` і `openbanking.NewMTLSHTTPClient`. Власний
  клієнт із `WithHTTPClient` зберігає свій таймаут; змінити лише таймаут:
  `monobank.WithHTTPClient(&http.Client{Timeout: d})`.
- `WithBaseURL(uri)` — шлях у `uri` стає префіксом кожного запиту
  (`https://proxy.example/mono` → `.../mono/personal/client-info`), для
  reverse proxy, що маршрутизує за префіксом і знімає його. Підпис
  `corporate` покриває шлях без префікса. Для самих API передавайте
  лише схему й хост. Адреса без схеми чи хоста, з логіном, query, fragment
  або портом поза 1–65535 дає `ErrInvalidURL` з першого запиту.
- `WithMaxResponseSize(n)` — найбільше тіло відповіді (типово 64 МіБ);
  довше дає `ErrResponseTooLarge`. З тіла помилки `APIError.Body`
  читаються перші 64 КіБ. Порожнє тіло там, де очікується JSON, дає
  `ErrEmptyResponse` (204 і методи без тіла відповіді — без змін).
- Безпечні для повтору запити типово повторюються на 429 і 5xx (крім 501 і 505, де повтор не допоможе): 3 спроби
  разом із першою, експонентна пауза з jitter від 500 мс, щонайбільше 30 с,
  з повагою до `Retry-After`. `WithRetry(attempts, base, max)` змінює ці
  числа, `WithRetry(1, 0, 0)` вимикає повтори (наприклад, коли їх уже робить
  ваш `*http.Client`). Після мережевої помилки, також коли обірвалася
  відповідь, повторюються лише читання й
  запити з `Idempotency-Key`, а якщо відповіді не було зовсім, то й видалення
  в `business` та `RevokeConsent` і `CancelPayment` в `openbanking`; якщо зʼєднатися не вдалося зовсім, нічого не
  надіслано, тож повторюється будь-який запит. Для записів останнє діє лише зі
  стандартним транспортом (`*http.Transport`): інший, зокрема обгортка, може не
  повідомляти про свої зʼєднання. Якщо результат запису невідомий (відповідь загубилася
  чи непридатна, 408, 5xx), помилка каже, що операція могла виконатися, а
  `monobank.MayHaveBeenDone(err)` дорівнює `true`: перевірте стан, перш ніж
  повторювати. `installment` має власний клієнт і `installment.WithRetry`
  з тими самими числами: повторює лише виклики, що читають, а ті, що
  створюють чи змінюють, надсилає один раз; `jar`
  повторює `ByLongID` і `ByShortID` сам, див. розділ про Jar.
- `WithRateLimiter(RateLimiter)` — клієнтський throttle (див. розділ
  «Rate limits» нижче).
- `WithStatementPacing(d)` — пауза між запитами діапазонних виписок
  `personal` (типово 60 с, `0` вимикає).
- `acquiring.WithCMS(name, version)` — заголовки `X-Cms` / `X-Cms-Version`
  для CMS-модулів.
- `WithUnsafeRetries(bool)` — за замовчуванням POST/PATCH ретраяться
  ЛИШЕ за наявності заголовка `Idempotency-Key` (інакше 502 від
  балансера може створити дублікат операції). Опція вмикає повтори для решти
  POST/PATCH (наприклад, адрес вебхуків чи контактів), крім тих, чий godoc каже,
  що запит надсилається один раз. Виклики, що рухають гроші
  або створюють те, що можна оплатити (рахунки, повернення, платежі, підписки),
  і згоди Open Banking надсилаються один раз і з нею. Винятки —
  `business.SearchSalaryRegistryRecipients`, `personal.PaymentStatus`,
  `corporate.RegistrationStatus` і
  `openbanking.TestCertificateStatus`: вони лише читають і повторюються без
  `WithUnsafeRetries`.
- `APIError` — типізована помилка з методом, URL, отриманим/очікуваним
  статусом, розпарсеними `ErrorDescription` і `ErrorCode` (його шлють
  corp-api як `errorCode`, acquiring і relay як `errCode`), `TraceID` та сирим body. Реалізує
  `errors.Is` проти sentinel-помилок (див. нижче). У тексті помилки — статус, метод,
  шаблон маршруту, код і опис; тіла й значень зі шляху там немає.
- `WithRequestHook` / `WithResponseHook` — підключіть власні метрики чи
  трейсинг без замін транспорту. Перезаписують один одного — щоб
  ДОДАТИ hook поверх існуючого (наприклад, application hook +
  OpenTelemetry): `Client.ChainRequestHook(fn)` / `ChainResponseHook(fn)`.
  Для повноцінного middleware-chain — `WithRoundTripper(http.RoundTripper)`:
  чистий слот під OpenTelemetry / Datadog / circuit-breaker, що зберігає
  таймаут і Cookie-jar вбудованого `*http.Client`.
- `WithUserAgentPrefix(string)` — додає частину застосунку перед SDK-частиною `User-Agent`:
  `monobank.WithUserAgentPrefix("acme/1.2.3")` дає
  `acme/1.2.3 go-monobank-sdk/vX.Y.Z (linux; goX.Y.Z)`. Mono використовує його у
  support-кейсах для розрізнення твого сервісу серед інших юзерів SDK. Такі самі опції мають
  `jar` та `installment`. Дозволено лише видимі символи ASCII і пробіли всередині (пробіли й
  табуляції на краях прибираються), тож назву пиши латиницею. Порожнє чи інше значення
  відхиляється: кожен виклик повертає `monobank.ErrInvalidUserAgent`, нічого не надсилаючи (у
  `jar` та `installment` помилку повертає `New`). Не вказуй там секретів чи персональних даних:
  значення бачить банк.
- `WithUserAgent(string)` — замінює `User-Agent` цілком; SDK-частину для власного значення дає
  `monobank.UserAgent()`. Порожнє значення чи з самих пробілів ігнорується, а з переносом рядка
  чи іншим керівним символом ASCII, крім табуляції, кожен виклик повертає
  `monobank.ErrInvalidUserAgent`.
- `Client.Close() error` — реалізує `io.Closer`; зупиняє sweeper
  фоновим `KeyedLimiter`. Безпечно викликати на клієнті без лімітера.

### Insecure base URL

За замовчуванням `WithBaseURL("http://...")` для не-loopback-хоста
повертає `monobank.ErrInsecureBaseURL` із першого `Do` — щоб
конфігураційна помилка не призвела до відправлення X-Token у
відкритому вигляді. Loopback дозволений завжди — і `localhost` у будь-якому регістрі, і
вся `127.0.0.0/8`, і `::1` (через `net.IP.IsLoopback`, не лише
дослівні `localhost`/`127.0.0.1`). Свідомо обійти для MITM-проксі
чи staging-у за VPN-ом:

```go
cli := personal.New(token,
    monobank.WithInsecureBaseURL(true),
    monobank.WithBaseURL("http://staging.example.com"),
)
// Порядок опцій не важить — New робить two-pass apply.
```

Та сама гарда у `installment.New`, `jar.New`, `corporate.Client.Auth`
(для `X-Callback URL`; колбек необовʼязковий — без нього підтвердження
відстежується опитуванням `CheckAuth`, де очікування — це 401
«X-Request-Id unauthorized», див. `corporate.IsAuthPending` і
`corporate.AuthReasonOf`) і для `ResultCallback` в `installment`. Кожен з пакетів має власну
`WithInsecureBaseURL` / `AllowInsecureCallback` / `WithInsecureResultCallback` для opt-out.

### Маскування токенів і персональних даних

Типи, що містять токен, ключ чи персональні дані, реалізують
`slog.LogValuer` і `fmt.Formatter` з однаковою маскою:

```go
slog.Info("auth", "creds", auth.NewPersonal(token))
// → ... creds=auth.Personal{token:***}
fmt.Printf("%+v\n", account) // {id:*** … iban:UA***6001 cardMasks:[****1234] …}
```

Що покрито:

- **Секрети.** `auth.Personal`, `auth.CorpAuthMaker`,
  `business.TokenAuth`, `business.WebhookHandlerOptions` (підписні секрети),
  `business.TokenCredentials`, `business.TokenHandlerOptions`,
  `acquiring.TokenAuth`, `installment.Client` (значення й вказівник),
  `openbanking.MTLSConfig`: у slog і в `fmt` з будь-яким дієсловом
  (`%v`, `%+v`, `%#v`, `%s`…). `json.Marshal` дає `{"Token":"***"}` для
  обох `TokenAuth`, маскує обидва поля `business.TokenCredentials`, а для
  `MTLSConfig` пропускає `KeyPEM`. Клієнти
  (`monobank.Client` з будь-яким авторизатором із `monobank.WithAuth`,
  клієнти `personal`, `business`, `acquiring`, `corporate`,
  `installment`) при друку теж не показують токен чи ключ.
- **Персональні й карткові дані.** Типи з `LogValue` у `bank`,
  `business`, `acquiring`, `openbanking`, `installment`, `corporate`,
  `jar`, `webhook`: IBAN → країна й останні 4, номер картки →
  останні 4, імʼя → перша літера й `***` (довжини не видно), РНОКПП/ЄДРПОУ,
  номери документів, `clientId`, id рахунків і банок у `bank`, CVV, термін
  дії й токени карток → `***`, `sendId` і id квитанцій не показуються,
  вільний текст (призначення, коментарі), зарплата й `leClientID` у
  `business`, а в `jar` і назва банки, імʼя власника та зображення → лише
  ознака наявності. IBAN до 8 символів, маска картки до 6 або значення з
  не-ASCII символом приховується цілком. Імʼя контрагента в
  `bank.Transaction` і `business.WebhookPayment`, а в останньому й обидва
  IBAN → `***`. `acquiring` маскує запити, відповіді, позиції кошика, рядки
  виписки, дані мерчанта, співробітників, субмерчантів і отримувачів
  спліту: імена, IBAN і маски карток (`maskedPan`) → `***` цілком, тексти
  замовлення (`reference`, `destination`, `comment`, `extRef`), назви
  товарів і файли → ознака наявності, email і `metadata` → кількість; id
  платежів, суми, статуси й валюти видно. `installment`, `openbanking` і
  `corporate` маскують і запити, і відповіді: телефони та email
  приховано цілком, назви товарів, магазину й торгової точки → ознака наявності,
  списки товарів і `sendIds` → кількість; від ID згоди в `openbanking` видно лише останні 4
  символи, а коротший за 9 символів приховано. Подія вебхука (`webhook.Response`,
  `acquiring.InvoiceStatusResponse`) і відповіді на кшталт
  `bank.ClientInfo` маскуються цілком. Повний перелік — типи з методом
  `LogValue` у godoc.
- У `fmt` і slog клієнти `jar`, `personal`, `corporate`, `business`,
  `acquiring`, `openbanking`, `bank` і `monobank.Client` показують лише
  тип та замасковані базові адреси. `acquiring` також показує режим.
  Токени, ключі й User-Agent приховано.
- **Адреси.** У тих самих типах від URL лишаються схема, хост і порт,
  від адреси власної схеми застосунку — лише схема (`myapp://***`), а без
  `//` після двокрапки (`myapp:done`) або з невидимим чи керівним символом
  або хибним UTF-8 у хості — `***`. Посилання `openbanking`
  (`_links`) показуються лише ознакою наявності. Так само, як адреси,
  показуються посилання `acquiring` на сторінки оплати, QR, 3-D Secure і
  чека. Де адреса сама є
  секретом, видно тільки, що її задано.

Чого маска не робить:

- Типізований nil-вказівник на відповідь чи клієнта, переданий у slog
  напряму, дає не `<nil>`, а текст паніки («LogValue panicked») зі
  стеком: метод `LogValue` має отримувач-значення. Перевіряйте вказівник
  на nil перед записом: у разі помилки запишіть лише помилку або
  передайте `fmt.Sprint(response)` для тексту `<nil>`. Непорожній
  вказівник передавайте напряму, щоб зберегти структуровані поля.
- `json.Marshal` DTO не маскується: JSON — це формат обміну з банком.
  Тому `slog.NewJSONHandler` маскує значення, передане в slog
  напряму, але не DTO у вашій структурі, зрізі чи map, зокрема зріз,
  який повертає метод клієнта (`Statement`, `Wallet` в `acquiring`).
  Передавайте в slog сам DTO, елементи записуйте окремо або лише їх
  кількість.
- `fmt` не викликає методів у неекспортованих полях. DTO в
  неекспортованому полі вашої структури друкується як є. Токени й
  ключі SDK зберігає так, що їх не видно й там. Так само клієнт SDK у
  неекспортованому полі не показує токен чи ключ, але його базова адреса
  й User-Agent можуть надрукуватися як є.
- Вказівник на звичайний зріз, map чи власну структуру з DTO
  (`*[]installment.Product`), який лежить у структурі, зрізі чи map,
  `fmt` з `%s` і `%q` друкує без маски: дієслово вказівнику не підходить,
  і методи елементів не викликаються. Беріть `%v` або іменований тип
  списку з SDK (`bank.Accounts`, `business.Contacts`,
  `openbanking.AccountList`), який маскує себе сам.
- `%p` і `%w` зі значенням, яке не є помилкою, `fmt` обробляє сам, без
  `Format`, тож маска не діє. Це стосується всіх типів SDK.
- Маскування працює для `fmt` і slog. Інструменти, що читають поля
  через reflection в обхід методів (дампери на кшталт `go-spew`,
  налагоджувачі), бачать значення як є.
- `GODEBUG=http2debug=1` або `2` змушує `net/http` писати в лог заголовки
  кожного запиту HTTP/2, разом із токеном, повз маскування SDK. Вмикайте це лише для
  локального налагодження з тестовим токеном.
- Явно записане поле (`slog.String("iban", acc.IBAN)`) SDK не
  маскує.

### Rate limits

Mono обмежує більшість endpoint-ів — наприклад, `/personal/client-info`
і `/personal/statement/{account}/…` дозволяють «не частіше ніж 1 раз у
60 секунд». Підтримка monobank (грудень 2026) сказала, що ліміт виписки
рахується на токен, а не на рахунок. Поза лімітом сервер повертає `429`;
заголовок `Retry-After` для personal API не задокументований, але якщо
він прийде, повтор його врахує. Пауза, довша за `maxDelay` (типово
30 с), не витримується: повтори припиняються, помилка повертається
одразу, а пауза є в `APIError.RetryAfter`. Без заголовка пауза теж не
довша за `maxDelay`, тож сам по собі retry 60 секунд не перечекає:
типові дві повторні спроби йдуть протягом приблизно 1,5 с.
corp-api шле `X-Rate-Limit-Retry-After-Seconds` — його враховано так
само.

`personal.Client.TransactionsRange` / `TransactionsRangeIter` самі
витримують паузу між своїми запитами (`WithStatementPacing`, типово
60 с); окремі виклики й клієнти між собою не координуються.

> При систематичному перевищенні лімітів edge Mono (AWS) може віддати
> `403` з HTML-тілом (а не JSON `errorDescription`) і заблокувати IP
> приблизно на добу — це не те саме, що `403` про права токена.
> Sentinel `ErrForbidden` все одно зматчиться за статусом, але
> `APIError.IsEdgeBlock()` поверне true.
> Не ретрайте такий `403` агресивно. (Поведінка недокументована офіційно,
> описана [community-докою](https://github.com/andrew-demb/monobank-api-community-docs).)

Щоб не вистрілити в `429` з самого початку, додайте `WithRateLimiter`:

```go
import (
    "time"

    monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

lim := monobank.NewLimiter(time.Minute, 1) // 1 запит / 60 с
cli := personal.New(token,
    monobank.WithRateLimiter(lim),
)
```

`Wait` викликається перед кожною спробою, включно з повтором після `429`
чи 5xx, тож кожна спроба бере з лімітера один токен. Сигнатура
`RateLimiter.Wait(ctx)` сумісна з `*golang.org/x/time/rate.Limiter` —
підставляйте, якщо вам потрібні дрібніші налаштування. Повтори теж чекають на
лімітер (виклики чекають у порядку черги, а очікування, довше за дедлайн
контексту, завершується помилкою одразу): якщо банк постійно відповідає 503, виклик із цим прикладом триває
близько 2 хвилин, а якщо токен щойно витрачено — до 3, тож задавайте дедлайн
контексту.

Ліміт виписки рахується на токен, тож використовуйте один `Limiter` на токен
для всіх його викликів виписки, незалежно від рахунку. `KeyedLimiter` створює
окрему корзину на кожен ключ. Без явного ключа персональний клієнт задає
типовий ключ маршруту: одна корзина на всі виписки клієнта, окрема на кожен
маршрут платежів, а `ClientInfo` та решта викликів ділять порожній ключ. Для рахунків,
балансів і виписки `openbanking` типовий ключ — ID згоди. Явний
`monobank.WithLimiterKey` має пріоритет над ключем маршруту. Тому, якщо один
`KeyedLimiter` обслуговує кілька токенів, задавайте явний ключ на кожен токен.
За `idleTTL > 0` корзини, до яких не зверталися довше, видаляє фоновий
sweeper, щоб мапа не росла безкінечно (`idleTTL <= 0` вимикає eviction —
годиться для коротких CLI-утиліт, але у long-running сервісах задавайте
розумне значення, ~10× за `every`). Корзина видаляється лише тоді, коли вона
знову повна і на ній ніхто не чекає, тож видалення не дає обійти ліміт.

### Структуровані помилки

Personal, corporate і business API повертають помилки у форматі
`{"errorDescription": "..."}`, acquiring — `{"errCode": "...", "errText": "..."}`. Опис
(`errorDescription`, `errText` або `message`) лежить у полі `APIError.ErrorDescription`:

```go
_, err := cli.ClientInfo(ctx)

// Sentinel-помилки за статусом — для типового control-flow:
switch {
case errors.Is(err, monobank.ErrUnauthorized):    // 401
    log.Println("токен невалідний")
case errors.Is(err, monobank.ErrForbidden):       // 403
    log.Println("токен не має прав на endpoint")
case errors.Is(err, monobank.ErrNotFound):        // 404
    log.Println("сутність не існує")
case errors.Is(err, monobank.ErrTooManyRequests): // 429
    log.Println("rate-limit перевищено")
}

// Повний APIError — коли треба ErrorDescription, raw body тощо:
var apiErr *monobank.APIError
if errors.As(err, &apiErr) {
    log.Printf("HTTP %d: %s", apiErr.StatusCode, apiErr.ErrorDescription)
    // apiErr.Body — оригінальні байти, якщо потрібен власний парсинг.
}
```

`monobank.NotSent(err)` каже, що запит точно не дійшов до банку: SDK відмовив йому сам
або не вдалося зʼєднатися. `false` означає «надіслано або невідомо».

`monobank.MayHaveBeenDone(err)` доповнює її: виклик щось змінює, і банк міг його виконати, попри
помилку (відповідь загубилася, не встигла чи непридатна, 408, 5xx). Це `true` і тоді, коли
остання відповідь — звичайна 400, а відповідь на попередню спробу загубилася. Спершу знайдіть
платіж, а тоді вирішуйте, чи повторювати. Для читань і відмов — `false`; разом із `NotSent`
`true` не буває ніколи. Передавайте саму помилку, яку повернув метод, а не `*APIError`, витягнуту
через `errors.As`, і не копію її тексту.

Рядок списку, який не вдалося прочитати, — це `*monobank.RowError` з його номером, а решта рядків
приходить. Ітератор після нього йде далі, тож `continue` дочитає решту. Якщо не прочитався запис
списку всередині одного обʼєкта, наприклад повернення в `acquiring.InvoiceStatus`, помилка приходить
поруч з обʼєктом, але це не `RowError`: обʼєкт неповний.

```go
var row *monobank.RowError
if errors.As(err, &row) {
    log.Print(err) // список неповний
    continue
}
```

`apiErr.IsEdgeBlock()` відрізняє блокування адреси на межі мережі банку (403 зі сторінкою)
від відмови API, `apiErr.IsVPNBlocked()` — відмову через VPN чи проксі. `apiErr.TraceID`
назвіть підтримці банку.

Open Banking повертає список повідомлень. Код і текст першого стоять у `ErrorCode` і
`ErrorDescription` та в тексті помилки, усі дає `openbanking.Messages(err)`. Якщо банк
прийняв запит на створення (201), а відповідь неповна, помилка — `*openbanking.AcceptedError`:
не повторюйте виклик, прочитане лежить у результаті, який метод повертає разом із нею.
Перевіряйте її першою, до `context.DeadlineExceeded` та інших причин для повтору: така
причина може бути всередині неї.

`installment` має власний формат і власний `installment.APIError` з полями
`Message`, `TraceID`, `RetryAfter`, `Route`. Підпис callback порівнюється або з
`installment.ErrCallbackBadLength` (для wrong-length header), або з
`installment.ErrCallbackSignatureMismatch` (для wrong MAC) — окремі
sentinels дозволяють security-телеметрії розрізняти "malformed request"
і "forgery attempt".

Інші локальні sentinel-помилки, які варто знати:

- `monobank.{ErrEmptyRequest, ErrInvalidURL, ErrInsecureBaseURL, ErrEmptyResponse, ErrResponseTooLarge, ErrInvalidUserAgent}`
- `auth.{ErrEmptyToken, ErrInvalidToken}` — порожній X-Token або такий, що починається чи закінчується пробілом або має недозволений у заголовку символ, відхиляється до першого запиту.
- `business.{ErrIdempotencyKeyRequired, ErrInvalidRequest, ErrInvalidTimeRange, ErrInvalidWebhook, ErrInvalidWebhookHandler, ErrNilRequest, ErrUnknownCurrency, ErrWebhookBadSignature, ErrWebhookHeader, ErrWebhookStale, ErrWebhookToken, ErrWebhookVersion}`
- `installment.{ErrBelowMinimum, ErrEmptyOrderID, ErrEmptyStoreReturnID, ErrEmptyDate, ErrInvalidDate, ErrEmptyPhone, ErrInvalidPhone, ErrEmptyQRID, ErrInvalidStoreOrderID, ErrEmptyResultCallback, ErrInvalidResultCallback, ErrInvalidInvoice, ErrInvalidPrograms, ErrEmptyProducts, ErrInvalidProductName, ErrInvalidProductCount, ErrInvalidEDRPOUCode, ErrEmptyStoreID, ErrInvalidStoreID, ErrEmptySecret, ErrInsecureBaseURL, ErrInvalidBaseURL, ErrInvalidUserAgent}`
- `acquiring.{ErrEmptyID, ErrInvalidPaymentType, ErrSaveCardRequired, ErrEmptyRedirectURL, ErrDestinationTooLong, ErrCommentTooLong, ErrTooManyMetadata, ErrInvalidDiscount, ErrInvalidRequest, ErrInvalidMonoPayKey, ErrInvalidMonoPayPayload, ErrInvalidMonoPayRequestID, ErrBadSignature, ErrWebhookStale, ErrWebhookNoTimestamp}`
- `personal.{ErrEmptyID, ErrInsecureWebHook, ErrInvalidWebHook}`
- `corporate.{ErrInsecureCallback, ErrInvalidCallback, ErrInsecureWebHook, ErrInvalidWebHook, ErrInvalidRegistration, ErrInvalidCompanyName, ErrInvalidCompanyUpdate, ErrInvalidPermissions, ErrInvalidSendID, ErrInvalidSignatureRequest, ErrPublicKeyMismatch, ErrNoPublicKey, ErrLogoTooLarge, ErrLogoWrongType, ErrEmptyAuthMaker, ErrEmptyID, ErrNilRequest}`
- `openbanking.{ErrEmptyID, ErrInvalidCA, ErrInvalidRequest, ErrMissingBookingStatus, ErrMissingConsentID, ErrMissingPSUIPAddress, ErrNilRequest, ErrNoClientCert, ErrOutcomeUnknown, ErrRepeatedPage, ErrUnreadablePageLink, ErrUnreadableRow}`
- `jar.{ErrNotFound, ErrRateLimited, ErrEmptyJarID, ErrEmptyClientID, ErrInvalidClientID, ErrInsecureBaseURL, ErrInvalidBaseURL, ErrInvalidUserAgent, ErrInvalidPayLink, ErrInvalidShareLink}`
- `money.ErrOverflow` — int64 overflow на `Add/Sub/Mul`.

Порожні ідентифікатори в шляху, query чи тілі та ті, що складаються лише з пробільних
символів, SDK відхиляє до відправлення. Перевіряйте `ErrEmptyID` у `acquiring`,
`personal`, `corporate` і `openbanking`, `business.ErrInvalidRequest` (для `Operation` —
`business.ErrOperationRefRequired`), `jar.ErrEmptyJarID` або `jar.ErrEmptyClientID` через `errors.Is`.

Пробільний `Consent-ID` дає `openbanking.ErrMissingConsentID`. У гарантійному листі дату
рахунку можна пропустити. Некоректна дата (потрібно `YYYY-MM-DD`) дає
`installment.ErrInvalidInvoice`.

### `bank` — публічні endpoint-и

- `Rates(ctx)` — поточні курси банку.
- `Rates.Convert(amount Money, to Code)` — конвертує суму за курсом
  банку для пари, у будь-якому напрямку. Якщо такого немає, рахує через
  гривню: це оцінка, а не курс банку. Якщо немає і цих курсів, повертається
  `bank.ErrNoRate`.
- `Rates.Pair(a, b Code)` — рядок із ціною `a` у валюті `b`.
- `ServerKey(ctx)` — публічний ECDSA-ключ для верифікації webhook;
  кешується, рефрешиться автоматично у `webhook.Handler`.

### `webhook` — серверна сторона

- `Verify(pub, body, signatureB64)` — приймає і raw `r||s`, і ASN.1 DER.
- `Parse(body)` → `*Response` з типізованими полями (transaction, mcc,
  amount, balance, opAmount, currencyCode, hold тощо).
- `NewHandler(ctx, Options)` — готовий `http.Handler`: верифікація,
  парсинг, дедуп, авторефреш ключа. Сам конструктор не ходить у мережу:
  ключ завантажується на першому POST, якому він потрібен.
- `Handler.Warm(ctx)` — завантажити ключ одразу й отримати помилку, якщо
  банк недоступний (`NewHandler`, тоді `Warm`). Рекомендовано на старті:
  крім раннього збою, це виносить запит ключа з 5 с першої доставки.
  Обмежений дедлайном `ctx`, без нього — 10 с.
- Дедуплікація ввімкнена за замовчуванням: без `Dedup`, `DedupContext` і
  `DedupClaim` обробник бере власний `MemoryDeduper` на 100 000 подій (повний займає
  приблизно 13–25 МБ). Він живе в одному процесі: після перезапуску порожній, інші процеси його не
  бачать. `Options.NoDedup` вимикає дедуплікацію; разом із дедуплікатором
  це помилка `ErrDedupConflict`.
- `Options.DedupContext` (`ContextDeduper`) — дедуп для сховищ із
  контекстом і помилками (Redis, SQL). Помилка `Has` → 503 без виклику
  `OnEvent`; помилка `Add` після успішного `OnEvent` → 200 і `OnError`.
  Mono повторює вебхук через 60 і 600 с, а тоді вимикає його, тож збій
  сховища на ~11 хвилин і довше може вимкнути вебхук. Підтримка банку
  підтвердила (30.12.2026): після трьох невдалих доставок його треба
  зареєструвати знову через `SetWebHook`, щоб отримувати наступні
  транзакції. Разом із `Dedup` задавати не можна (`ErrDedupConflict`).
- `NewMemoryDeduper(n)` — LRU-set на `Data.Transaction.ID` (id транзакції
  з payload-у); підставте власну реалізацію `Deduper` для Redis/SQL —
  in-memory deduper втрачає стан при рестарті, що дозволяє replay
  валідно підписаного webhook-у. Нульове значення `MemoryDeduper` теж
  готове до роботи (місткість 100 000); коли ключів більше за місткість,
  забувається найдавніше використаний, і повторна доставка з ним знову запустить
  `OnEvent`. Якщо забуто ключ, використаний менш ніж 11 хвилин тому,
  `OnError` отримає про це помилку: збільште місткість.
- `Options.MaxBodyBytes` — стеля на розмір тіла запиту (за дефолтом
  1 MiB через `DefaultMaxBodyBytes`). Захист від OOM на публічно
  доступному webhook-URL.
- Запит серверного ключа спільний для конкурентних запитів і дроселюється:
  наступний не раніше ніж через 30 с після успішного й 5 с після невдалого.
  Доставка чекає на нього до 3 с від свого приходу й отримує 503, а сам запит
  триває далі (до 45 с), і наступна доставка вже має ключ. Лімітер клієнта
  (`WithRateLimiter`) цих запитів не затримує; прямий виклик `ServerKey` чи
  `PubKey` на нього чекає.
- Поки дедуплікацію не вимкнено, одночасні доставки тієї самої транзакції
  виконуються по черзі в межах процесу, тож `OnEvent` не запуститься двічі.
  Друга чекає до 3 с від свого приходу (разом з очікуванням ключа), потім
  отримує 503. Для кількох реплік — `DedupClaim` (`ClaimDeduper`) або
  `DedupToken` (`TokenDeduper`, те саме з токеном, за яким сховище впізнає свою
  оренду): атомарний `Claim` у спільному сховищі, далі `Complete` чи `Release`;
  доставка, яку тримає інша репліка, отримує 503. Оренда в сховищі має бути
  довшою за `EventTimeout` плюс 4 с (з relay плюс 8 с) і коротшою за 60 с.
  Кожен виклик сховища має 2 с (з `Record` relay є ще спільна межа, див.
  `EventTimeout`): якщо `Has` чи `Claim` не встигає, відповідь 503. Помилка
  `OnEvent` звільняє ключ і дає 500; паніка теж звільняє ключ, а тоді йде далі
  як паніка обробника (`net/http` обриває відповідь: з'єднання в HTTP/1.x,
  потік в HTTP/2).
- `Options.Accounts` — список id рахунків і банок; `nil` пропускає всі
  події, порожній список чи порожній id — помилка `ErrInvalidAccounts`.
  Події по інших рахунках отримують 200 без дедуплікатора й `OnEvent` і
  йдуть в `OnOtherAccount`; подія, яку `Parse` не розбирає, туди не йде, а
  потрапляє в `OnError` з `ErrUnparsedOtherAccount`.
- `Options.OnPayment` отримує кінцевий стан платежу, створеного через
  `personal.Client.CreatePayment` без `callbackUrl`: за специфікацією банк
  надсилає його на вебхук токена. Чи підписує банк цей запит, специфікація не
  каже; без дійсного підпису відповідь 401, як і для решти. Помилка функції —
  500 і повторна доставка.
- `Options.OnUnparsed` отримує підписану подію, яку `Parse` не розбирає (також
  з ключем, що повторюється в об'єкті на будь-якій глибині) або в
  якій немає `id`, `time`, `amount` чи `currencyCode` (а з `Accounts` — рахунку)
  (`*webhook.Unparsed`): сире тіло `Body` і причину `Reason` — шлях поля й
  JSON-типи, без значень із тіла. Повернув `nil` — 200, помилку — 500, і
  Mono повторить доставку. Без `OnUnparsed` така подія отримує 200, а
  `OnError` — помилку з `ErrUnparsed`, текст якої — `Unparsed.Message()`:
  причина й посилання на нове issue в репозиторії SDK із заповненим звітом
  (`Unparsed.Report()`: версія SDK, платформа й версія Go, вид `unparsed`,
  місце `webhook:statement`, причина, тіло з JSON-типами замість значень;
  лишаються тільки ключі, які знає SDK, і відомий `type`). Саме нічого не
  надсилається. Посилання відкриває форму «Undocumented API behaviour»
  (спільну з monobank-rs) із заповненими полями; якщо його не відкрити,
  вставте частини `Unparsed.Report()` у ті самі поля форми вручну.
  Перш ніж надіслати, прочитайте звіт. Дедуплікатор бачить таку подію під
  ключем `sha256:<hex SHA-256 тіла>`. З `Accounts` подія, рахунок якої
  читається з тіла (`data.account`, як його читає relay) і не входить у
  список, отримує 200 без `OnUnparsed`, а `OnError` — помилку з
  `ErrUnparsedOtherAccount`; подія, рахунок якої не прочитати, йде в
  `OnUnparsed`. Подія невідомого типу, навіть з іншою формою `data`, йде в
  `OnUnknownEvent`, раз на тіло: помилка — 500 і повторна доставка. Старіша
  `OnUnknownType` помилки не повертає; задати можна лише одну з них. Без обох
  відповідь 200, а `OnError` отримує `ErrUnknownType`.
- `Options.EventTimeout` (типово 30 с) обмежує `OnEvent`. Його контекст
  зберігає значення запиту, але не скасовується разом із ним. Час до `OnEvent`
  сюди не входить: до 3 с від приходу доставки на очікування і час на сховища —
  перевірку дедуплікатора й `Record` relay: до 2 с на виклик, а разом до 4 с
  від приходу доставки або 2 с на всі виклики, залежно від того, що закінчиться
  пізніше. Перевірка в `Record` має щонайменше 0,5 с, а запис події, яку relay
  вже поставив у чергу, — 1 с. Обробник відповідає після `OnEvent`. При зупинці
  викличте `http.Server.Shutdown`, потім `WaitForHandlers`, і дайте їм на 10 с
  більше, ніж `EventTimeout`. `WaitForHandlers` мають усі обробники вебхуків і
  callback-ів.
- Підпис, що не перевірився, коли `X-Key-Id` відрізняється від ключа в
  кеші, отримує 401 лише після перевірки ключем, отриманим уже після
  приходу запиту. Поки такого ключа отримати не можна (30 с після
  будь-якого запиту ключа, зокрема одразу після `Warm`, або поки
  провайдер ключа падає) — 503, і Mono повторить доставку. Кожен
  відхилений POST іде в `OnError` (без тіла).
- `Options.MaxEventAge` — подія, старша за цей час (за `statementItem.time`),
  отримує 200 і нікуди не йде (`ErrEventTooOld` в `OnError`). Типово
  вимкнено; з `Options.Relay` — 24 год.

### `webhook/relay` — пересилання подій іншим програмам

monobank тримає один вебхук на токен, а програм на одному рахунку буває
кілька. `relay.New` пересилає кожну перевірену подію на адреси з коду, кожну
зі своїм фільтром (протокол `relay/1`, спільний з monobank-rs):

```go
r, err := relay.New(relay.Options{
    Owner: personal.New(token), // події лише рахунків і банок власника
    Targets: []relay.Target{
        {URL: "https://budget.example/mono/<секрет>", Filter: relay.Filter{Direction: relay.Credit}},
        {URL: "http://tickets:8080/hook", AllowInsecure: true}, // квиток на благодійний захід за донат
    },
})
if err != nil { return err }
h, err := webhook.NewHandler(ctx, webhook.Options{Keys: bank.New(), OnEvent: onEvent, Relay: r})
if err != nil { return err }
// При зупинці, до http.Server.Shutdown:
if err := r.Shutdown(ctxWithDeadline); err != nil { log.Print(err) }
// Потім srv.Shutdown і h.WaitForHandlers зі спільним власним таймаутом. Час на
// зупинку контейнера має бути більший за суму обох; типових 10 с у Docker і 30 с у Kubernetes замало.
```

- Ціль отримує запит банку без змін: тіло байт у байт, `X-Sign` і
  `X-Key-Id`. Будь-який приймач, що перевіряє підпис банку, працює як ціль
  без змін; ключ банку він бере з `api.monobank.ua`, не з relay. Крім них
  relay надсилає `Content-Type`, `X-Mono-Relay-Hops` і `User-Agent`, а
  HTTP-бібліотека додає свої (`Host`, `Content-Length` тощо); на
  наявність чи відсутність цих заголовків ціль не має покладатися.
- Відповідь банку не чекає на цілі. Повтори через 60 і 600 с після
  мережевої помилки, таймауту (5 с), 408, 429 чи 5xx; до 4 доставок
  одночасно й до 1024 у черзі на ціль; редиректи й проксі з оточення не
  використовуються. Черга в пам'яті.
- Пересилаються лише події рахунків і банок власника (з client-info через
  `Owner`, не частіше разу на хвилину) і id з `Accounts`; `AnyAccount` —
  усі. Подія відомого рахунку пересилається, хоч би як запізнилася. Якщо
  не вдалося дізнатися, чий рахунок (client-info не прочитано, минуло 3 с
  або від останнього читання — менше хвилини), подія отримує 200, але не
  пересилається, банк її не повторить, а `OnError` отримує повідомлення.
  Щоб нічого не пропустити, вкажіть id власника в `Accounts`. Дайте `Owner` окремий клієнт, без спільного з
  програмою лімітера.
- Повтор банку після помилки `OnEvent` не пересилається вдруге (запис у
  пам'яті й, за бажанням, у `Options.Record`). `X-Mono-Relay-Hops` не дає
  relay-ям зациклитися (не більше 4). Подію, не переслану через лічильник,
  relay пересилає, коли вона приходить знову з меншим, один раз і без
  повторного `OnEvent` (пам'ятає останні 10 000, лише в пам'яті).
  Під'єднуйте застосунки до одного relay напряму, а не через ланцюжок relay.
- `Shutdown(ctx)` зупиняє приймання (503, банк повторить пізніше) і
  чекає на чергу до дедлайну `ctx`. Горутини запускають і інші частини
  SDK; повний перелік у розділі «Background work» файлу
  [`ARCHITECTURE.md`](ARCHITECTURE.md#background-work).
- Цілі бачать персональні дані подій, які пропускає їхній фільтр: скажіть
  про це тим, хто їх запускає.

#### Реєстрація програм через relay

Для благодійного заходу задайте в `Options.Accounts` id банки. Увімкніть
`Options.API` з `IngressURL` обробника банку й окремим `StateFile` для
ключів та адрес. Видайте касі ключ лише на надходження цієї банки.

```go
desk, err := r.IssueKey(ctx, relay.KeyRequest{
    Name: "tickets", Scope: relay.Filter{Accounts: []string{jarID}, Direction: relay.Credit},
})
```

Передайте `desk.Key.Reveal()` захищеним каналом. На окремому HTTPS-хості
в корені розмістіть `r.APIHandler()`. [Приклад каси](examples/relay-charity)
використовує цей хост і ключ через звичайний `personal.New`. Перевіряйте
підписи за ключем безпосередньо з банку.

`SetWebHook` перевіряє HTTPS-адресу через GET (рівно 200 за 5 с).
`ClientInfo` показує першу адресу ключа, `DeleteWebHook(ctx)` звільняє
його слоти. За замовчуванням ключ має один слот. Через `/relay/v1/targets`
можна переглянути цілі, змінити фільтр, призупинити чи видалити ціль.
Фільтр діє разом з обмеженнями ключа. Зареєстрована ціль видаляється після
чергової невдалої спроби, якщо з першої помилки минула доба без успіху й за
цей час їй не вдалося доставити щонайменше три події.
Файл стану містить повні адреси цілей, тож зберігайте його як секрет.

З файлом стану працює лише один процес: `relay.New` блокує файл
`<StateFile>.lock` поруч, чекає до 30 с, доки попередній процес завершиться,
а тоді повертає `relay.ErrStateFileInUse`. Під час оновлення спершу
зупиняйте старий процес (у Kubernetes — стратегія `Recreate`): якщо його
зупиняють лише після готовності нового, новий не запуститься. `Shutdown`
старого процесу має вкластися в ці 30 с. Тримайте файл на локальному диску.
Його каталог має існувати, інакше `relay.New` поверне помилку. Усім процесам
задавайте той самий шлях: файл стану, відкритий через символічне чи жорстке
посилання, для блокування є іншим файлом.

Коли обробник банку вже працює, `r.AdoptExisting(ctx, bankClient)`
додає попередній вебхук як ціль і перемикає банк на relay. Якщо стара
програма сама відновлює свою адресу, вона забере вебхук назад. Переведіть
її на ключ relay і перевіряйте `r.BankWebhookPointsHere(ctx, bankClient)`.

#### Програми, що самі забирають події

Програма, яка не може приймати з'єднання (застосунок на телефоні, пристрій за
NAT), забирає події власним relay-ключем:

```
GET /relay/v1/events/next?after=<курсор>&wait=<0..25>
```

- `200` — одна подія такою, як її надіслав банк, з `X-Sign` і `X-Key-Id`:
  перевіряйте підпис так само, як у вебхука. `204` — за `wait` секунд нічого
  не надійшло. Курсор для наступного запиту — в `X-Mono-Relay-Cursor`.
- Подію підтверджує лише наступний запит з її курсором в `after`, тож доставка
  щонайменше одна: зберігайте курсор після обробки й відкидайте повтори за id.
- Relay тримає події для ключа від його першого запиту: у пам'яті, до 1024 на
  ключ і до `APIOptions.MaxPullBytes` (64 МіБ) на всі ключі; далі відкидає
  найстаріші. Без запитів протягом доби вони зникають. Про відкинуте
  повідомляє `OnError`: id ключа, кількість і причина.
- Курсор має вигляд `<епоха>.<номер>`. Інша епоха, пропуск у номерах або `204`
  з курсором, більшим за ваш `after`, означають, що події могли бути
  відкинуті: прочитайте виписку один раз.
- На ключ — один запит одночасно (`409 PULL_IN_PROGRESS`). Коли клієнт
  від'єднався, його черга вільна, щойно це помітить сервер, найпізніше в кінці
  очікування (до 25 с). Таймаути
  HTTP-клієнта й проксі перед relay мають бути довші за `wait`; `ReadTimeout`
  і `WriteTimeout` самого `http.Server` relay на час очікування подовжує.

### `acquiring` — тестовий токен

Тестовий токен еквайрингу видає https://api.monobank.ua/. Хост і шляхи ті
самі, гроші не списуються. За самим токеном SDK не бачить, що він тестовий,
тож режим оголошуєте ви:

```go
cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TEST_TOKEN"),
    acquiring.WithMode(acquiring.ModeTest))

_, err := cli.SplitReceivers(ctx)
errors.Is(err, acquiring.ErrTestMode) // true, запит не надсилався
```

Запити до банку в обох режимах однакові. Клієнт у `ModeTest` лише не
надсилає:

| Виклик | Чому | Як дозволити |
|---|---|---|
| `SplitReceivers`, `SplitReceiverByID` | за повідомленнями розробників, split на тестовому токені не вимикається, і кожен наступний рахунок вимагає `basketOrder` | `acquiring.WithSplitOnTestToken()`, з токеном, якого не шкода |
| `CreateInvoice`, `PaymentDirect`, `WalletPayment` з `SplitReceiverID` у будь-якому рядку кошика | те саме | те саме |
| `Receipt` | monobank не підтримує квитанції з тестовим токеном | ніяк; замокайте через `monobanktest` або перевірте на бойовому токені |

Звичайні рахунки, зокрема з `basketOrder` без split, надсилаються. Режим
повертає `cli.Mode()`, його видно при друку клієнта через `fmt` і в записах
`monobank.WithLogger` (`mode=test`). Бойовий токен, оголошений як
`ModeTest`, списує справжні гроші.

### `acquiring` — серверні helper-и та звірка

Поверх самих ендпоінтів еквайринг має батарейки для типових production-задач:

```go
// 1. Готовий http.Handler для acquiring-webhook-ів (аналог webhook.NewHandler,
//    але для еквайрингу): верифікація → парсинг → dedup → колбек.
//    Dedup за invoiceId і хешем тіла; ключ авторефрешиться при поганому підписі.
//    Ключ завантажується на першому POST; h.Warm(ctx) — одразу.
h, err := acquiring.NewWebhookHandler(ctx, acquiring.WebhookHandlerOptions{
    Keys: cli, // *acquiring.Client (PubKeyProvider)
    // Dedup типово — у памʼяті процесу; у проді — persistent (Redis/SQL)
    OnEvent: func(ctx context.Context, inv *acquiring.InvoiceStatusResponse) error {
        return fulfil(ctx, inv) // помилка → 500 → Mono ретраїть; nil → 200
    },
})
if err != nil { return err }
mux.Handle("/mono/webhook", h)

// 2. Reconciliation: добити статус, якщо webhook загубився. "expired"
//    приходить webhook-ом лише для холду, який не фіналізували вчасно, і
//    для неоплаченого інвойсу із SaveCardData; для інших неоплачених
//    інвойсів статус треба опитувати. Плюс diff виписки.
inv, err := cli.PollInvoice(ctx, invoiceID, acquiring.PollOptions{
    Interval: time.Second, Timeout: 2 * time.Minute,
}) // → термінальний стан або acquiring.ErrPollTimeout; 408, 429, 5xx (крім 501, 505) і обрив звʼязку перечікує
if err != nil { return err }
stmt, err := cli.Statement(ctx, from, time.Time{}, "")
if err != nil { return err }
rec := acquiring.ReconcileStatement(stmt, local) // local: map[invoiceID]LocalPayment
// Задайте LocalPayment.Status: без нього рядок failure вважається збігом.
// Повернення звіряються завжди: без LocalPayment.Refunded кожне з cancelList — розбіжність
// "refund".
if !rec.Clean() { /* rec.OnlyRemote / OnlyLocal / Mismatches */ }

// 3. Basket-білдер із валідацією (найчастіша помилка — відсутній code або
//    total != qty*sum). Build звіряє суму кошика з amount інвойсу.
items, err := acquiring.NewBasket().
    AddItem("Кава", "SKU-1", 2, money.UAH(45).Minor, acquiring.WithUnit("шт.")).
    AddItem("Чай", "SKU-2", 1, money.UAH(30).Minor).
    Build(money.UAH(120).Minor)
if err != nil { return err }

// 4. Типізовані помилки API ({errCode, errText}) з предикатами.
if _, err := cli.InvoiceStatus(ctx, id); err != nil {
    switch {
    case acquiring.IsNotFound(err):        // невідомий invoiceId
    case acquiring.IsTooManyRequests(err): // back off
    }
    if e, ok := acquiring.AsAPIError(err); ok { log.Println(e.Code, e.Text) }
}
// Для запису спершу дивіться на StatusCode: після 200 з кодом TMR операція могла виконатися.

// 5. Subscription lifecycle: класифікатор, що драйвить grace-логіку.
// Зберігайте доступ на пільговий період лише після хоча б одного успішного списання.
// Скасування ця функція не бачить: спершу перевірте sub.Status.
if sub.Status == acquiring.SubscriptionCancelled { /* доступ до кінця оплаченого періоду */ return nil }
switch acquiring.ClassifyChargeWithPaid(payment.Status, sub.WalletData.Status, sub.Summary.TotalPaid) {
case acquiring.HealthAwaitingFirstPayment: // дочекайтеся першого платежу
case acquiring.HealthChargeFailed: // тимчасово — тримати доступ у grace-вікні
case acquiring.HealthWalletDead:   // збій токена картки: скасуйте цю підписку, потім попросіть клієнта оформити нову
case acquiring.HealthActive:       // ок
}
```

- `NewWebhookHandler` дзеркалить `webhook.NewHandler`: спільний дроселюваний
  запит ключа, `MaxBodyBytes` (дефолт 1 MiB), `OnError`-хук. Приймає лише
  POST. Стани одного інвойсу виконуються по черзі в межах
  процесу, але порядок не гарантовано: `modifiedDate` звіряйте самі.
- `OnUnparsed` отримує підписаний стан, який SDK не може прочитати (також з
  ключем, що повторюється в об'єкті на будь-якій глибині) або в якому
  немає `invoiceId`, `status`, `amount` чи `ccy` або статусу повернення
  (`*acquiring.UnparsedWebhook`).
  Без цієї функції — 400 і `ErrWebhookUnparsed` в `OnError`; задайте хоча б
  одну з двох.
- `Deduper` / `NewMemoryDeduper(n)` — LRU; обробник ключує доставку як
  `invoiceId|sha256(тіла)`. `DedupKey(inv)` =
  `invoiceId|modifiedDate|status|walletData.status` — для коду без тіла.
  Без власного дедуплікатора обробник бере `MemoryDeduper` у памʼяті процесу;
  `NoDedup` вимикає дедуплікацію.
  `DedupContext` (`ContextDeduper`) — для Redis/SQL: помилка `Has` → 503 без
  `OnEvent`, помилка `Add` → 200 і `OnError`. `DedupClaim` (`ClaimDeduper`) —
  для кількох реплік зі спільним сховищем: помилка `OnEvent` звільняє ключ і
  дає 500, паніка теж звільняє ключ, а тоді йде далі як паніка обробника
  (`net/http` обриває відповідь: з'єднання в HTTP/1.x, потік в HTTP/2). Нульове значення
  `MemoryDeduper` готове до роботи (місткість 100 000); коли ключів більше за
  місткість, забувається найдавніше використаний, і повторна доставка з ним знову запустить
  `OnEvent`.
- `EventTimeout` (типово 30 с) — як у `webhook`: `OnEvent` не переривається,
  коли зʼєднання обривається, а лише цим таймаутом.
- Поганий підпис отримує 503, а не 401, поки ключ не можна отримати
  наново: 30 с після будь-якого запиту ключа (зокрема одразу після `Warm`)
  або поки провайдер ключа падає. Mono повторить доставку.
- `MaxAge` типово вимкнений, і так краще лишити: він міряє `modifiedDate`,
  тож доставка, що прийшла із запізненням, отримує 200 без `OnEvent`, а
  `OnError` — `ErrWebhookStale`. Стан без `modifiedDate` обробляється, і
  `OnError` отримує `ErrWebhookNoTimestamp`.
- `NewWebhookHandler` не ходить у мережу; `WebhookHandler.Warm(ctx)` завантажує
  ключ одразу й повертає помилку, якщо його не отримати. Рекомендовано
  викликати на старті, щоб запит ключа не потрапив у першу доставку.
- `InvoiceStatus.IsTerminal()` і `PollOptions.TreatHoldAsTerminal` — для
  auth-then-capture, де цільовий стан саме `hold`.
- `AsAPIError` / `Code` / `Is{BadRequest,Forbidden,NotFound,TooManyRequests,InternalError}`
  — падають на HTTP-статус, якщо тіло без `errCode`; зберігають monobank-sentinel-и
  через `Unwrap`.
- `SubscriptionHealth`: `GraceEligible()`, `Terminal()`, `RetainAccess()`.

### `money` — типізовані суми

```go
m := money.New(12550, currency.UAH)        // 125.50 грн
k := money.UAH(125.50)                      // 12550 копійок — без плутанини *100
p, err := money.ParseMajor("0.10", currency.UAH) // 10 копійок, ціломатематично (без float-похибки)
if err != nil { return err }
fmt.Println(money.UAH(125.50).Major())     // 125.5 — назад у гривні
trip, err := m.Mul(3)                      // → ErrOverflow при MaxInt64*N
if err != nil { return err }
sum, err := m.Add(other)                   // різні валюти → error
                                           // переповнення → ErrOverflow
if err != nil { return err }
fmt.Println(trip)                          // "376.50 UAH"
fmt.Println(money.New(1250, currency.JPY)) // "1250 JPY" — 0 знаків після коми
```

`ParseMajor` не приймає знаків, яких валюта не має (`"1.505"` у гривнях — помилка), крім
зайвих нулів у кінці: `"1.500"` — це 1.50 UAH. Крапка завжди відділяє дробову частину.

`Money` серіалізується в JSON як ціле число мінорних одиниць — wire-сумісно
з форматом Mono. `Money.Major` / `String` поважають
`currency.Code.Decimals()` за ISO 4217 — UAH/USD/EUR/... (2 знаки),
JPY/KRW/VND/... (0 знаків), KWD/IQD/... (3 знаки), CLF/UYW (4 знаки)
форматуються коректно без жорстко зашитого ділення на 100. Helper
`currency.Code.MinorPerMajor()` повертає `10^Decimals` для конвертації
decimal-float ↔ int64 minor.

`Add/Sub/Mul` повертають `ErrOverflow` при перетині межі int64 — silent
wrap на сумах рівня квартальної виписки виключений.

### `installment.Money` — UAH з exact-decimal wire-форматом

`installment` API унікальна тим, що шле гроші як `"total_sum": 2499.99`
(decimal-float), а не як int64 minor units. Щоб уникнути float64 precision
loss, у пакеті є окремий тип:

```go
amt := installment.NewMoney(2499, 99)     // 2499.99 грн
amt = installment.MoneyFromKopecks(249999)
amt = installment.MoneyFromMajor(2499.99) // round half away from zero

// MarshalJSON емітить `2499.99` (без лапок); UnmarshalJSON парсить через
// рядок, без float64. 0.10, 0.20, 0.30 round-trip точно.
```

### `currency`, `mcc` — enum-и

- `currency.Code(980).String()` → `"UAH"`; `currency.FromAlpha3("USD")` → `840`.
- `currency.Parse("UAH")` і `currency.Parse("980")` обидва → `980` — приймає
  alpha-3 або числовий код рядком (corp-api шле формат непослідовно).
- Відомі й коди, вилучені з ISO 4217 від 2017 року, які лишилися в старих виписках: `BYR`,
  `MRO`, `STD`, `VEF`, `CUC`, `HRK`, `SLL`, `ZWL`, `BGN`.
  `ANG` читається як 532, тепер це `XCG`.
- `currency.UAH.Decimals()` → `2`; `currency.JPY.Decimals()` → `0`;
  `currency.BHD.Decimals()` → `3`.
- `mcc.Code(5411).Category()` → `mcc.CategoryGroceries`.
- `mcc.Code(3500).Category()` → `mcc.CategoryHotels` (3000-3299 авіакомпанії,
  3300-3499 оренда авто, 3500-3999 готелі).
- `mcc.Code(5912).Category()` → `mcc.CategoryHealth` (аптека-override).

### `openbanking` — статуси, суми й тестовий сертифікат

- Після старту авторизації опитуйте `ConsentStatus`, доки `ConsentStatus.IsValid` (згодою
  можна користуватися) або `ConsentStatus.IsFinal` (вона вже не стане дійсною) не дасть `true`.
- `CreatePayment` і старти авторизації повертають `SCAApproach`, спосіб підтвердження, який
  обрав банк, а `CreateConsent` і старти авторизації — `Location`, адресу створеного. Обидва
  поля SDK читає із заголовків відповіді там, де їх описує специфікація; без заголовка вони
  порожні.
- `Amount.Money` перетворює текстову суму на `money.Money` точно або повертає `false`, якщо
  вона туди не вміщується (наприклад, має третій знак після крапки).
- `NewSandbox` — клієнт без сертифіката для `RequestTestCertificate` і
  `TestCertificateStatus`. CSR можна передати як PEM або як його base64; приймається лише запит
  на сертифікат, на все інше повертається `ErrInvalidRequest`.

### Пагінатори

Усі ендпоінти, де є природний курсор, мають `iter.Seq2`-обгортки:

- `personal.Client.TransactionsRangeIter` — виписка за довільний період,
  ліниво по 31-денних вікнах, від найновішої транзакції до найстарішої;
  нульовий `to` означає «до зараз», а `to` раніше за `from` дає
  `bank.ErrInvalidTimeRange`. Вікна, де більше за 500 транзакцій на
  відповідь, добираються прозоро (Mono віддає максимум 500 найновіших
  рядків без offset-курсора, у порядку, на який corporate-специфікація
  радить не покладатися; SDK переносить `to` на найстарішу секунду
  сторінки за полем `time` і відкидає за id повтори цієї секунди). Якщо
  в одній секунді 500 транзакцій чи більше, решту отримати неможливо, і
  ітератор повертає `bank.ErrStatementOverflow`.
- `corporate.Client.TransactionsRangeIter` — те саме для corp-API (без
  пауз: corporate-специфікація ліміту на виписку не задає).
- `business.Client.ContactsAll` / `SearchContactsAll` — зарплатні
  контакти.
- `business.Client.StatementAll` — виписка з курсором по часу від
  старих операцій до нових (`direction=DOWN`, як у специфікації);
  `pageSize` 0 означає 500; секунду, що не вмістилась у сторінку,
  дочитує однією сторінкою на 500,
  а про секунду з 500 операціями й більше повідомляє помилкою
  `business.ErrStatementOverflow`.
- `openbanking.Client.TransactionsAll` — виписка за курсором `pageId`: на кожній сторінці
  спершу проведені записи, потім ті, що в обробці. Курсор, що повторився, — помилка
  `openbanking.ErrRepeatedPage`, посилання без курсора — `openbanking.ErrUnreadablePageLink`.
- `acquiring.Client.SubscriptionListAll` / `SubscriptionPaymentsAll` —
  списки підписок та їх платежів. Не змінюйте підписки всередині циклу: решта
  списку зсувається, і частину ви не побачите. Спершу зберіть ID.

Усі поважають `break` (зупиняють подальші HTTP-виклики) і `ctx.Done()`.

### `monobanktest` — фейковий monobank для тестів

```go
srv := monobanktest.NewServer(t)
srv.WithClientInfo(&bank.ClientInfo{ID: "c1", Name: "Тест"})
cli := personal.New("token", srv.Option())

info, err := cli.ClientInfo(ctx) // повертає те, що зашили вище
if err != nil { t.Fatal(err) }
```

Білдери покривають типові сценарії: клієнт-інфо, виписки за період,
курси, webhook-події. Конкурентно-безпечні.

Для інтеграційних тестів верифікації acquiring-webhook-ів є генератор
підписаного тіла — не треба руками піднімати ECDSA-ключі:

```go
signer := monobanktest.NewAcquiringWebhookSigner(t)        // P-256 keypair
srv := monobanktest.NewServer(t).WithAcquiringPubKey(signer) // віддає /api/merchant/pubkey
cli := acquiring.New("tok", srv.Option())
h, err := acquiring.NewWebhookHandler(ctx, acquiring.WebhookHandlerOptions{
    Keys: cli, OnEvent: onEvent,
})
if err != nil { t.Fatal(err) }

body := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{
    InvoiceID: "p2_x", Status: acquiring.InvoiceSuccess, Currency: 980,
})
req := signer.Request(t, "POST", "/webhook", body) // X-Sign проставлено
h.ServeHTTP(rec, req)                              // підпис верифікується справжнім ключем
```

Вебхуки персонального й корпоративного API так само підписує
`monobanktest.NewPersonalWebhookSigner(t)` (`X-Sign` і `X-Key-Id`). Його ключ віддає
`srv.WithPersonalWebhookKey(signer)`, або передайте в `Keys` обробника сам `signer`.

### `otelmonobank` — OpenTelemetry

```go
import (
    "go.opentelemetry.io/otel"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/otelmonobank"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

cli := personal.New(token, otelmonobank.WithTracer(otel.Tracer("my-app")))
```

Кожен HTTP-виклик (включно з ретраями) стає окремим span-ом із атрибутами
`http.request.method`, `http.response.status_code`, `server.address`, `server.port`, `url.template`,
`url.full`, `error.type`, `http.request.resend_count` за специфікацією OpenTelemetry. Span має назву
`GET /personal/statement/{account}/{from}/{to}`: замість значень у шляху — шаблон маршруту (в `url.full` —
`REDACTED`), query немає. Вид span-а — `Client`; статус — `Error` для збою
зв'язку і HTTP-статусу від 400, інакше не заданий (також для відмови банку з `errCode` у відповіді
200: її повертає сам виклик; і для запиту, скасованого через контекст). Винесено в окремий sub-module, щоб OTel не тягнувся у проєкти, які
його не використовують.

### Звіти про незадокументовану поведінку

Пакет [`undocumented`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/undocumented)
визначає, що робить SDK, коли monobank відповідає не так, як описує документація: тіло не
декодується, значення enum невідоме, статус або тіло помилки не описані. Звіти створюють клієнти
всіх пакетів (`jar` — лише про відповідь 200: його API не має специфікації) і обробники вебхуків
(`webhook`, `acquiring`, `corporate`, `installment`, `business`), останні лише для подій із
дійсним підписом. Звіт не змінює ні результату виклику, ні помилки. Якщо у відповіді немає поля,
без якого виклик не має сенсу, SDK лише пише попередження: такий випадок не надсилається й не
потрапляє в `OnReport`.

Нове поле, якого немає в моделі SDK, нічого не ламає, тому його SDK шукає, лише коли задано
`OnReport` або `Autoreport`: у першій успішній відповіді ендпоінта чи події, а потім не частіше
ніж раз на годину. Назву поля звіт не показує, лише місце й JSON-тип; значення `null` не
рахується. Пошук читає тіло ще раз: для виписки на 500 рядків це близько 10 мс.

За замовчуванням SDK один раз на звіт і процес пише попередження в лог із посиланням на
заповнене issue й нічого не надсилає. Надсилання вмикає лише застосунок, у `main`:

```go
undocumented.Configure(undocumented.Config{Autoreport: true})
```

Тоді звіти йдуть на `https://monobank.ishawyha.dev/report/v1`, сервер супровідника SDK.
Він зберігає звіт, а раз на годину відкриває за збереженими звітами публічні issue в цьому
репозиторії, щонайбільше 5 нових на добу, або оновлює наявні. Лічильник в issue — це кількість
днів, коли таку поведінку бачили, а не кількість звітів. Що надсилається:

- версія SDK, ОС і архітектура, день за UTC;
- вид звіту, ендпоінт у написанні документації або назва вебхука, що зробив SDK, а для
  вебхука ще й статус відповіді;
- пакет клієнта й назви заданих опцій, назви параметрів запиту, номер спроби;
- статус, тип вмісту й назви заголовків із фіксованих списків, скільки було інших
  заголовків, чи були заголовки ліміту запитів і `Retry-After`;
- тіла запиту й відповіді як JSON-типи під іменами, які знає SDK; будь-який інший ключ — `?`;
- для вебхука — що підпис дійсний; чи обрізано тіло, щоб звіт уклався в ліміт розміру;
- поле, очікуваний і отриманий JSON-типи; для невідомого значення enum ще його довжина й
  клас символів (`camelCase`), крім `gender` і `documentType`.

Ніколи не надсилаються значення, ідентифікатори, імена, суми, токени, значення заголовків і
параметрів, назви невідомих ключів. Як і в будь-якому запиті, сервер бачить IP-адресу: програми
або проксі, заданого в середовищі (`HTTPS_PROXY`), через який ідуть і звіти.

Кожен звіт іде один раз на процес, у фоні, щонайбільше 2 одночасно й 20 на годину, до 5 с. Нічого
не надсилається з тестових бінарників, `go run`, debug-збірок, версії SDK, що не є релізом, від
клієнта з базовою адресою, яку задав застосунок (навіть тією самою), чи зі зміненим HTTP-клієнтом
і від приймача вебхуків, ключі якого надходять не від клієнта SDK. Звіти про вебхуки `business` і
callback-и `installment` не надсилаються ніколи: секрет для їх перевірки дає застосунок, тож подія
може бути не від банку. Попередження й `OnReport` для них працюють. Не надсилається й звіт з
ендпоінтом або назвою поля поза спільним із сервером списком. Продуктивний Open Banking потребує
клієнтського сертифіката, тож його HTTP-клієнт завжди змінений і його звіти ніколи не
надсилаються; попередження в лозі й `OnReport` працюють.

`Config.OnReport` передає звіти вашому коду, з `Autoreport` чи без нього;
`monobanktest.CaptureReports(t)` передає їх тесту.

## Приклади

Робочі програми в [`examples/`](examples/):

| Каталог | Що показує |
|---|---|
| `examples/personal` | ClientInfo, виписка за 7 днів, MCC-категорії |
| `examples/corporate` | ECDSA-авторизація, очікування підтвердження клієнта |
| `examples/business` | Список рахунків + виписка за 7 днів |
| `examples/business-webhook` | Токен-ендпоінт і приймач вебхуків про платежі corp-api: токен, підпис, дедуп, `OnUnparsed` |
| `examples/acquiring` | Створення інвойсу, поллінг до фінального стану |
| `examples/installment` | Sandbox-флоу ПЧ: create → state → confirm |
| `examples/openbanking` | PSD2: згода → авторизація → рахунки й баланси (mTLS) |
| `examples/jar` | Lookup банки за longJarId та коротким clientId |
| `examples/webhook` | HTTP-сервер з ECDSA-верифікацією і дедупом |
| `examples/relay-charity` | Реєстрація каси благодійного заходу в relay: ключ, `SetWebHook`, `ClientInfo` |

Кожен — `go run ./examples/<name>` з відповідною env-змінною (`MONO_TOKEN`,
`MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET`, `MONO_BUSINESS_WEBHOOK_LOGIN`+`MONO_BUSINESS_TOKEN_SECRET`+`MONO_BUSINESS_SIGNING_SECRET`,
`MONO_ACQUIRING_TOKEN`, `CHAST_STORE_ID`+`CHAST_SECRET`,
`LONG_JAR_ID` тощо).

## Документація

Повна godoc-документація на кожен пакет, тип, функцію:
<https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2>.

Wire-ідентифікатори (HTTP-заголовки, JSON-ключі) лишаються англійською —
як це бачить власне API.

- [`CHANGELOG.md`](CHANGELOG.md) — історія релізів (Keep a Changelog).
- [`SECURITY.md`](SECURITY.md) — як приватно повідомити про вразливість.
- [`CONTRIBUTING.md`](CONTRIBUTING.md) — як долучитися PR-ом.

## Сумісність

- Go: 1.26+ для кореневого модуля й `otelmonobank`, 1.27+ для `laravelmonobank`.
- Перевірено на 1.26.x і 1.27.x у CI.
- Race-clean — `go test -race ./...` проходить.

## Зв'язок з vtopc/go-monobank

Upstream свідомо мінімалістичний: тонкі обгортки лише для Personal та
Corporate Open API, без серверних helper-ів, без enum-ів, без corp-api
чи еквайрингу. Цей SDK залишає кожен endpoint upstream-у і додає решту.
Хочете «батерейки в комплекті» — беріть це; хочете мінімум — беріть upstream.

MIT-ліцензія несе авторські права upstream-у далі (див. [LICENSE](LICENSE)).

## Ліцензія

MIT — див. [LICENSE](LICENSE).
