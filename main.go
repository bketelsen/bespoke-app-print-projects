// print-projects: a Bespoke app — manifest, routes, views, migrations, nothing
// else (CLAUDE.md).
package main

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/a-h/templ"
	"github.com/bketelsen/bespoke-app-print-projects/views"
	"github.com/bketelsen/bespoke/pkg/auth"
	"github.com/bketelsen/bespoke/pkg/db"
	"github.com/bketelsen/bespoke/pkg/events"
	"github.com/bketelsen/bespoke/pkg/web"
	"github.com/google/uuid"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

func main() {
	migrations, _ := fs.Sub(migrationFS, "migrations")
	sqldb, err := db.Open("print-projects", migrations)
	if err != nil {
		log.Fatal(err)
	}

	web.Run("print-projects", func(mux *http.ServeMux) {
		registerTools(mux, sqldb)
		web.EnableChat(mux, "print-projects", func(ctx context.Context, user auth.User) (string, error) {
			return chatContext(ctx, sqldb, user.Login)
		})
		web.DashboardCard(mux, func(ctx context.Context, user auth.User) (templ.Component, error) {
			var waiting, projects, recent int
			err := sqldb.QueryRowContext(ctx, `SELECT
				count(*),
				coalesce(sum(CASE WHEN NOT EXISTS (SELECT 1 FROM print_history h WHERE h.project_id = p.id AND h.login = p.login) THEN 1 ELSE 0 END),0),
				(SELECT count(*) FROM print_history WHERE login = ? AND printed_on >= date('now','-30 days'))
				FROM projects p WHERE login = ?`, user.Login, user.Login).Scan(&projects, &waiting, &recent)
			if err != nil {
				return nil, err
			}
			return views.DashCard(waiting, projects, recent), nil
		})
		web.Live(mux, func(ctx context.Context, user auth.User) (templ.Component, error) {
			projects, err := loadProjects(ctx, sqldb, user.Login)
			if err != nil {
				return nil, err
			}
			return views.ProjectsLive(projects, time.Now().Format("2006-01-02")), nil
		})
		web.Search(mux, func(ctx context.Context, user auth.User, q string) ([]web.SearchResult, error) {
			return searchProjects(ctx, sqldb, user.Login, q)
		})
		web.Intent(mux, "Print Projects", web.IntentDef{
			Name: "create-project", Title: "Create Print Project",
			Prompt: "This text becomes the project name; add its URL and notes afterward if needed.",
			Handler: func(ctx context.Context, user auth.User, text string) (string, error) {
				name := strings.TrimSpace(text)
				if name == "" {
					return "", fmt.Errorf("project name required")
				}
				res, err := sqldb.ExecContext(ctx, "INSERT INTO projects (login, name) VALUES (?, ?)", user.Login, name)
				if err == nil {
					web.Changed(user.Login)
					id, _ := res.LastInsertId()
					publishProjectCreated(ctx, user, id, name, "", "intent")
				}
				return "/", err
			},
		})

		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			user := auth.FromContext(r.Context())
			projects, err := loadProjects(r.Context(), sqldb, user.Login)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			views.Home(user, projects, time.Now().Format("2006-01-02")).Render(r.Context(), w)
		})
		mux.HandleFunc("POST /projects", func(w http.ResponseWriter, r *http.Request) {
			user := auth.FromContext(r.Context())
			name := strings.TrimSpace(r.FormValue("name"))
			if name == "" {
				http.Error(w, "project name required", http.StatusBadRequest)
				return
			}
			url := strings.TrimSpace(r.FormValue("source_url"))
			if !validURL(url) {
				http.Error(w, "URL must start with http:// or https://", http.StatusBadRequest)
				return
			}
			res, err := sqldb.ExecContext(r.Context(), "INSERT INTO projects (login,name,source_url,notes) VALUES (?,?,?,?)", user.Login, name, url, strings.TrimSpace(r.FormValue("notes")))
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			web.Changed(user.Login)
			id, _ := res.LastInsertId()
			publishProjectCreated(r.Context(), user, id, name, url, "ui")
			http.Redirect(w, r, "/", http.StatusSeeOther)
		})
		mux.HandleFunc("POST /projects/{id}/prints", func(w http.ResponseWriter, r *http.Request) {
			user := auth.FromContext(r.Context())
			r.Body = http.MaxBytesReader(w, r.Body, 9<<20)
			if err := r.ParseMultipartForm(8 << 20); err != nil {
				http.Error(w, "upload must be 8 MiB or smaller", http.StatusBadRequest)
				return
			}
			date := r.FormValue("printed_on")
			if _, err := time.Parse("2006-01-02", date); err != nil {
				http.Error(w, "print date must be YYYY-MM-DD", http.StatusBadRequest)
				return
			}
			var image []byte
			var imageType string
			file, _, err := r.FormFile("image")
			if err == nil {
				defer file.Close()
				image, err = io.ReadAll(io.LimitReader(file, (8<<20)+1))
				if err != nil || len(image) > 8<<20 {
					http.Error(w, "image must be 8 MiB or smaller", http.StatusBadRequest)
					return
				}
				imageType = http.DetectContentType(image)
				if !allowedImage(imageType) {
					http.Error(w, "image must be JPEG, PNG, WebP, or GIF", http.StatusBadRequest)
					return
				}
			} else if err != http.ErrMissingFile {
				http.Error(w, "invalid image", http.StatusBadRequest)
				return
			}
			res, err := sqldb.ExecContext(r.Context(), `INSERT INTO print_history (project_id,login,printed_on,notes,image,image_type)
				SELECT id,login,?,?,?,? FROM projects WHERE id = ? AND login = ?`, date, strings.TrimSpace(r.FormValue("notes")), nullableBytes(image), imageType, r.PathValue("id"), user.Login)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if n, _ := res.RowsAffected(); n == 0 {
				http.NotFound(w, r)
				return
			}
			web.Changed(user.Login)
			printID, _ := res.LastInsertId()
			projectID, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
			publishPrintLogged(r.Context(), sqldb, user, projectID, printID, date, len(image) > 0)
			http.Redirect(w, r, "/", http.StatusSeeOther)
		})
		mux.HandleFunc("POST /projects/{id}/edit", func(w http.ResponseWriter, r *http.Request) {
			user := auth.FromContext(r.Context())
			name := strings.TrimSpace(r.FormValue("name"))
			url := strings.TrimSpace(r.FormValue("source_url"))
			if name == "" {
				http.Error(w, "project name required", http.StatusBadRequest)
				return
			}
			if !validURL(url) {
				http.Error(w, "URL must start with http:// or https://", http.StatusBadRequest)
				return
			}
			res, err := sqldb.ExecContext(r.Context(), "UPDATE projects SET name=?,source_url=?,notes=? WHERE id=? AND login=?", name, url, strings.TrimSpace(r.FormValue("notes")), r.PathValue("id"), user.Login)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if n, _ := res.RowsAffected(); n == 0 {
				http.NotFound(w, r)
				return
			}
			web.Changed(user.Login)
			http.Redirect(w, r, "/", http.StatusSeeOther)
		})
		mux.HandleFunc("GET /prints/{id}/image", func(w http.ResponseWriter, r *http.Request) {
			user := auth.FromContext(r.Context())
			var image []byte
			var typ string
			if err := sqldb.QueryRowContext(r.Context(), "SELECT image,image_type FROM print_history WHERE id = ? AND login = ? AND image IS NOT NULL", r.PathValue("id"), user.Login).Scan(&image, &typ); err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", typ)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "private, max-age=86400")
			w.Write(image)
		})
		mux.HandleFunc("POST /projects/{id}/delete", func(w http.ResponseWriter, r *http.Request) {
			user := auth.FromContext(r.Context())
			_, err := sqldb.ExecContext(r.Context(), "DELETE FROM projects WHERE id = ? AND login = ?", r.PathValue("id"), user.Login)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			web.Changed(user.Login)
			http.Redirect(w, r, "/", http.StatusSeeOther)
		})
	})
}

