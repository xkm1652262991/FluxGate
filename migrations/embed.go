// Package migrations embeds sequential MySQL DDL scripts for automated idempotent schema migration.
package migrations

import "embed"

// Files embeds all ordered SQL migration scripts (*.sql).
//
//go:embed *.sql
var Files embed.FS
