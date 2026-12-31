# laravelmonobank

🇺🇦 Українська · [🇬🇧 English](README.en.md)

monobank для [Laravel Go](https://github.com/laravel/go-framework) (`go.laravel.com`
v0.7): клієнти SDK зі змінних середовища, маршрути вебхуків поза CSRF, перевірки на
старті й 502 на помилку банку. Потрібен Go 1.27, як і Laravel Go.

```sh
go get github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank
```

```go
// bootstrap/app.go
laravel.Options{
	Packages: []laravel.Package{laravelmonobank.New()},
}
```

У `.env` по одній змінній на кожен доступ і лише для тих API, якими користуєтеся:

| API | Змінні | Клієнт |
|---|---|---|
| personal | `MONOBANK_PERSONAL_TOKEN` | `personal.Client` |
| еквайринг | `MONOBANK_ACQUIRING_TOKEN` | `acquiring.Client` |
| еквайринг, тест | `MONOBANK_ACQUIRING_TEST_TOKEN` | `acquiring.Client` у `acquiring.ModeTest` |
| corp-api | `MONOBANK_BUSINESS_TOKEN` | `business.Client` |
| Покупка частинами | `MONOBANK_INSTALLMENT_STORE_ID`, `MONOBANK_INSTALLMENT_SECRET` | `installment.Client` |

Жодна змінна не підставляється замість іншої. Обробник бере клієнт із запиту:

```go
func Balance(r *web.Request) *web.Response {
	client, err := laravelmonobank.From(r).Personal()
	if err != nil {
		return web.Fail(err) // змінна не задана: 500
	}
	info, err := client.ClientInfo(r)
	if err != nil {
		return web.Fail(err) // помилка банку: 502
	}

	return web.Text(fmt.Sprintf("%d рахунків", len(info.Accounts)))
}
```

- Клієнт є, лише коли задані всі його змінні; інакше метод (`Personal`, `Acquiring`,
  `Business`, `Installment`) повертає помилку з `ErrNotConfigured`, яка називає змінну.
- Відповідь банку, якої SDK не чекав (`*monobank.APIError`, `*acquiring.APIError`,
  `*installment.APIError`) або з якою нічого не зміг зробити (порожня, не JSON, поле іншого
  типу), дає 502 замість 500. Свій статус застосунок ставить у
  `Errors.Respond`, який виконується після пакета.
- Застосунок не стартує, коли змінна задана, але порожня (пробіли в лапках; порожнє
  значення чи `null` Laravel і так читає як «не задано»), задана лише половина пари
  Покупки частинами, задані обидві змінні еквайрингу, `MONOBANK_ACQUIRING_TOKEN`
  дорівнює `MONOBANK_PERSONAL_TOKEN` (тестовий токен на місці бойового: оплати не
  списують гроші), секрет шляху вебхука коротший за 32 символи, або маршрут вебхука
  змонтовано без `OnEvent`, секрету, його змінних чи обов'язкових опцій.
  Повідомлення називає змінну й ніколи її значення. На старті пакет не звертається до
  банку.
- Будь-яке поле `Config` можна змінити в коді: `laravelmonobank.New(func(cfg
  *laravelmonobank.Config) { ... })`. `ClientOptions` передаються клієнтам (наприклад,
  адреса тестового сервера).

## Вебхуки

Маршрут монтується, коли застосунок задає його `OnEvent`. Це «голий» маршрут Laravel
(`Registrar.Bare`): без сесії, без перевірки CSRF, без middleware групи API. У групі
`web` CSRF відповів би банку 403.

| Маршрут | Секрет шляху | Обробник | Ім'я |
|---|---|---|---|
| `GET`, `POST /webhooks/monobank/personal/<секрет>` | `MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET` | `webhook.Handler` | `monobank.webhooks.personal` |
| `POST /webhooks/monobank/acquiring/<секрет>` | `MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET` | `acquiring.WebhookHandler` | `monobank.webhooks.acquiring` |
| `POST /webhooks/monobank/business` | немає | `business.WebhookHandler` | `monobank.webhooks.business` |
| `POST /webhooks/monobank/installment` | немає | `installment.CallbackHandler` | `monobank.webhooks.installment` |

```go
laravelmonobank.New(func(cfg *laravelmonobank.Config) {
	cfg.PersonalWebhook.OnEvent = tickets.FromDonation
})
```

