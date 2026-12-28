// Package migrations embeds the database migrations, applied with
// golang-migrate by `apotek-mcp migrate up` before each deploy.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
