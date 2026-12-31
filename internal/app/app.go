// Package app contains the product: issues, workers, attempts and their review.
package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/openhands-alternative-source-code/internal/agent"
	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/platform"
)

type (
	// Row is a database record.
	Row = platform.Row
	ctx = platform.Ctx
)

func userErr(s string) error { return platform.UserError(s) }

func asUser(err error) bool { var u platform.UserError; return errors.As(err, &u) }

const schema = `
CREATE TABLE IF NOT EXISTS repos(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL, host TEXT NOT NULL DEFAULT 'none', web TEXT NOT NULL DEFAULT '', base TEXT NOT NULL DEFAULT 'main', areas TEXT NOT NULL DEFAULT '', protected TEXT NOT NULL DEFAULT '', tests TEXT NOT NULL DEFAULT '', guide TEXT NOT NULL DEFAULT '',
 max_files INTEGER NOT NULL DEFAULT 8, max_lines INTEGER NOT NULL DEFAULT 300, need_test INTEGER NOT NULL DEFAULT 1, second INTEGER NOT NULL DEFAULT 1, auto TEXT NOT NULL DEFAULT '', max_attempts INTEGER NOT NULL DEFAULT 4, max_requests INTEGER NOT NULL DEFAULT 25,
 hook_hash TEXT NOT NULL DEFAULT '', hook_token TEXT NOT NULL DEFAULT '', hook_key TEXT NOT NULL DEFAULT '', form_token TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL, created_at INTEGER NOT NULL, UNIQUE(workspace_id,name));
CREATE INDEX IF NOT EXISTS ix_repos_hook ON repos(hook_hash) WHERE hook_hash<>'';
CREATE INDEX IF NOT EXISTS ix_repos_form ON repos(form_token) WHERE form_token<>'';
CREATE TABLE IF NOT EXISTS issues(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, repo_id INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE, title TEXT NOT NULL, body TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL DEFAULT 'bug', area TEXT NOT NULL DEFAULT '', size TEXT NOT NULL DEFAULT 'medium', fit INTEGER NOT NULL DEFAULT 0, urgent INTEGER NOT NULL DEFAULT 0,
 missing TEXT NOT NULL DEFAULT '[]', files TEXT NOT NULL DEFAULT '[]', reasons TEXT NOT NULL DEFAULT '[]', twins TEXT NOT NULL DEFAULT '[]', status TEXT NOT NULL DEFAULT 'triage', verdict TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT 'form', ext_id TEXT NOT NULL DEFAULT '', ext_url TEXT NOT NULL DEFAULT '', ext_at TEXT NOT NULL DEFAULT '', reporter TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '', token TEXT NOT NULL DEFAULT '',
 dup_of INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL DEFAULT 0, reopened INTEGER NOT NULL DEFAULT 0, rev INTEGER NOT NULL DEFAULT 1, created_at INTEGER NOT NULL, touched_at INTEGER NOT NULL, closed_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_issues ON issues(workspace_id,status);
CREATE INDEX IF NOT EXISTS ix_issues_repo ON issues(repo_id,id);
CREATE UNIQUE INDEX IF NOT EXISTS ux_issues_ext ON issues(repo_id,ext_id) WHERE ext_id<>'';
CREATE UNIQUE INDEX IF NOT EXISTS ux_issues_token ON issues(token) WHERE token<>'';
CREATE TABLE IF NOT EXISTS notes(id INTEGER PRIMARY KEY AUTOINCREMENT, issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE, user_id INTEGER NOT NULL DEFAULT 0, kind TEXT NOT NULL, body TEXT NOT NULL, ext_id TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_notes ON notes(issue_id,id);
CREATE UNIQUE INDEX IF NOT EXISTS ux_notes_ext ON notes(issue_id,ext_id) WHERE ext_id<>'';
CREATE TABLE IF NOT EXISTS workers(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, status TEXT NOT NULL DEFAULT 'active', offers TEXT NOT NULL DEFAULT '[]', version TEXT NOT NULL DEFAULT '', seen_at INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_workers ON workers(workspace_id);
CREATE TABLE IF NOT EXISTS attempts(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE, repo_id INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE, n INTEGER NOT NULL, solver TEXT NOT NULL, user_id INTEGER NOT NULL DEFAULT 0, sent_by INTEGER NOT NULL DEFAULT 0, worker_id INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'queued', lease TEXT NOT NULL DEFAULT '', lease_until INTEGER NOT NULL DEFAULT 0, issue_rev INTEGER NOT NULL DEFAULT 1,
 base TEXT NOT NULL DEFAULT '', branch TEXT NOT NULL DEFAULT '', head TEXT NOT NULL DEFAULT '', patch TEXT NOT NULL DEFAULT '', files INTEGER NOT NULL DEFAULT 0, adds INTEGER NOT NULL DEFAULT 0, dels INTEGER NOT NULL DEFAULT 0, cause TEXT NOT NULL DEFAULT '', change TEXT NOT NULL DEFAULT '', look TEXT NOT NULL DEFAULT '', before TEXT NOT NULL DEFAULT '[]', after TEXT NOT NULL DEFAULT '[]', gates TEXT NOT NULL DEFAULT '[]', requests INTEGER NOT NULL DEFAULT 0, cost INTEGER NOT NULL DEFAULT 0,
 reviewer INTEGER NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT '', note TEXT NOT NULL DEFAULT '', say TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '', trimmed INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, started_at INTEGER NOT NULL DEFAULT 0, ended_at INTEGER NOT NULL DEFAULT 0, reviewed_at INTEGER NOT NULL DEFAULT 0, UNIQUE(issue_id,n));
CREATE INDEX IF NOT EXISTS ix_attempts ON attempts(workspace_id,status);
CREATE INDEX IF NOT EXISTS ix_attempts_worker ON attempts(worker_id,status);
CREATE TABLE IF NOT EXISTS steps(id INTEGER PRIMARY KEY AUTOINCREMENT, attempt_id INTEGER NOT NULL REFERENCES attempts(id) ON DELETE CASCADE, seq INTEGER NOT NULL, kind TEXT NOT NULL, title TEXT NOT NULL, detail TEXT NOT NULL DEFAULT '', output TEXT NOT NULL DEFAULT '', exit INTEGER NOT NULL DEFAULT 0, ms INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, UNIQUE(attempt_id,seq));
CREATE TABLE IF NOT EXISTS asks(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, attempt_id INTEGER NOT NULL REFERENCES attempts(id) ON DELETE CASCADE, seq INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'sent', answer TEXT NOT NULL DEFAULT '', tokens INTEGER NOT NULL DEFAULT 0, cost INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0, UNIQUE(attempt_id,seq));
CREATE INDEX IF NOT EXISTS ix_asks ON asks(workspace_id,created_at);
CREATE TABLE IF NOT EXISTS lessons(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, repo_id INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE, kind TEXT NOT NULL, value TEXT NOT NULL, why TEXT NOT NULL DEFAULT '', attempts TEXT NOT NULL DEFAULT '[]', status TEXT NOT NULL DEFAULT 'proposed', user_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0, UNIQUE(repo_id,kind,value));
CREATE TABLE IF NOT EXISTS deliveries(repo_id INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE, key TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(repo_id,key));
CREATE TABLE IF NOT EXISTS prefs(workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE, price INTEGER NOT NULL DEFAULT 0, month_cost INTEGER NOT NULL DEFAULT 0, keep_days INTEGER NOT NULL DEFAULT 90);
`

