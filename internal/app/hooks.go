package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/platform"
)

// Event is what the three Git hosts have in common.
type Event struct {
	Kind, Action         string // issue: open, edit, close, reopen; comment: open; pull: merge
	Repo                 string
	Ext, Title, Body     string
	URL, At, Author      string
	CommentID, Comment   string
	CommentBy            string
	Branch, BranchOrigin string
}

type person struct{ Login, Username, Name string }

func (p person) name() string {
	for _, s := range []string{p.Login, p.Username, p.Name} {
		if s != "" {
			return s
		}
	}
	return ""
}

func num(n json.Number) string {
	if i, err := n.Int64(); err == nil && i > 0 {
		return n.String()
	}
	return ""
}

// readGitHub also reads Gitea, which uses the same form.
func readGitHub(name string, b []byte) (*Event, error) {
	var x struct {
		Action     string
		Repository struct {
			FullName string `json:"full_name"`
		}
		Issue struct {
			Number      json.Number
			Title, Body string
			HTMLURL     string `json:"html_url"`
			UpdatedAt   string `json:"updated_at"`
			User        person
			PullRequest json.RawMessage `json:"pull_request"`
		}
		Comment struct {
			ID   json.Number
			Body string
			User person
		}
		PullRequest struct {
			Merged bool
			Head   struct {
				Ref  string
				Repo struct {
					FullName string `json:"full_name"`
				}
			}
		} `json:"pull_request"`
	}
	if err := json.Unmarshal(b, &x); err != nil {
		return nil, err
	}
	e := &Event{Repo: x.Repository.FullName, Ext: num(x.Issue.Number), Title: x.Issue.Title, Body: x.Issue.Body, URL: x.Issue.HTMLURL, At: x.Issue.UpdatedAt, Author: x.Issue.User.name()}
	isPull := len(x.Issue.PullRequest) > 0 && string(x.Issue.PullRequest) != "null"
	switch {
	case name == "issues" && !isPull:
		e.Kind, e.Action = "issue", map[string]string{"opened": "open", "edited": "edit", "closed": "close", "reopened": "reopen"}[x.Action]
	case name == "issue_comment" && !isPull && x.Action == "created":
		e.Kind, e.Action, e.CommentID, e.Comment, e.CommentBy = "comment", "open", num(x.Comment.ID), x.Comment.Body, x.Comment.User.name()
	case name == "pull_request" && x.Action == "closed" && x.PullRequest.Merged:
		e.Kind, e.Action, e.Branch, e.BranchOrigin = "pull", "merge", x.PullRequest.Head.Ref, x.PullRequest.Head.Repo.FullName
	}
	return e, nil
}

func readGitLab(b []byte) (*Event, error) {
	var x struct {
		Kind    string `json:"object_kind"`
		User    person
		Project struct {
			Path string `json:"path_with_namespace"`
		}
		At struct {
			ID           json.Number
			IID          json.Number
			Title        string
			Description  string
			URL          string
			UpdatedAt    string `json:"updated_at"`
			Action       string
			Note         string
			NoteableType string `json:"noteable_type"`
			SourceBranch string `json:"source_branch"`
			Source       struct {
				Path string `json:"path_with_namespace"`
			}
		} `json:"object_attributes"`
		Issue struct {
			IID                              json.Number
			Title, Description, URL, Updated string
		}
	}
	if err := json.Unmarshal(b, &x); err != nil {
		return nil, err
	}
	e := &Event{Repo: x.Project.Path, Author: x.User.name()}
	switch {
	case x.Kind == "issue":
		e.Kind, e.Action = "issue", map[string]string{"open": "open", "update": "edit", "close": "close", "reopen": "reopen"}[x.At.Action]
		e.Ext, e.Title, e.Body, e.URL, e.At = num(x.At.IID), x.At.Title, x.At.Description, x.At.URL, x.At.UpdatedAt
	case x.Kind == "note" && x.At.NoteableType == "Issue":
		e.Kind, e.Action, e.Ext, e.CommentID, e.Comment, e.CommentBy = "comment", "open", num(x.Issue.IID), num(x.At.ID), x.At.Note, x.User.name()
	case x.Kind == "merge_request" && x.At.Action == "merge":
		e.Kind, e.Action, e.Branch, e.BranchOrigin = "pull", "merge", x.At.SourceBranch, x.At.Source.Path
	}
	return e, nil
}

