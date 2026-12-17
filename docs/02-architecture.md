# Архитектура Veridex

Veridex — верифицируемый индексатор событий EVM-сетей, устойчивый к реорганизациям цепочки,
с REST API и модулем аналитических запросов на естественном языке.

## 1. Компоненты

```mermaid
flowchart LR
    subgraph Источники
      RPC1[(EVM RPC #1)]
      RPC2[(EVM RPC #2..n)]
      SIM[chainsim<br/>эмулятор сети]
    end
    subgraph Veridex
      SRC[adapter/source<br/>выборка + верификация + фильтр]
      SYN[usecase/syncer<br/>синхронизатор, откаты]
      W[worker/indexer<br/>цикл, пробуждение по newHeads]
      API[handler<br/>REST API]
      NL[usecase/nlquery<br/>NL→SQL + guard]
    end
    PG[(PostgreSQL<br/>схема на цепочку)]
    PROM[Prometheus] --> GRAF[Grafana]
    RPC1 & RPC2 & SIM --> SRC --> SYN
    W --> SYN --> PG
    API --> PG
    NL --> PG
    SYN -. метрики .-> PROM
```

Процессы (бинарники):

| Бинарник | Назначение |
|---|---|
| `cmd/indexer` | Следит за одной цепочкой, пишет в свою схему. Один активный писатель на цепочку (advisory lock) |
| `cmd/api` | REST API, статус, NL-запросы, позже раздаёт веб-консоль |
| `cmd/chainsim` | Эмулятор EVM-сети: JSON-RPC (HTTP + WS), реорганизации, сбои, подмена данных, админ-API |
| `cmd/migrate` | Создаёт схему цепочки и накатывает goose-миграции (для compose и тестов; в Makefile есть и вызов goose напрямую) |

## 2. Раскладка пакетов (по конвенциям povhub)

```
cmd/{indexer,api,chainsim,migrate}/main.go   — config.New() → Validate() → app.RunX(cfg)
config/                  — конфиг из ENV с дефолтами
internal/
  app/                   — сборка зависимостей и graceful shutdown для каждого бинарника
  entity/                — Block, Header, BlockRef, Log, Heads, Reorg, SyncState, уровни верификации, ошибки
  usecase/
    contracts.go         — интерфейсы источника (BlockSource) и сценариев для хендлеров
    syncer/              — алгоритм синхронизации (ядро)
    query/               — сценарии чтения для API
    nlquery/             — NL→SQL (позже)
  repo/
    contracts.go         — ChainStore и репозитории чтения, ошибки хранилища
    postgres/            — реализация на pgx
    memory/              — эталонная реализация в памяти (модель для property-based тестов)
    storetest/           — общий контрактный набор тестов для всех реализаций ChainStore
  adapter/
    rpc/                 — JSON-RPC клиент: батчи, ретраи, rate limit, классификация ошибок
    source/              — BlockSource поверх rpc: выборка, верификация, фильтрация логов
  verify/                — чистые функции: хеш заголовка, receiptsRoot, transactionsRoot, Bloom
  chainsim/              — эмулятор сети как библиотека (используется и в тестах in-process)
  handler/               — REST-хендлеры, router.go
  middleware/            — Logging, метрики HTTP
  worker/                — цикл индексатора
  metrics/               — коллекторы Prometheus
pkg/{logger,postgres,httpserver}/
migrations/              — goose SQL, без имени схемы (накат через search_path)
deploy/                  — docker-compose, prometheus, grafana
docs/                    — проектная документация
```

## 3. Модель предметной области

### 3.1. Цепочка как дерево блоков

Блоки образуют дерево `T = (V, E)`: у каждого блока ровно один родитель, `parent(v)` задаётся полем
`parentHash`, а хеш блока — `H(v) = Keccak256(RLP(header(v)))`. Каноническая цепочка в момент
времени `t` — путь `C_t` от генезиса до головы `head_t`, выбранной правилом fork choice.
**Реорганизация** — смена головы на блок, который не является потомком прежней головы. Её глубина —
`d = h(head_old) − h(lca(head_old, head_new))`, где `lca` — наименьший общий предок.