type service struct {
	a   *platform.App
	bg  context.Context
	now func() int64
	// lease is how long a worker may be silent.
	lease int64
	out   sync.WaitGroup
}

func newService(bg context.Context, a *platform.App) *service {
	return &service{a: a, bg: bg, now: platform.Now, lease: 120}
}

// reader is a database or a transaction.
type reader interface {
	All(q string, args ...any) ([]Row, error)
	One(q string, args ...any) (Row, error)
	Int(q string, args ...any) int64
}

// store offers the helpers of the database inside a transaction.
type store struct{ tx *sql.Tx }

func (s store) All(q string, args ...any) ([]Row, error) {
	rows, err := s.tx.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []Row{}
	for rows.Next() {
		vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		r := Row{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				r[c] = string(b)
			} else {
				r[c] = vals[i]
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s store) One(q string, args ...any) (Row, error) {
	rs, err := s.All(q, args...)
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	return rs[0], nil
}

func (s store) Int(q string, args ...any) int64 {
	var n sql.NullInt64
	if s.tx.QueryRow(q, args...).Scan(&n) != nil {
		return 0
	}
	return n.Int64
}

func (s store) Run(q string, args ...any) (int64, error) { return s.Changed(q, args...) }

func (s store) Changed(q string, args ...any) (int64, error) {
	r, err := s.tx.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (s store) Insert(table string, r Row) (int64, error) {
	cols, marks, args := []string{}, []string{}, []any{}
	for k, v := range r {
		cols, marks, args = append(cols, k), append(marks, "?"), append(args, v)
	}
	res, err := s.tx.Exec("INSERT INTO "+table+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(marks, ",")+")", args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// tx runs fn in one transaction. Functions given to later run after it has been stored.
func (s *service) tx(fn func(db store, later func(func())) error) error {
	t, err := s.a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	after := []func(){}
	if err := fn(store{t}, func(f func()) { after = append(after, f) }); err != nil {
		return err
	}
	if err := t.Commit(); err != nil {
		return err
	}
	for _, f := range after {
		f()
	}
	return nil
}

// got turns a missing record into the 404 page.
func got(r Row, err error) (Row, error) {
	if err == nil && r == nil {
		err = platform.ErrNotFound
	}
	return r, err
}

func repoOf(db reader, ws, id int64) (Row, error) {
	return got(db.One("SELECT * FROM repos WHERE id=? AND workspace_id=?", id, ws))
}

func issueOf(db reader, ws, id int64) (Row, error) {
	return got(db.One("SELECT i.*,r.name AS repo FROM issues i JOIN repos r ON r.id=i.repo_id WHERE i.id=? AND i.workspace_id=?", id, ws))
}

func attemptOf(db reader, ws, id int64) (Row, error) {
	return got(db.One("SELECT t.*,i.title,i.rev AS now_rev,i.status AS issue_status,r.name AS repo FROM attempts t JOIN issues i ON i.id=t.issue_id JOIN repos r ON r.id=t.repo_id WHERE t.id=? AND t.workspace_id=?", id, ws))
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

func unjs[T any](s string) T { var v T; _ = json.Unmarshal([]byte(s), &v); return v }

// moved tells open pages that an issue has changed.
func (s *service) moved(ws, issue int64) {
	s.a.Hub.Publish(fmt.Sprintf("ws:%d", ws), "moved", Row{"issue": issue})
}

func issueHref(id int64) string   { return fmt.Sprintf("/app/issues/%d", id) }
func attemptHref(id int64) string { return fmt.Sprintf("/app/attempts/%d", id) }

func note(db store, issue, user int64, kind, body string, at int64) error {
	_, err := db.Insert("notes", Row{"issue_id": issue, "user_id": user, "kind": kind, "body": body, "created_at": at})
	return err
}

// names are the people of a workspace.
func (s *service) names(ws int64) map[int64]string {
	rs, _ := s.a.DB.All("SELECT u.id,u.name FROM members m JOIN users u ON u.id=m.user_id WHERE m.workspace_id=?", ws)
	m := map[int64]string{}
	for _, r := range rs {
		m[r.I("id")] = r.S("name")
	}
	return m
}

func (s *service) prefs(db reader, ws int64) Row {
	r, _ := db.One("SELECT * FROM prefs WHERE workspace_id=?", ws)
	if r == nil {
		r = Row{"price": int64(0), "month_cost": int64(0), "keep_days": int64(90)}
	}
	return r
}

const mostTokens = 4000

// model is the connection a workspace uses, its own or the shared one.
func (s *service) model(ws int64) agent.Model {
	t := .2
	w, _ := s.a.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
	if w.S("llm_base") != "" && w.S("llm_model") != "" {
		return agent.Model{Base: w.S("llm_base"), Name: w.S("llm_model"), Key: s.a.Open(w.S("llm_key")), AllowPrivate: s.a.Cfg.AllowPrivateNet, Temperature: &t, MaxTokens: mostTokens}
	}
	return agent.Model{Base: s.a.Cfg.LLMBase, Name: s.a.Cfg.LLMModel, Key: s.a.Cfg.LLMKey, AllowPrivate: true, Temperature: &t, MaxTokens: mostTokens}
}

// Setup adds the product to the platform.
func Setup(bg context.Context, a *platform.App) error {
	s := newService(bg, a)
	if err := s.prepare(); err != nil {
		return err
	}
	a.Every(bg, 10*time.Second, func(context.Context) { s.silent() })
	a.Every(bg, time.Hour, func(context.Context) { s.forget() })
	return nil
}

func (s *service) prepare() error {
	if _, err := s.a.DB.Exec(schema); err != nil {
		return err
	}
	if err := s.modules(); err != nil {
		return err
	}
	s.repoRoutes()
	s.issueRoutes()
	s.attemptRoutes()
	s.workerRoutes()
	s.wireRoutes()
	s.hookRoutes()
	s.reportRoutes()
	s.lessonRoutes()
	s.statRoutes()
	s.apiRoutes()
	s.a.Dashboard = s.mine
	s.a.Starter = s.starter
	return s.recover()
}

// recover closes what a stopped server left behind. A model request that was out is not sent again.
func (s *service) recover() error {
	rs, err := s.a.DB.All("SELECT DISTINCT attempt_id FROM asks WHERE status='sent'")
	if err != nil {
		return err
	}
	for _, r := range rs {
		if err := s.end(r.I("attempt_id"), "failed", "The server stopped while a request to the model was out. The answer is lost and the request may have been charged, so nothing was sent again."); err != nil {
			return err
		}
	}
	_, err = s.a.DB.Run("UPDATE asks SET status='lost',ended_at=? WHERE status='sent'", s.now())
	return err
}

// silent gives up attempts whose worker has not been heard, and work of people who have left.
func (s *service) silent() {
	rs, err := s.a.DB.All("SELECT id FROM attempts WHERE status IN ('running','pushing') AND lease_until<?", s.now())
	if err != nil {
		return
	}
	for _, r := range rs {
		if err := s.lost(r.I("id"), "The worker has not been heard for two minutes.", false); err != nil {
			slog.Error("silent worker", "attempt", r.I("id"), "err", err)
		}
	}
	rs, _ = s.a.DB.All("SELECT t.id FROM attempts t WHERE t.status IN ('queued','running') AND t.solver='person' AND NOT EXISTS(SELECT 1 FROM members m JOIN users u ON u.id=m.user_id AND u.status='active' WHERE m.workspace_id=t.workspace_id AND m.user_id=t.user_id AND m.role<>'viewer')")
	for _, r := range rs {
		if err := s.end(r.I("id"), "withdrawn", "The person who had this work can no longer do it."); err != nil {
			slog.Error("work of somebody who left", "attempt", r.I("id"), "err", err)
		}
	}
}

// forget deletes what is no longer needed: outputs of old runs, addresses of reporters, old delivery numbers.
func (s *service) forget() {
	now := s.now()
	for _, q := range []struct {
		q    string
		args []any
	}{
		{"DELETE FROM steps WHERE attempt_id IN (SELECT t.id FROM attempts t LEFT JOIN prefs p ON p.workspace_id=t.workspace_id WHERE t.ended_at>0 AND t.ended_at<?-86400*COALESCE(p.keep_days,90) AND t.trimmed=0)", []any{now}},
		{"UPDATE attempts SET trimmed=1 WHERE trimmed=0 AND ended_at>0 AND ended_at<?-86400*COALESCE((SELECT keep_days FROM prefs p WHERE p.workspace_id=attempts.workspace_id),90)", []any{now}},
		{"UPDATE asks SET answer='' WHERE answer<>'' AND attempt_id IN (SELECT id FROM attempts WHERE trimmed=1)", nil},
		{"UPDATE issues SET email='',token='' WHERE (email<>'' OR token<>'') AND closed_at>0 AND closed_at<?", []any{now - 30*86400}},
		{"DELETE FROM deliveries WHERE created_at<?", []any{now - 90*86400}},
	} {
		if _, err := s.a.DB.Exec(q.q, q.args...); err != nil {
			slog.Error("cleaning", "err", err)
			return
		}
	}
}

func (s *service) modules() error {
	a := s.a
	if err := a.AddResource(&platform.Resource{Key: "words", Title: "Triage words", Singular: "word", Icon: "list", Order: "word", Write: "editor",
		Desc: "Your own words for the triage. “person” keeps an issue away from workers, “urgent” moves it to the front. Capitals and punctuation make no difference.",
		Fields: []platform.Field{
			{Name: "word", Label: "Word or phrase", Type: "text", Required: true, List: true},
			{Name: "effect", Label: "Effect", Type: "select", Options: []string{"person", "urgent"}, Default: "person", List: true},
			{Name: "note", Label: "Why", Type: "text", List: true, Help: "Shown next to the verdict"},
		},
		Check: func(_ *ctx, r Row) error {
			r["word"], r["note"] = patch.Clean(r.S("word"), 60), patch.Clean(r.S("note"), 160)
			if len([]rune(r.S("word"))) < 2 {
				return userErr("Write a word with at least two letters.")
			}
			return nil
		}}); err != nil {
		return err
	}
	return a.AddResource(&platform.Resource{Key: "questions", Title: "Questions to reporters", Singular: "question", Icon: "chat", Order: "title", Write: "editor",
		Desc: "Texts for asking a reporter back. The triage offers the ones that fit to what is missing.",
		Fields: []platform.Field{
			{Name: "title", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "about", Label: "Offer it when this is missing", Type: "select", Options: []string{"steps", "expected", "version", "purpose", "other"}, Default: "other", List: true},
			{Name: "text", Label: "Text", Type: "textarea", Required: true, List: true},
		},
		Check: func(_ *ctx, r Row) error {
			r["title"], r["text"] = patch.Clean(r.S("title"), 100), patch.CleanText(r.S("text"), 1000)
			if r.S("title") == "" || r.S("text") == "" {
				return userErr("Write a name and the question.")
			}
			return nil
		}})
}

// starter puts the usual questions into a new workspace.
func (s *service) starter(ws, owner int64) error {
	for _, q := range [][3]string{
		{"Steps", "steps", "What exactly did you do before it happened? Please write it down step by step, so that somebody else can do the same."},
		{"Expected result", "expected", "What did you expect to see, and what did you see instead? The exact words of a message help."},
		{"Version and device", "version", "Which version do you use, and on which device or browser?"},
		{"Purpose", "purpose", "What would you like to do that is not possible today? An example from your day is best."},
	} {
		if _, err := s.a.DB.Insert("questions", Row{"workspace_id": ws, "created_by": owner, "title": q[0], "about": q[1], "text": q[2], "created_at": s.now(), "updated_at": s.now()}); err != nil {
			return err
		}
	}
	return nil
}

func contains(l []string, s string) bool { return slices.Contains(l, s) }
