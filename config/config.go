package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/gremislaw/veridex/internal/entity"
)

// schemaRe - имя схемы подставляется в SQL как идентификатор (CREATE SCHEMA,
// advisory lock), поэтому допускаем только безопасные символы
var schemaRe = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// Config - общий для всех бинарников конфиг. Каждый бинарник читает свои
// разделы и проверяет их своим Validate*
type Config struct {
	Env string
	Log struct {
		Level string
	}

	PG struct {
		HOST     string
		PORT     string
		NAME     string
		LOGIN    string
		PASSWORD string
		// Schema - схема цепочки: у каждой сети свои таблицы
		Schema string
	}

	HTTP struct {
		Addr string
	}

	// Metrics - отдельный порт /metrics у индексатора
	Metrics struct {
		Addr string
	}

	Chain struct {
		// ID - ожидаемый chain_id. 0 - взять у источника, но тогда защиты от
		// подключения не к той сети нет
		ID uint64
	}

	RPC struct {
		URLs       []string
		WSURL      string
		Timeout    time.Duration
		BatchLimit int
		// RateLimit - запросов в секунду на эндпоинт; 0 - без ограничения
		RateLimit  float64
		MaxRetries int
		RetryBase  time.Duration
		RetryMax   time.Duration
	}

	Verify struct {
		Level string
		// Strict - не стартовать, если сеть не поддерживает заявленный уровень;
		// иначе понизить уровень с предупреждением
		Strict bool
	}

	Sync struct {
		// Start - откуда начинать на пустой схеме: номер, "latest", "finalized",
		// "latest-N"
		Start        string
		BatchSize    int
		PollInterval time.Duration
		// FollowDistance - сколько блоков не доходить до головы. 0 - индексировать
		// и небезопасные блоки, помечая их unsafe
		FollowDistance uint64
		// FinalityMode - tags (теги safe/finalized у ноды) или depth
		FinalityMode      string
		ConfirmationDepth uint64
		// MaxReorgDepth - предел поиска общего предка, если финализированной
		// границы ещё нет
		MaxReorgDepth uint64
	}

	Filter struct {
		Addresses []string
		Topics0   []string
	}

	// Reorgwatch - наблюдатель реорганизаций (cmd/reorgwatch)
	Reorgwatch struct {
		// Providers - элементы "сеть:имя=url"; имя попадает в БД, url - нет
		Providers    []string
		PollInterval time.Duration
		// ChainPolls - переопределение PollInterval по сетям: "polygon:1500ms,bsc:1s"
		ChainPolls   []string
		Timeout      time.Duration
		MaxRetries   int
		RetryBase    time.Duration
		// MaxGap - сколько провайдер может молчать, прежде чем интервал
		// наблюдения закрывается (реорганизации в разрыве не учитываются в N)
		MaxGap time.Duration
		// Window - сколько последних блоков канонической цепочки помнит
		// наблюдатель; реорганизации глубже окна не разрешаются
		Window int
		// SeedDepth - сколько предков подтягивается при старте интервала
		SeedDepth int
		// Heartbeat - период обновления конца интервала в БД
		Heartbeat time.Duration
		// SkipUnchanged - не писать наблюдение, если голова и финализация не изменились
		SkipUnchanged bool
	}

	Sim struct {
		Addr           string
		ChainID        uint64
		BlockTime      time.Duration
		Seed           int64
		SafeDepth      uint64
		FinalizedDepth uint64
		ReorgProb      float64
		ReorgMaxDepth  uint64
		TxsPerBlock    int
		LogsPerTx      int
	}
}

