package app

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/platform"
	"github.com/imranbru99/openhands-alternative-source-code/internal/triage"
	"github.com/imranbru99/openhands-alternative-source-code/internal/wire"
)

// Offer is what a worker does for one repository.
type Offer = wire.Offer

// Worker is a program on a machine of the team.
type Worker struct {
	Row
	Offers []Offer
	Fresh  bool
}

func (w Worker) offer(repo string) *Offer {
	for k := range w.Offers {
		if strings.EqualFold(w.Offers[k].Repo, repo) {
			return &w.Offers[k]
		}
	}
	return nil
}

// offers are the active workers of a workspace.
func (s *service) offers(ws int64) ([]Worker, error) {
	rs, err := s.a.DB.All("SELECT * FROM workers WHERE workspace_id=? AND status='active' ORDER BY name,id", ws)
	out := []Worker{}
	for _, r := range rs {
		out = append(out, Worker{r, unjs[[]Offer](r.S("offers")), r.I("seen_at") > s.now()-90})
	}
	return out, err
}

// solvers lists who could solve an issue of a repository, without the people.
func (s *service) solvers(ws int64, repo string) ([]string, error) {
	ws2, err := s.offers(ws)
	if err != nil {
		return nil, err
	}
	out := []string{}
	add := func(x string) {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	for _, w := range ws2 {
		if o := w.offer(repo); o != nil {
			if o.Model && s.model(ws).Ready() {
				add("model")
			}
			for _, x := range o.Scripts {
				add("script:" + x)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *service) workerRoutes() {
	a := s.a
	a.Member("GET /app/workers", "viewer", func(c *ctx) error {
		ws, err := s.offers(c.WSID())
		if err != nil {
			return err
		}
		busy, err := a.DB.All("SELECT t.id,t.worker_id,t.n,t.issue_id,t.status,t.started_at,i.title,(SELECT title FROM steps p WHERE p.attempt_id=t.id ORDER BY seq DESC LIMIT 1) AS now FROM attempts t JOIN issues i ON i.id=t.issue_id WHERE t.workspace_id=? AND t.status IN ('running','pushing') ORDER BY t.id", c.WSID())
		if err != nil {
			return err
		}
		by := map[int64][]Row{}
		for _, b := range busy {
			by[b.I("worker_id")] = append(by[b.I("worker_id")], b)
		}
		done, err := a.DB.All("SELECT worker_id,COUNT(*) AS n FROM attempts WHERE workspace_id=? AND status IN ('pushed','merged') GROUP BY worker_id", c.WSID())
		if err != nil {
			return err
		}
		solved := map[int64]int64{}
		for _, d := range done {
			solved[d.I("worker_id")] = d.I("n")
		}
		wait, err := a.DB.All("SELECT t.id,t.n,t.solver,t.user_id,t.issue_id,t.created_at,i.title,r.name AS repo FROM attempts t JOIN issues i ON i.id=t.issue_id JOIN repos r ON r.id=t.repo_id WHERE t.workspace_id=? AND t.status='queued' ORDER BY i.urgent DESC,t.id LIMIT 100", c.WSID())
		if err != nil {
			return err
		}
		old, err := a.DB.All("SELECT id,name,seen_at FROM workers WHERE workspace_id=? AND status='revoked' ORDER BY id DESC LIMIT 20", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("workers", Row{"Title": "Workers", "Rows": ws, "Busy": by, "Solved": solved, "Wait": wait, "Old": old, "Names": s.names(c.WSID())})
	})
	a.Member("GET /app/workers/add", "manager", func(c *ctx) error {
		return c.Render("workeradd", Row{"Title": "Connect a worker"})
	})
	a.Member("POST /app/workers", "manager", func(c *ctx) error {
		name := patch.Clean(c.F("name"), 60)
		if name == "" {
			return userErr("Give the worker a name, for example that of its machine.")
		}
		tok := "sw_" + platform.Token(24)
		var id int64
		if err := s.tx(func(db store, _ func(func())) (err error) {
			if lim, ok := a.PlanOf(c.WS).Limits["workers"]; ok && lim >= 0 && db.Int("SELECT COUNT(*) FROM workers WHERE workspace_id=? AND status='active'", c.WSID()) >= lim {
				return userErr(fmt.Sprintf("Your plan includes %d workers. Upgrade to add more.", lim))
			}
			id, err = db.Insert("workers", Row{"workspace_id": c.WSID(), "name": name, "hash": platform.Hash(tok), "user_id": c.UID(), "created_at": s.now()})
			return err
		}); err != nil {
			return err
		}
		c.Audit("worker.add", name)
		repo, _ := a.DB.One("SELECT name FROM repos WHERE workspace_id=? ORDER BY id LIMIT 1", c.WSID())
		example := "team/project"
		if repo != nil {
			example = repo.S("name")
		}
		return c.Render("workeradd", Row{"Title": "Connect a worker", "Name": name, "Secret": tok, "ID": id, "Example": example, "Server": a.Cfg.BaseURL})
	})
	a.Member("POST /app/workers/{id}/revoke", "manager", func(c *ctx) error {
		w, err := got(a.DB.One("SELECT * FROM workers WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID()))
		if err != nil {
			return err
		}
		if _, err := a.DB.Run("UPDATE workers SET status='revoked',offers='[]' WHERE id=?", w.I("id")); err != nil {
			return err
		}
		ts, err := a.DB.All("SELECT id FROM attempts WHERE worker_id=? AND status IN ('running','pushing')", w.I("id"))
		if err != nil {
			return err
		}
		for _, t := range ts {
			if err := s.lost(t.I("id"), "The worker was disconnected by a manager.", true); err != nil {
				return err
			}
		}
		c.Audit("worker.revoke", w.S("name"))
		return c.Go("/app/workers", "Disconnected. Its token no longer works. Files on its machine stay there until you delete them.")
	})
}

var errStale = errors.New("stale")

// wireRoutes are the addresses a worker talks to. They have their own tokens; keys of the API do not work here.
func (s *service) wireRoutes() {
	on := func(name string, most int64, fn func(w Row, body []byte) (any, error)) {
		s.a.Mux.HandleFunc("POST /api/v1/worker/"+name, func(rw http.ResponseWriter, r *http.Request) {
			reply := func(code int, v any) {
				rw.Header().Set("Content-Type", "application/json")
				rw.Header().Set("Cache-Control", "no-store")
				rw.WriteHeader(code)
				_ = json.NewEncoder(rw).Encode(v)
			}
			tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			w, err := s.a.DB.One("SELECT k.* FROM workers k JOIN workspaces w ON w.id=k.workspace_id AND w.status='active' WHERE k.hash=? AND k.status='active'", platform.Hash(tok))
			if err != nil {
				reply(500, Row{"error": "internal error"})
				return
			}
			if w == nil || !strings.HasPrefix(tok, "sw_") {
				if !s.a.Allow("worker-auth:"+(&ctx{W: rw, R: r, App: s.a}).IP(), 60, time.Minute) {
					reply(429, Row{"error": "too many attempts"})
					return
				}
				reply(401, Row{"error": "this worker is not connected, or no longer"})
				return
			}
			if !s.a.Allow("worker:"+w.S("id"), 600, time.Minute) {
				reply(429, Row{"error": "too many requests"})
				return
			}
			var raw json.RawMessage
			if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, most)).Decode(&raw); err != nil {
				reply(400, Row{"error": "the message could not be read, or it is too large"})
				return
			}
			_, _ = s.a.DB.Run("UPDATE workers SET seen_at=? WHERE id=?", s.now(), w.I("id"))
			v, err := fn(w, raw)
			switch {
			case errors.Is(err, errStale):
				reply(409, Row{"error": "this attempt no longer belongs to you"})
			case asUser(err):
				reply(422, Row{"error": err.Error()})
			case err != nil:
				slog.Error("worker", "address", name, "err", err)
				reply(500, Row{"error": "internal error"})
			default:
				reply(200, v)
			}
		})
	}
	on("hello", 256<<10, func(w Row, b []byte) (any, error) { return s.hello(w, b) })
	on("next", 4<<10, func(w Row, _ []byte) (any, error) { return s.next(w, 0) })
	on("take", 4<<10, func(w Row, b []byte) (any, error) {
		return s.next(w, unjs[wire.Held](string(b)).Attempt)
	})
	on("steps", 3<<20, func(w Row, b []byte) (any, error) { return s.steps(w, b) })
	on("ask", 3<<20, func(w Row, b []byte) (any, error) { return s.ask(w, b) })
	on("hand", 5<<20, func(w Row, b []byte) (any, error) { return s.hand(w, b) })
	on("fail", 64<<10, func(w Row, b []byte) (any, error) {
		x := unjs[wire.Fail](string(b))
		return wire.Go{}, s.tx(func(db store, later func(func())) error {
			t, err := s.held(db, w, x.Held, "running")
			if err != nil {
				return err
			}
			return s.close(db, later, t, "failed", patch.Output(x.Why))
		})
	})
	on("pushed", 64<<10, func(w Row, b []byte) (any, error) { return s.pushed(w, b) })
}

func (s *service) hello(w Row, b []byte) (any, error) {
	var h wire.Hello
	if json.Unmarshal(b, &h) != nil || len(h.Offers) > 100 {
		return nil, userErr("The offer could not be read.")
	}
	out := []Offer{}
	for _, o := range h.Offers {
		if !repoForm.MatchString(o.Repo) || len(o.Checks) > 20 || len(o.Scripts) > 20 {
			return nil, userErr("The offer for a repository could not be read.")
		}
		for _, n := range slices.Concat(o.Checks, o.Scripts) {
			if !wire.GoodTool(n) {
				return nil, userErr("Names of checks and scripts use small letters, digits and “-”.")
			}
		}
		out = append(out, o)
	}
	_, err := s.a.DB.Run("UPDATE workers SET offers=?,version=? WHERE id=? AND status='active'", js(out), patch.Clean(h.Version, 40), w.I("id"))
	return Row{"name": w.S("name")}, err
}

// held loads the attempt a worker speaks about. The lease shows that it is still the same one.
func (s *service) held(db reader, w Row, h wire.Held, states ...string) (Row, error) {
	t, err := db.One("SELECT * FROM attempts WHERE id=? AND worker_id=?", h.Attempt, w.I("id"))
	if err != nil {
		return nil, err
	}
	if t == nil || t.S("lease") == "" || subtle.ConstantTimeCompare([]byte(t.S("lease")), []byte(platform.Hash(h.Lease))) != 1 || !slices.Contains(states, t.S("status")) {
		return nil, errStale
	}
	return t, nil
}

func leaseFor(s *service, t Row) int64 {
	if t.S("solver") == "person" && t.S("status") != "approved" {
		return s.now() + 24*3600
	}
	return s.now() + s.lease
}

// next gives a worker one piece of work, or nothing. take is the number of an attempt that a person wants to do.
func (s *service) next(w Row, take int64) (any, error) {
	var job *wire.Job
	err := s.tx(func(db store, later func(func())) error {
		w, err := db.One("SELECT * FROM workers WHERE id=? AND status='active'", w.I("id"))
		if err != nil {
			return err
		}
		if w == nil {
			return errStale
		}
		// one piece of work at a time; an older one that is still held has to end or run out first
		if db.Int("SELECT COUNT(*) FROM attempts WHERE worker_id=? AND status IN ('running','pushing') AND lease_until>=? AND (status='pushing' OR solver<>'person')", w.I("id"), s.now()) > 0 && take == 0 {
			return nil
		}
		me := Worker{Row: w, Offers: unjs[[]Offer](w.S("offers"))}
		q, args := "SELECT t.* FROM attempts t WHERE t.status='approved' AND t.worker_id=? ORDER BY t.reviewed_at LIMIT 1", []any{w.I("id")}
		if take > 0 {
			q, args = "SELECT t.* FROM attempts t WHERE t.id=? AND t.workspace_id=? AND t.status='queued' AND t.solver='person'", []any{take, w.I("workspace_id")}
		}
		t, err := db.One(q, args...)
		if err != nil {
			return err
		}
		if t == nil && take > 0 {
			return userErr("There is no attempt with this number that waits for a person.")
		}
		if t == nil {
			ts, err := db.All("SELECT t.*,r.name AS repo FROM attempts t JOIN repos r ON r.id=t.repo_id JOIN issues i ON i.id=t.issue_id WHERE t.workspace_id=? AND t.status='queued' AND t.solver<>'person' ORDER BY i.urgent DESC,t.id LIMIT 500", w.I("workspace_id"))
			if err != nil {
				return err
			}
			for _, x := range ts {
				o := me.offer(x.S("repo"))
				if o == nil {
					continue
				}
				if n, ok := strings.CutPrefix(x.S("solver"), "script:"); ok && slices.Contains(o.Scripts, n) || x.S("solver") == "model" && o.Model {
					t = x
					break
				}
			}
		}
		if t == nil {
			return nil
		}
		repo, err := db.One("SELECT * FROM repos WHERE id=?", t.I("repo_id"))
		if err != nil {
			return err
		}
		if me.offer(repo.S("name")) == nil {
			if take > 0 {
				return userErr("This worker does not offer “" + repo.S("name") + "”.")
			}
			return nil
		}
		i, err := db.One("SELECT * FROM issues WHERE id=?", t.I("issue_id"))
		if err != nil {
			return err
		}
		text := ""
		if t.S("status") == "approved" {
			text = markdown(db, t)
		}
		lease := platform.Token(24)
		j := wire.Job{Attempt: t.I("id"), Lease: lease, Repo: me.offer(repo.S("name")).Repo, Base: repo.S("base"), Branch: t.S("branch"), Solver: t.S("solver"), Requests: int(repo.I("max_requests")), Protected: triage.Tidy(repo.S("protected")), Tests: rulesOf(repo, i).Tests, Subject: subject(i.I("id"), i.S("title")), Text: s.commitText(i)}
		if len(j.Tests) == 0 {
			j.Tests = patch.TestFiles
		}
		if t.S("status") == "approved" {
			j.Do, j.Head, j.Sum, j.Text = "push", t.S("head"), sum(t.S("patch")), text
			_, err = db.Run("UPDATE attempts SET status='pushing',lease=?,lease_until=? WHERE id=?", platform.Hash(lease), leaseFor(s, t), t.I("id"))
		} else {
			j.Do = "solve"
			j.Issue = wire.Issue{ID: i.I("id"), Title: i.S("title"), Body: i.S("body"), Kind: i.S("kind"), Area: i.S("area"), Files: unjs[[]string](i.S("files")), Guide: repo.S("guide")}
			ns, err := db.All("SELECT body FROM notes WHERE issue_id=? AND kind='answer' ORDER BY id DESC LIMIT 10", i.I("id"))
			if err != nil {
				return err
			}
			for _, n := range ns {
				j.Issue.Answers = append([]string{n.S("body")}, j.Issue.Answers...)
			}
			es, err := db.All("SELECT n,note FROM attempts WHERE issue_id=? AND status='sent_back' ORDER BY n DESC LIMIT 5", i.I("id"))
			if err != nil {
				return err
			}
			for _, e := range es {
				j.Issue.Earlier = append(j.Issue.Earlier, fmt.Sprintf("Attempt %d: %s", e.I("n"), e.S("note")))
			}
			if _, err := db.Run("UPDATE attempts SET status='running',worker_id=?,lease=?,lease_until=?,started_at=?,issue_rev=? WHERE id=?", w.I("id"), platform.Hash(lease), leaseFor(s, t), s.now(), i.I("rev"), t.I("id")); err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
		job = &j
		return s.settle(db, later, t.I("issue_id"))
	})
	if err != nil {
		return nil, err
	}
	if job == nil {
		return wire.Job{}, nil
	}
	return job, nil
}

func (s *service) steps(w Row, b []byte) (any, error) {
	var r wire.Report
	if json.Unmarshal(b, &r) != nil || len(r.Steps) > 100 {
		return nil, userErr("The report could not be read.")
	}
	t, err := s.held(s.a.DB, w, r.Held, "running", "pushing")
	if err != nil {
		return nil, err
	}
	err = s.tx(func(db store, later func(func())) error {
		if t, err = s.held(db, w, r.Held, "running", "pushing"); err != nil {
			return err
		}
		if len(r.Steps) > 0 && db.Int("SELECT COUNT(*) FROM steps WHERE attempt_id=?", t.I("id"))+int64(len(r.Steps)) > wire.MostSteps+20 {
			return userErr("The attempt has too many steps.")
		}
		for _, x := range r.Steps {
			if x.Seq < 1 || x.Seq > 10000 || !contains([]string{"git", "read", "write", "check", "ask", "note"}, x.Kind) {
				return userErr("A step could not be read.")
			}
			if _, err := db.Run("INSERT OR IGNORE INTO steps(attempt_id,seq,kind,title,detail,output,exit,ms,created_at) VALUES(?,?,?,?,?,?,?,?,?)", t.I("id"), x.Seq, x.Kind, patch.Clean(patch.Mask(x.Title), 200), patch.CleanText(patch.Mask(x.Detail), 4000), patch.CleanText(patch.Mask(patch.Output(x.Output)), wire.MostOutput), x.Exit, max(0, x.Millis), s.now()); err != nil {
				return err
			}
		}
		if t.S("status") == "pushing" || t.S("solver") != "person" {
			_, err = db.Run("UPDATE attempts SET lease_until=? WHERE id=?", s.now()+s.lease, t.I("id"))
		}
		if len(r.Steps) > 0 {
			later(func() {
				s.a.Hub.Publish(fmt.Sprintf("ws:%d", t.I("workspace_id")), "step", Row{"attempt": t.I("id"), "issue": t.I("issue_id"), "title": patch.Clean(patch.Mask(r.Steps[len(r.Steps)-1].Title), 200)})
			})
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return wire.Go{Go: true}, nil
}

// hand takes the result. A second message about the same attempt changes nothing.
func (s *service) hand(w Row, b []byte) (any, error) {
	var h wire.Hand
	if json.Unmarshal(b, &h) != nil {
		return nil, userErr("The result could not be read.")
	}
	if len(h.Patch) > wire.MostPatch || strings.Contains(h.Patch, "\x00") {
		return nil, userErr("The change is too large to be handed in.")
	}
	if !wire.GoodSum(h.Base) || !wire.GoodSum(h.Head) || len(h.Before) > 20 || len(h.After) > 20 {
		return nil, userErr("The result could not be read.")
	}
	if fs, err := patch.Parse(h.Patch); err != nil || len(fs) > 2000 {
		return nil, userErr("The change could not be read as a Git patch, or it has too many files.")
	}
	tidy := func(rs []patch.Result) []patch.Result {
		out := []patch.Result{}
		for _, r := range rs {
			r.Name, r.Tail, r.Millis = patch.Clean(r.Name, 40), patch.CleanText(patch.Mask(patch.Output(r.Tail)), 4000), max(0, r.Millis)
			r.Failed = r.Failed[:min(len(r.Failed), 100)]
			for k := range r.Failed {
				r.Failed[k] = patch.Clean(patch.Mask(r.Failed[k]), 160)
			}
			out = append(out, r)
		}
		return out
	}
	h.Before, h.After = tidy(h.Before), tidy(h.After)
	state := ""
	err := s.tx(func(db store, later func(func())) error {
		old, err := db.One("SELECT * FROM attempts WHERE id=? AND worker_id=?", h.Attempt, w.I("id"))
		if err != nil {
			return err
		}
		if old != nil && old.S("head") == h.Head && old.S("patch") == h.Patch && old.S("status") != "running" {
			state = old.S("status") // the first answer did not arrive
			return nil
		}
		t, err := s.held(db, w, h.Held, "running")
		if err != nil {
			return err
		}
		repo, err := db.One("SELECT * FROM repos WHERE id=?", t.I("repo_id"))
		if err != nil {
			return err
		}
		i, err := db.One("SELECT * FROM issues WHERE id=?", t.I("issue_id"))
		if err != nil {
			return err
		}
		fs, _ := patch.Parse(h.Patch)
		gs := patch.Check(fs, rulesOf(repo, i), h.Before, h.After)
		state = "review"
		if patch.Stopped(gs) {
			state = "stopped"
		}
		adds, dels := 0, 0
		for _, f := range fs {
			adds, dels = adds+f.Adds, dels+f.Dels
		}
		x := func(v string) string { return patch.CleanText(patch.Mask(v), 3000) }
		if _, err := db.Run("UPDATE attempts SET status=?,base=?,head=?,patch=?,files=?,adds=?,dels=?,cause=?,change=?,look=?,before=?,after=?,gates=?,ended_at=?,lease='' WHERE id=?", state, h.Base, h.Head, h.Patch, len(fs), adds, dels, x(h.Cause), x(h.Change), x(h.Look), js(h.Before), js(h.After), js(gs), s.now(), t.I("id")); err != nil {
			return err
		}
		later(func() {
			msg := fmt.Sprintf("Number %d has a change to review", i.I("id"))
			if state == "stopped" {
				msg = fmt.Sprintf("A gate has stopped the attempt on number %d", i.I("id"))
			}
			s.a.NotifyWorkspace(t.I("workspace_id"), "editor", msg, attemptHref(t.I("id")))
		})
		return s.settle(db, later, t.I("issue_id"))
	})
	return Row{"state": state}, err
}

func (s *service) pushed(w Row, b []byte) (any, error) {
	var p wire.Pushed
	if json.Unmarshal(b, &p) != nil {
		return nil, userErr("The message could not be read.")
	}
	return wire.Go{}, s.tx(func(db store, later func(func())) error {
		t, err := s.held(db, w, p.Held, "pushing")
		if errors.Is(err, errStale) && db.Int("SELECT COUNT(*) FROM attempts WHERE id=? AND worker_id=? AND status IN ('pushed','merged')", p.Attempt, w.I("id")) > 0 {
			return nil
		}
		if err != nil {
			return err
		}
		if p.Error != "" {
			// back to the review, so that a failing push is not repeated for ever
			if _, err := db.Run("UPDATE attempts SET status='review',reviewer=0,reviewed_at=0,lease='',say=? WHERE id=?", "The push did not work: "+patch.CleanText(patch.Mask(patch.Output(p.Error)), 1500), t.I("id")); err != nil {
				return err
			}
			later(func() {
				s.a.NotifyWorkspace(t.I("workspace_id"), "editor", fmt.Sprintf("The branch for number %d could not be pushed", t.I("issue_id")), attemptHref(t.I("id")))
			})
			return s.settle(db, later, t.I("issue_id"))
		}
		repo, err := db.One("SELECT * FROM repos WHERE id=?", t.I("repo_id"))
		if err != nil {
			return err
		}
		link := ""
		if web := repo.S("web"); web != "" && strings.HasPrefix(p.URL, web+"/") && len(p.URL) < 500 && !strings.ContainsAny(p.URL, " \t\r\n\"'<>\\") {
			link = p.URL
		}
		if _, err := db.Run("UPDATE attempts SET status='pushed',lease='',url=?,say='' WHERE id=?", link, t.I("id")); err != nil {
			return err
		}
		if err := note(db, t.I("issue_id"), t.I("reviewer"), "pushed", t.S("branch"), s.now()); err != nil {
			return err
		}
		return s.settle(db, later, t.I("issue_id"))
	})
}
