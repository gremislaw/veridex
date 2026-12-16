-- +goose Up

-- Сырые наблюдения: только дописываются. Имя провайдера - метка из конфигурации,
-- URL (с ключами) в базу не попадает
CREATE TABLE observations (
    id              BIGSERIAL PRIMARY KEY,
    chain           TEXT        NOT NULL,
    provider        TEXT        NOT NULL,
    observed_at     TIMESTAMPTZ NOT NULL,
    latest_number   BIGINT      NOT NULL,
    latest_hash     TEXT        NOT NULL,
    parent_hash     TEXT        NOT NULL,
    finalized_number BIGINT,
    finalized_hash  TEXT,
    -- повторная вставка при перезапуске в ту же долю секунды не создаёт дубль
    UNIQUE (chain, provider, observed_at)
);

-- Интервал непрерывного наблюдения провайдера: знаменатель N для оценки p_k.
-- stopped_at/stop_number обновляются периодическим «пульсом» и при остановке
CREATE TABLE intervals (
    id           BIGSERIAL PRIMARY KEY,
    chain        TEXT        NOT NULL,
    provider     TEXT        NOT NULL,
    started_at   TIMESTAMPTZ NOT NULL,
    start_number BIGINT      NOT NULL,
    stopped_at   TIMESTAMPTZ NOT NULL,
    stop_number  BIGINT      NOT NULL,
    UNIQUE (chain, provider, started_at),
    CHECK (stop_number >= start_number)
);

-- События реорганизации с точки зрения одного провайдера
CREATE TABLE reorgs (
    id               BIGSERIAL PRIMARY KEY,
    chain            TEXT        NOT NULL,
    provider         TEXT        NOT NULL,
    observed_at      TIMESTAMPTZ NOT NULL,
    old_head_number  BIGINT      NOT NULL,
    old_head_hash    TEXT        NOT NULL,
    new_head_number  BIGINT      NOT NULL,
    new_head_hash    TEXT        NOT NULL,
    lca_number       BIGINT      NOT NULL,
    lca_hash         TEXT        NOT NULL,
    depth            INT         NOT NULL CHECK (depth >= 1),
    orphaned         TEXT[]      NOT NULL,
    finalized_number BIGINT,
    UNIQUE (chain, provider, old_head_hash, new_head_hash)
);

CREATE INDEX reorgs_chain_idx ON reorgs (chain, lca_hash);
CREATE INDEX intervals_chain_idx ON intervals (chain);

-- +goose Down
DROP TABLE reorgs;
DROP TABLE intervals;
DROP TABLE observations;