func New() *Config {
	cfg := &Config{}
	cfg.Env = getenv("ENV", "local")
	cfg.Log.Level = getenv("LOG_LEVEL", "info")

	cfg.PG.HOST = getenv("PG_HOST", "localhost")
	cfg.PG.PORT = getenv("PG_PORT", "5432")
	cfg.PG.NAME = getenv("PG_NAME", "veridex")
	cfg.PG.LOGIN = getenv("PG_LOGIN", "veridex")
	cfg.PG.PASSWORD = getenv("PG_PASSWORD", "veridex")
	cfg.PG.Schema = getenv("PG_SCHEMA", "sim")

	cfg.HTTP.Addr = getenv("HTTP_ADDR", ":8080")
	cfg.Metrics.Addr = getenv("METRICS_ADDR", ":9102")

	cfg.Chain.ID = getenvUint64("CHAIN_ID", 0)

	cfg.RPC.URLs = getenvList("RPC_URLS", []string{"http://localhost:8545"})
	cfg.RPC.WSURL = getenv("RPC_WS_URL", "")
	cfg.RPC.Timeout = getenvDuration("RPC_TIMEOUT", 15*time.Second)
	cfg.RPC.BatchLimit = getenvInt("RPC_BATCH_LIMIT", 50)
	cfg.RPC.RateLimit = getenvFloat("RPC_RATE_LIMIT", 0)
	cfg.RPC.MaxRetries = getenvInt("RPC_MAX_RETRIES", 8)
	cfg.RPC.RetryBase = getenvDuration("RPC_RETRY_BASE", 250*time.Millisecond)
	cfg.RPC.RetryMax = getenvDuration("RPC_RETRY_MAX", 30*time.Second)

	cfg.Verify.Level = getenv("VERIFY_LEVEL", "receipts")
	cfg.Verify.Strict = getenvBool("VERIFY_STRICT", true)

	cfg.Sync.Start = getenv("START_BLOCK", "latest-100")
	cfg.Sync.BatchSize = getenvInt("SYNC_BATCH_SIZE", 20)
	cfg.Sync.PollInterval = getenvDuration("SYNC_POLL_INTERVAL", 2*time.Second)
	cfg.Sync.FollowDistance = getenvUint64("FOLLOW_DISTANCE", 0)
	cfg.Sync.FinalityMode = getenv("FINALITY_MODE", "tags")
	cfg.Sync.ConfirmationDepth = getenvUint64("CONFIRMATION_DEPTH", 64)
	cfg.Sync.MaxReorgDepth = getenvUint64("MAX_REORG_DEPTH", 128)

	cfg.Filter.Addresses = getenvList("FILTER_ADDRESSES", nil)
	cfg.Filter.Topics0 = getenvList("FILTER_TOPICS0", nil)

	cfg.Reorgwatch.Providers = getenvList("REORGWATCH_PROVIDERS", nil)
	cfg.Reorgwatch.PollInterval = getenvDuration("REORGWATCH_POLL_INTERVAL", 2*time.Second)
	cfg.Reorgwatch.ChainPolls = getenvList("REORGWATCH_CHAIN_POLLS", nil)
	cfg.Reorgwatch.Timeout = getenvDuration("REORGWATCH_TIMEOUT", 10*time.Second)
	cfg.Reorgwatch.MaxRetries = getenvInt("REORGWATCH_MAX_RETRIES", 3)
	cfg.Reorgwatch.RetryBase = getenvDuration("REORGWATCH_RETRY_BASE", 300*time.Millisecond)
	cfg.Reorgwatch.MaxGap = getenvDuration("REORGWATCH_MAX_GAP", 2*time.Minute)
	cfg.Reorgwatch.Window = getenvInt("REORGWATCH_WINDOW", 256)
	cfg.Reorgwatch.SeedDepth = getenvInt("REORGWATCH_SEED_DEPTH", 32)
	cfg.Reorgwatch.Heartbeat = getenvDuration("REORGWATCH_HEARTBEAT", 30*time.Second)
	cfg.Reorgwatch.SkipUnchanged = getenvBool("REORGWATCH_SKIP_UNCHANGED", false)

	cfg.Sim.Addr = getenv("SIM_ADDR", ":8545")
	cfg.Sim.ChainID = getenvUint64("SIM_CHAIN_ID", 1337)
	cfg.Sim.BlockTime = getenvDuration("SIM_BLOCK_TIME", 2*time.Second)
	cfg.Sim.Seed = int64(getenvInt("SIM_SEED", 42))
	cfg.Sim.SafeDepth = getenvUint64("SIM_SAFE_DEPTH", 8)
	cfg.Sim.FinalizedDepth = getenvUint64("SIM_FINALIZED_DEPTH", 32)
	cfg.Sim.ReorgProb = getenvFloat("SIM_REORG_PROB", 0.05)
	cfg.Sim.ReorgMaxDepth = getenvUint64("SIM_REORG_MAX_DEPTH", 4)
	cfg.Sim.TxsPerBlock = getenvInt("SIM_TXS_PER_BLOCK", 20)
	cfg.Sim.LogsPerTx = getenvInt("SIM_LOGS_PER_TX", 2)

	return cfg
}

// DSN - строка подключения без схемы: схему задаёт pkg/postgres через search_path
func (c *Config) DSN() string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.PG.LOGIN, c.PG.PASSWORD),
		Host:     net.JoinHostPort(c.PG.HOST, c.PG.PORT),
		Path:     c.PG.NAME,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}

// ValidateSchema - схема нужна всем, кто ходит в базу
func (c *Config) ValidateSchema() error {
	if !schemaRe.MatchString(c.PG.Schema) {
		return fmt.Errorf("PG_SCHEMA %q: допустимы a-z, 0-9, _ и не больше 63 символов", c.PG.Schema)
	}
	return nil
}

