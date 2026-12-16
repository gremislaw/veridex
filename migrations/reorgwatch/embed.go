// Package reorgwatch встраивает миграции наблюдателя реорганизаций (cmd/migrate -set reorgwatch).
// Набор отдельный от цепочечного: таблицы наблюдателя живут в своей схеме
package reorgwatch

import "embed"

//go:embed *.sql
var FS embed.FS
