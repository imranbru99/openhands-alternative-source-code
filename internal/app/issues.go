package app

import (
	"fmt"
	"net/http"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/platform"
	"github.com/imranbru99/openhands-alternative-source-code/internal/triage"
)

// Twin is an issue that looks like another one.
type Twin struct {
	ID      int64    `json:"id"`
	Title   string   `json:"title"`
	Status  string   `json:"status"`
	Percent int      `json:"percent"`
	Shared  []string `json:"shared"`
}

// arrival is a new issue from any side.
type arrival struct {
	title, body, source, ext, url, at, reporter, email string
	user                                               int64
}

const mostIssues = 20000

// file stores a new issue and lets the rules look at it.
func (s *service) file(db store, later func(func()), repo Row, x arrival) (int64, string, error) {
	ws, now := repo.I("workspace_id"), s.now()
	x.title, x.body = patch.Clean(patch.Mask(x.title), 200), patch.CleanText(patch.Mask(x.body), 20000)
	if x.title == "" {
		return 0, "", userErr("Write a title.")
	}
	if db.Int("SELECT COUNT(*) FROM issues WHERE repo_id=?", repo.I("id")) >= mostIssues {
		return 0, "", userErr("This repository has reached its limit of issues.")
	}
	tok := ""
	if x.source == "form" {
		tok = platform.Token(16)
	}
	id, err := db.Insert("issues", Row{"workspace_id": ws, "repo_id": repo.I("id"), "title": x.title, "body": x.body, "source": x.source, "ext_id": x.ext, "ext_url": x.url, "ext_at": x.at, "reporter": patch.Clean(x.reporter, 80), "email": x.email, "token": tok, "user_id": x.user, "created_at": now, "touched_at": now})
	if err != nil {
		return 0, "", err
	}
	if err := note(db, id, x.user, "filed", x.source, now); err != nil {
		return 0, "", err
	}
	later(func() { s.moved(ws, id) })
	return id, tok, s.judge(db, id)
}

// judge applies the triage rules again. What people have decided stays.
func (s *service) judge(db store, id int64) error {
	i, err := db.One("SELECT * FROM issues WHERE id=?", id)
	if err != nil {
		return err
	}
	repo, err := db.One("SELECT * FROM repos WHERE id=?", i.I("repo_id"))
	if err != nil {
		return err
	}
	ws, err := db.All("SELECT word,effect,note FROM words WHERE workspace_id=? LIMIT 500", i.I("workspace_id"))
	if err != nil {
		return err
	}
	words := []triage.Word{}
	for _, w := range ws {
		words = append(words, triage.Word{Text: w.S("word"), Effect: w.S("effect"), Note: w.S("note")})
	}
	text := i.S("body")
	more, err := db.All("SELECT body FROM notes WHERE issue_id=? AND kind='answer' ORDER BY id LIMIT 50", id)
	if err != nil {
		return err
	}
	for _, m := range more {
		text += "\n" + m.S("body")
	}
	areas, _ := triage.ParseAreas(repo.S("areas"))
	v := triage.Judge(i.S("title"), text, areas, triage.Tidy(repo.S("protected")), words)
	old, err := db.All("SELECT id,title,SUBSTR(body,1,4000) AS body,status FROM issues WHERE repo_id=? AND id<>? AND dup_of=0 ORDER BY id DESC LIMIT 1500", i.I("repo_id"), id)
	if err != nil {
		return err
	}
	papers, by := []triage.Paper{}, map[int64]Row{}
	for _, o := range old {
		papers, by[o.I("id")] = append(papers, triage.Paper{ID: o.I("id"), Title: o.S("title"), Body: o.S("body")}), o
	}
	tw := []Twin{}
	for _, t := range triage.Similar(triage.Paper{ID: id, Title: i.S("title"), Body: i.S("body")}, papers, 45) {
		if len(tw) < 4 {
			tw = append(tw, Twin{t.ID, by[t.ID].S("title"), by[t.ID].S("status"), t.Percent, t.Shared})
		}
	}
	if len(tw) > 0 && tw[0].Percent >= 75 && tw[0].Status != "done" && tw[0].Status != "declined" {
		v.Fit, v.Reasons = false, append(v.Reasons, triage.Reason{Text: fmt.Sprintf("It is probably the same as number %d", tw[0].ID)})
	}
	_, err = db.Run("UPDATE issues SET kind=?,area=?,size=?,fit=?,urgent=?,missing=?,files=?,reasons=?,twins=? WHERE id=?", v.Kind, v.Area, v.Size, v.Fit, v.Urgent, js(append([]string{}, v.Missing...)), js(append([]string{}, v.Files...)), js(append([]triage.Reason{}, v.Reasons...)), js(tw), id)
	return err
}

