// Package db holds the embedded schema migrations.
package db

import "embed"

// Migrations is the embedded migration set applied by store.Migrate.
//
//go:embed migrations/*.sql
var Migrations embed.FS