Підпис доводить, що подію надіслав monobank, а не що вона для вашого сервера, тому
останній сегмент адреси вебхука personal і еквайрингу — секрет: щонайменше 32 літери, цифри, `-` або
`_` (`openssl rand -hex 32`). `OnEvent` без секрету чи секрет без `OnEvent` не дають
застосунку стартувати. Будь-який хибний секрет отримує 404 з тим самим тілом. Метод,
якого маршрут не має, отримує 405 із `Allow`, а `OPTIONS` — 200 із `Allow`; обидві
відповіді показують лише існування префікса. Коли в застосунку є власний запасний
(fallback) маршрут, на `GET` за іншим невідомим шляхом відповідає він, тож 404 на `GET`
із хибним секретом теж показує існування префікса. Маршрути зареєстровано з
параметром `{secret}`, тож `route:list`, помилка конфлікту маршрутів на старті й назва
маршруту в трасуванні показують `{secret}`, а не секрет. Повна адреса все ж потрапляє в журнал запитів Laravel (поза локальною
розробкою на рівні debug), в `url.path` трасування, в журнали платформи, у звіти про
помилки, що надсилаються сторонньому сервісу, і в рядки журналу, які пишуться під час
запиту: тримайте їх закритими, як `.env`.

Тіло читає сам обробник SDK, і JSON теж, ще до того, як його розбирав би Laravel. Тому підписане
тіло, яке не є правильним JSON або має повторений ключ, потрапляє в `OnUnparsed` (у Покупки частинами його нема: банк
отримує 400, а причину дізнається `OnError`), і на запит із правильною адресою відповідає
обробник. Розмір тіла обмежує `MaxBodyBytes` в опціях вебхука (типово 1 МіБ), а читання всього
тіла — `BodyTimeout`: 0 означає 10 с, від'ємне значення вимикає власну межу обробника. Діє й
`SERVER_BODY_TIMEOUT` Laravel, скільки часу тіло може не надсилати нових даних (типово 60 с, 0
вимикає); спрацьовує та межа, що настає раніше.

Шлях для `personal.Client.SetWebHook` чи `WebHookURL` рахунку дають
`laravelmonobank.From(ctx).PersonalWebhookPath()` і `AcquiringWebhookPath()`. Вони
повертають `laravelmonobank.WebhookPath`. `fmt` і текстовий обробник `slog` друкують його
з `***` замість секрету, зокрема в полі іншої структури й у тексті помилки; JSON-обробник
`slog` друкує для нього всередині структури порожній об'єкт. Де `fmt` не може викликати
методи (неекспортоване поле, хибне дієслово), він друкує адресу вказівника, а не секрет.
Програма, що читає поля через reflection, секрет усе ж прочитає, тож не кладіть
результат у дампи. Справжній шлях віддає лише `Reveal()`. Хост додаєте ви. Коли
маршрут не змонтовано, повертається помилка з `ErrNotConfigured`, яка називає змінну:

```go
path, err := laravelmonobank.From(ctx).PersonalWebhookPath()
if err != nil {
	return err
}
err = client.SetWebHook(ctx, "https://example.com"+path.Reveal())
```

Повну адресу з хостом дає й `urls.Route(ctx, laravelmonobank.PersonalWebhookRoute,
secret)`.

Вебхук платежів corp-api монтується, коли задано `cfg.BusinessWebhook.OnEvent`; разом із
ним обов'язкові `SigningSecrets`, `Tokens` і `OnUnparsed`. Коли задано лише частину з цих
чотирьох, застосунок не стартує. Секрету в адресі немає: обробник звіряє Bearer-токен,
який видав ваш застосунок, і підпис HMAC. `MONOBANK_BUSINESS_TOKEN` маршруту не потрібен.

Адресу, за якою банк отримує токени, пакет не монтує: її обслуговує застосунок, найпростіше
через `business.NewTokenHandler`. Обидві частини зручно тримати у власному пакеті Laravel,
який читає секрети з `.env` і сам додає `laravelmonobank`.

У `laravel.Options.Packages` додайте `Payments{}`, а `laravelmonobank.New(…)`, якщо він там уже
є, приберіть і перенесіть його налаштування у функцію нижче. Laravel виконує пакет кожного типу
лише раз і другий мовчки пропускає: маршруту corp-api тоді не буде, і банк отримає 404.