// ValidateIndexer проверяет то, с чем индексатор поднимется, но будет вести себя
// не так, как ждут: опечатка в уровне верификации молча выключила бы проверки
func (c *Config) ValidateIndexer() error {
	if err := c.ValidateSchema(); err != nil {
		return err
	}
	if len(c.RPC.URLs) == 0 {
		return fmt.Errorf("RPC_URLS пуст")
	}
	if _, err := entity.ParseVerificationLevel(c.Verify.Level); err != nil {
		return fmt.Errorf("VERIFY_LEVEL: %w", err)
	}
	if _, err := c.LogFilter(); err != nil {
		return err
	}
	switch c.Sync.FinalityMode {
	case "tags", "depth":
	default:
		return fmt.Errorf("FINALITY_MODE %q: допустимы tags, depth", c.Sync.FinalityMode)
	}
	if _, _, err := ParseStart(c.Sync.Start); err != nil {
		return fmt.Errorf("START_BLOCK: %w", err)
	}
	if c.Sync.BatchSize > c.RPC.BatchLimit {
		return fmt.Errorf("SYNC_BATCH_SIZE (%d) больше RPC_BATCH_LIMIT (%d)", c.Sync.BatchSize, c.RPC.BatchLimit)
	}
	return nil
}

func (c *Config) ValidateSim() error {
	if c.Sim.FinalizedDepth < c.Sim.SafeDepth {
		return fmt.Errorf("SIM_FINALIZED_DEPTH (%d) меньше SIM_SAFE_DEPTH (%d)", c.Sim.FinalizedDepth, c.Sim.SafeDepth)
	}
	if c.Sim.ReorgMaxDepth >= c.Sim.FinalizedDepth {
		return fmt.Errorf("SIM_REORG_MAX_DEPTH (%d) должен быть меньше SIM_FINALIZED_DEPTH (%d)", c.Sim.ReorgMaxDepth, c.Sim.FinalizedDepth)
	}
	if c.Sim.ReorgProb < 0 || c.Sim.ReorgProb > 1 {
		return fmt.Errorf("SIM_REORG_PROB %v вне [0, 1]", c.Sim.ReorgProb)
	}
	return nil
}

// LogFilter собирает фильтр логов из строковых списков конфига
func (c *Config) LogFilter() (entity.LogFilter, error) {
	var f entity.LogFilter
	for _, a := range c.Filter.Addresses {
		if !common.IsHexAddress(a) {
			return f, fmt.Errorf("FILTER_ADDRESSES: %q не адрес", a)
		}
		f.Addresses = append(f.Addresses, common.HexToAddress(a))
	}
	for _, t := range c.Filter.Topics0 {
		b, err := hexBytes(t)
		if err != nil || len(b) != common.HashLength {
			return f, fmt.Errorf("FILTER_TOPICS0: %q не 32-байтный хеш", t)
		}
		f.Topics0 = append(f.Topics0, common.BytesToHash(b))
	}
	return f, nil
}

// StartKind - как трактовать START_BLOCK
type StartKind int

const (
	StartNumber StartKind = iota
	StartLatest
	StartFinalized
)

// ParseStart разбирает START_BLOCK: "123", "latest", "finalized", "latest-100".
// Для latest-N второе значение - N
func ParseStart(s string) (StartKind, uint64, error) {
	switch {
	case s == "latest":
		return StartLatest, 0, nil
	case s == "finalized":
		return StartFinalized, 0, nil
	case strings.HasPrefix(s, "latest-"):
		n, err := strconv.ParseUint(strings.TrimPrefix(s, "latest-"), 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("%q: ожидается latest-N", s)
		}
		return StartLatest, n, nil
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("%q: ожидается номер, latest, finalized или latest-N", s)
	}
	return StartNumber, n, nil
}

func hexBytes(s string) ([]byte, error) {
	return hexutil.Decode(s)
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getenvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.Atoi(v); err == nil && i >= 0 {
			return i
		}
	}
	return fallback
}

// getenvUint64 в отличие от getenvInt принимает и 0: FOLLOW_DISTANCE=0 - осмысленное значение
func getenvUint64(key string, fallback uint64) uint64 {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.ParseUint(v, 10, 64); err == nil {
			return i
		}
	}
	return fallback
}

func getenvFloat(key string, fallback float64) float64 {
	if v := os.Getenv(key); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			return f
		}
	}
	return fallback
}

func getenvBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

func getenvDuration(key string, fallback time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}

// getenvList разбирает список через запятую, пустые элементы отбрасывает
func getenvList(key string, fallback []string) []string {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	var out []string
	for _, item := range strings.Split(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}
