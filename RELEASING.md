# Releasing

Гайд для мейнтейнера. Інструкція для контриб'юторів — у [`CONTRIBUTING.md`](CONTRIBUTING.md).

## SemVer

Модуль — `github.com/OlexiyOdarchuk/go-monobank-sdk/v2`, теги `v2.Y.Z`.

- **patch** (`v2.Y.Z`) — багфікси, dependabot-апдейти, internal рефактор
  без зміни публічного API.
- **minor** (`v2.Y.0`) — нові endpoint-и, нові опції, нові експортовані
  типи. Не ламають існуючі підписи. Новий метод в інтерфейсі `API`
  пакета ламає власні реалізації цього інтерфейсу — це окремо
  зазначається в `CHANGELOG.md`.
- **major** (`v3.0.0`) — зміни, що ламають існуючий код користувачів
  (видалений чи перейменований експортований ідентифікатор, змінений
  підпис). Потребує шляху `/v3` у `go.mod` і в усіх імпортах.

## Чек-лист релізу

Жодного `git tag` без КОЖНОГО пункту нижче. Один пропущений рядок —
один retract.

### Перед комітом

1. **CHANGELOG**:
   - перенести зміни з `[Unreleased]` у нову секцію
     `## [X.Y.Z] — YYYY-MM-DD`;
   - якщо breaking — додати розділ `### Migration з vX.Y` із
     before/after-прикладами;
   - оновити посилання-діффи внизу файла:
     - додати `[X.Y.Z]: …compare/v(prev)...vX.Y.Z`;
     - оновити `[Unreleased]` на `…compare/vX.Y.Z...HEAD`.

2. **README і SECURITY.md**:
   - перевірити, що жоден код-блок у `README.md` / `README.en.md` не
     посилається на видалені/перейменовані символи;
   - якщо додано опцію/функцію — переконатися, що вона згадана хоча б
     в одній з: `README`, `doc.go`, `Example*` тест;
   - якщо виходить новий minor — оновити таблицю підтримуваних версій
     у `SECURITY.md`.

3. **Локальні перевірки** (фейл — стоп):

   ```bash
   make ci                                # gofmt + vet + test-race кореневого модуля
   GOWORK=off go build ./examples/...     # приклади
   (cd otelmonobank && GOWORK=off go vet ./... && GOWORK=off go test -race ./...)
   env -u GOFLAGS go test -count=20 -race ./...   # race-stress
   make bench                             # нічого не сповільнилося
   make fuzz-all FUZZTIME=10s             # fuzz-прогін усіх цілей
   govulncheck ./... && (cd otelmonobank && govulncheck ./...)   # CVE-сканер
   python3 scripts/check-undocumented.py --upstream   # чи не змінилися спільні списки звітів
   python3 scripts/check-spec-drift.py    # чи не змінилися доки monobank
   ```

   Останній пункт — не формальність: SDK написаний за опублікованими
   специфікаціями, і якщо котрась із них зрушила, код міг тихо
   розійтися з API. При спрацюванні звірити відповідний пакет і
   оновити піни через `--update` у тому ж коміті.

4. **README-приклади компілюються**: всі `examples/*` мають збиратися
   через `GOWORK=off go build ./examples/...` (`make ci` їх окремо не
   збирає; у CI це крок `build examples`). Якщо додав
   новий блок коду в README — додай мінімальний `examples/<feature>`
   або `Example*`-тест, який цей блок повторює.

5. **retract** старих версій (якщо актуально): якщо попередня
   `v2.X.Y` має критичний баг або зламану документацію, додай
   `retract v2.X.Y` у `go.mod` із коротким коментарем у тому ж
   commit-і, що готує реліз.

### PR і CI

6. **Реліз-коміт — через PR**. `main` захищена: прямий push у неї
   відхиляється, зокрема й для адміністраторів.

   ```bash
   git fetch origin
   git switch -c docs/release-vX.Y.Z origin/main
   git add CHANGELOG.md README.md README.en.md SECURITY.md ...
   git commit -m "Release vX.Y.Z"
   git push -u origin docs/release-vX.Y.Z
   gh pr create --base main
   ```

7. **Злити PR після зеленого CI і дочекатися зеленого CI на
   merge-коміті**. Для злиття GitHub вимагає `test (1.26.x)`,
   `race-stress (10x)` та `analyze (go)`; govulncheck не обов'язковий,
   його результат прочитати окремо. CI збирає кожен модуль окремо
   (`GOWORK=off`) на найсвіжіших патчах Go 1.26.x і 1.27.x
   (`laravelmonobank` — лише на 1.27.x), CodeQL — окремий workflow.

   ```bash
   gh pr checks N --watch                 # N — номер PR
   gh pr merge N --merge
   sha=$(gh pr view N --json mergeCommit --jq .mergeCommit.oid)
   gh run list --commit "$sha"            # два прогони: CI і CodeQL
   gh run watch <run-id> --exit-status    # кожен із них
   ```

   Поки ці прогони не завершилися, не зливати інші PR: новий push у
   `main` скасовує прогін попереднього.

