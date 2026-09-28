-- +goose Up

-- Одна строка на схему: схема = одна цепочка
CREATE TABLE sync_state (
    id               SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    chain_id         BIGINT      NOT NULL,
    filter_hash      TEXT        NOT NULL,
    anchor_number    BIGINT,
    tip_number       BIGINT,
    tip_hash         BYTEA,
    safe_number      BIGINT,
    safe_hash        BYTEA,
    finalized_number BIGINT,
    finalized_hash   BYTEA,
    source_latest    BIGINT      NOT NULL DEFAULT 0,
    source_safe      BIGINT      NOT NULL DEFAULT 0,
    source_finalized BIGINT      NOT NULL DEFAULT 0,
    halted_reason    TEXT        NOT NULL DEFAULT '',
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK ((tip_number IS NULL) = (tip_hash IS NULL))
);

-- Только каноническая цепочка: на высоту ровно один блок
CREATE TABLE blocks (
    number        BIGINT      PRIMARY KEY,
    hash          BYTEA       NOT NULL UNIQUE,
    parent_hash   BYTEA       NOT NULL,
    block_time    TIMESTAMPTZ NOT NULL,
    receipts_root BYTEA       NOT NULL,
    tx_root       BYTEA       NOT NULL,
    gas_used      BIGINT      NOT NULL,
    base_fee      NUMERIC(78, 0),
    tx_count      INT         NOT NULL,
    log_count     INT         NOT NULL,
    verification  SMALLINT    NOT NULL,
    finality      SMALLINT    NOT NULL DEFAULT 0,
    indexed_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- цель внешнего ключа логов: лог привязан и к высоте, и к хешу своего блока
    UNIQUE (number, hash)
);

-- Лог живёт, пока жив его блок: откат удаляет блоки, логи уходят каскадом.
-- Партиции по диапазонам высот создаются заранее; DEFAULT ловит всё остальное
CREATE TABLE logs (
    block_number BIGINT NOT NULL,
    log_index    INT    NOT NULL,
    block_hash   BYTEA  NOT NULL,
    tx_hash      BYTEA  NOT NULL,
    tx_index     INT    NOT NULL,
    address      BYTEA  NOT NULL,
    topic0       BYTEA,
    topic1       BYTEA,
    topic2       BYTEA,
    topic3       BYTEA,
    data         BYTEA  NOT NULL,
    PRIMARY KEY (block_number, log_index),
    FOREIGN KEY (block_number, block_hash) REFERENCES blocks (number, hash) ON DELETE CASCADE
) PARTITION BY RANGE (block_number);

CREATE TABLE logs_default PARTITION OF logs DEFAULT;

CREATE INDEX logs_address_block_idx ON logs (address, block_number);
CREATE INDEX logs_topic0_block_idx ON logs (topic0, block_number);

CREATE TABLE reorgs (
    id              BIGSERIAL PRIMARY KEY,
    detected_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    old_tip_number  BIGINT      NOT NULL,
    old_tip_hash    BYTEA       NOT NULL,
    new_tip_number  BIGINT      NOT NULL,
    new_tip_hash    BYTEA       NOT NULL,
    ancestor_number BIGINT      NOT NULL,
    -- NULL, если откат ушёл ниже якоря и предок не хранится
    ancestor_hash   BYTEA,
    depth           BIGINT      NOT NULL,
    orphaned        BYTEA[]     NOT NULL,
    logs_removed    BIGINT      NOT NULL
);

-- Защита в глубину: финализированный блок не удаляется ни кодом с ошибкой, ни руками
-- +goose StatementBegin
CREATE FUNCTION forbid_finalized_delete() RETURNS trigger AS $$
BEGIN
    IF OLD.finality = 2 THEN
        RAISE EXCEPTION 'finalized block % cannot be deleted', OLD.number
            USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    RETURN OLD;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER blocks_forbid_finalized_delete
    BEFORE DELETE ON blocks
    FOR EACH ROW EXECUTE FUNCTION forbid_finalized_delete();

-- +goose Down
DROP TRIGGER IF EXISTS blocks_forbid_finalized_delete ON blocks;
DROP FUNCTION IF EXISTS forbid_finalized_delete();
DROP TABLE IF EXISTS reorgs;
DROP TABLE IF EXISTS logs;
DROP TABLE IF EXISTS blocks;
DROP TABLE IF EXISTS sync_state;
