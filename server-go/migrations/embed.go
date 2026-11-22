// Package migrations embeds SQL schema migrations for goose and sqlc.
package migrations

import "embed"

// FS holds all SQL migration files under migrations/.
//
//go:embed *.sql
var FS embed.FS