### Тег

8. **Тільки після зеленого CI на merge-коміті** — анотований
   (непідписаний) тег саме на нього, а не на коміт із гілки PR. **НЕ**
   тегати раніше, навіть якщо тести проходять локально чи на PR.

   ```bash
   git fetch origin
   git tag -a vX.Y.Z -m "vX.Y.Z" "$sha"
   git push origin vX.Y.Z
   ```

9. **Workflow `release.yaml` автоматично**:
   - витягне секцію `## [X.Y.Z]` з `CHANGELOG.md`;
   - створить GitHub Release із цим body.

   Якщо очікувана GitHub Release не зʼявилася за 2 хв — глянь
   `gh run list --workflow=release.yaml`.

10. **pkg.go.dev**:
    - відкрити <https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2@vX.Y.Z>;
    - якщо нова версія не з'являється протягом 5-10 хв —
      `GOPROXY=https://proxy.golang.org go list -m github.com/OlexiyOdarchuk/go-monobank-sdk/v2@vX.Y.Z`
      форсить індексацію.

### Якщо тег виявився поламаним

Див. розділ нижче — НЕ видаляти тег, випустити patch + retract.

## Реліз `otelmonobank` submodule

`otelmonobank/` — окремий Go-модуль з власним `go.mod`. Його теги
формату `otelmonobank/v1.Y.Z`: у шляху модуля немає `/v2`, тож дійсні
лише версії v0 і v1. Нумерація своя, окрема від версій кореневого
модуля. Випускати окремо лише коли в submodule є зміни — або разом із
основним релізом для зручності.

Користувачі отримують ту версію кореневого модуля, що записана в
`require`. Але через `replace ../` і `go mod tidy`, і CI беруть
кореневий модуль із робочого дерева, тож помилку в номері або ще не
випущену версію вони не помітять.

1. Якщо разом виходить кореневий модуль — спершу поставити й запушити
   його тег (кроки 1–8).

2. Підняти в `otelmonobank/go.mod` вимогу до тієї версії кореневого
   модуля, яка виходить у цьому релізі (не просто до «останнього
   релізу»). Якщо otelmonobank виходить окремо — до вже випущеної
   версії, з якою він має працювати.

   ```bash
   (cd otelmonobank &&
     GOWORK=off go mod edit -require=github.com/OlexiyOdarchuk/go-monobank-sdk/v2@v2.Y.Z &&
     GOWORK=off go mod tidy)
   ```

3. Провести зміну через PR і дочекатися зеленого CI на merge-коміті,
   як у кроках 6 і 7.

4. До тегу перевірити на тимчасовій копії без `replace`, що модуль
   збирається з опублікованим кореневим модулем. `-mod=mod` потрібен,
   бо через `replace` у `go.sum` немає запису для кореневого модуля.

   ```bash
   git fetch origin
   sha=$(gh pr view N --json mergeCommit --jq .mergeCommit.oid)   # N — номер PR із кроку 3
   tmp=$(mktemp -d)
   git archive "$sha" otelmonobank | tar -x -C "$tmp"
   (cd "$tmp/otelmonobank" &&
     go mod edit -dropreplace=github.com/OlexiyOdarchuk/go-monobank-sdk/v2 &&
     GOWORK=off go build -mod=mod ./...)
   ```

5. Лише якщо збірка пройшла — тег на merge-коміт PR із кроку 3. `sha`
   задається тут знову: після кроку 7 у ньому лишається merge-коміт
   релізу кореневого модуля.

   ```bash
   sha=$(gh pr view N --json mergeCommit --jq .mergeCommit.oid)   # N — номер PR із кроку 3
   git tag -a otelmonobank/v1.Y.Z -m "otelmonobank v1.Y.Z" "$sha"
   git push origin otelmonobank/v1.Y.Z
   ```

## Якщо тег виявився поламаний

Видалення тегу — погана практика (модулі, що його вже завантажили,
кешовані у `proxy.golang.org` назавжди). Натомість:

1. Випустити новий patch (`vX.Y.Z+1`) із виправленням.
2. Якщо проблема критична — додати запис у `CHANGELOG.md` під
   попередньою версією: `### Yanked`.
3. Опційно — позначити версію як `retracted` у `go.mod`:

   ```go
   retract vX.Y.Z // contains a bug in <…>
   ```

   `go get` показуватиме попередження користувачам.