// auto gives a fresh, suitable issue to a worker when the repository asks for that.
func (s *service) auto(id int64) {
	i, err := s.a.DB.One("SELECT i.*,r.auto FROM issues i JOIN repos r ON r.id=i.repo_id WHERE i.id=?", id)
	if err != nil || i == nil || i.S("auto") == "" || i.S("status") != "triage" || !i.B("fit") || i.S("verdict") != "" {
		return
	}
	if _, err := s.queue(i.I("workspace_id"), id, i.S("auto"), 0, 0); err != nil && asUser(err) {
		_ = s.tx(func(db store, _ func(func())) error {
			return note(db, id, 0, "note", "It could not be handed to a worker by itself: "+err.Error(), s.now())
		})
	}
}

// touch changes the state of an issue and tells the people who have it open.
func (s *service) touch(db store, later func(func()), i Row, status string) error {
	at := int64(0)
	if status == "done" || status == "declined" {
		at = s.now()
	}
	_, err := db.Run("UPDATE issues SET status=?,closed_at=?,touched_at=? WHERE id=?", status, at, s.now(), i.I("id"))
	later(func() { s.moved(i.I("workspace_id"), i.I("id")) })
	return err
}

// settle derives the state of an accepted issue from its attempts.
func (s *service) settle(db store, later func(func()), id int64) error {
	i, err := db.One("SELECT * FROM issues WHERE id=?", id)
	if err != nil || i == nil {
		return err
	}
	if contains([]string{"triage", "asked", "done", "declined"}, i.S("status")) {
		later(func() { s.moved(i.I("workspace_id"), id) })
		return nil
	}
	has := func(in string) bool {
		return db.Int("SELECT COUNT(*) FROM attempts WHERE issue_id=? AND status IN ("+in+")", id) > 0
	}
	st := "ready"
	switch {
	case has("'review','stopped'"):
		st = "review"
	case has("'queued','running','approved','pushing'"):
		st = "working"
	case db.Int("SELECT COUNT(*) FROM attempts WHERE issue_id=? AND status='pushed'", id) > 0:
		st = "pushed"
	}
	return s.touch(db, later, i, st)
}

// withdraw ends everything that is under way for an issue.
func (s *service) withdraw(db store, id int64, why string) error {
	_, err := db.Run("UPDATE attempts SET status='withdrawn',note=?,ended_at=?,lease='' WHERE issue_id=? AND status IN ('queued','running','review','stopped','approved')", why, s.now(), id)
	return err
}

func (s *service) finish(db store, later func(func()), i Row, uid int64, why string) error {
	if err := s.withdraw(db, i.I("id"), "The issue was closed."); err != nil {
		return err
	}
	if err := note(db, i.I("id"), uid, "done", why, s.now()); err != nil {
		return err
	}
	return s.touch(db, later, i, "done")
}

func (s *service) reopen(db store, later func(func()), i Row, uid int64, why string) error {
	add := 0
	if i.S("status") == "done" || i.S("status") == "pushed" {
		add = 1
	}
	if _, err := db.Run("UPDATE issues SET reopened=reopened+?,dup_of=0,verdict='' WHERE id=?", add, i.I("id")); err != nil {
		return err
	}
	if _, err := db.Run("UPDATE attempts SET status='undone' WHERE issue_id=? AND status IN ('pushed','merged')", i.I("id")); err != nil {
		return err
	}
	if err := note(db, i.I("id"), uid, "reopened", why, s.now()); err != nil {
		return err
	}
	if err := s.judge(db, i.I("id")); err != nil {
		return err
	}
	return s.touch(db, later, i, "triage")
}

// change loads an issue in a transaction, does something with it and returns to its page.
func (s *service) change(c *ctx, done string, fn func(db store, later func(func()), i Row) error) error {
	id := c.ID("id")
	err := s.tx(func(db store, later func(func())) error {
		i, err := issueOf(db, c.WSID(), id)
		if err != nil {
			return err
		}
		return fn(db, later, i)
	})
	if err != nil {
		return err
	}
	return c.Go(issueHref(id), done)
}