// signed checks the signature the way each host makes it.
func signed(host, key string, h http.Header, b []byte) bool {
	if key == "" {
		return false
	}
	if host == "gitlab" {
		return subtle.ConstantTimeCompare([]byte(platform.Hash(h.Get("X-Gitlab-Token"))), []byte(platform.Hash(key))) == 1
	}
	sig, ok := strings.CutPrefix(h.Get("X-Hub-Signature-256"), "sha256=")
	if host == "gitea" && !ok {
		sig = h.Get("X-Gitea-Signature")
	}
	got, err := hex.DecodeString(sig)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	m := hmac.New(sha256.New, []byte(key))
	m.Write(b)
	return hmac.Equal(got, m.Sum(nil))
}

// moment reads the time of a change. GitLab has used several forms.
func moment(s string) int64 {
	for _, f := range []string{time.RFC3339Nano, "2006-01-02 15:04:05 MST", "2006-01-02 15:04:05 -0700"} {
		if t, err := time.Parse(f, s); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func webAddress(s string) string {
	if (strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")) && len(s) <= 500 && !strings.ContainsAny(s, " \t\r\n\"'<>\\") {
		return s
	}
	return ""
}

func (s *service) hookRoutes() {
	a := s.a
	a.Mux.HandleFunc("POST /webhooks/issues/{token}", func(w http.ResponseWriter, r *http.Request) {
		c := &ctx{W: w, R: r, App: a}
		no := func(code int, m string) { _ = c.JSON(code, Row{"error": m}) }
		if !a.Allow("hook:"+c.IP(), 300, time.Minute) {
			no(429, "too many deliveries")
			return
		}
		repo, err := a.DB.One("SELECT r.* FROM repos r JOIN workspaces w ON w.id=r.workspace_id AND w.status='active' WHERE r.hook_hash=? AND r.hook_hash<>''", platform.Hash(r.PathValue("token")))
		if err != nil || repo == nil {
			no(404, "not found")
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			no(413, "the delivery is too large or did not arrive completely")
			return
		}
		if !signed(repo.S("host"), a.Open(repo.S("hook_key")), r.Header, b) {
			no(401, "the signature is wrong")
			return
		}
		if t := r.Header.Get("Content-Type"); !strings.HasPrefix(t, "application/json") {
			no(415, "choose application/json as the content type of the webhook")
			return
		}
		name := r.Header.Get("X-GitHub-Event")
		if repo.S("host") == "gitea" {
			name = r.Header.Get("X-Gitea-Event")
		}
		var e *Event
		if repo.S("host") == "gitlab" {
			e, err = readGitLab(b)
		} else {
			e, err = readGitHub(name, b)
		}
		if err != nil {
			no(400, "the delivery could not be read")
			return
		}
		if e.Kind == "" || e.Action == "" {
			_ = c.JSON(200, Row{"state": "ignored"})
			return
		}
		if !strings.EqualFold(e.Repo, repo.S("name")) {
			no(422, "this address belongs to another repository")
			return
		}
		state, id, err := s.deliver(repo, e, platform.Hash(string(b)))
		if asUser(err) {
			no(422, err.Error())
			return
		} else if err != nil {
			no(500, "internal error")
			return
		}
		if state == "filed" {
			s.auto(id)
		}
		_ = c.JSON(200, Row{"state": state, "issue": id})
	})
}

// deliver applies an event once. The same bytes a second time do nothing, and neither does an older state of an issue.
func (s *service) deliver(repo Row, e *Event, key string) (state string, id int64, err error) {
	state = "ignored"
	err = s.tx(func(db store, later func(func())) error {
		n, err := db.Changed("INSERT OR IGNORE INTO deliveries(repo_id,key,created_at) VALUES(?,?,?)", repo.I("id"), key, s.now())
		if err != nil {
			return err
		}
		if n == 0 {
			state = "seen before"
			return nil
		}
		if e.Kind == "pull" {
			if !strings.EqualFold(e.BranchOrigin, repo.S("name")) {
				return nil // a branch with this name in somebody else's copy
			}
			t, err := db.One("SELECT * FROM attempts WHERE repo_id=? AND branch=? AND status='pushed'", repo.I("id"), e.Branch)
			if err != nil || t == nil {
				return err
			}
			if _, err := db.Run("UPDATE attempts SET status='merged' WHERE id=?", t.I("id")); err != nil {
				return err
			}
			i, err := db.One("SELECT * FROM issues WHERE id=?", t.I("issue_id"))
			if err != nil {
				return err
			}
			state, id = "solved", i.I("id")
			if closed(i) {
				return nil
			}
			return s.finish(db, later, i, 0, "The branch was merged.")
		}
		if e.Ext == "" {
			return nil
		}
		i, err := db.One("SELECT * FROM issues WHERE repo_id=? AND ext_id=?", repo.I("id"), e.Ext)
		if err != nil {
			return err
		}
		if i == nil {
			if e.Kind != "issue" || e.Action == "close" {
				return nil
			}
			state = "filed"
			id, _, err = s.file(db, later, repo, arrival{title: e.Title, body: e.Body, source: repo.S("host"), ext: e.Ext, url: webAddress(e.URL), at: e.At, reporter: e.Author})
			return err
		}
		id = i.I("id")
		if e.Kind == "comment" {
			// answers count only from the reporter; everybody else leaves a note
			answer := i.S("reporter") != "" && patch.Clean(e.CommentBy, 80) == i.S("reporter") && !closed(i)
			text := e.Comment
			if !answer {
				text = patch.Clean(e.CommentBy, 80) + " wrote on the Git host:\n" + text
			}
			if e.CommentID != "" && db.Int("SELECT COUNT(*) FROM notes WHERE issue_id=? AND ext_id=?", id, e.CommentID) > 0 {
				return nil
			}
			if strings.TrimSpace(patch.CleanText(text, 6000)) == "" {
				return nil
			}
			state = "noted"
			if err := s.remark(db, later, i, 0, text, answer); err != nil {
				return err
			}
			_, err := db.Run("UPDATE notes SET ext_id=? WHERE id=(SELECT MAX(id) FROM notes WHERE issue_id=?)", e.CommentID, id)
			return err
		}
		if at := moment(e.At); at > 0 && at < moment(i.S("ext_at")) {
			state = "older than what is known"
			return nil
		}
		if _, err := db.Run("UPDATE issues SET ext_at=? WHERE id=?", e.At, id); err != nil {
			return err
		}
		t, b := patch.Clean(patch.Mask(e.Title), 200), patch.CleanText(patch.Mask(e.Body), 20000)
		if t != "" && (t != i.S("title") || b != i.S("body")) {
			if err := s.reword(db, later, i, 0, t, b, e.At); err != nil {
				return err
			}
			state = "changed"
		}
		switch {
		case e.Action == "close" && !closed(i):
			if db.Int("SELECT COUNT(*) FROM attempts WHERE issue_id=? AND status='pushing'", id) > 0 {
				return nil
			}
			state = "closed"
			if _, err := db.Run("UPDATE attempts SET status='merged' WHERE issue_id=? AND status='pushed'", id); err != nil {
				return err
			}
			return s.finish(db, later, i, 0, "Closed on the Git host.")
		case e.Action == "reopen" && closed(i):
			state = "reopened"
			return s.reopen(db, later, i, 0, "Reopened on the Git host.")
		}
		return nil
	})
	return state, id, err
}
