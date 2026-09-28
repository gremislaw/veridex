package postgres_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/dekhovalyg/veridex/internal/entity"
	"github.com/dekhovalyg/veridex/internal/repo"
	"github.com/dekhovalyg/veridex/internal/repo/postgres"
	"github.com/dekhovalyg/veridex/internal/repo/storetest"
	pgpkg "github.com/dekhovalyg/veridex/pkg/postgres"
)

// Интеграционные тесты идут в PostgreSQL из TEST_PG_DSN (make test-integration).
// Каждый тест получает свою схему, поэтому параллельные прогоны не мешают друг другу
const envTestPGDSN = "TEST_PG_DSN"

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) repo.ChainStore {
		return postgres.NewChainStore(NewTestPool(t))
	})
}

// NewTestPool создаёт одноразовую схему с накатанными миграциями
func NewTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv(envTestPGDSN)
	if dsn == "" {
		t.Skip(envTestPGDSN + " не задан")
	}
	ctx := context.Background()

	var buf [6]byte
	_, _ = rand.Read(buf[:])
	schema := "t_" + hex.EncodeToString(buf[:])
	_, err := postgres.Migrate(ctx, dsn, schema)
	require.NoError(t, err)

	pg, err := pgpkg.New(ctx, dsn, schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pg.Pool.Exec(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
		pg.Close()
	})
	return pg.Pool
}

// chainWithLogs - цепочка, в которой у каждого блока есть хотя бы один лог
func chainWithLogs(t *testing.T, n int) []entity.Block {
	t.Helper()
	var out []entity.Block
	parent := common.Hash{}
	for branch := uint64(0); len(out) < n; branch++ {
		b := storetest.NewBlock(uint64(len(out)+1), parent, branch)
		if len(b.Logs) == 0 {
			continue
		}
		out = append(out, b)
		parent = b.Hash
	}
	return out
}