func closed(i Row) bool { return i.S("status") == "done" || i.S("status") == "declined" }

func (s *service) issueRoutes() {
	a := s.a
	a.Member("GET /app/issues", "viewer", s.desk)
	a.Member("GET /app/issues/add", "editor", func(c *ctx) error {
		rs, err := a.DB.All("SELECT id,name FROM repos WHERE workspace_id=? ORDER BY name", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("issueform", Row{"Title": "Report an issue", "Repos": rs, "R": Row{"repo_id": c.F("repo")}})
	})
	a.Member("POST /app/issues", "editor", func(c *ctx) error {
		repo, err := repoOf(a.DB, c.WSID(), Row{"n": c.F("repo_id")}.I("n"))
		var id int64
		if err == nil {
			err = s.tx(func(db store, later func(func())) (err error) {
				id, _, err = s.file(db, later, repo, arrival{title: c.F("title"), body: c.F("body"), source: "desk", user: c.UID(), reporter: ""})
				return err
			})
		}
		if asUser(err) {
			rs, _ := a.DB.All("SELECT id,name FROM repos WHERE workspace_id=? ORDER BY name", c.WSID())
			c.W.WriteHeader(422)
			return c.Render("issueform", Row{"Title": "Report an issue", "Repos": rs, "R": Row{"repo_id": c.F("repo_id"), "title": c.F("title"), "body": c.F("body")}, "Bad": err.Error()})
		} else if err != nil {
			return err
		}
		s.auto(id)
		return c.Go(issueHref(id), "")
	})
	a.Member("GET /app/issues/{id}", "viewer", s.issuePage)
	a.Member("POST /app/issues/{id}/edit", "editor", func(c *ctx) error {
		return s.change(c, "Saved.", func(db store, later func(func()), i Row) error {
			if closed(i) {
				return userErr("This issue is closed.")
			}
			if i.S("ext_id") != "" {
				return userErr("The text comes from the Git host. Change it there.")
			}
			t, b := patch.Clean(patch.Mask(c.F("title")), 200), patch.CleanText(patch.Mask(c.F("body")), 20000)
			if t == "" {
				return userErr("Write a title.")
			}
			if t == i.S("title") && b == i.S("body") {
				return nil
			}
			return s.reword(db, later, i, c.UID(), t, b, "")
		})
	})
	a.Member("POST /app/issues/{id}/note", "editor", func(c *ctx) error {
		return s.change(c, "", func(db store, later func(func()), i Row) error {
			return s.remark(db, later, i, c.UID(), c.F("text"), c.F("kind") == "answer")
		})
	})
	a.Member("POST /app/issues/{id}/ask", "editor", func(c *ctx) error {
		var mailTo, link string
		text := patch.CleanText(c.F("text"), 4000)
		err := s.change(c, "The question is written down.", func(db store, later func(func()), i Row) error {
			if closed(i) || !contains([]string{"triage", "ready", "asked"}, i.S("status")) {
				return userErr("Ask before a worker has begun. Stop the attempt first.")
			}
			if text == "" {
				return userErr("Write the question.")
			}
			if i.S("email") != "" && i.S("token") != "" {
				mailTo, link = i.S("email"), a.Cfg.BaseURL+"/report/seen/"+i.S("token")
			}
			if err := note(db, i.I("id"), c.UID(), "question", text, s.now()); err != nil {
				return err
			}
			return s.touch(db, later, i, "asked")
		})
		if err == nil && mailTo != "" {
			a.MailPrivate(mailTo, "A question about your report", text+"\n\nAnswer here: "+link)
		}
		return err
	})
	a.Member("POST /app/issues/{id}/accept", "editor", func(c *ctx) error {
		return s.change(c, "Accepted. Choose who should solve it.", func(db store, later func(func()), i Row) error {
			if !contains([]string{"triage", "asked"}, i.S("status")) {
				return userErr("This issue is already past the triage.")
			}
			if err := note(db, i.I("id"), c.UID(), "accepted", "", s.now()); err != nil {
				return err
			}
			return s.touch(db, later, i, "ready")
		})
	})
	a.Member("POST /app/issues/{id}/decline", "editor", func(c *ctx) error {
		return s.change(c, "Closed.", func(db store, later func(func()), i Row) error {
			if closed(i) {
				return userErr("This issue is already closed.")
			}
			if db.Int("SELECT COUNT(*) FROM attempts WHERE issue_id=? AND status='pushing'", i.I("id")) > 0 {
				return userErr("A worker is pushing the branch right now. Try again in a moment.")
			}
			why, dup := patch.CleanText(c.F("why"), 1000), Row{"n": strings.TrimPrefix(c.F("dup_of"), "#")}.I("n")
			if dup > 0 {
				o, err := db.One("SELECT * FROM issues WHERE id=? AND repo_id=?", dup, i.I("repo_id"))
				if err != nil {
					return err
				}
				if o == nil || dup == i.I("id") || o.I("dup_of") > 0 {
					return userErr("There is no other issue with this number in this repository, or it is a duplicate itself.")
				}
				if _, err := db.Run("UPDATE issues SET dup_of=? WHERE dup_of=?", dup, i.I("id")); err != nil {
					return err
				}
				why = strings.TrimSpace(fmt.Sprintf("The same as number %d. ", dup) + why)
			} else if why == "" {
				return userErr("Write down why. The reporter can read it.")
			}
			if _, err := db.Run("UPDATE issues SET dup_of=? WHERE id=?", dup, i.I("id")); err != nil {
				return err
			}
			if err := s.withdraw(db, i.I("id"), "The issue was closed."); err != nil {
				return err
			}
			if err := note(db, i.I("id"), c.UID(), "declined", why, s.now()); err != nil {
				return err
			}
			return s.touch(db, later, i, "declined")
		})
	})
	a.Member("POST /app/issues/{id}/done", "editor", func(c *ctx) error {
		return s.change(c, "Solved.", func(db store, later func(func()), i Row) error {
			if closed(i) {
				return userErr("This issue is already closed.")
			}
			if db.Int("SELECT COUNT(*) FROM attempts WHERE issue_id=? AND status='pushing'", i.I("id")) > 0 {
				return userErr("A worker is pushing the branch right now. Try again in a moment.")
			}
			if _, err := db.Run("UPDATE attempts SET status='merged' WHERE issue_id=? AND status='pushed'", i.I("id")); err != nil {
				return err
			}
			return s.finish(db, later, i, c.UID(), patch.CleanText(c.F("why"), 1000))
		})
	})
	a.Member("POST /app/issues/{id}/reopen", "editor", func(c *ctx) error {
		return s.change(c, "It is back on the desk.", func(db store, later func(func()), i Row) error {
			if !closed(i) && i.S("status") != "pushed" {
				return userErr("This issue is open.")
			}
			return s.reopen(db, later, i, c.UID(), patch.CleanText(c.F("why"), 1000))
		})
	})
	a.Member("POST /app/issues/{id}/delete", "manager", func(c *ctx) error {
		id := c.ID("id")
		if err := s.tx(func(db store, later func(func())) error {
			i, err := issueOf(db, c.WSID(), id)
			if err != nil {
				return err
			}
			if db.Int("SELECT COUNT(*) FROM attempts WHERE issue_id=? AND status IN ('running','pushing')", id) > 0 {
				return userErr("Stop the attempt first.")
			}
			if _, err := db.Run("UPDATE issues SET dup_of=0 WHERE dup_of=?", id); err != nil {
				return err
			}
			_, err = db.Run("DELETE FROM issues WHERE id=?", id)
			later(func() { s.moved(i.I("workspace_id"), id) })
			return err
		}); err != nil {
			return err
		}
		c.Audit("issue.delete", fmt.Sprint(id))
		return c.Go("/app/issues", "Deleted.")
	})
}

// reword stores a new text of an issue. Attempts that rest on the old one are marked by its number.
func (s *service) reword(db store, later func(func()), i Row, uid int64, title, body, at string) error {
	if _, err := db.Run("UPDATE issues SET title=?,body=?,rev=rev+1,ext_at=CASE WHEN ?<>'' THEN ? ELSE ext_at END WHERE id=?", title, body, at, at, i.I("id")); err != nil {
		return err
	}
	if err := note(db, i.I("id"), uid, "changed", "Before: "+i.S("title"), s.now()); err != nil {
		return err
	}
	if err := s.judge(db, i.I("id")); err != nil {
		return err
	}
	return s.touch(db, later, i, i.S("status"))
}

// remark adds a note of the team, or an answer of the reporter.
func (s *service) remark(db store, later func(func()), i Row, uid int64, text string, answer bool) error {
	text = patch.CleanText(patch.Mask(text), 6000)
	if text == "" {
		return userErr("Write something first.")
	}
	if db.Int("SELECT COUNT(*) FROM notes WHERE issue_id=?", i.I("id")) >= 1000 {
		return userErr("This issue has too many notes.")
	}
	if !answer {
		later(func() { s.moved(i.I("workspace_id"), i.I("id")) })
		return note(db, i.I("id"), uid, "note", text, s.now())
	}
	if closed(i) {
		return userErr("This issue is closed.")
	}
	if err := note(db, i.I("id"), uid, "answer", text, s.now()); err != nil {
		return err
	}
	if _, err := db.Run("UPDATE issues SET rev=rev+1 WHERE id=?", i.I("id")); err != nil {
		return err
	}
	if err := s.judge(db, i.I("id")); err != nil {
		return err
	}
	st := i.S("status")
	if st == "asked" {
		st = "triage"
	}
	return s.touch(db, later, i, st)
}

var boardNames = [][2]string{{"triage", "To look at"}, {"asked", "Asked back"}, {"ready", "Ready"}, {"working", "In the works"}, {"review", "To review"}, {"pushed", "Handed over"}}

// Lane is a column of the desk.
type Lane struct {
	Key, Name string
	N         int64
	Rows      []Row
}

func (s *service) desk(c *ctx) error {
	w, args := "i.workspace_id=?", []any{c.WSID()}
	if n := (Row{"n": c.F("repo")}).I("n"); n > 0 {
		w, args = w+" AND i.repo_id=?", append(args, n)
	}
	if a := c.F("area"); a != "" {
		w, args = w+" AND i.area=?", append(args, a)
	}
	switch c.F("fit") {
	case "yes":
		w += " AND i.fit=1"
	case "no":
		w += " AND i.fit=0"
	}
	if q := c.F("q"); q != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
		w, args = w+` AND (i.title LIKE ? ESCAPE '\' OR i.body LIKE ? ESCAPE '\' OR CAST(i.id AS TEXT)=?)`, append(args, like, like, strings.TrimPrefix(q, "#"))
	}
	from := " FROM issues i JOIN repos r ON r.id=i.repo_id WHERE " + w
	cols := "SELECT i.id,i.title,i.kind,i.area,i.size,i.fit,i.urgent,i.status,i.missing,i.twins,i.source,i.created_at,i.touched_at,i.reopened,i.dup_of,r.name AS repo,(SELECT COUNT(*) FROM attempts t WHERE t.issue_id=i.id) AS tries,(SELECT t.id FROM attempts t WHERE t.issue_id=i.id ORDER BY t.id DESC LIMIT 1) AS last_id,(SELECT t.status FROM attempts t WHERE t.issue_id=i.id ORDER BY t.id DESC LIMIT 1) AS last,(SELECT p.title FROM steps p JOIN attempts t ON t.id=p.attempt_id WHERE t.issue_id=i.id AND t.status='running' ORDER BY p.id DESC LIMIT 1) AS now"
	repos, err := s.a.DB.All("SELECT id,name,areas FROM repos WHERE workspace_id=? ORDER BY name", c.WSID())
	if err != nil {
		return err
	}
	areas := []string{}
	for _, r := range repos {
		as, _ := triage.ParseAreas(r.S("areas"))
		for _, x := range as {
			if !contains(areas, x.Name) {
				areas = append(areas, x.Name)
			}
		}
	}
	slices.Sort(areas)
	d := Row{"Title": "Desk", "Repos": repos, "Areas": areas, "Repo": c.F("repo"), "Area": c.F("area"), "Fit": c.F("fit"), "Q": c.F("q"), "Filtered": len(args) > 1 || c.F("fit") != "", "Show": c.F("show")}
	keep := c.R.URL.Query()
	keep.Del("page")
	keep.Del("show")
	d["Keep"] = keep.Encode()
	if c.F("show") == "closed" {
		pg := max(1, Row{"n": c.F("page")}.I("n"))
		rs, err := s.a.DB.All(cols+from+" AND i.status IN ('done','declined') ORDER BY i.closed_at DESC,i.id DESC LIMIT 41 OFFSET ?", append(args, (pg-1)*40)...)
		if err != nil {
			return err
		}
		d["More"], d["Page"], d["PageN"] = len(rs) > 40, pg, int(pg)
		d["Rows"] = rs[:min(len(rs), 40)]
		return c.Render("desk", d)
	}
	lanes := []Lane{}
	total := int64(0)
	for _, b := range boardNames {
		l := Lane{Key: b[0], Name: b[1]}
		l.N = s.a.DB.Int("SELECT COUNT(*)"+from+" AND i.status=?", append(slices.Clone(args), b[0])...)
		if l.Rows, err = s.a.DB.All(cols+from+" AND i.status=? ORDER BY i.urgent DESC,i.touched_at DESC,i.id DESC LIMIT 60", append(slices.Clone(args), b[0])...); err != nil {
			return err
		}
		total += l.N
		lanes = append(lanes, l)
	}
	d["Lanes"], d["Total"] = lanes, total
	return c.Render("desk", d)
}