Финализированный блок `f_t` — блок, который по правилам консенсуса больше не покинет каноническую цепочку.
Отсюда следует, что `lca(head_old, head_new)` всегда не ниже `f_t`.

### 3.2. Состояние индексатора

Хранилище содержит последовательность блоков `S = (s_a, …, s_b)` (от стартового до `tip`) и логи этих блоков.

**Инварианты** (проверяются в тестах; I1–I3 дополнительно обеспечены ограничениями БД):

| Инвариант | Формулировка | Чем обеспечен |
|---|---|---|
| I1 Связность | `∀i∈(a,b]: parentHash(s_i) = H(s_{i−1})` | проверка в `Append`, откат только суффиксом |
| I2 Каноничность финализированного | если `s_i` помечен finalized, то `s_i ∈ C_t` для всех будущих `t` | пометка только после сверки хеша с каноническим на этой высоте + I1; триггер БД запрещает удалять finalized |
| I3 Полнота и отсутствие дублей | множество логов в БД = объединение отфильтрованных логов блоков `S`, каждый ровно один раз | PK `(block_number, log_index)`, FK на `blocks(number, hash)` с `ON DELETE CASCADE`, одна транзакция на батч |
| I4 Курсор | `sync_state.tip = s_b` | курсор меняется в той же транзакции, что и блоки |
| I5 Сходимость | если источник отвечает консистентно, реорганизации прекратились и голова сети не ниже сохранённого tip, то после конечного числа шагов `S` = суффикс `C_t` от стартового блока до головы (или до `head − follow_distance`). Пока голова ниже tip, откат на короткую ветку не выполняется: доказательства нет (C2) | алгоритм §4, property-based тест против эталонной модели |

## 4. Алгоритм синхронизации

Один шаг `Step(ctx)` выполняется так:

```
heads ← source.Heads()                               // latest, safe, finalized
tip   ← store.Tip()
if tip = ∅: anchor(startBlock); return

target ← heads.latest.number − followDistance
if target < tip.number:                               // голова «ушла назад»
    h ← source.HeaderByNumber(target)
    if h.hash ≠ store.HeaderAt(target).hash: handleReorg(tip.number)
    return                                           // иначе ждём: отстающая нода или короткая ветка
blocks ← source.Blocks(tip.number+1, min(tip.number+batch, target))   // уже проверены
if blocks[0].parentHash ≠ tip.hash: handleReorg(tip.number); return
blocks ← longest prefix where blocks[i].parentHash = blocks[i−1].hash
store.Append(blocks)                                 // атомарно вместе с курсором
markFinality(heads)
```

Поиск общего предка и откат:

```
handleReorg(from):
    low ← max(store.highestFinalized, startBlock, from − maxReorgDepth)
    canon ← source.HeadersByRange(low, from)          // одним батчем
    assert canon[i].parentHash = canon[i−1].hash       // иначе источник неконсистентен → повтор позже
    for h from `from` down to low:
        if store.HeaderAt(h).hash = canon[h].hash: lca ← h; break
    if lca = ∅ and low = startBlock and startBlock not finalized: re-anchor
    if lca = ∅: HALT(ErrDeepReorg)                    // глубже финализации или maxReorgDepth
    if lca = from: return                            // расхождение не подтвердилось → источник неконсистентен
    store.Rollback(reorg{oldTip, ancestor=lca, orphaned=S[lca+1..tip]})
```

Правило: **откат только при положительном доказательстве** — на уже проиндексированной высоте
канонический хеш отличается от сохранённого. Меньший номер головы, `null` от ноды или
неконсистентный ответ сами по себе к удалению данных не приводят.

Пометка финальности:

```
markFinality(heads):
    for (tag, F) in {finalized, safe}:
        if F.number > tip.number: skip                  // догоним - пометим
        if store.HeaderAt(F.number).hash = F.hash:
            store.MarkFinality(tag, F)                  // по I1 пометка распространяется на всех предков
        else: handleReorg()
```

