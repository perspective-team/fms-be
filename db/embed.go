// Package db embeds the SQL migrations so the binary carries its own schema.
package db

import "embed"

// FS holds the dbmate migration files: core/ (schema core) and migrations/ (the schema of every site).
//
//go:embed core/*.sql migrations/*.sql
var FS embed.FS

// SiteLink connects a migrated site schema to core (see the comment in the file).
//
//go:embed link/site-link.sql
var SiteLink string