```go
// app/payments/package.go
type Payments struct{}

func (Payments) Register(app *laravel.Registrar) error {
	env := app.Env()
	tokens, err := business.NewTokenHandler(business.TokenHandlerOptions{
		Credentials: []business.TokenCredentials{{
			Login:       env.String("PAYMENTS_LOGIN"),
			TokenSecret: env.String("PAYMENTS_TOKEN_SECRET"), // щонайменше 32 байти
		}},
		OnError: reportError,
	})
	if err != nil {
		return err
	}
	app.Bare(func(route *routing.Router, _ *config.Config) {
		route.Post("/webhooks/monobank/business/token", web.WrapHandler(tokens))
	})
	app.Packages(laravelmonobank.New(func(cfg *laravelmonobank.Config) {
		cfg.BusinessWebhook = business.WebhookHandlerOptions{
			SigningSecrets: []string{env.String("PAYMENTS_SIGNING_SECRET")},
			Tokens:         tokens.Tokens,
			OnEvent:        savePayment,
			OnUnparsed:     saveUnparsed,
			OnError:        reportError,
		}
	}))

	return nil
}
```

- Логін і обидва секрети — ті самі тексти, що в `Login`, `TokenSecret` і `SigningSecret`
  виклику `business.Client.SaveWebhook`. `HookURL` дає `urls.Route(ctx,
  laravelmonobank.BusinessWebhookRoute)`, а `TokenURL` — адреса вашого маршруту токенів.
  Банк звертається по токен, поки триває `SaveWebhook`, тож спершу запустіть
  застосунок з обома маршрутами.
- Маршрут токенів має бути «голим» (`app.Bare`), як у прикладі: у групі `web` CSRF відповів би
  банку 403.
- Збережіть подію в `OnEvent`, а підписане тіло, яке SDK не прочитав, в `OnUnparsed` і лише
  тоді поверніть `nil`: після 200 банк подію не повторює. Які платежі вважати отриманими,
  описує godoc `business.WebhookEvent`.
- Помилка `Tokens` чи дедуплікатора дає банку 503, помилка `OnEvent` чи `OnUnparsed` — 500.
  Причину отримує лише `OnError`, пакет її в журнал не пише. Вона містить текст помилки
  вашого сховища, тож перед записом у журнал перевірте, що в ньому немає токенів.

Callback Покупки частинами монтується, коли задано `cfg.InstallmentCallback.OnEvent`;
адресу маршруту передайте в `result_callback` замовлення (її дає
`urls.Route(ctx, laravelmonobank.InstallmentCallbackRoute)`). Секрету в адресі немає:
callback підписано секретом самого магазину, тож callback із правильним підписом
адресовано цьому магазину. Підпис перевіряє клієнт Покупки частинами, тому маршрут
потребує `MONOBANK_INSTALLMENT_STORE_ID` і `MONOBANK_INSTALLMENT_SECRET` (або власного
`cfg.InstallmentCallback.Client`). У callback звірте `order_id` із замовленнями, які
створив застосунок, і прочитайте стан через `OrderState`: на
`WAITING_FOR_STORE_CONFIRM` видайте товар один раз на `order_id`, тоді викличте
`ConfirmOrder`, а якщо він повернув помилку, перевірте замовлення ще раз.

