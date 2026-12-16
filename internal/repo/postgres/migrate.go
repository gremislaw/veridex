package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"net/url"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/gremislaw/veridex/migrations"
)

// Migrate создаёт схему цепочки и накатывает в неё миграции, возвращает число
// применённых. SQL миграций написан без имени схемы, поэтому таблицы, включая
// служебную таблицу goose, попадают в схему из search_path. Имя схемы должно
// быть проверено вызывающим (config.ValidateSchema): оно подставляется в SQL
func Migrate(ctx context.Context, dsn, schema string) (int, error) {
	return MigrateFS(ctx, dsn, schema, migrations.FS)
}

// MigrateFS - то же для произвольного набора миграций (например, наблюдателя
// реорганизаций): корень fsys содержит *.sql
func MigrateFS(ctx context.Context, dsn, schema string, fsys fs.FS) (int, error) {
	db, err := sql.Open("pgx", withSearchPath(dsn, schema))
	if err != nil {
		return 0, fmt.Errorf("Migrate open: %w", err)
	}
	defer db.Close()

	if _, err := db.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS `+schema); err != nil {
		return 0, fmt.Errorf("Migrate create schema: %w", err)
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, db, fsys)
	if err != nil {
		return 0, fmt.Errorf("Migrate provider: %w", err)
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return 0, fmt.Errorf("Migrate up: %w", err)
	}
	return len(results), nil
}

func withSearchPath(dsn, schema string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}
