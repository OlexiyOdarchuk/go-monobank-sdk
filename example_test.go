package monobank_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// Token-bucket: 1 запит на 60 секунд (типовий ліміт /personal/client-info).
func ExampleNewLimiter() {
	lim := monobank.NewLimiter(time.Minute, 1)

	cli := personal.New(os.Getenv("MONO_TOKEN"),
		monobank.WithRateLimiter(lim),
	)

	if _, err := cli.ClientInfo(context.Background()); err != nil {
		log.Fatal(err)
	}
}

// Ліміт виписки: підтримка monobank (грудень 2026) сказала, що він
// рахується на токен, а не на рахунок. KeyedLimiter дає окрему корзину
// на кожен ключ для лімітів, які справді рахуються на ключ; приклад
// нижче показує лише механіку, а корзини на рахунок для виписок
// ризикують 429. idleTTL=10*time.Minute видаляє корзини, до яких не
// зверталися довше 10 хв, щоб мапа не росла на сервісах із великою
// кількістю ключів.
func ExampleNewKeyedLimiter() {
	klim := monobank.NewKeyedLimiter(time.Minute, 1, 10*time.Minute)
	defer klim.Stop()

	cli := personal.New(os.Getenv("MONO_TOKEN"),
		monobank.WithRateLimiter(klim),
	)

	to := time.Now()
	from := to.Add(-time.Hour)
	for _, acc := range []string{"acc-1", "acc-2"} {
		ctx := monobank.WithLimiterKey(context.Background(), acc)
		if _, err := cli.Transactions(ctx, acc, from, to); err != nil {
			log.Printf("%s: %v", acc, err)
		}
	}
}

// Розпізнавання конкретного типу помилки і доступ до errorDescription.
func ExampleAPIError() {
	cli := personal.New(os.Getenv("MONO_TOKEN"))

	_, err := cli.ClientInfo(context.Background())
	var apiErr *monobank.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusForbidden:
			fmt.Printf("token rejected: %s\n", apiErr.ErrorDescription)
		case http.StatusTooManyRequests:
			fmt.Println("rate limited — wait and retry")
		default:
			fmt.Printf("HTTP %d: %s\n", apiErr.StatusCode, apiErr.ErrorDescription)
		}
	}
}

// What to do after an error of the bank. The server here stands for it, so that
// the example runs without a token.
func ExampleAPIError_handling() {
	bank := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.Header().Set("Trace-Id", "0af7651916cd43dd")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"errorDescription":"Too many requests"}`))
	}))
	defer bank.Close()
	cli := personal.New("token", monobank.WithBaseURL(bank.URL))

	_, err := cli.ClientInfo(context.Background())
	apiErr, answered := errors.AsType[*monobank.APIError](err)
	switch {
	case err == nil:
		return
	case !answered:
		// No answer of the bank: the network, the context or the settings of
		// the client.
		fmt.Println("no answer:", err)
	case errors.Is(err, monobank.ErrUnauthorized):
		fmt.Println("the token is not valid, ask for a new one")
	case apiErr.IsEdgeBlock():
		fmt.Println("the bank blocks this address, do not repeat")
	case errors.Is(err, monobank.ErrForbidden):
		fmt.Println("the token may not do this")
	case errors.Is(err, monobank.ErrTooManyRequests):
		// A pause of more than 30 s is not waited out by the SDK.
		fmt.Println("come back in", apiErr.RetryAfter)
	default:
		// Quote the trace id to the support of the bank.
		fmt.Println(err, apiErr.TraceID)
	}
	// Output: come back in 1m0s
}

// Sentinel-помилки через errors.Is — без необхідності розпаковувати
// APIError, якщо потрібен тільки control-flow за статусом.
func ExampleErrUnauthorized() {
	cli := personal.New(os.Getenv("MONO_TOKEN"))

	_, err := cli.ClientInfo(context.Background())
	switch {
	case errors.Is(err, monobank.ErrUnauthorized):
		fmt.Println("токен невалідний — перегенеруй")
	case errors.Is(err, monobank.ErrTooManyRequests):
		fmt.Println("ліміт — почекати")
	case err != nil:
		fmt.Printf("інша помилка: %v\n", err)
	}
}

// За замовчуванням POST/PATCH без Idempotency-Key НЕ ретраяться, щоб
// 502 від балансера не створив дублікат операції. WithUnsafeRetries
// явно вмикає ретрай — лише коли впевнений, що endpoint ідемпотентний.
// Виклики, що рухають гроші, і з нею надсилаються один раз.
func ExampleWithUnsafeRetries() {
	cli := personal.New(os.Getenv("MONO_TOKEN"),
		monobank.WithUnsafeRetries(true),
	)
	_ = cli
}
