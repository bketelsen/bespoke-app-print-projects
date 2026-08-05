package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/bketelsen/bespoke-app-print-projects/views"
	"github.com/bketelsen/bespoke/pkg/web"
)

// likeEscape neutralizes LIKE wildcards in q so it matches as a literal
// substring (pair with ESCAPE '\' in the query).
func likeEscape(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(q)
}

// truncateRunes caps s at n runes; long results would otherwise blow the
// fan-out's response size cap and drop the whole app from search.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// searchProjects returns the user's projects whose name or notes contain q
// (case-insensitive substring), newest first, deep-linked to the project
// card anchor.
func searchProjects(ctx context.Context, db *sql.DB, login, q string) ([]web.SearchResult, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, name, notes FROM projects
		WHERE login=? AND (name LIKE '%'||?||'%' ESCAPE '\' OR notes LIKE '%'||?||'%' ESCAPE '\')
		ORDER BY created_at DESC, id DESC LIMIT 20`, login, likeEscape(q), likeEscape(q))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []web.SearchResult
	for rows.Next() {
		var id int64
		var name, notes string
		if err := rows.Scan(&id, &name, &notes); err != nil {
			return nil, err
		}
		out = append(out, web.SearchResult{
			Title:   truncateRunes(name, 120),
			Snippet: truncateRunes(notes, 200),
			URL:     fmt.Sprintf("/#project-%d", id),
		})
	}
	return out, rows.Err()
}

func loadProjects(ctx context.Context, db *sql.DB, login string) ([]views.Project, error) {
	rows, err := db.QueryContext(ctx, `SELECT p.id,p.name,p.source_url,p.notes,
		(SELECT count(*) FROM print_history h WHERE h.project_id=p.id AND h.login=p.login)
		FROM projects p WHERE p.login=? ORDER BY 5=0 DESC,p.created_at DESC,p.id DESC`, login)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []views.Project
	for rows.Next() {
		var p views.Project
		if err := rows.Scan(&p.ID, &p.Name, &p.SourceURL, &p.Notes, &p.PrintCount); err != nil {
			return nil, err
		}
		h, err := db.QueryContext(ctx, `SELECT id,printed_on,notes,image IS NOT NULL FROM print_history
			WHERE project_id=? AND login=? ORDER BY printed_on DESC,id DESC`, p.ID, login)
		if err != nil {
			return nil, err
		}
		for h.Next() {
			var x views.Print
			if err := h.Scan(&x.ID, &x.PrintedOn, &x.Notes, &x.HasImage); err != nil {
				h.Close()
				return nil, err
			}
			p.Prints = append(p.Prints, x)
		}
		if err := h.Close(); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func chatContext(ctx context.Context, db *sql.DB, login string) (string, error) {
	projects, err := loadProjects(ctx, db, login)
	if err != nil {
		return "", err
	}
	if len(projects) == 0 {
		return "No print projects yet.", nil
	}
	var b strings.Builder
	for _, p := range projects {
		fmt.Fprintf(&b, "#%d %s (%d prints)\n", p.ID, p.Name, p.PrintCount)
		if p.SourceURL != "" {
			fmt.Fprintf(&b, "Source: %s\n", p.SourceURL)
		}
		if p.Notes != "" {
			fmt.Fprintf(&b, "Notes: %s\n", p.Notes)
		}
		for _, h := range p.Prints {
			fmt.Fprintf(&b, "- %s: %s\n", h.PrintedOn, h.Notes)
		}
	}
	return b.String(), nil
}