func (s *service) issuePage(c *ctx) error {
	a := s.a
	i, err := issueOf(a.DB, c.WSID(), c.ID("id"))
	if err != nil {
		return err
	}
	repo, err := repoOf(a.DB, c.WSID(), i.I("repo_id"))
	if err != nil {
		return err
	}
	ts, err := a.DB.All("SELECT id,n,solver,user_id,status,gates,files,adds,dels,cost,requests,created_at,started_at,ended_at,note,reason FROM attempts WHERE issue_id=? ORDER BY n DESC", i.I("id"))
	if err != nil {
		return err
	}
	ns, err := a.DB.All("SELECT * FROM notes WHERE issue_id=? ORDER BY id LIMIT 1000", i.I("id"))
	if err != nil {
		return err
	}
	qs, err := a.DB.All("SELECT * FROM questions WHERE workspace_id=? ORDER BY title LIMIT 100", c.WSID())
	if err != nil {
		return err
	}
	missing := unjs[[]string](i.S("missing"))
	ask := ""
	for _, q := range qs {
		if contains(missing, q.S("about")) {
			ask += q.S("text") + "\n"
		}
	}
	who, err := s.solvers(c.WSID(), repo.S("name"))
	if err != nil {
		return err
	}
	people, err := a.DB.All("SELECT u.id,u.name FROM members m JOIN users u ON u.id=m.user_id AND u.status='active' WHERE m.workspace_id=? AND m.role<>'viewer' ORDER BY u.name", c.WSID())
	if err != nil {
		return err
	}
	dups, err := a.DB.All("SELECT id,title FROM issues WHERE dup_of=? ORDER BY id LIMIT 50", i.I("id"))
	if err != nil {
		return err
	}
	tw := unjs[[]Twin](i.S("twins"))
	for k := range tw { // the state may have changed since
		if o, _ := a.DB.One("SELECT title,status FROM issues WHERE id=? AND repo_id=?", tw[k].ID, i.I("repo_id")); o != nil {
			tw[k].Title, tw[k].Status = o.S("title"), o.S("status")
		} else {
			tw[k].ID = 0
		}
	}
	tw = slices.DeleteFunc(tw, func(t Twin) bool { return t.ID == 0 })
	return c.Render("issue", Row{"Title": fmt.Sprintf("%d. %s", i.I("id"), i.S("title")), "It": i, "Repo": repo, "Coins": coins, "Attempts": ts, "Notes": ns, "Reasons": unjs[[]triage.Reason](i.S("reasons")), "Missing": missing, "Files": unjs[[]string](i.S("files")), "Twins": tw, "Dups": dups, "Questions": qs, "Ask": strings.TrimSpace(ask), "Who": who, "People": people, "Names": s.names(c.WSID()), "Model": s.model(c.WSID()).Ready(), "Closed": closed(i)})
}

