package mysql

import (
	"io/fs"
	"sort"
	"strings"
	"testing"

	"github.com/xukunming/fluxgate/migrations"
)

func TestSplitSQLStatementsHandlesAllEmbeddedMigrations(t *testing.T) {
	entries, err := fs.Glob(migrations.Files, "*.sql")
	if err != nil {
		t.Fatalf("glob embedded migrations: %v", err)
	}
	sort.Strings(entries)
	if len(entries) < 8 {
		t.Fatalf("expected at least 8 embedded migration files, got %d (%v)", len(entries), entries)
	}

	for _, name := range entries {
		raw, err := migrations.Files.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		stmts := splitSQLStatements(string(raw))
		if len(stmts) == 0 {
			t.Fatalf("migration %s produced 0 SQL statements", name)
		}
		for i, s := range stmts {
			if strings.TrimSpace(s) == "" {
				t.Fatalf("migration %s produced empty statement #%d", name, i+1)
			}
		}
	}

	// Verify quote & comment handling in splitSQLStatements.
	sample := `
-- comment with ; semicolon
SET @a := 'hello; ''world'';'; /* block ; comment */
SELECT 1;
`
	got := splitSQLStatements(sample)
	if len(got) != 2 {
		t.Fatalf("expected 2 statements from sample, got %d: %#v", len(got), got)
	}
	if !strings.Contains(got[0], `'hello; ''world'';'`) {
		t.Fatalf("semicolon inside string literal was split incorrectly: %q", got[0])
	}
}
