// Package db embeds the SQL migrations so the binary carries its own schema.
package db

import "embed"

// FS holds the dbmate migration files under migrations/.
//
//go:embed migrations/*.sql
var FS embed.FS
