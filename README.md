# go-monobank-sdk

🇺🇦 Українська · [🇬🇧 English](README.en.md)

[![Go Reference](https://pkg.go.dev/badge/github.com/OlexiyOdarchuk/go-monobank-sdk/v2.svg)](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)
[![CI](https://github.com/OlexiyOdarchuk/go-monobank-sdk/actions/workflows/ci.yaml/badge.svg)](https://github.com/OlexiyOdarchuk/go-monobank-sdk/actions/workflows/ci.yaml)
[![codecov](https://codecov.io/gh/OlexiyOdarchuk/go-monobank-sdk/branch/main/graph/badge.svg)](https://codecov.io/gh/OlexiyOdarchuk/go-monobank-sdk)
[![Go Report Card](https://goreportcard.com/badge/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)](https://goreportcard.com/report/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)
[![MIT License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Неофіційний Go SDK для публічних API monobank: особистого, корпоративного (з підписами
monoКЕП), бізнесового (corp-api), еквайрингу, Покупки частинами, Open Banking і публічних
банок. Є в ньому й те, що потрібно серверу довкола них: `http.Handler`-и, які перевіряють
підпис банку й відсіюють повтори, relay, що передає події кільком програмам, ліміти й
повтори запитів, типізовані суми, валюти та MCC і фейковий банк для тестів.

| Що ви хочете зробити | Пакет | Розділ |
|---|---|---|
| Приймати донати й оплату на благодійний збір | `jar`, `webhook` | [Приймати оплату на банку](#приймати-оплату-на-банку) |
| Приймати оплату за товари й послуги | `acquiring` | [Приймати оплату як ФОП чи компанія](#приймати-оплату-як-фоп-чи-компанія) |
| Продавати частинами | `installment` | [Покупка частинами](#покупка-частинами) |
| Читати власні рахунки й виписку | `personal` | [Особистий API](#особистий-api), [Пагінатори](#пагінатори) |
| Платити зі своєї картки | `personal` | [Платежі з особистої картки](#платежі-з-особистої-картки) |
| Одразу дізнаватися про кожну операцію | `webhook` | [Вебхуки](#вебхуки) |
| Передавати події кільком програмам | `webhook/relay` | [Relay](#webhookrelay--пересилання-подій-іншим-програмам) |
| Працювати з рахунками, платежами й зарплатами компанії | `business` | [Бізнесовий API](#бізнесовий-api) |
| Читати рахунки клієнтів з їхнього дозволу, підписувати документи | `corporate` | [Корпоративний API](#корпоративний-api) |
| Працювати як надавач послуг за PSD2 | `openbanking` | [Open Banking](#open-banking) |
| Тестувати без банку | `monobanktest` | [Тести без банку](#тести-без-банку) |

Також: [готові програми](#готові-програми), [повтори, ліміти, помилки й
маскування](#що-вміє-кожен-клієнт), [робота з ШІ](#робота-з-ші).

## Встановлення

```bash
go get github.com/OlexiyOdarchuk/go-monobank-sdk/v2
```

Потрібен Go 1.26 або новіший. Кожен пакет імпортується окремо.

| API | Пакет | Доступ | Специфікація | Ендпоінти |
|---|---|---|---|---|
| Особистий | [`personal`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal) | токен з [api.monobank.ua](https://api.monobank.ua/) | [документація](https://api.monobank.ua/docs/) | 6 |
| Курси валют і ключ банку | [`bank`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank) | не потрібен | [документація](https://api.monobank.ua/docs/) | 2 |
| Корпоративний і monoКЕП | [`corporate`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate) | ключ ECDSA | [документація](https://monobank.ua/api-docs/providers) | 17 |
| Бізнесовий (corp-api, юр. особи) | [`business`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business) | токен компанії | [документація](https://corp-api.monobank.ua/) | 27 |
| Еквайринг | [`acquiring`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring) | токен мерчанта або [тестовий](#acquiring--тестовий-токен) | [документація](https://monobank.ua/api-docs/acquiring) | 35 |
| Покупка частинами | [`installment`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment) | id і секрет магазину | [документація](https://monobank.ua/api-docs/chast) | 16 |
| Open Banking (PSD2) | [`openbanking`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking) | клієнтський сертифікат (mTLS) | [документація](https://ob.mono.bank/) | 17 |
| Публічні банки | [`jar`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar) | не потрібен | [опис спільноти](https://github.com/andrew-demb/monobank-api-community-docs) | 2 |

Офіційного API для публічних банок немає (підтримка monobank, грудень 2026): `jar`
користується двома ендпоінтами, які описала спільнота.

Решта пакетів: `webhook` і `webhook/relay` приймають і передають події, `auth` підписує
запити, `money`, `currency` і `mcc` — типи значень, `monobanktest` — для тестів,
`undocumented` — для [звітів](#звіти-про-незадокументовану-поведінку). `otelmonobank`
(OpenTelemetry) і `laravelmonobank` ([Laravel Go](laravelmonobank/), Go 1.27) — окремі
модулі.

## Перші програми

Перша програма повна. Решта фрагментів — це тіло функції, що повертає помилку, а `ctx` у
них від `context.WithTimeout`.

### Особистий API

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
    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    defer cancel()

    info, err := personal.New(os.Getenv("MONO_TOKEN")).ClientInfo(ctx)
    if err != nil {
        log.Fatal(err)
    }
    for _, account := range info.Accounts {
        fmt.Println(account.Type, account.Balance)
    }
}
```

Цей виклик банк дозволяє раз на 60 секунд. Про виписку — у розділі
[Пагінатори](#пагінатори) і в [`examples/spending`](examples/spending).

### Вебхук

```go
h, err := webhook.NewHandler(ctx, webhook.Options{
    Keys: bank.New(), // публічний ключ банку: обробник сам його завантажує й оновлює
    OnEvent: func(_ context.Context, e *webhook.Response) error {
        log.Printf("transaction %v", e.Data.Transaction) // друкується замаскованою
        return nil
    },
    OnError: func(err error) { log.Printf("webhook: %v", err) },
})
if err != nil {
    return err
}
if err := h.Warm(ctx); err != nil { // завантажує ключ ще до першої події
    return err
}
// secret: щонайменше 32 літери й цифри, які знаєте лише ви й банк,
// наприклад з "openssl rand -hex 32".
http.Handle("/webhook/"+secret, h)
```

Тоді один раз дайте банку адресу:
`personal.New(token).SetWebHook(ctx, "https://example.com/webhook/"+secret)`.
[`examples/webhook`](examples/webhook) — цілий сервер, який ще й коректно зупиняється.
Докладніше: [Вебхуки](#вебхуки).

### Еквайринг

```go
cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))
invoice, err := cli.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{
    Amount:      100_00, // у копійках: 100.00 грн
    Currency:    currency.UAH,
    PaymentType: acquiring.PaymentDebit,
    MerchantPaymInfo: &acquiring.MerchantPaymInfo{
        Reference:   "order-42-1", // новий для кожної спроби оплати
        Destination: "Замовлення 42",
    },
    WebHookURL: "https://shop.example/monobank/invoice",
})
if err != nil {
    return err // може означати «невідомо», див. посилання нижче
}
fmt.Println("Оплатити тут:", invoice.PageURL)
```

Повернення покупця на ваш сайт оплати не доводить: дочекайтеся вебхука або викличте
`PollInvoice`. [`examples/shop`](examples/shop) проходить шлях від рахунку через вебхук і
звірку до повернення грошей. Докладніше:
[Приймати оплату як ФОП чи компанія](#приймати-оплату-як-фоп-чи-компанія).

### Рахунки компанії (corp-api)

```go
cli := business.New(os.Getenv("MONO_BUSINESS_TOKEN"))
accounts, err := cli.Accounts(ctx)
if err != nil {
    return err
}
for _, account := range accounts {
    fmt.Println(account.BalanceMoney())
}
```

Докладніше: [Бізнесовий API](#бізнесовий-api) і [`examples/business`](examples/business).

### Доступ до рахунків клієнта

```go
key, err := os.ReadFile("mono-corp.key")
if err != nil {
    return err
}
maker, err := auth.NewCorpAuthMaker(key)
if err != nil {
    return err
}
cli, err := corporate.New(maker)
if err != nil {
    return err
}
request, err := cli.Auth(ctx, "https://yourapp.example/callback", auth.PermSt, auth.PermPI)
if err != nil {
    return err
}
// Покажіть клієнтові це посилання й викликайте cli.CheckAuth(ctx, request.RequestID),
// доки не зникне помилка. Збережіть повний RequestID.
fmt.Println(request.AcceptURL)
```

Докладніше: [Корпоративний API](#корпоративний-api) і
[`examples/corporate`](examples/corporate).

### Замовлення частинами

```go
cli, err := installment.New(os.Getenv("CHAST_STORE_ID"), os.Getenv("CHAST_SECRET"),
    installment.WithBaseURL(installment.BaseURLSandbox))
if err != nil {
    return err
}
order, err := cli.CreateOrder(ctx, &installment.CreateOrderRequest{
    StoreOrderID: "ORD-001",
    ClientPhone:  "+380501234561", // у тестовому середовищі номер з 1 у кінці проходить успішно
    TotalSum:     installment.NewMoney(2499, 99),
    Invoice: installment.CreateOrderInvoice{
        Number: "INV-001", Date: "2026-12-31", Source: installment.SourceInternet,
    },
    AvailablePrograms: []installment.Program{{AvailablePartsCount: []int{3, 6}}},
    Products: []installment.Product{
        {Name: "Набір", Count: 1, Sum: installment.NewMoney(2499, 99)},
    },
    ResultCallback: "https://shop.example/monobank/chast",
})
if err != nil {
    return err
}
// Далі OrderState до WAITING_FOR_STORE_CONFIRM, віддати товар, ConfirmOrder.
fmt.Println(order.OrderID)
```

Докладніше: [Покупка частинами](#покупка-частинами) і
[`examples/installment`](examples/installment).

### Open Banking (PSD2)

```go
httpClient, err := openbanking.NewMTLSHTTPClientFromFiles("qwac.pem", "qwac.key", "")
if err != nil {
    return err
}
cli := openbanking.New(
    monobank.WithBaseURL(openbanking.BaseURLStage), // у продакшені не потрібно
    monobank.WithHTTPClient(httpClient),
)
// consentID дає CreateConsent; клієнт уже має погодити згоду.
accounts, err := cli.Accounts(ctx, openbanking.AccountsOptions{
    AccountOptions: openbanking.AccountOptions{ConsentID: consentID, PSUIPAddress: customerIP},
    WithBalance:    true,
})
if err != nil {
    return err
}
fmt.Println(accounts) // друкується замаскованим
```

У [`examples/openbanking`](examples/openbanking) є весь шлях, разом зі згодою. Докладніше:
[Open Banking](#open-banking).

### Банка

```go
id, err := jar.ParseShareLink("https://send.monobank.ua/jar/AAAAAAAAAA")
if err != nil {
    return err
}
cli, err := jar.New()
if err != nil {
    return err
}
short, err := cli.ByShortID(ctx, id) // ліміт тут суворіший: викличте один раз
if err != nil {
    return err
}
info, err := cli.ByLongID(ctx, short.LongJarID) // збережіть LongJarID і далі викликайте цей метод
if err != nil {
    return err
}
fmt.Println(info.Money(), "із", info.GoalMoney())
```

Докладніше: [Приймати оплату на банку](#приймати-оплату-на-банку) і
[`examples/fundraiser`](examples/fundraiser).

## Готові програми

Кожен каталог в [`examples/`](examples/) — програма: `go run ./examples/<назва>`. Змінні
середовища перелічено в коментарі на початку її `main.go`. Усі їх збирає CI.

| Що потрібно | Програма |
|---|---|
| побачити рахунки, виписку за 7 днів і категорії MCC | [`personal`](examples/personal) |
| порахувати витрати за період за категоріями MCC | [`spending`](examples/spending) |
| приймати події картки й коректно зупинятися | [`webhook`](examples/webhook) |
| передавати події одного токена двом програмам | [`relay`](examples/relay) |
| показати програмі донати на одну банку, не даючи їй токена банку | [`relay-charity/owner`](examples/relay-charity/owner) для власника, [`relay-charity`](examples/relay-charity) для програми |
| показати, скільки зібрано, і зробити посилання для донату | [`fundraiser`](examples/fundraiser) |
| прочитати банку за будь-яким з її двох id | [`jar`](examples/jar) |
| продавати: рахунок, вебхук, звірка, повернення, невідомий результат | [`shop`](examples/shop) |
| створити один рахунок і дочекатися кінцевого статусу | [`acquiring`](examples/acquiring) |
| прочитати рахунки й виписку компанії | [`business`](examples/business) |
| приймати події про платежі компанії | [`business-webhook`](examples/business-webhook) |
| отримати дозвіл клієнта через корпоративний API | [`corporate`](examples/corporate) |
| продати частинами в тестовому середовищі | [`installment`](examples/installment) |
| пройти шлях від згоди до балансів в Open Banking | [`openbanking`](examples/openbanking) |

Короткі приклади окремих функцій є на
[pkg.go.dev](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2) у розділі
«Examples» кожного пакета.

## Приймати оплату на банку

Для благодійного збору: квитки на подію, ярмарок, аукціон, продаж речей на користь збору.
Посилання із сумою й кодом у коментарі, підтвердження через вебхук або виписку.

> Продаєте товари чи послуги для себе? Використовуйте
> [еквайринг](#приймати-оплату-як-фоп-чи-компанія): банка для цього офіційно не призначена.
> Приймання платежів регулює НБУ.

Наприклад, квиток на благодійний захід за донат від 500 ₴. Посилання відкриває банку з уже
підставленими сумою й кодом учасника; QR-код для афіші з нього зробить будь-яка бібліотека:

```go
// shortID — id з посилання на банку, send.monobank.ua/jar/<shortID>.
link, err := jar.PayLink(shortID, money.New(500_00, currency.UAH), code)
if err != nil {
    return err
}
fmt.Println(link) // https://send.monobank.ua/jar/<shortID>?a=500&t=%6B%37%71…
```

Учасник може змінити обидва поля, тож підтверджуйте донат за подією банки, а не за
посиланням. Звірте все, від чого залежить квиток: банку, суму й коментар.

```go
onEvent := func(ctx context.Context, e *webhook.Response) error {
    t := e.Data.Transaction
    // jarID — id гривневої банки збору, сума в копійках.
    if e.Data.AccountID != jarID || t.Amount.Minor < 500_00 {
        return nil // це не донат за квиток
    }
    // IssueTicket — ваша функція. Вона видає квиток один раз на t.ID і пам'ятає
    // це в базі: та сама подія може прийти вдруге.
    return tickets.IssueTicket(ctx, t.ID, t.Comment)
}
```

- `jarID` — це id банки з `Jars` у `ClientInfo`, а вебхук — той, що належить
  [токену власника](#вебхук). Якщо сервера немає, шукайте ту саму суму й коментар у
  виписці банки.
- Параметрів `a` і `t` банк не документує, і сторінка може змінитися. Суму поза межами банки
  вона ігнорує (на перевірених банках межі 10–29 999 ₴); `PayLink` цього не перевіряє, бо в
  кожної банки вони свої.
- Щоб прочитати баланс, токен не потрібен. `ByShortID` знаходить банку за посиланням, але
  ліміт там суворіший, тож збережіть `LongJarID` і далі викликайте `ByLongID`. Якщо у
  відповіді `ByShortID` немає балансу, `HasJarAmount` дорівнює `false`. Обидва методи лише
  читають і повторюються самі.

[`examples/fundraiser`](examples/fundraiser) показує, скільки зібрано, і робить посилання.

### Не хочете давати токен програмі?

Тоді запустіть [relay](#реєстрація-програм-через-relay) зі своїм токеном самі, а програмі,
наприклад касі з квитками чи екрану з донатами, дайте ключ relay, обмежений надходженнями на цю
одну банку. [`examples/relay-charity/owner`](examples/relay-charity/owner) — ваша сторона,
[`examples/relay-charity`](examples/relay-charity) — сторона програми.

- Програма отримує лише події свого ключа, такими, як їх надіслав банк. Тож вона бачить суму,
  коментар, часто ім'я платника в описі та баланс банки після платежу.
- Крім подій, ключ показує програмі лише себе: `ClientInfo` від relay містить id і назву ключа та
  зареєстрований ним вебхук, а `/relay/v1/whoami` — його обмеження. Рахунків, інших балансів і
  виписки там немає.

## Приймати оплату як ФОП чи компанія

Для товарів і послуг: еквайринг із рахунком, сторінкою оплати, вебхуком і поверненнями. З
тестовим токеном гроші не списуються.

> Збираєте на благодійність? Вистачить [банки](#приймати-оплату-на-банку).

[`examples/shop`](examples/shop) — весь шлях одного замовлення, а рахунок показано в
[першій програмі](#еквайринг).

### Коли результат невідомий

Виклики, які створюють рахунок, списують, повертають чи закривають, надсилаються один раз.
Якщо для помилки `monobank.MayHaveBeenDone` дає `true`, банк міг виконати операцію, тож не
надсилайте одразу ще одне списання чи повернення. Коротко:

1. Дайте кожній спробі свій `Reference` (поверненню — свій `ExtRef`) і збережіть його до
   виклику.
2. `monobank.NotSent(err)` або 4xx, крім 408: нічого не виконано, нова спроба можлива. Це
   так, поки запитів не повторює щось ваше, наприклад проксі.
3. В інших випадках шукайте: платіж — у рядках `Statement` з цим `Reference`, повернення — в
   `CancelList` від `InvoiceStatus` з цим `ExtRef`. «Не знайдено» — це теж «невідомо»:
   перевірте пізніше ще раз.
4. Якщо так і не з'ясувалося, людина перевіряє це в кабінеті мерчанта або через підтримку
   банку.

Є один простий випадок: після втраченої відповіді `CreateInvoice` без `QrID` можна створити
новий рахунок, бо сторінки втраченого покупець не бачив. `PaymentDirect`, `WalletPayment` і
`SyncPayment` списують одразу, тож до них це не стосується. Якщо загубилася відповідь
`SubscriptionEdit` з поверненням, дочекайтеся, поки банк підтвердить результат.

Перед новим списанням за те саме замовлення закрийте і його попередні рахунки: рахунок у
статусі `created` ще можна оплатити. Точні правила — в
[«Unknown
outcomes»](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring#hdr-Unknown_outcomes)
і [«Unusable
answers»](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring#hdr-Unusable_answers).

### Перш ніж віддати товар

- **Подія.** Звірте `InvoiceID` з тим, що повернув `CreateInvoice`, а `Amount` і `Currency` —
  із замовленням: однакового `Reference` замало. Стани можуть прийти в будь-якому порядку:
  порівнюйте `ModifiedDate`.
- **Прострочений рахунок** зазвичай не надсилає вебхука. `PollInvoice` чекає на кінцевий
  статус і витримує обрив зв'язку, 429 і 5xx.
- **Виписка.** Статусу для повернення немає: воно є лише в `CancelList` рядка,
  тож перевірте його перед відправленням товару.
- **QR-каса.** Рахунок ваш, якщо `InvoiceStatus` показує ваш `Reference`, суму
  й валюту; не скидайте суми чужого. Документація не каже, що після `QRResetAmount` рахунок
  не можна оплатити, тож закрийте і його через `RemoveInvoice`. Після `ORDER_IN_PROGRESS`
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

### Вебхук і допоміжні функції

```go
h, err := acquiring.NewWebhookHandler(ctx, acquiring.WebhookHandlerOptions{
    Keys: cli,
    OnEvent: func(ctx context.Context, invoice *acquiring.InvoiceStatusResponse) error {
        return orders.Update(ctx, invoice) // ваша функція
    },
    OnError: onError,
})
if err != nil {
    return err
}
http.Handle("/monobank/invoice", h)

// Раз на добу. Виписка, що прийшла з помилкою, неповна: не звіряйте її.
statement, err := cli.Statement(ctx, from, to, "")
if err != nil {
    return err
}
// local — ваш облік: map[string]acquiring.LocalPayment за id рахунку.
result := acquiring.ReconcileStatement(statement, local)
if !result.Clean() {
    log.Print(len(result.OnlyRemote), len(result.OnlyLocal), len(result.Mismatches))
}

// Кошик, рядки якого разом мають дати суму рахунку.
items, err := acquiring.NewBasket().
    AddItem("Кава", "SKU-1", 2, money.UAH(45).Minor, acquiring.WithUnit("шт")).
    AddItem("Чай", "SKU-2", 1, money.UAH(30).Minor).
    Build(money.UAH(120).Minor)
if err != nil {
    return err
}
fmt.Println(len(items)) // іде в MerchantPaymInfo.BasketOrder
```

- Обробник працює так, як описано в розділі [Вебхуки](#вебхуки); повтор він упізнає за
  рахунком і хешем тіла. `MaxAge` не вмикайте: він міряє, коли змінився рахунок, а не коли
  надіслано подію. На подію, яку не вдалося прочитати, без `OnUnparsed` відповідь 400. Щоб
  перевірити підпис самостійно, викличте `acquiring.VerifyWebhook` з ключем від `cli.PubKey`.
- У `LocalPayment` задайте `Status`, а для повернених грошей і `Refunded`: без них невдала
  оплата зійде за збіг, а кожне повернення — за розбіжність.
- `acquiring.AsAPIError`, `acquiring.Code` і `acquiring.IsNotFound` з рештою таких функцій
  читають `errCode` банку.
- `acquiring.ClassifyChargeWithPaid` підказує, що робити з підписником: `HealthActive`,
  `HealthAwaitingFirstPayment`, `HealthChargeFailed` (залиште доступ на якийсь час),
  `HealthWalletDead` (скасуйте підписку й попросіть нову картку). Скасування функція не
  бачить: спершу перевірте, чи статус підписки не `SubscriptionCancelled`, і залиште доступ до
  кінця оплаченого періоду.

У пакеті також є холди (`FinalizeInvoice`, `FinalizeInvoicePartial`), повернення
(`CancelInvoice`, `CancelInvoicePartial`), токенізовані картки, підписки, QR-каси, фіскальні
чеки, кнопка monopay (`SignMonoPayOrder`), розщеплення платежів, термінали T2P і POS, а для
мерчантів з PCI DSS — оплата за номером картки. `SuccessURL` і `FailURL` рахунку працюють
після того, як їх увімкне підтримка monobank; `WithAppURL` додає посилання, що відкриває
застосунок.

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

## Покупка частинами

```go
h, err := installment.NewCallbackHandler(installment.CallbackHandlerOptions{
    Client: cli,
    OnEvent: func(ctx context.Context, info *installment.OrderStateInfo) error {
        return orders.QueueCheck(ctx, info.OrderID) // ваша черга
    },
    OnError: onError,
})
if err != nil {
    return err
}
http.Handle("POST /monobank/chast", h)
```

- **Callback — лише підказка.** Прочитайте стан через `OrderState`: підпис не покриває часу, а
  callback може прийти двічі або не прийти зовсім. Тож перевіряйте й замовлення, про які
  нічого не надійшло.
- **Порядок дій.** На `WAITING_FOR_STORE_CONFIRM` віддайте товар, один раз на `order_id`, а
  тоді викличте `ConfirmOrder`. Якщо він повернув помилку, знову прочитайте `OrderState`.
  Товар із QR-кошика віддають на `SUCCESS/ACTIVE`, без `ConfirmOrder`.
- **Чи покупка відбулася**, каже `info.IsPaid()`, а не сам `SUCCESS`: його має й повернуте
  замовлення.
- Повтори відсіюються, як описано в розділі [Вебхуки](#вебхуки), за замовленням і його станом.
  Постійне сховище важливе й тут.
- Для власного HTTP-коду є `cli.VerifyCallback` і `installment.ParseCallback`. Підпис іншої
  довжини дає `installment.ErrCallbackBadLength`, а той, що не збігся, —
  `installment.ErrCallbackSignatureMismatch`.
- `installment.Money` зберігає копійки й записує їх як `2499.99`, як цього хоче API, без
  `float64`: `installment.NewMoney(2499, 99)`, `installment.MoneyFromKopecks(249999)`.
- Порожній `Program.Type` надсилається як `payment_installments`. Специфікація каже, що поле не
  використовується; значення надсилається для сумісності.

## Платежі з особистої картки

Увімкніть платежі для токена на [api.monobank.ua](https://api.monobank.ua/): без цього всі три
методи повертають 403. `CreatePayment` надсилає запит на підтвердження в застосунок клієнта:
доки клієнт не підтвердить, гроші не рухаються.

```go
created, err := cli.CreatePayment(ctx, personal.PaymentCreateRequest{
    ExternalID: orderID, // ваш, унікальний
    Receiver:   personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: phone},
    Amount:     money.New(150_00, currency.UAH),
    Purpose:    purpose, // від 3 до 420 символів
})
if err != nil {
    return err
}
status, err := cli.PaymentStatus(ctx, created.PaymentID) // збережіть PaymentID
if err != nil {
    return err
}
fmt.Println(status.Status)
```

- **Після помилки.** Запит надсилається один раз. Якщо `monobank.MayHaveBeenDone(err)` дає
  `true`, повторіть виклик з тим самим `ExternalID`: банк відхиляє повторний протягом 24 годин,
  тож другого платежу не буде. Відповідь 4xx на повтор відхиляє лише сам повтор: не беріть
  через неї новий `ExternalID`.
- **Рахунок.** Задайте в `Account` значення `AccountID` гривневого рахунку з `ClientInfo`,
  інакше картку вибере банк. З рахунку `fop` можна переказати лише на власну картку
  (`PaymentReceiverCard`), а призначення має містити щонайменше 6 символів.
- **Отримувача** перевірено до надсилання: IBAN — це UA і 27 цифр, картка — 13–19 цифр із
  правильною контрольною, телефон — `0XXXXXXXXX` або `380XXXXXXXXX`.
- **Кінцевий статус.** Задайте в `CallbackURL` окрему https-адресу. Без неї банк надсилає
  статус на вебхук токена, де його отримує `webhook.Options.OnPayment`, якщо запит підписано.
  Про підпис специфікація не згадує, тож перед будь-якою дією прочитайте `PaymentStatus`.
- **Скасування.** `CancelPayment` діє, поки платіж чекає на підтвердження. Після помилки не
  повторюйте його, а прочитайте `PaymentStatus`. Для `personal.PaymentPartiallyCompleted`
  перегляньте `Legs`, по одному на кожну картку.

## Вебхуки

Що відповідає обробник:

| Запит | Відповідь |
|---|---|
| порожнє тіло: банк перевіряє адресу | 200, нічого не викликається |
| немає дійсного `X-Sign` | 401 |
| ключ зараз не вдається завантажити | 503, банк прийде ще раз |
| подію вже оброблено | 200, `OnEvent` не викликається |
| `OnEvent` повернув nil | 200 |
| `OnEvent` повернув помилку | 500, банк прийде ще раз |
| рахунку немає в `Options.Accounts`, якщо їх задано | 200, викликається `OnOtherAccount` |
| SDK не може прочитати подію | вирішує `OnUnparsed`; без нього 200 і помилка в `OnError` |

- **Повтори.** Банк повторює доставку через 60 і 600 секунд, а після трьох невдач вебхук
  вимкнено, доки ви знову не викличете `SetWebHook` (підтримка банку, 2026-12-30). Типово
  обробник пам'ятає 100 000 подій у пам'яті. У продакшені дайте йому постійне сховище, одне з:
  - `Dedup` або `DedupContext`: перевірка й запис, для одного процесу;
  - `DedupClaim` або `DedupToken`: атомарне захоплення, для кількох реплік. Воно має діяти
    довше, ніж `EventTimeout` плюс 4 с (з relay — плюс 8 с), і менше ніж 60 с.
- **Час.** Банк розриває з'єднання через 5 с, але `OnEvent` працює далі на власному контексті до
  `EventTimeout`, типово 30 с. Довшу роботу кладіть у чергу.
- **Чия це подія.** Дійсний підпис каже, що подія від monobank, але не те, що вона призначена
  вашому серверу. Тому не показуйте випадкової частини адреси, зокрема в журналах доступу, а
  якщо вона стала відомою, поставте нову адресу. `Options.Accounts` пропускає лише перелічені
  рахунки й банки. Візьміть їхні id з `ClientInfo` і допишіть ті, яких там немає: картки, якими
  з вами поділилися, і допоміжні банки.
- **Події, які SDK не може прочитати.** Задайте `OnUnparsed` або хоча б `OnError`, інакше від
  них не лишиться сліду. `Unparsed.Message()` містить посилання на заповнене issue; прочитайте
  його, перш ніж надсилати.
- **Сервер.** Задайте `ReadHeaderTimeout` і `ReadTimeout` в `http.Server`. На тіло запиту
  обробник дає 10 с (`BodyTimeout`) і 1 МіБ (`MaxBodyBytes`).
- `DeleteWebHook` вимикає вебхук. Обробники `corporate`, `acquiring`, `business` та
  `installment` працюють так само, а відповідають так, як потребує їхній API.

### Зупинка сервера

На SIGTERM дайте подіям, що вже обробляються, завершитися, як в
[`examples/webhook`](examples/webhook):

1. Якщо є relay, викличте `Relay.Shutdown` з власним таймаутом, наприклад 10 с.
2. Викличте `http.Server.Shutdown`, а потім `WaitForHandlers` обробника, з одним контекстом на
   обидва, на 15 с довшим за `EventTimeout`: типово це 45 с. Сам `Shutdown` не чекає на подію по
   HTTP/2, з'єднання якої банк уже закрив.
3. Дайте контейнеру більше часу, ніж усе це разом. Типових значень замало: Docker дає 10 с
   (`docker stop --timeout`, `stop_grace_period`), Kubernetes — 30 с
   (`terminationGracePeriodSeconds`).

Після першого сигналу викличте `stop` від `signal.NotifyContext`, щоб другий завершив процес
одразу.

## `webhook/relay` — пересилання подій іншим програмам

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
// Потім srv.Shutdown і h.WaitForHandlers, див. «Зупинка сервера».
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
  Щоб нічого не пропустити, вкажіть id власника в `Accounts`. Дайте `Owner`
  окремий клієнт, без спільного з програмою лімітера.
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

### Реєстрація програм через relay

Інша програма може зареєструвати свій вебхук у relay за ключем, як у банку за токеном. Для
благодійного заходу задайте в `Options.Accounts` id банки, увімкніть `Options.API` з `IngressURL`
обробника банку й окремим `StateFile` для ключів та адрес і обмежте касу надходженнями на цю
банку:

```go
desk, err := r.IssueKey(ctx, relay.KeyRequest{
    Name: "tickets", Scope: relay.Filter{Accounts: []string{jarID}, Direction: relay.Credit},
})
```

Передайте `desk.Key.Reveal()` програмі захищеним каналом: показати ключ удруге relay не може.
Розмістіть `r.APIHandler()` в корені окремого HTTPS-хоста. Програма використовує цей хост і ключ
через `personal.New`, а ключ для перевірки підписів бере в самого банку. Обидві сторони є в
[`examples/relay-charity`](examples/relay-charity).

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
старого процесу має вкластися в ці 30 с. Файл звільняється раніше
за порт, тож новий процес на тій самій машині має повторювати `net.Listen`, як у
[`examples/relay`](examples/relay). Тримайте файл на локальному диску. Його
каталог має існувати, інакше `relay.New` поверне помилку. Усім процесам задавайте той самий
шлях: файл стану, відкритий через символічне чи жорстке посилання, для блокування є іншим
файлом.

Коли обробник банку вже працює, `r.AdoptExisting(ctx, bankClient)`
додає попередній вебхук як ціль і перемикає банк на relay. Якщо результат
першого виклику був невідомий, а другий відхилено, ціль лишається. Якщо стара програма
сама відновлює свою адресу, вона забере вебхук назад. Переведіть її на ключ relay і перевіряйте
`r.BankWebhookPointsHere(ctx, bankClient)`.

### Програми, що самі забирають події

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

## Бізнесовий API

`PreparePayment`, `CreateSalaryRegistry` і `SubmitSalaryRegistryBatch` приймають
`Idempotency-Key`. Створіть його окремо для кожного платежу, реєстру чи частини реєстру й
збережіть до виклику: повтор з тим самим ключем не виконує операції вдруге.

```go
key, err := business.NewIdempotencyKey()
if err != nil {
    return err
}
prepared, err := cli.PreparePayment(ctx, key, &business.PaymentRequest{
    SenderIBAN:  senderIBAN,
    Receiver:    business.PaymentReceiver{IBAN: iban, EDRPOU: edrpou, Name: name},
    Amount:      1500_00, // у копійках
    Currency:    "980",
    Destination: "Оплата за договором 42",
})
if err != nil {
    return err // monobank.MayHaveBeenDone: повторіть з тим самим ключем
}
fmt.Println(prepared.ID) // далі PaymentState; платіж підписують у компанії
```

- Порожній ключ — це `ErrIdempotencyKeyRequired`: без ключа банк створив би другий платіж. Для
  зарплатних реєстрів ключ має бути UUID.
- Значення поза специфікацією дають `ErrInvalidRequest`, і нічого не надсилається: IBAN не за
  формою, ІПН не з 10 цифр, керівні символи, код і назва отримувача, переплутані місцями.
- Підтримка банку радить уникати переносів рядка в призначенні платежу.
- Платіж людині без податкового номера, за документом, поки що підготувати не можна; банк планує
  це додати (співробітники monobank, грудень 2026).
- **Виписка.** Зберігайте операції за `ID`, унікальним для всіх рахунків компанії, й оновлюйте
  їхній `Status`. `Time` не змінюється, коли операція з `PENDING` стає `DONE` або `DECLINED`, тож
  період, у якому такі були, прочитайте ще раз.
- **Сторно.** Це окрема операція з `Reverse`, а перша не змінюється. Сторно від іншого банку
  приходить як надходження. Не шукайте пари за виглядом `ID` (співробітники monobank, грудень
  2026).
- `Statement` більш ніж за 31 день надсилається як є: специфікація не називає обмеження. На
  живому API це не перевірено.

### Вебхуки про платежі

Спершу банк отримує токен за вашою адресою (`TokenURL`), а тоді надсилає з ним події. Обидва
обробники є в SDK:

```go
tokens, err := business.NewTokenHandler(business.TokenHandlerOptions{
    // Ті самі тексти, що й у SaveWebhook. TokenSecret: щонайменше 32 байти.
    Credentials: []business.TokenCredentials{{Login: login, TokenSecret: tokenSecret}},
    OnError:     onError,
})
if err != nil {
    return err
}
h, err := business.NewWebhookHandler(business.WebhookHandlerOptions{
    SigningSecrets: []string{signingSecret},
    Tokens:         tokens.Tokens,
    OnEvent: func(ctx context.Context, e *business.WebhookEvent) error {
        return queue.Add(ctx, e) // ваша черга; банк чекає на відповідь 15 с
    },
    OnUnparsed: func(ctx context.Context, u *business.UnparsedWebhook) error {
        return queue.AddRaw(ctx, u.DedupKey(), u.Body) // підписана, але SDK її не прочитав
    },
    OnError: onError,
})
if err != nil {
    return err
}
http.Handle("/monobank/token", tokens)
http.Handle("/monobank/payments", h)
```

- **Порядок.** Спершу запустіть обидва обробники, тоді викличте `SaveWebhook`: банк просить
  токен, поки триває цей виклик. Обидві адреси мають бути `https` і без перенаправлень.
- **Коли гроші надійшли.** Лише якщо `Type` — `payment.incoming`, `Payment.Status` — `DONE`, а
  `Payment.Reverse` — `false`. Суму беріть з `Payment.AmountMoney()`: тут банк надсилає гривні
  десятковим числом, а напрям — у `Type`, тоді як у виписці копійки зі знаком. Переказ між
  рахунками однієї компанії дає дві події. Відповідь банку про `reverse` була неоднозначна,
  тому сторно обробляйте окремо.
- **Повтори.** Після таймауту, 3xx, 408, 429 чи 5xx банк робить до п'яти спроб з інтервалом
  чотири хвилини (підтримка банку, 2026-12-24; специфікація не обіцяє жодного з цих чисел).
  Після іншої відповіді 4xx подія не прийде знову й буде лише у виписці. Повтори відсіюються, як
  описано в розділі [Вебхуки](#вебхуки); якщо екземплярів кілька, беріть `DedupClaim` або
  `DedupToken`.
- **Годинники** мають бути синхронізовані: подія, час якої відрізняється від часу сервера більш
  ніж на 300 с, не приймається, а токени обчислюються з часу. Тому ж виданий токен чинний і
  після перезапуску, і на інших екземплярах.
- **Заміна секрету** має чотири кроки, щоб не загубити жодної події: дивіться «Replacing the
  secret» у godoc типу
  [`TokenHandler`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business#TokenHandler).
- **Власний ендпоінт токенів**: дайте в `Tokens` функцію, що повертає всі видані ним чинні
  токени.

[`examples/business-webhook`](examples/business-webhook) — цілий сервер.

## Корпоративний API

- **Доступ.** `Auth` створює запит, клієнт погоджує його за посиланням, і відтоді `CheckAuth` не
  повертає помилки; поки клієнт не вирішив, `corporate.IsAuthPending(err)` дає `true`.
  Збережіть повний `RequestID`: він потрібен викликам для цього клієнта.
- **Кінець доступу.** Доступ діє 90 днів. Стежте за `ValidUntil` від `CheckAuthStatus` або за
  `ExpiresAt` доступів. Після 401, для якої `corporate.AuthReasonOf(err)` дає
  `corporate.AuthReasonAccessPeriodExpired`, припиніть запити для цього клієнта й попросіть доступ
  знову; SDK їх не повторює. Якщо клієнтів багато, розподіліть запити в часі.
- **Усі доступи.** `for grant, err := range cli.GrantsIter(ctx)` читає їх і сам тримається ліміту
  банку, 10 запитів на хвилину; `Grants` дає одну сторінку. Якщо доступ не вдалося прочитати,
  ітератор повертає `corporate.ErrGrantsUnreadable` з `*monobank.RowError` і йде далі; помилка
  без `RowError` його завершує. Доступ безстроковий, лише якщо `ExpiresAt` дорівнює nil. Якщо
  він не nil, але `IsZero()`, кінець невідомий, а в `ExpiresAtText` є текст від банку, якщо
  банк його надіслав. Для `RevokeGrant` потрібен повний `RequestID`: у списку є лише його
  частина.
- **monoID.** Для доступу з `auth.PermMonoID` дані клієнта повертає `cli.MonoID`. Цей дозвіл банк
  погоджує окремо; без нього помилка — `corporate.ErrNoMonoIDData`. Не записуйте JSON від
  `MonoIDInfo` в логи.
- **monoКЕП.** `SignatureCreate`, `SignatureStatus` і `SignatureCancel` підписують документи в
  застосунку. `IsSigned` повторює те, що сказав банк, і дає `false`, якщо в підписанта немає
  `tin` чи `signature`; самого підпису SDK не перевіряє. Для `CallbackURL` розмістіть
  `corporate.NewSignatureCallbackHandler` на окремому шляху з випадковою частиною. Підпису в
  callback немає (співробітники monobank, 2026-12-14), тож обробник дає лише `requestId`:
  ігноруйте чужі id і перед будь-якою дією прочитайте `SignatureStatus`. Callback може не прийти,
  тож опитуйте стан і самі, до 72 годин.
- **Вебхук компанії.** `corporate.NewBankRequestHandler` перевіряє підпис і дає сире тіло в
  `OnRequest`. Повтори він відсіює так само, як `webhook.Handler`.
- **Назва компанії.** `Rename` подає заявку, `RenameCancel` її відкликає. Читайте
  `RenameRequest.Status` і без помилки: невідомий статус може бути відмовою. Якщо помилка каже,
  що зміну могло бути подано, перевірте `cli.GetSettings`.

## Open Banking

Банк упізнає вас за клієнтським сертифікатом, тож проблема з ним — це помилка TLS, а не 401.
Шлях до даних: `CreateConsent`, `StartConsentAuthorisation`, клієнт погоджує, а тоді `Accounts`,
`Balances` і `Transactions`.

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

## Що вміє кожен клієнт

`personal`, `corporate`, `business`, `acquiring`, `openbanking` і `bank` мають спільний
HTTP-клієнт, `monobank.Client`, і приймають його опції. `installment` і `jar` мають власні
клієнти, у яких частина опцій називається так само.

### Повтори

Запит, який безпечно повторити, має до 3 спроб: після 429 або 5xx (крім 501 і 505), з паузою до
0,5 с, яка подвоюється й має випадкову частину, або такою, як просить `Retry-After`, до 30 с.

- `WithRetry(attempts, base, max)` змінює ці числа, а `WithRetry(1, 0, 0)` вимикає повтори,
  наприклад коли їх уже робить ваш `*http.Client`.
- `POST` і `PATCH` повторюються лише з `Idempotency-Key` або з `WithUnsafeRetries(true)`.
  Виклики, що рухають гроші, створюють те, що можна оплатити, або просять згоду, надсилаються
  один раз і з цією опцією. Кілька `POST` лише читають і повторюються як читання:
  `personal.Client.PaymentStatus`, `corporate.Client.RegistrationStatus`,
  `business.Client.SearchSalaryRegistryRecipients`, `openbanking.Client.TestCertificateStatus` і
  `jar.Client.ByShortID`.
- Після збою мережі повторюються лише читання й запити з `Idempotency-Key`, а також кілька
  видалень, де зрозуміло, що означає повтор (їх називає `monobank.WithRetry`). Запит, який не
  дістав з'єднання, не надіслано, тож повторюється будь-який; для запису це діє зі стандартним
  `*http.Transport`.
- `installment` повторює лише виклики, що читають.

Одна спроба має 60 с, з них 10 с на з'єднання, тож виклик з повторами може тривати довше:
задавайте дедлайн контексту.

### Ліміти запитів

`/personal/client-info` і `/personal/statement` дозволяють один запит на 60 секунд, а ліміт
виписки рахується на токен, а не на рахунок (підтримка monobank, грудень 2026). Типові повтори
стільки не чекають: `Retry-After`, більший за 30 с, їх завершує, а його значення є в
`APIError.RetryAfter`. Щоб не перевищувати ліміту, задайте лімітер:

```go
limiter := monobank.NewLimiter(time.Minute, 1) // один запит на 60 с
cli := personal.New(token, monobank.WithRateLimiter(limiter))
```

- Кожна спроба бере токен з лімітера, повторна теж. Якщо банк постійно відповідає 503, виклик із
  цим лімітером триває 2–3 хвилини: задавайте дедлайн. Виклики чекають у порядку черги, а той,
  що чекав би довше за дедлайн, одразу завершується помилкою.
- На один токен беріть один лімітер для всіх виписок. Виписка за період сама робить паузи між
  своїми запитами (60 с, `WithStatementPacing`), але про інші виклики не знає.
- `KeyedLimiter` має окремий ліміт на кожен ключ. Типовий ключ задають клієнти: `personal` — один
  на всі виписки й по одному на кожен маршрут платежів, `openbanking` — id згоди. Ваш ключ
  (`monobank.WithLimiterKey`) має перевагу, тож якщо один `KeyedLimiter` обслуговує кілька
  токенів, задайте ключ на кожен. У сервісі, що працює довго, дайте йому `idleTTL` близько
  десяти інтервалів, а наприкінці викличте `Client.Close` або `KeyedLimiter.Stop`.
- Підходить і `*rate.Limiter` з `golang.org/x/time/rate`.

> Якщо запитів забагато, може прийти `403` з HTML-сторінкою замість JSON: мережа банку
> заблокувала адресу приблизно на добу. Тоді `APIError.IsEdgeBlock()` дає `true`: не повторюйте
> запит. Банк цього не документує, це описала
> [спільнота](https://github.com/andrew-demb/monobank-api-community-docs).

### Помилки

```go
_, err := cli.ClientInfo(ctx)
switch {
case errors.Is(err, monobank.ErrUnauthorized): // 401: токен недійсний
case errors.Is(err, monobank.ErrForbidden): // 403: немає дозволу
case errors.Is(err, monobank.ErrNotFound): // 404
case errors.Is(err, monobank.ErrTooManyRequests): // 429
}
if apiErr, ok := errors.AsType[*monobank.APIError](err); ok {
    log.Print(apiErr.StatusCode, " ", apiErr.ErrorDescription, " ", apiErr.TraceID)
}
```

- **Чи виконано операцію?** Після помилки виклику, що щось змінює, перевірте
  `monobank.MayHaveBeenDone(err)`. `true` означає, що банк міг її виконати: відповідь загубилася
  чи непридатна, прийшло 408 або 5xx, або 400 після спроби, відповідь на яку загубилася. Спершу
  знайдіть платіж, а тоді повторюйте. `monobank.NotSent(err)` дає `true`, коли запит точно не
  дійшов до банку; `false` означає «надіслано або невідомо». Передавайте їм помилку, яку
  повернув метод, а не витягнуту з неї `*APIError`.
- **Список з рядком, який не вдалося прочитати**, приходить без цього рядка й разом із помилкою,
  що містить `*monobank.RowError`. Ітератор після неї йде далі, тож `continue` дочитує решту;
  підсумки тоді неповні.
- **Відповідь 200 теж може бути помилкою**: коли в ній є `errCode`, `errorCode` чи
  `errorDescription` або бракує поля, потрібного викликові (`monobank.ErrEmptyResponse`). Якщо id
  створеного відомий, результат приходить разом із помилкою.
- `APIError.IsVPNBlocked()` — це відмова через VPN або проксі. `APIError.TraceID` назвіть
  підтримці банку. У тексті помилки немає ні тіла відповіді, ні значень зі шляху.
- Open Banking надсилає список повідомлень: `openbanking.Messages(err)`. Спершу перевірте, чи це
  не `*openbanking.AcceptedError`: банк прийняв запит, неповна лише відповідь, тож не повторюйте
  виклику.
- `installment` має власну `installment.APIError` з полями `Message`, `TraceID`, `RetryAfter` і
  `Route`.
- Порожній id і багато значень поза межами специфікації відхиляються до надсилання. Помилки
  кожного пакета перелічено в його godoc.

### Маскування токенів і персональних даних

Типи з токеном, ключем або персональними даними друкуються замаскованими, і в `slog`, і з
будь-яким дієсловом `fmt`:

```go
slog.Info("auth", "creds", auth.NewPersonal(token)) // creds=auth.Personal{token:***}
fmt.Println(account) // {id:*** … iban:UA***6001 cardMasks:[****1234] …}
```

Від IBAN і номера картки лишаються щонайбільше останні 4 символи, від імені — щонайбільше перша
літера, а про довільний текст видно лише, чи його задано. Суми, статуси й id платежів читаються.
Маска не поширюється на:

- `json.Marshal`, бо JSON — це те, що йде до банку. Тому JSON-обробник `slog` маскує значення,
  передане йому напряму, але не те, що лежить у вашій структурі, слайсі чи мапі;
- поле, яке ви логуєте окремо, як-от `account.IBAN`, і неекспортоване поле вашої структури;
- налагоджувачі, `go-spew` і `GODEBUG=http2debug=1`, який пише в лог заголовки запиту разом із
  токеном: вмикайте його лише з тестовим токеном.

Перш ніж передати вказівник у `slog`, перевірте, що він не nil. Повний перелік — у розділі
[«Masking»](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2#hdr-Masking) godoc.

### Опції клієнта

| Опція | Що робить |
|---|---|
| `WithHTTPClient`, `WithHTTPDoer` | ваш клієнт зі своїм таймаутом. Змінити лише таймаут: `WithHTTPClient(&http.Client{Timeout: d})` |
| `WithRoundTripper` | шар довкола транспорту, наприклад для трасування |
| `WithRequestHook`, `WithResponseHook` | функція на кожну спробу. Щоб додати ще одну до наявних: `Client.ChainRequestHook`, `Client.ChainResponseHook` |
| `WithLogger` | `*slog.Logger` для запитів |
| `WithMaxResponseSize` | найбільша відповідь, типово 64 МіБ; довша дає `ErrResponseTooLarge` |
| `WithUserAgentPrefix("acme/1.2.3")` | назва вашого застосунку в `User-Agent`, щоб підтримка банку могла знайти його запити. Лише латиниця й нічого таємного: значення бачить банк. `WithUserAgent` замінює весь рядок |
| `WithBaseURL` | інша адреса, для тестів чи reverse proxy. Шлях із неї додається перед шляхом кожного запиту; корпоративний підпис покриває шлях без нього |
| `WithInsecureBaseURL(true)` | дозволяє адресу `http://`, що не є localhost. Без цього такий клієнт повертає `ErrInsecureBaseURL`, бо токен ішов би незашифрованим |
| `acquiring.WithCMS(name, version)` | заголовки модуля CMS |

Для адрес callback з `http://` є такі самі перемикачі: `installment.WithInsecureResultCallback` і
`AllowInsecureCallback` у `corporate`.

## Суми, валюти й MCC

```go
m := money.New(125_50, currency.UAH)             // з копійок: 125.50 грн
p, err := money.ParseMajor("0.10", currency.UAH) // з тексту, без float64
if err != nil {
    return err
}
sum, err := m.Add(p) // помилка для різних валют і переповнення
if err != nil {
    return err
}
fmt.Println(sum, sum.Minor)            // 125.60 UAH 12560
fmt.Println(mcc.Code(5411).Category()) // Groceries
```

- `Money` зберігає ціле число найменших одиниць і знає, скільки знаків має валюта: 2 в гривні, 0 в
  єни, 3 в кувейтського динара. У JSON це саме ціле число.
- `ParseMajor` не приймає знаків, яких валюта не має: `"1.505"` у гривнях — помилка, а `"1.500"` —
  це 1.50. Крапка завжди відділяє дробову частину.
- `money.UAH(125.50)` приймає гривні, а `m.Major()` повертає їх як `float64`, лише для показу.
- `currency.Parse` читає і `"UAH"`, і `"980"`. Відомі й коди, вилучені з 2017 року, які лишилися у
  старих виписках, зокрема `HRK` і `BGN`.
- Рядок виписки називає лише валюту операції. Перш ніж додавати суми, викличте
  `tx.SetAccountCurrency(account.Currency)`.
- `bank.Rates.Convert` рахує за курсом банку для пари валют або через гривню, і тоді це оцінка.
  Якщо курсу немає, помилка — `bank.ErrNoRate`.

## Пагінатори

```go
for tx, err := range cli.TransactionsRangeIter(ctx, account.AccountID, from, to) {
    if _, ok := errors.AsType[*monobank.RowError](err); ok {
        log.Print(err) // один рядок не прочитався; підсумки неповні
        continue
    }
    if err != nil {
        return err
    }
    tx.SetAccountCurrency(account.Currency)
    fmt.Println(tx.Time, tx.Amount, tx.MCCCode().Category())
}
```

`break` і завершення контексту зупиняють подальші запити.

| Метод | Що читає |
|---|---|
| `personal.Client.TransactionsRangeIter` | виписку за будь-який період, від найновіших, вікнами по 31 дню з паузою 60 с між запитами. Нульовий `to` означає «дотепер» |
| `corporate.Client.TransactionsRangeIter` | те саме без пауз: корпоративна специфікація ліміту не задає |
| `business.Client.StatementAll` | виписку, від найстаріших |
| `business.Client.ContactsAll`, `business.Client.SearchContactsAll` | зарплатні контакти |
| `corporate.Client.GrantsIter` | доступи, які клієнти дали компанії |
| `openbanking.Client.TransactionsAll` | виписку: на кожній сторінці спершу проведені записи, потім ті, що в обробці |
| `acquiring.Client.SubscriptionListAll`, `acquiring.Client.SubscriptionPaymentsAll` | підписки та їхні списання. Не змінюйте підписок усередині циклу: список зсувається, і частину ви пропустите. Спершу зберіть id |

Якщо на одну секунду припадає 500 рядків або більше, прочитати її всю неможливо:
`bank.ErrStatementOverflow`, а в `business` — `business.ErrStatementOverflow`.

## Тести без банку

```go
func TestBalance(t *testing.T) {
    srv := monobanktest.NewServer(t)
    srv.WithClientInfo(&bank.ClientInfo{ID: "c1", Name: "Test"})
    cli := personal.New("token", srv.Option())

    info, err := cli.ClientInfo(t.Context())
    if err != nil || info.Name != "Test" {
        t.Fatal(info, err)
    }
}
```

Сервер відповідає на client-info, виписки, курси й платежі, а через `srv.Handle` — на будь-який
маршрут. Для вебхуків є підписувачі з власним ключем:

```go
signer := monobanktest.NewAcquiringWebhookSigner(t)
srv := monobanktest.NewServer(t).WithAcquiringPubKey(signer)
h, err := acquiring.NewWebhookHandler(t.Context(), acquiring.WebhookHandlerOptions{
    Keys: acquiring.New("token", srv.Option()), OnEvent: onInvoice, OnError: onError,
})
if err != nil {
    t.Fatal(err)
}
body := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{
    InvoiceID: "p2_x", Status: acquiring.InvoiceSuccess,
    Amount: money.UAH(100), Currency: currency.UAH,
})
rec := httptest.NewRecorder()
h.ServeHTTP(rec, signer.Request(t, "POST", "/webhook", body))
```

`monobanktest.NewPersonalWebhookSigner` підписує події особистого й корпоративного API і сам може
бути `Keys` обробника. `monobanktest.NewBusinessWebhookSigner` і
`monobanktest.BusinessTokenRequest` — для corp-api.

## Трасування і звіти

### OpenTelemetry

```go
import (
    "go.opentelemetry.io/otel"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/otelmonobank"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

cli := personal.New(token, otelmonobank.WithTracer(otel.Tracer("my-app")))
```

Кожен HTTP-виклик (включно з ретраями) стає окремим span-ом із атрибутами
`http.method`, `http.url`, `http.target`, `http.status_code`. Вид span-а — `Client`; статус —
`Error` для збою зв'язку і HTTP-статусу від 400, інакше не заданий (також для відмови банку з
`errCode` у відповіді 200: її повертає сам виклик). Винесено в окремий sub-module, щоб OTel не
тягнувся у проєкти, які його не використовують.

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
рахується. `ccy` у вебхуку, що не є кодом валюти, звіту не дає. Пошук читає тіло ще раз:
для виписки на 500 рядків це близько 10 мс.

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

## Робота з ШІ

[Agent Skill для Go](skills/monobank/SKILL.md) містить правила роботи з грошима,
лімітами та вебхуками й пʼять тестів без доступу до банку. Завантажте
`monobank-skill.zip` зі сторінки
[релізу](https://github.com/OlexiyOdarchuk/go-monobank-sdk/releases), версія якого збігається з
версією SDK у вашому проєкті, і розпакуйте в корені проєкту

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

## Документація

- [pkg.go.dev](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2): кожен пакет, тип і
  функція.
- [`ARCHITECTURE.md`](ARCHITECTURE.md): як влаштовано SDK.
- [`CHANGELOG.md`](CHANGELOG.md): що змінилося в кожному релізі.
- [`CONTRIBUTING.md`](CONTRIBUTING.md): як надіслати pull request.
- [`SECURITY.md`](SECURITY.md): як приватно повідомити про вразливість.

## Сумісність

Кореневому модулю й `otelmonobank` потрібен Go 1.26 або новіший, `laravelmonobank` — Go 1.27. CI
перевіряє перші два на Go 1.26 і 1.27 з детектором гонок.

## Зв'язок з vtopc/go-monobank

SDK починався як форк [vtopc/go-monobank](https://github.com/vtopc/go-monobank), який свідомо
лишається тонким шаром над особистим і корпоративним API. Якщо цього досить, беріть його.

## Ліцензія

MIT, див. [LICENSE](LICENSE). У ній збережено повідомлення про авторські права vtopc/go-monobank.