Пометка ставится только тем блоком, который источник сам назвал `safe`/`finalized`.
Первая версия алгоритма помечала высоту `min(F, tip)` и спрашивала хеш на ней отдельным запросом —
property-based тест нашёл контрпример: этот запрос обслужила отставшая реплика со старой веткой,
и блок осиротевшей ветки получил отметку `finalized` (нарушение I2). Финализированный блок из
ответа любой честной ноды действительно финален, поэтому текущая схема от этого защищена.

Защита от устаревших реплик за балансировщиком RPC:

| Наблюдение | Реакция |
|---|---|
| `finalized` источника ниже уже сохранённого `finalized` | ответ устаревший, шаг пропускается |
| голова источника ниже `tip` | ждём, откат только когда ветка дорастёт до `tip` (C2) |
| картина при поиске предка не дотягивается до `tip` или несвязна | шаг пропускается |
| источник противоречит сохранённому финализированному блоку, общий предок ниже границы, осиротел якорь | «подозрительное» наблюдение; действие (Halted / переякорение) — только после `SuspectThreshold` наблюдений подряд |

Сложность: откат на глубину `d` требует `O(d)` сравнений хешей и одного батч-запроса заголовков.
Удаление в БД — `O(d + L_d)`, где `L_d` — число логов в осиротевших блоках (каскад по индексу PK).

Состояния рабочего цикла:

```mermaid
stateDiagram-v2
    [*] --> Following
    Following --> Following: Append / ожидание
    Following --> Reorg: расхождение хеша на проиндексированной высоте
    Reorg --> Following: Rollback до LCA
    Reorg --> Following: расхождение не подтвердилось (повтор)
    Reorg --> Halted: LCA ниже финализированного / maxReorgDepth
    Following --> Halted: конфликт финальности, chain_id не совпал
    Halted --> [*]: вмешательство оператора
```

## 5. Верификация (пакет `verify`)

| Функция | Вход | Проверка |
|---|---|---|
| `HeaderHash(h *types.Header)` | заголовок из JSON-RPC | `Keccak256(RLP(h))` = ожидаемый хеш |
| `ReceiptsRoot(rs types.Receipts)` | все квитанции блока | `DeriveSha(rs, StackTrie)` = `header.ReceiptHash` |
| `TxRoot(txs types.Transactions)` | все транзакции блока | `DeriveSha(txs, StackTrie)` = `header.TxHash`; `receipt[i].TxHash = txs[i].Hash()` |
| `BloomContains(bloom, log)` | лог | адрес и все топики входят в `logsBloom` |
| `LogIndexes(rs)` | квитанции | `logIndex` идут подряд с нуля по всему блоку |

Профиль сети решает, какие уровни доступны: у части сетей есть системные транзакции,
которые не входят в корни, или нестандартные типы транзакций. При старте индексатор выполняет
**самопроверку**: берёт свежий блок, пересчитывает хеш и корни. Если уровень не поддерживается,
он либо понижает его с предупреждением (`VERIFY_STRICT=false`), либо не стартует.

## 6. Хранилище

Каждая цепочка — отдельная схема PostgreSQL (`sim`, `eth_mainnet`, …). Миграции не содержат имени
схемы и накатываются с `search_path=<schema>`.

```sql
sync_state(id=1, chain_id, tip_number, tip_hash, head_number, safe_number, finalized_number,
           halted_reason, updated_at)
blocks(number PK, hash UNIQUE, parent_hash, block_time, receipts_root, tx_root, gas_used,
       base_fee, tx_count, log_count, verification, finality, indexed_at, UNIQUE(number, hash))
logs(block_number, log_index, block_hash, tx_hash, tx_index, address, topic0..topic3, data,
     PK(block_number, log_index), FK(block_number, block_hash) → blocks(number, hash) ON DELETE CASCADE)
     PARTITION BY RANGE(block_number)
reorgs(id, detected_at, old_tip_number, old_tip_hash, new_tip_number, new_tip_hash,
       ancestor_number, ancestor_hash, depth, orphaned bytea[], logs_removed)
-- позже: erc20_transfers и другие декодированные таблицы с FK на logs
```

