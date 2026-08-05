package main

import (
	"context"
	"io/fs"
	"strings"
	"testing"

	"github.com/bketelsen/bespoke/pkg/db"
)

func TestSearchProjects(t *testing.T) {
	t.Setenv("BESPOKE_DATA", t.TempDir())
	migrations, _ := fs.Sub(migrationFS, "migrations")
	sqldb, err := db.Open("print-projects", migrations)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := sqldb.ExecContext(ctx, "INSERT INTO projects (login, name, notes) VALUES (?, ?, ?)", "me@x", "Spool holder", "print in PETG"); err != nil {
		t.Fatal(err)
	}
	if _, err := sqldb.ExecContext(ctx, "INSERT INTO projects (login, name, notes) VALUES (?, ?, ?)", "me@x", "Benchy", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := sqldb.ExecContext(ctx, "INSERT INTO projects (login, name, notes) VALUES (?, ?, ?)", "other@x", "Spool rack", "other user's spool"); err != nil {
		t.Fatal(err)
	}

	t.Run("matches only the user's projects with deep links", func(t *testing.T) {
		got, err := searchProjects(ctx, sqldb, "me@x", "SPOOL")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("want 1 hit, got %d: %+v", len(got), got)
		}
		if got[0].Title != "Spool holder" {
			t.Errorf("title = %q", got[0].Title)
		}
		if !strings.HasPrefix(got[0].URL, "/#project-") {
			t.Errorf("want project-anchor deep-link url, got %q", got[0].URL)
		}
	})

	t.Run("matches on notes too", func(t *testing.T) {
		got, err := searchProjects(ctx, sqldb, "me@x", "PETG")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("want 1 hit, got %d: %+v", len(got), got)
		}
		if got[0].Snippet != "print in PETG" {
			t.Errorf("snippet = %q", got[0].Snippet)
		}
	})

	t.Run("LIKE wildcards match literally", func(t *testing.T) {
		got, err := searchProjects(ctx, sqldb, "me@x", "%")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Errorf("bare %% should match nothing, got %+v", got)
		}
	})

	t.Run("returns nil for whitespace query", func(t *testing.T) {
		got, err := searchProjects(ctx, sqldb, "me@x", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			t.Errorf("want nil results, got %+v", got)
		}
	})

	t.Run("long fields are truncated", func(t *testing.T) {
		if _, err := sqldb.ExecContext(ctx, "INSERT INTO projects (login, name, notes) VALUES (?, ?, ?)", "me@x", strings.Repeat("gizmo ", 40), strings.Repeat("popcorn ", 100)); err != nil {
			t.Fatal(err)
		}
		got, err := searchProjects(ctx, sqldb, "me@x", "popcorn")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("want 1 hit, got %d", len(got))
		}
		if n := len([]rune(got[0].Title)); n > 121 {
			t.Errorf("title not truncated: %d runes", n)
		}
		if n := len([]rune(got[0].Snippet)); n > 201 {
			t.Errorf("snippet not truncated: %d runes", n)
		}
	})
}
