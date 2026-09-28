# Конвенции разработки

Стиль и структура повторяют сервисы povhub (эталон — publication-service).

## Раскладка

- `cmd/<бинарник>/main.go` — только `config.New()`, `cfg.Validate()`, `app.RunX(cfg)`; ошибки в `slog.Error` и `os.Exit(1)`.
- `config/config.go` — одна структура `Config` с вложенными анонимными структурами по разделам;
  значения из ENV через `getenv`, `getenvInt`, `getenvDuration` (+ `getenvUint64`, `getenvList`) с дефолтами;
  `Validate()` проверяет то, с чем сервис поднимется, но будет вести себя не так, как ждёт деплой.
- `internal/app` — сборка зависимостей, горутины воркеров, `waitForShutdown`. `Run` возвращает ошибку, а не зовёт
  `os.Exit`, иначе отложенные `Close` не отработают.
- `internal/entity` — доменные типы и доменные ошибки.
- `internal/usecase/contracts.go` — интерфейсы сценариев и внешних зависимостей сценариев; реализация — в подпакетах.
- `internal/repo/contracts.go` — интерфейсы хранилищ и ошибки (`ErrNotFound` и т.п.); реализация — `repo/postgres`.
- `internal/handler` — хендлеры + `router.go` (stdlib `http.ServeMux`, паттерны вида `"GET    /v1/status"`),
  `writeJSON` / `writeError(code, message)`, маппинг ошибок в `handleErr`.
- `internal/worker` — фоновые циклы `Run(ctx)` с тикером; ошибка итерации логируется, цикл не падает.
- `pkg/logger` (slog JSON, `AddSource`), `pkg/postgres` (pgxpool + Ping), `pkg/httpserver` — обёртки.

## Код

- Ошибки оборачиваются с контекстом: `fmt.Errorf("Append insert blocks: %w", err)`; сравнение — `errors.Is/As`.
- Логи: `log.Error("syncer: step failed", slog.String("err", err.Error()), slog.Uint64("tip", n))`.
- Зависимости конструктора, когда их больше трёх-четырёх, — структурой `Deps`, а не позиционными аргументами.
- Транзакции — через транзактор `RunWithTx(ctx, fn)` с tx в контексте либо внутри метода репозитория,
  если атомарность — его контракт (как у `ChainStore.Append`).
- Комментарии на русском, только про неочевидное: ограничение, причину выбора, инвариант. Без пересказа истории изменений.
  Плотность — как в окружающем коде. Экспортируемые типы и методы интерфейсов — с однострочным комментарием.
- Форматирование — `gofmt`; статанализ — `go vet` и `golangci-lint` (конфиг в корне).

## Тесты

- Юнит-тесты рядом с кодом, stdlib `testing`; заглушки — простые структуры в `_test.go`.
- Интеграционные тесты с БД: `TEST_PG_DSN` указывает на поднятый PostgreSQL (`make up`). Без переменной тесты
  пропускаются через `t.Skip`: `go test ./...` зелёный без Docker.
- Контрактный набор `repo/storetest` прогоняется на всех реализациях `ChainStore`.
- Property-based — `pgregory.net/rapid`.
- Фикстуры реальных блоков — `testdata/` пакета, JSON как отдала нода, с указанием источника и высоты в имени файла.

## Миграции

- goose, SQL-файлы `migrations/YYYYMMDDhhmmss_name.sql`, секции `-- +goose Up` / `-- +goose Down`.
- Без имени схемы: накатываются с `search_path=<schema>` (`make migrate SCHEMA=sim` или `cmd/migrate`).
- Приложение миграции на старте не применяет.

## Git

- Ветки: `VDX-<n>-kratkoe-opisanie`; интеграция в `main`.
- Сообщение коммита — одна строка `[VDX-<n>] что сделано`, тело пустое.

## Зависимости

- Не вендорим: CI с доступом в интернет, воспроизводимость обеспечивает `go.sum`.
- Новая зависимость добавляется, только если без неё заметно хуже (см. ADR-13 в `docs/01-decisions.md`).