// reportRoutes is the form for people without an account.
func (s *service) reportRoutes() {
	a := s.a
	find := func(c *ctx) (Row, error) {
		if len(c.R.PathValue("token")) < 8 {
			return nil, platform.ErrNotFound
		}
		return got(a.DB.One("SELECT r.*,w.name AS team FROM repos r JOIN workspaces w ON w.id=r.workspace_id AND w.status='active' WHERE r.form_token=?", c.R.PathValue("token")))
	}
	page := func(c *ctx, r Row, d Row) error {
		c.W.Header().Set("Referrer-Policy", "no-referrer")
		c.W.Header().Set("X-Robots-Tag", "noindex")
		d["Title"], d["Repo"], d["Team"], d["Token"] = "Report a problem", r.S("name"), r.S("team"), c.R.PathValue("token")
		return c.Render("report", d)
	}
	a.Public("GET /report/{token}", func(c *ctx) error {
		r, err := find(c)
		if err != nil {
			return err
		}
		return page(c, r, Row{"V": Row{}})
	})
	a.Public("POST /report/{token}", func(c *ctx) error {
		r, err := find(c)
		if err != nil {
			return err
		}
		v := Row{"title": c.F("title"), "steps": c.F("steps"), "want": c.F("want"), "version": c.F("version"), "name": c.F("name"), "email": c.F("email")}
		bad := func(m string) error {
			c.W.WriteHeader(422)
			return page(c, r, Row{"V": v, "Bad": m})
		}
		if c.F("website") != "" { // a field nobody sees
			return c.Go("/report/"+c.R.PathValue("token"), "Thank you.")
		}
		if !a.Allow("report:"+c.IP(), 10, time.Hour) || !a.Allow("report-repo:"+r.S("id"), 200, time.Hour) {
			c.W.WriteHeader(http.StatusTooManyRequests)
			return page(c, r, Row{"V": v, "Bad": "Too many reports at the moment. Please try again later."})
		}
		if v.S("title") == "" || v.S("steps") == "" {
			return bad("Please write what is wrong and what you did.")
		}
		if e := v.S("email"); e != "" {
			m, err := mail.ParseAddress(e)
			if err != nil || m.Address != e || len(e) > 200 {
				return bad("This is not a mail address.")
			}
		}
		body := "What I did:\n" + v.S("steps")
		if v.S("want") != "" {
			body += "\n\nWhat I expected:\n" + v.S("want")
		}
		if v.S("version") != "" {
			body += "\n\nVersion or device: " + v.S("version")
		}
		var id int64
		var tok string
		if err := s.tx(func(db store, later func(func())) (err error) {
			id, tok, err = s.file(db, later, r, arrival{title: v.S("title"), body: body, source: "form", reporter: v.S("name"), email: v.S("email")})
			return err
		}); err != nil {
			if asUser(err) {
				return bad(err.Error())
			}
			return err
		}
		if e := v.S("email"); e != "" {
			a.MailPrivate(e, "Your report has arrived", "Thank you for your report. You can follow it and answer questions here:\n"+a.Cfg.BaseURL+"/report/seen/"+tok)
		}
		s.auto(id)
		return c.Go("/report/seen/"+tok, "Thank you. Keep this address to see what happens.")
	})
	seen := func(c *ctx) (Row, error) {
		return got(a.DB.One("SELECT i.*,r.name AS repo,w.name AS team FROM issues i JOIN repos r ON r.id=i.repo_id JOIN workspaces w ON w.id=i.workspace_id AND w.status='active' WHERE i.token=? AND i.token<>''", c.R.PathValue("token")))
	}
	a.Public("GET /report/seen/{token}", func(c *ctx) error {
		i, err := seen(c)
		if err != nil {
			return err
		}
		ns, err := a.DB.All("SELECT kind,body,created_at FROM notes WHERE issue_id=? AND kind IN ('question','answer','declined','done','reopened') ORDER BY id LIMIT 200", i.I("id"))
		if err != nil {
			return err
		}
		c.W.Header().Set("Referrer-Policy", "no-referrer")
		c.W.Header().Set("X-Robots-Tag", "noindex")
		return c.Render("seen", Row{"Title": i.S("title"), "Issue": i, "Notes": ns, "Token": c.R.PathValue("token"), "Closed": closed(i)})
	})
	a.Public("POST /report/seen/{token}", func(c *ctx) error {
		i, err := seen(c)
		if err != nil {
			return err
		}
		to := "/report/seen/" + c.R.PathValue("token")
		if !a.Allow("answer:"+i.S("id"), 20, time.Hour) {
			return c.Fail(to, "Too many answers at the moment. Please try again later.")
		}
		err = s.tx(func(db store, later func(func())) error { return s.remark(db, later, i, 0, c.F("text"), true) })
		if asUser(err) {
			return c.Fail(to, err.Error())
		} else if err != nil {
			return err
		}
		if i.S("status") == "asked" {
			a.NotifyWorkspace(i.I("workspace_id"), "editor", fmt.Sprintf("The reporter of number %d has answered", i.I("id")), issueHref(i.I("id")))
		}
		return c.Go(to, "Thank you. Your answer has arrived.")
	})
}