У події еквайрингу звірте `invoiceId` з тим, який повернув ваш `CreateInvoice`, і перевірте,
що сума й валюта ті самі, що в рахунку. Самого `reference` замало.
Для рахунку в EUR чи USD вони можуть відрізнятися: див. примітку в
[`acquiring.WebhookHandlerOptions.OnEvent`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring#WebhookHandlerOptions.OnEvent).

Коли подія personal щось запускає, перевірте, від чого це залежить. Для благодійного
заходу, де за донат дають квиток, це банка, на яку прийшли гроші, сума й коментар, а
квиток видається один раз на id транзакції.

- Банк отримує 200 (подію оброблено або це повтор), 401 (немає підпису або він не
  банку), 500, коли `OnEvent` повернув помилку (банк надішле подію ще раз), і решту
  статусів, описаних в обробниках SDK.
- `ctx` в `OnEvent` несе застосунок: працюють `laravelmonobank.From(ctx)`, база,
  черга.
- Без власного дедуплікатора обробник бере той, що в пам'яті процесу, на 100 000 ключів:
  після перезапуску, а також коли найстаріший ключ витіснено, повтор може вдруге
  запустити `OnEvent`. Зробіть його безпечним для
  повтору або задайте постійний `Dedup`, `DedupContext` чи `DedupClaim`.
- Ключ еквайрингу береться клієнтом еквайрингу, тож маршрут потребує
  `MONOBANK_ACQUIRING_TOKEN` або `MONOBANK_ACQUIRING_TEST_TOKEN`.
- `MONOBANK_ACQUIRING_TEST_TOKEN` при `APP_ENV=production`: застосунок стартує і пише
  попередження в журнал. Так само, коли `MONOBANK_INSTALLMENT_STORE_ID` і
  `MONOBANK_INSTALLMENT_SECRET` — тестовий магазин, опублікований у специфікації
  Покупки частинами (sandbox чи stage).
- Обробник Покупки частинами так само бере дедуплікатор у пам'яті, з ключем
  `order_id|state|order_sub_state`. Помилка `OnEvent` звільняє ключ, інакше повторний
  callback отримав би 200 без обробки. Це не захист від повтору чужого запиту: підпис
  не покриває часу, тож перед дією читайте стан через `OrderState`. Специфікація не
  каже, чи банк повторює callback після помилки: стан замовлення, callback якого не
  прийшов чи не вдався, перевіряйте опитуванням (`OrderState`).

## Зупинка

Під власним сервером Laravel (`laravel.Run`, `App.Serve`) робити нічого не треба, крім одного:
задайте `SERVER_SHUTDOWN_TIMEOUT`, довший за `EventTimeout` вебхуків. Типові 20 с менші за
типові 30 с `EventTimeout`, тож Laravel завершив би програму, поки `OnEvent` ще працює.

```ini
SERVER_SHUTDOWN_TIMEOUT=45
```

Прийнята подія триває щонайбільше `EventTimeout` і ще 7 с: до 3 с очікування, 2 с перевірки
дедуплікатора і 2 с запису; з relay ще 4 с на його `Record`. З типовим `EventTimeout` це
37 с, з relay 41 с. `OnEvent`, який не зважає на свій `ctx`, може тривати довше. Час на
зупинку контейнера задайте ще на кілька секунд більшим.

Коли застосунок стоїть за власним `http.Server`, після його `Shutdown` викличте
`Monobank.WaitForHandlers`: по HTTP/2 `Shutdown` не чекає на подію, з'єднання якої банк уже
закрив. Він чекає на всі змонтовані маршрути, а коли `ctx` закінчився раніше, помилка називає
обробники, що ще працюють. Порядок такий (`mono` — результат `laravelmonobank.New`, `events` —
ваш relay, якщо він є, з окремим контекстом):

```go
relayErr := events.Shutdown(relayCtx)
ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
defer cancel()
err := errors.Join(relayErr, srv.Shutdown(ctx), mono.WaitForHandlers(ctx),
	app.Close()) // закриває базу, тож останнім
```

Relay зупиняє застосунок. Якщо ви самі викликаєте `App.Serve`, зупиніть relay після нього і
перед `app.Close()`:

```go
err := app.Serve(ctx, ":8080")
relayCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
defer cancel()
err = errors.Join(err, events.Shutdown(relayCtx), app.Close())
```

Ці 10 с додаються до `SERVER_SHUTDOWN_TIMEOUT`: врахуйте їх у часі на зупинку контейнера.

`laravel.Run` закриває застосунок сам, тож під ним викличте `Relay.Shutdown` у власному `Tick`:

```go
laravel.Options{
	Ticks: []laravel.Tick{{
		Name:          "relay:stop",
		Every:         math.MaxInt64, // лише під час зупинки
		RunOnShutdown: true,
		Run: func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()

			return events.Shutdown(ctx)
		},
	}},
}
```

Власна межа тут потрібна: `ctx` цього `Tick` не має дедлайну, тож із недоступною ціллю
зупинка тривала б увесь `SERVER_SHUTDOWN_TIMEOUT`. `Tick` виконується в межах цього часу, після
сервера. Якщо наприкінці його ще працює ваша робота з `laravel.Background`, Laravel не
запускає `Tick` зовсім, і черга relay губиться без повідомлення. Так само вона губиться, коли
relay ніхто не зупиняє.

В обох випадках першим зупиняється сервер, а relay до того приймає події й далі. Потім relay
досилає чергу; що не встиг, відкидає і повідомляє в `OnError` relay. Банк ці події вже не
повторить, бо отримав 200. Запит `GET /relay/v1/events/next`, що чекає на подію, затримує
зупинку сервера до 25 с.

## Версії

Тег `laravelmonobank/v0.Y.Z`, де `Y` — мінорна версія Laravel Go: `v0.7.x` працює з
Laravel Go v0.7.

Частина [go-monobank-sdk](https://github.com/OlexiyOdarchuk/go-monobank-sdk),
неофіційного Go SDK для API monobank.
