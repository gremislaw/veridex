# для локального запуска
.PHONY: up down migrate build test test-integration test-race lint fmt run-sim run-indexer run-reorgwatch analyze-reorg run-api e2e tidy

COMPOSE ?= docker compose -f deploy/docker-compose.yml
SCHEMA  ?= sim

# локальный postgres из deploy/docker-compose.yml
LOCAL_ENV = PG_HOST=localhost PG_PORT=5442 PG_LOGIN=veridex PG_PASSWORD=veridex PG_NAME=veridex ENV=local
TEST_PG_DSN ?= postgres://veridex:veridex@localhost:5442/veridex?sslmode=disable

up:
	$(COMPOSE) up -d postgres
	until $(COMPOSE) exec -T postgres pg_isready -U veridex >/dev/null 2>&1; do sleep 1; done

down:
	$(COMPOSE) down

migrate:
	$(LOCAL_ENV) PG_SCHEMA=$(SCHEMA) go run ./cmd/migrate

build:
	CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...

test:
	go test ./...

# интеграционные тесты сами создают себе схемы в TEST_PG_DSN
test-integration: up
	TEST_PG_DSN="$(TEST_PG_DSN)" go test -count=1 ./...

test-race:
	TEST_PG_DSN="$(TEST_PG_DSN)" go test -race -count=1 ./...

lint:
	go vet ./...
	golangci-lint run ./...

fmt:
	gofmt -w $$(git ls-files '*.go')

tidy:
	go mod tidy

# эмулятор сети на :8545
run-sim:
	go run ./cmd/chainsim

# индексатор против эмулятора: postgres + миграции + индексатор
run-indexer: up migrate
	$(LOCAL_ENV) PG_SCHEMA=$(SCHEMA) RPC_URLS=http://localhost:8545 go run ./cmd/indexer

run-reorgwatch:
	$(LOCAL_ENV) PG_SCHEMA=reorgwatch go run ./cmd/reorgwatch

analyze-reorg:
	$(LOCAL_ENV) PG_SCHEMA=reorgwatch go run ./cmd/reorgwatch analyze

run-api:
	$(LOCAL_ENV) PG_SCHEMA=$(SCHEMA) go run ./cmd/api

# сквозной прогон на эмуляторе (нужен make up)
e2e:
	PG_PORT=5442 PG_LOGIN=veridex PG_PASSWORD=veridex ./scripts/e2e.sh
