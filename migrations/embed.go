// Package migrations встраивает SQL-миграции в бинарник cmd/migrate и в тесты.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