func validURL(s string) bool {
	return s == "" || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}
func allowedImage(s string) bool {
	return s == "image/jpeg" || s == "image/png" || s == "image/webp" || s == "image/gif"
}
func nullableBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

// clipBytes caps s at n UTF-8 bytes on a rune boundary; notification titles
// are limited to 120 bytes.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// publishProjectCreated emits the silent print_projects.project_created event
// after a project insert commits. Publish failures are logged, never surfaced:
// the mutation already succeeded.
func publishProjectCreated(ctx context.Context, user auth.User, id int64, name, sourceURL, source string) {
	err := events.New("print-projects").Publish(ctx, user, events.Event{
		ID: uuid.NewString(), Type: "print_projects.project_created", SubjectID: fmt.Sprint(id),
		OccurredAt: time.Now().UTC(),
		Data:       map[string]any{"id": id, "name": name, "source_url": sourceURL, "source": source},
	})
	if err != nil {
		log.Printf("print-projects event publish: %v", err)
	}
}

// publishPrintLogged emits print_projects.print_logged after a history insert
// commits, plus a notifying print_projects.print_milestone when that insert
// made the project's count exactly 1, 5, or 10. The milestone event ID is
// derived from (login, project, count), so a replayed request cannot create a
// duplicate — platformd dedupes on (source, id).
func publishPrintLogged(ctx context.Context, sqldb *sql.DB, user auth.User, projectID, printID int64, printedOn string, hasImage bool) {
	var name string
	var count int64
	err := sqldb.QueryRowContext(ctx, `SELECT p.name,
		(SELECT count(*) FROM print_history h WHERE h.project_id=p.id AND h.login=p.login)
		FROM projects p WHERE p.id=? AND p.login=?`, projectID, user.Login).Scan(&name, &count)
	if err != nil {
		log.Printf("print-projects event publish: %v", err)
		return
	}
	client := events.New("print-projects")
	if err := client.Publish(ctx, user, events.Event{
		ID: uuid.NewString(), Type: "print_projects.print_logged", SubjectID: fmt.Sprint(printID),
		OccurredAt: time.Now().UTC(),
		Data:       map[string]any{"project_id": projectID, "print_id": printID, "printed_on": printedOn, "has_image": hasImage, "print_count": count},
	}); err != nil {
		log.Printf("print-projects event publish: %v", err)
	}
	if count != 1 && count != 5 && count != 10 {
		return
	}
	title := fmt.Sprintf("%s: %d prints!", clipBytes(name, 96), count)
	if count == 1 {
		title = fmt.Sprintf("First print logged for %s!", clipBytes(name, 90))
	}
	milestoneID := uuid.NewSHA1(uuid.NameSpaceURL, fmt.Appendf(nil, "bespoke/print-projects/%s/%d/milestone/%d", user.Login, projectID, count))
	if err := client.Publish(ctx, user, events.Event{
		ID: milestoneID.String(), Type: "print_projects.print_milestone", SubjectID: fmt.Sprint(projectID),
		OccurredAt: time.Now().UTC(),
		Data:       map[string]any{"project_id": projectID, "name": name, "print_count": count},
		Notification: &events.Notification{
			Title: title, AppSlug: "print-projects",
			Path: fmt.Sprintf("/#project-%d", projectID), GroupKey: "print-projects:milestones",
		},
	}); err != nil {
		log.Printf("print-projects event publish: %v", err)
	}
}
