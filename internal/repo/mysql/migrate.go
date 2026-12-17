package mysql

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"

	"github.com/xukunming/fluxgate/migrations"
)

const createSchemaMigrationsSQL = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version    VARCHAR(128) NOT NULL PRIMARY KEY,
	checksum   CHAR(64)     NOT NULL,
	applied_at DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`

// RunMigrations initializes schema_migrations and idempotently applies all embedded SQL migrations in order.
// It uses a MySQL GET_LOCK advisory lock so concurrent replicas booting together never race on DDL.
func RunMigrations(ctx context.Context, db *sql.DB, log *slog.Logger) error {
	if db == nil {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}
	defer conn.Close()

	var lockOK sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK('fluxgate_schema_migrations', 30)`).Scan(&lockOK); err != nil {
		return fmt.Errorf("acquire mysql migration lock: %w", err)
	}
	if !lockOK.Valid || lockOK.Int64 != 1 {
		return fmt.Errorf("timed out waiting for mysql migration advisory lock")
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT RELEASE_LOCK('fluxgate_schema_migrations')`)
	}()

	if _, err := conn.ExecContext(ctx, createSchemaMigrationsSQL); err != nil {
		return fmt.Errorf("ensure schema_migrations table: %w", err)
	}

	applied := make(map[string]string)
	rows, err := conn.QueryContext(ctx, `SELECT version, checksum FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("query applied schema_migrations: %w", err)
	}
	for rows.Next() {
		var ver, sum string
		if sErr := rows.Scan(&ver, &sum); sErr != nil {
			_ = rows.Close()
			return fmt.Errorf("scan schema_migrations: %w", sErr)
		}
		applied[ver] = sum
	}
	if err := rows.Close(); err != nil {
		return err
	}

	entries, err := fs.Glob(migrations.Files, "*.sql")
	if err != nil {
		return fmt.Errorf("list embedded migrations: %w", err)
	}
	sort.Strings(entries)

	for _, name := range entries {
		if _, done := applied[name]; done {
			continue
		}
		raw, err := migrations.Files.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}
		sumBytes := sha256.Sum256(raw)
		checksum := hex.EncodeToString(sumBytes[:])

		stmts := splitSQLStatements(string(raw))
		for idx, stmt := range stmts {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("apply migration %s statement #%d: %w", name, idx+1, err)
			}
		}

		if _, err := conn.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, checksum) VALUES (?, ?)`,
			name, checksum,
		); err != nil {
			return fmt.Errorf("record migration %s: %w", name, err)
		}
		log.Info("applied mysql schema migration", slog.String("version", name), slog.Int("statements", len(stmts)))
	}
	return nil
}

// splitSQLStatements splits a multi-statement SQL script on semicolons while respecting
// single/double/backtick quotes, escaped characters, `--` line comments, and `/* ... */` block comments.
func splitSQLStatements(script string) []string {
	var out []string
	var cur strings.Builder

	inSingle := false
	inDouble := false
	inBacktick := false
	inLineComment := false
	inBlockComment := false

	n := len(script)
	for i := 0; i < n; i++ {
		ch := script[i]
		next := byte(0)
		if i+1 < n {
			next = script[i+1]
		}

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
				cur.WriteByte('\n')
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && next == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingle {
			cur.WriteByte(ch)
			if ch == '\\' && i+1 < n {
				i++
				cur.WriteByte(script[i])
				continue
			}
			if ch == '\'' {
				if next == '\'' {
					i++
					cur.WriteByte(next)
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			cur.WriteByte(ch)
			if ch == '\\' && i+1 < n {
				i++
				cur.WriteByte(script[i])
				continue
			}
			if ch == '"' {
				if next == '"' {
					i++
					cur.WriteByte(next)
				} else {
					inDouble = false
				}
			}
			continue
		}
		if inBacktick {
			cur.WriteByte(ch)
			if ch == '`' {
				inBacktick = false
			}
			continue
		}

		if ch == '-' && next == '-' && (i+2 >= n || script[i+2] == ' ' || script[i+2] == '\t' || script[i+2] == '\r' || script[i+2] == '\n') {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && next == '*' {
			inBlockComment = true
			i++
			continue
		}
		if ch == '\'' {
			inSingle = true
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' {
			inDouble = true
			cur.WriteByte(ch)
			continue
		}
		if ch == '`' {
			inBacktick = true
			cur.WriteByte(ch)
			continue
		}
		if ch == ';' {
			if stmt := strings.TrimSpace(cur.String()); stmt != "" {
				out = append(out, stmt)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}

	if stmt := strings.TrimSpace(cur.String()); stmt != "" {
		out = append(out, stmt)
	}
	return out
}
