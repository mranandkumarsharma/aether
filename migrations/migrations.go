// Package migrations embeds the SQLite schema migrations. Files are named
// NNNN_description.sql and are never edited once released.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
