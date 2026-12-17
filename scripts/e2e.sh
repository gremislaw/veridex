#!/bin/sh
# Сквозной прогон: эмулятор с реорганизациями -> индексатор (L3) -> сверка с каноническими хешами.
# Нужен запущенный PostgreSQL (make up) на PG_PORT, по умолчанию 5442.
set -eu

export PG_HOST="${PG_HOST:-127.0.0.1}" PG_PORT="${PG_PORT:-5442}" PG_LOGIN="${PG_LOGIN:-veridex}"
export PG_PASSWORD="${PG_PASSWORD:-veridex}" PG_NAME="${PG_NAME:-veridex}" PG_SCHEMA="${PG_SCHEMA:-e2e}" ENV=local
BIN="$(mktemp -d)"
SIM=127.0.0.1:18545
trap 'kill $SIM_PID $IDX_PID 2>/dev/null || true; rm -rf "$BIN"' EXIT

go build -o "$BIN/" ./cmd/chainsim ./cmd/migrate ./cmd/indexer
"$BIN/migrate"

SIM_ADDR=$SIM SIM_CHAIN_ID=1337 SIM_BLOCKS=100 SIM_FINALITY_DEPTH=12 SIM_SAFE_DEPTH=4 \
  SIM_BLOCK_INTERVAL_MS=300 SIM_REORG_EVERY=15 SIM_REORG_DEPTH=3 "$BIN/chainsim" >/dev/null 2>&1 &
SIM_PID=$!
sleep 2
RPC_URLS="http://$SIM" CHAIN_ID=1337 VERIFY_LEVEL=full START_BLOCK=0 SYNC_POLL_INTERVAL=300ms \
  METRICS_ADDR=127.0.0.1:19102 "$BIN/indexer" >/dev/null 2>&1 &
IDX_PID=$!
sleep "${E2E_SECONDS:-30}"

PSQL="psql -h $PG_HOST -p $PG_PORT -U $PG_LOGIN $PG_NAME -At"
echo "блоков: $($PSQL -c "SELECT count(*) FROM $PG_SCHEMA.blocks")"
echo "реорганизаций: $($PSQL -c "SELECT count(*) FROM $PG_SCHEMA.reorgs")"
echo "разрывов parentHash (ждём 0): $($PSQL -c "SELECT count(*) FROM $PG_SCHEMA.blocks b LEFT JOIN $PG_SCHEMA.blocks p ON p.number=b.number-1 WHERE b.number>0 AND p.hash IS DISTINCT FROM b.parent_hash")"
echo "причина остановки (ждём пусто): '$($PSQL -c "SELECT halted_reason FROM $PG_SCHEMA.sync_state")'"