Защита в глубину: триггер `BEFORE DELETE ON blocks` запрещает удалять блоки с `finality = finalized`.

Один писатель: индексатор держит `pg_advisory_lock(hashtext(schema))` на отдельном соединении.
Каждый `Append` дополнительно проверяет курсор: `UPDATE sync_state … WHERE tip_hash = $expected`.

## 7. API

Один процесс `cmd/api` обслуживает одну схему цепочки (`PG_SCHEMA`); несколько сетей — несколько экземпляров.

Реализовано:

- `GET /v1/status` — chain_id, `as_of`, головы источника, отставание, причина остановки.
- `GET /v1/blocks/{number}` — блок с логами, уровнем верификации и финальностью.
- `GET /v1/logs?address&topic0&from_block&to_block&finality=latest|safe|finalized&cursor&limit` —
  keyset-пагинация по `(block_number, log_index)`, непрозрачный курсор.
- `GET /v1/reorgs?limit` — журнал реорганизаций индексатора.
- `GET /healthz`.

Запланировано: `blocks/{n}/verification` (повторная проверка по запросу), `POST /v1/query/nl`, `POST /v1/query/sql`.

Каждый ответ содержит `as_of: {tip, safe, finalized}`: клиент знает, какие данные ещё могут измениться.

## 8. Наблюдаемость

Префикс метрик `veridex_`: `blocks_indexed_total`, `logs_indexed_total`, `reorgs_total`, `reorg_depth` (histogram),
`rollback_duration_seconds`, `verification_failures_total{check}`, `rpc_requests_total{method,code}`,
`rpc_request_duration_seconds{method}`, `chain_head{tag}`, `index_tip`, `index_lag_blocks`,
`sync_step_duration_seconds`, `db_tx_duration_seconds{op}`, `halted`.

## 9. Угловые случаи (обязательны к тестам)

| # | Сценарий | Ожидаемое поведение |
|---|---|---|
| C1 | Реорганизация глубины 1…k ниже финальности | Откат до LCA, догрузка новой ветки, запись в журнал |
| C2 | Реорганизация на более короткую ветку (новая голова ниже старого tip) | Откат при доказательстве расхождения. Если хеш на новой голове совпадает — ожидание |
| C3 | Нода за балансировщиком отстаёт (head прыгает назад, `null` на высоте ≤ head) | Никаких удалений, повтор с backoff |
| C4 | Неконсистентные ответы при поиске LCA | Шаг прерывается, данные не трогаются, метрика |
| C5 | Реорганизация глубже финализированного блока / `maxReorgDepth` | `Halted`, алерт, данные не удаляются |
| C6 | Реорганизация затронула стартовый (незафинализированный) блок | Переякорение на канонический блок той же высоты |
| C7 | Провайдер подменил лог / квитанцию / заголовок | Ошибка верификации, блок не пишется, метрика `verification_failures_total` |
| C8 | Падение процесса между выборкой и записью / во время записи | После рестарта — продолжение с курсора, без дублей и дыр |
| C9 | Два индексатора на одну схему | Второй ждёт advisory lock; при гонке `Append` — `ErrTipMismatch` |
| C10 | `chain_id` источника не совпал с ожидаемым / со схемой | Отказ старта |
| C11 | Блок без транзакций / без подходящих логов | Блок сохраняется (нужен для связности), логов 0 |
| C12 | 429 / 5xx / таймауты / разрыв WS | Ретраи с экспоненциальной задержкой и джиттером, WS не критичен |
| C13 | Сеть без тегов `safe`/`finalized` | Режим `depth`: `finalized = latest − CONFIRMATION_DEPTH` |
| C14 | Смена конфигурации фильтров на уже заполненной схеме | Старт запрещён без явного флага переиндексации: иначе данные разнородны |
