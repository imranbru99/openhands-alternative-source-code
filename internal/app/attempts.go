package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/triage"
)

// Causes are the reasons for sending an attempt back.
var Causes = [][2]string{{"wrong", "It does not solve the problem"}, {"unrelated", "It changes things that have nothing to do with it"}, {"no-test", "A test is missing"}, {"too-large", "It is too large"}, {"style", "It does not fit to the rest of the code"}, {"other", "Something else"}}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// queue creates an attempt. solver is "model", "person" or "script:" with a name.
func (s *service) queue(ws, issue int64, solver string, person, by int64) (int64, error) {
	if !strings.HasPrefix(solver, "script:") && solver != "model" && solver != "person" {
		return 0, userErr("Choose who should solve it.")
	}
	if solver == "model" && !s.model(ws).Ready() {
		return 0, userErr("No language model is connected. Connect one in the settings, or choose a script or a person.")
	}
	i, err := issueOf(s.a.DB, ws, issue)
	if err != nil {
		return 0, err
	}
	who, err := s.solvers(ws, i.S("repo"))
	if err != nil {
		return 0, err
	}
	if solver != "person" && !contains(who, solver) {
		return 0, userErr("No active worker offers this for “" + i.S("repo") + "”.")
	}
	if err := s.a.Spend(ws, "attempts", 1); err != nil {
		return 0, err
	}
	var id int64
	err = s.tx(func(db store, later func(func())) (err error) {
		id, err = s.enqueue(db, later, ws, issue, solver, person, by)
		return err
	})
	if err != nil {
		s.a.Meter(ws, "attempts", -1)
	}
	return id, err
}

func (s *service) enqueue(db store, later func(func()), ws, issue int64, solver string, person, by int64) (int64, error) {
	i, err := issueOf(db, ws, issue)
	if err != nil {
		return 0, err
	}
	repo, err := repoOf(db, ws, i.I("repo_id"))
	if err != nil {
		return 0, err
	}
	if closed(i) {
		return 0, userErr("This issue is closed.")
	}
	if db.Int("SELECT COUNT(*) FROM attempts WHERE issue_id=? AND status IN ('approved','pushing','pushed')", issue) > 0 {
		return 0, userErr("An attempt is already approved.")
	}
	if solver == "person" {
		if db.Int("SELECT COUNT(*) FROM members m JOIN users u ON u.id=m.user_id AND u.status='active' WHERE m.workspace_id=? AND m.user_id=? AND m.role<>'viewer'", ws, person) == 0 {
			return 0, userErr("Choose a person of this workspace who may work on issues.")
		}
	} else {
		person = 0
	}
	if db.Int("SELECT COUNT(*) FROM attempts WHERE issue_id=? AND solver=? AND user_id=? AND status IN ('queued','running')", issue, solver, person) > 0 {
		return 0, userErr("This attempt is already waiting or running.")
	}
	n := db.Int("SELECT COALESCE(MAX(n),0) FROM attempts WHERE issue_id=?", issue)
	if n >= repo.I("max_attempts") {
		return 0, userErr(fmt.Sprintf("This issue has had %d attempts, the limit of this repository. A manager can raise it.", n))
	}
	id, err := db.Insert("attempts", Row{"workspace_id": ws, "issue_id": issue, "repo_id": repo.I("id"), "n": n + 1, "solver": solver, "user_id": person, "sent_by": by, "issue_rev": i.I("rev"), "branch": fmt.Sprintf("slipway/issue-%d-%d", issue, n+1), "created_at": s.now()})
	if err != nil {
		return 0, err
	}
	if contains([]string{"triage", "asked"}, i.S("status")) {
		if _, err := db.Run("UPDATE issues SET status='ready' WHERE id=?", issue); err != nil {
			return 0, err
		}
	}
	if person > 0 && person != by {
		later(func() {
			s.a.Notify(person, fmt.Sprintf("Number %d is yours: %s", issue, i.S("title")), attemptHref(id))
		})
	}
	return id, s.settle(db, later, issue)
}

// end closes an attempt that is under way.
func (s *service) end(id int64, status, why string) error {
	return s.tx(func(db store, later func(func())) error {
		t, err := db.One("SELECT * FROM attempts WHERE id=?", id)
		if err != nil || t == nil {
			return err
		}
		if !contains([]string{"queued", "running"}, t.S("status")) {
			return nil
		}
		return s.close(db, later, t, status, why)
	})
}

func (s *service) close(db store, later func(func()), t Row, status, why string) error {
	if _, err := db.Run("UPDATE attempts SET status=?,note=?,ended_at=?,lease='' WHERE id=?", status, patch.CleanText(patch.Mask(why), 2000), s.now(), t.I("id")); err != nil {
		return err
	}
	if status == "failed" || status == "lost" {
		to := t.I("sent_by")
		if to > 0 {
			later(func() {
				s.a.Notify(to, fmt.Sprintf("Attempt %d on number %d ended without a result", t.I("n"), t.I("issue_id")), attemptHref(t.I("id")))
			})
		}
	}
	return s.settle(db, later, t.I("issue_id"))
}

// lost handles a worker that is gone. The attempt starts again by itself only when that costs nothing.
func (s *service) lost(id int64, why string, now bool) error {
	return s.tx(func(db store, later func(func())) error {
		t, err := db.One("SELECT * FROM attempts WHERE id=?", id)
		if err != nil || t == nil || !now && t.I("lease_until") >= s.now() {
			return err
		}
		switch t.S("status") {
		case "pushing":
			if _, err := db.Run("UPDATE attempts SET status='approved',lease='',say=? WHERE id=?", why+" The branch may or may not have arrived. The same worker tries again.", id); err != nil {
				return err
			}
			return s.settle(db, later, t.I("issue_id"))
		case "running":
		default:
			return nil
		}
		again := t.S("solver") != "person" && t.I("requests") == 0 && db.Int("SELECT COUNT(*) FROM attempts WHERE issue_id=? AND status='lost'", t.I("issue_id")) == 0
		if again {
			why += " Another attempt is waiting."
		} else if t.I("requests") > 0 {
			why += " It had already asked the model, so it does not start again by itself."
		}
		if err := s.close(db, later, t, "lost", why); err != nil {
			return err
		}
		if again {
			if _, err := s.enqueue(db, later, t.I("workspace_id"), t.I("issue_id"), t.S("solver"), 0, t.I("sent_by")); err != nil && !asUser(err) {
				return err
			}
		}
		return nil
	})
}

// Say is a note on a finished attempt with the gates that a person has to confirm.
func gatesOf(t Row) []patch.Gate { return unjs[[]patch.Gate](t.S("gates")) }

func (s *service) attemptRoutes() {
	a := s.a
	a.Member("POST /app/issues/{id}/attempt", "editor", func(c *ctx) error {
		solver, person := c.F("solver"), int64(0)
		if solver == "person" {
			person = Row{"n": c.F("person")}.I("n")
		}
		id, err := s.queue(c.WSID(), c.ID("id"), solver, person, c.UID())
		if err != nil {
			return err
		}
		return c.Go(attemptHref(id), "")
	})
	a.Member("GET /app/attempts/{id}", "viewer", s.attemptPage)
	a.Member("GET /app/attempts/{id}/steps", "viewer", func(c *ctx) error {
		t, err := attemptOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		ps, err := a.DB.All("SELECT seq,kind,title,detail,output,exit,ms,created_at FROM steps WHERE attempt_id=? AND seq>? ORDER BY seq LIMIT 400", t.I("id"), Row{"n": c.F("after")}.I("n"))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"status": t.S("status"), "steps": ps})
	})
	a.Member("GET /app/attempts/{id}/patch", "viewer", func(c *ctx) error {
		t, err := attemptOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return sendPatch(c, t)
	})
	a.Member("GET /app/attempts/{id}/report.md", "viewer", func(c *ctx) error {
		t, err := attemptOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		c.W.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		c.W.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="attempt-%d-%d.md"`, t.I("issue_id"), t.I("n")))
		_, err = c.W.Write([]byte(markdown(a.DB, t)))
		return err
	})
	a.Member("GET /app/issues/{id}/compare", "viewer", s.comparePage)
	act := func(name, done string, fn func(c *ctx, db store, later func(func()), t Row) error) {
		a.Member("POST /app/attempts/{id}/"+name, "editor", func(c *ctx) error {
			id := c.ID("id")
			if err := s.tx(func(db store, later func(func())) error {
				t, err := attemptOf(db, c.WSID(), id)
				if err != nil {
					return err
				}
				return fn(c, db, later, t)
			}); err != nil {
				return err
			}
			if name == "approve" && a.DB.Int("SELECT COUNT(*) FROM attempts WHERE id=? AND status='stopped'", id) > 0 {
				return c.Fail(attemptHref(id), "The rules of the repository have become stricter since the attempt was handed in. A gate stops it now.")
			}
			return c.Go(attemptHref(id), done)
		})
	}
	act("stop", "Stopped.", func(c *ctx, db store, later func(func()), t Row) error {
		if !contains([]string{"queued", "running"}, t.S("status")) {
			return userErr("This attempt is not running.")
		}
		return s.close(db, later, t, "withdrawn", "Stopped by a person.")
	})
	act("approve", "Approved. The worker that has the branch pushes it now.", func(c *ctx, db store, later func(func()), t Row) error {
		_ = c.R.ParseForm()
		return s.approve(db, later, t, c.UID(), c.F("sum"), c.R.Form["seen"], c.F("text"))
	})
	act("undo", "Taken back.", func(c *ctx, db store, later func(func()), t Row) error {
		if t.S("status") != "approved" {
			return userErr("Only an approval that has not been pushed can be taken back.")
		}
		if _, err := db.Run("UPDATE attempts SET status='review',reviewer=0,reviewed_at=0,say='' WHERE id=?", t.I("id")); err != nil {
			return err
		}
		return s.settle(db, later, t.I("issue_id"))
	})
	a.Member("POST /app/attempts/{id}/back", "editor", func(c *ctx) error {
		id := c.ID("id")
		_ = c.R.ParseForm()
		var t Row
		if err := s.tx(func(db store, later func(func())) (err error) {
			if t, err = attemptOf(db, c.WSID(), id); err != nil {
				return err
			}
			return s.back(db, later, t, c.UID(), c.F("reason"), c.F("note"), c.R.Form["file"], c.F("remember"))
		}); err != nil {
			return err
		}
		if c.F("again") != "" {
			next, err := s.queue(c.WSID(), t.I("issue_id"), t.S("solver"), t.I("user_id"), c.UID())
			if asUser(err) {
				return c.Fail(issueHref(t.I("issue_id")), "Sent back, but there is no new attempt: "+err.Error())
			} else if err != nil {
				return err
			}
			return c.Go(attemptHref(next), "Sent back. The next attempt gets your note.")
		}
		return c.Go(issueHref(t.I("issue_id")), "Sent back.")
	})
}

func (s *service) approve(db store, later func(func()), t Row, uid int64, seen string, confirmed []string, text string) error {
	if t.S("status") == "stopped" {
		return userErr("A gate stops this attempt. Nobody can approve it; send it back.")
	}
	if t.S("status") != "review" {
		return userErr("This attempt is not waiting for a review any more.")
	}
	if seen != sum(t.S("patch")) {
		return userErr("The page was out of date. Look at the change again.")
	}
	repo, err := db.One("SELECT * FROM repos WHERE id=?", t.I("repo_id"))
	if err != nil {
		return err
	}
	if repo.B("second") && t.I("user_id") == uid {
		return userErr("You wrote this change. Somebody else has to approve it.")
	}
	issue, err := db.One("SELECT * FROM issues WHERE id=?", t.I("issue_id"))
	if err != nil {
		return err
	}
	// the rules may have become stricter since the attempt was handed in
	fs, err := patch.Parse(t.S("patch"))
	if err != nil {
		return userErr("The change can no longer be read.")
	}
	gs := patch.Check(fs, rulesOf(repo, issue), unjs[[]patch.Result](t.S("before")), unjs[[]patch.Result](t.S("after")))
	if patch.Stopped(gs) {
		if _, err := db.Run("UPDATE attempts SET gates=?,status='stopped' WHERE id=?", js(gs), t.I("id")); err != nil {
			return err
		}
		return s.settle(db, later, t.I("issue_id"))
	}
	for _, g := range gs {
		if g.Level == "ask" && !slices.Contains(confirmed, g.Key) {
			return userErr("Confirm this point first: " + g.Title + ".")
		}
	}
	if t.I("now_rev") != t.I("issue_rev") && !slices.Contains(confirmed, "rev") {
		return userErr("The issue has changed since the worker read it. Confirm that the change still fits.")
	}
	if db.Int("SELECT COUNT(*) FROM attempts WHERE issue_id=? AND status IN ('approved','pushing','pushed')", t.I("issue_id")) > 0 {
		return userErr("Another attempt is already approved.")
	}
	if _, err := db.Run("UPDATE attempts SET status='approved',gates=?,reviewer=?,reviewed_at=?,note=?,say='' WHERE id=?", js(gs), uid, s.now(), patch.CleanText(text, 2000), t.I("id")); err != nil {
		return err
	}
	if _, err := db.Run("UPDATE attempts SET status='passed',note='Another attempt was taken.',ended_at=?,lease='' WHERE issue_id=? AND id<>? AND status IN ('queued','running','review','stopped')", s.now(), t.I("issue_id"), t.I("id")); err != nil {
		return err
	}
	return s.settle(db, later, t.I("issue_id"))
}

func (s *service) back(db store, later func(func()), t Row, uid int64, reason, text string, files []string, remember string) error {
	if !contains([]string{"review", "stopped"}, t.S("status")) {
		return userErr("This attempt is not waiting for a review any more.")
	}
	if !slices.ContainsFunc(Causes, func(x [2]string) bool { return x[0] == reason }) {
		return userErr("Choose a reason.")
	}
	text = patch.CleanText(patch.Mask(text), 4000)
	if text == "" {
		return userErr("Write what is wrong. The next attempt gets this note.")
	}
	if _, err := db.Run("UPDATE attempts SET status='sent_back',reviewer=?,reviewed_at=?,reason=?,note=? WHERE id=?", uid, s.now(), reason, text, t.I("id")); err != nil {
		return err
	}
	if err := s.learn(db, t, uid, reason, files, patch.Clean(patch.Mask(remember), 300)); err != nil {
		return err
	}
	return s.settle(db, later, t.I("issue_id"))
}

func sendPatch(c *ctx, t Row) error {
	c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
	c.W.Header().Set("X-Content-Type-Options", "nosniff")
	c.W.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="issue-%d-%d.patch"`, t.I("issue_id"), t.I("n")))
	_, err := c.W.Write([]byte(t.S("patch")))
	return err
}

// subject is the first line of the commit. Signs that make a Git host do something are taken out of the foreign words.
func subject(issue int64, title string) string {
	t := strings.Join(strings.Fields(strings.NewReplacer("@", " ", "#", " ", "[", "(", "]", ")", "!", " ").Replace(patch.Clean(title, 90))), " ")
	return fmt.Sprintf("Issue %d: %s", issue, t)
}

func (s *service) commitText(i Row) string {
	t := "Written by a worker of Slipway and approved there by a person before it was pushed."
	if u := i.S("ext_url"); u != "" {
		t += "\n\nIssue: " + u
	}
	return t
}

// pullAddress is the page of the Git host where the pull request is opened.
func pullAddress(repo Row, branch string) string {
	w := repo.S("web")
	if w == "" {
		return ""
	}
	b, h := url.PathEscape(repo.S("base")), url.PathEscape(branch)
	switch repo.S("host") {
	case "github":
		return w + "/compare/" + b + "..." + h + "?expand=1"
	case "gitea":
		return w + "/compare/" + b + "..." + h
	case "gitlab":
		return w + "/-/merge_requests/new?" + url.Values{"merge_request[source_branch]": {branch}, "merge_request[target_branch]": {repo.S("base")}}.Encode()
	}
	return ""
}

func quote(s string) string { return "> " + strings.ReplaceAll(s, "\n", "\n> ") }

var plainMark = strings.NewReplacer("`", "'", "@", "(at)", "<", "&lt;", "[", "(", "]", ")", "!", "&#33;", "|", "&#124;", "*", "&#42;", "_", "&#95;", "#", "&#35;")

// markdown is the text for the pull request. Foreign words cannot become links, pictures or mentions in it.
func markdown(db reader, t Row) string {
	var b strings.Builder
	p := func(f string, args ...any) { fmt.Fprintf(&b, f, args...) }
	i, _ := db.One("SELECT * FROM issues WHERE id=?", t.I("issue_id"))
	p("## %s\n\n", plainMark.Replace(subject(i.I("id"), i.S("title"))))
	if u := i.S("ext_url"); u != "" {
		p("Issue: %s\n\n", u)
	}
	for _, x := range [][2]string{{"Cause", t.S("cause")}, {"What was changed", t.S("change")}, {"Where to look closely", t.S("look")}} {
		if x[1] != "" {
			p("### %s\n\n%s\n\n", x[0], quote(plainMark.Replace(x[1])))
		}
	}
	p("### Checks\n\n| Check | Before | After |\n|---|---|---|\n")
	was := map[string]patch.Result{}
	for _, r := range unjs[[]patch.Result](t.S("before")) {
		was[r.Name] = r
	}
	for _, r := range unjs[[]patch.Result](t.S("after")) {
		p("| %s | %s | %s |\n", plainMark.Replace(r.Name), state(was[r.Name], was[r.Name].Name != ""), state(r, true))
	}
	p("\n### Gates\n\n")
	for _, g := range gatesOf(t) {
		p("- %s: %s\n", map[string]string{"pass": "ok", "ask": "to be confirmed", "stop": "stopped"}[g.Level], plainMark.Replace(strings.TrimSpace(g.Title+". "+g.Detail)))
	}
	p("\n%d files, %d lines added, %d removed. Solved by %s.\n", t.I("files"), t.I("adds"), t.I("dels"), plainMark.Replace(strings.Replace(t.S("solver"), "script:", "the script ", 1)))
	return b.String()
}

func state(r patch.Result, known bool) string {
	switch {
	case !known:
		return "not run"
	case r.Exit == 0:
		return "passed"
	case r.Exit < 0:
		return "stopped"
	}
	return "failed"
}

// Pair is a check before and after.
type Pair struct {
	Name          string
	Before, After patch.Result
	Known         bool
}

func pairs(t Row) []Pair {
	was, out := unjs[[]patch.Result](t.S("before")), []Pair{}
	for _, r := range unjs[[]patch.Result](t.S("after")) {
		p := Pair{Name: r.Name, After: r}
		if k := slices.IndexFunc(was, func(x patch.Result) bool { return x.Name == r.Name }); k >= 0 {
			p.Before, p.Known = was[k], true
		}
		out = append(out, p)
	}
	return out
}

func (s *service) attemptPage(c *ctx) error {
	a := s.a
	t, err := attemptOf(a.DB, c.WSID(), c.ID("id"))
	if err != nil {
		return err
	}
	i, err := issueOf(a.DB, c.WSID(), t.I("issue_id"))
	if err != nil {
		return err
	}
	repo, err := repoOf(a.DB, c.WSID(), t.I("repo_id"))
	if err != nil {
		return err
	}
	ps, err := a.DB.All("SELECT * FROM steps WHERE attempt_id=? ORDER BY seq LIMIT 400", t.I("id"))
	if err != nil {
		return err
	}
	w, err := a.DB.One("SELECT id,name,status,seen_at FROM workers WHERE id=? AND workspace_id=?", t.I("worker_id"), c.WSID())
	if err != nil {
		return err
	}
	others, err := a.DB.All("SELECT id,n,status FROM attempts WHERE issue_id=? ORDER BY n", i.I("id"))
	if err != nil {
		return err
	}
	fs, _ := patch.Parse(t.S("patch"))
	marks := map[string]string{}
	for _, g := range gatesOf(t) {
		if g.Level != "pass" {
			for _, f := range g.Files {
				if marks[f] != "stop" {
					marks[f] = g.Level
				}
			}
		}
	}
	r := rulesOf(repo, i)
	kinds := map[string]bool{}
	for _, f := range fs {
		kinds[f.Name] = r.IsTest(f.Name)
	}
	return c.Render("attempt", Row{"Title": fmt.Sprintf("Attempt %d on number %d", t.I("n"), i.I("id")), "T": t, "Issue": i, "Repo": repo, "Coins": coins, "Steps": ps, "Worker": w, "Others": others, "Files": fs, "Marks": marks, "IsTest": kinds, "Gates": gatesOf(t), "Pairs": pairs(t), "Sum": sum(t.S("patch")), "Causes": Causes, "Names": s.names(c.WSID()), "Mine": t.I("user_id") == c.UID(), "Pull": pullAddress(repo, t.S("branch")), "Moved": t.I("now_rev") != t.I("issue_rev"), "Text": markdown(a.DB, t), "Server": a.Cfg.BaseURL})
}

// Side is one attempt in a comparison.
type Side struct {
	T     Row
	Files []patch.File
	Gates []patch.Gate
	Pairs []Pair
}

// Both is a file with its place in the two attempts.
type Both struct {
	Name        string
	Left, Right *patch.File
	Same        bool
}

func (s *service) comparePage(c *ctx) error {
	i, err := issueOf(s.a.DB, c.WSID(), c.ID("id"))
	if err != nil {
		return err
	}
	ts, err := s.a.DB.All("SELECT * FROM attempts WHERE issue_id=? AND patch<>'' ORDER BY n DESC", i.I("id"))
	if err != nil {
		return err
	}
	if len(ts) < 2 {
		return c.Fail(issueHref(i.I("id")), "There have to be two finished attempts to compare.")
	}
	pick := func(k string, other int) Row {
		n := Row{"n": c.F(k)}.I("n")
		for _, t := range ts {
			if t.I("n") == n {
				return t
			}
		}
		return ts[other]
	}
	side := func(t Row) Side {
		fs, _ := patch.Parse(t.S("patch"))
		return Side{t, fs, gatesOf(t), pairs(t)}
	}
	l, r := side(pick("a", 1)), side(pick("b", 0))
	fs := []Both{}
	at := map[string]int{}
	for k := range l.Files {
		at[l.Files[k].Name] = len(fs)
		fs = append(fs, Both{Name: l.Files[k].Name, Left: &l.Files[k]})
	}
	for k := range r.Files {
		if n, ok := at[r.Files[k].Name]; ok {
			fs[n].Right = &r.Files[k]
			fs[n].Same = js(fs[n].Left.Hunks) == js(r.Files[k].Hunks)
		} else {
			fs = append(fs, Both{Name: r.Files[k].Name, Right: &r.Files[k]})
		}
	}
	return c.Render("compare", Row{"Title": fmt.Sprintf("Two attempts on number %d", i.I("id")), "Issue": i, "Coins": coins, "All": ts, "Left": l, "Right": r, "Files": fs, "Names": s.names(c.WSID())})
}

// learn turns a review into proposals for the rules of the repository. Nothing changes until somebody accepts one.
func (s *service) learn(db store, t Row, uid int64, reason string, files []string, remember string) error {
	repo, err := db.One("SELECT * FROM repos WHERE id=?", t.I("repo_id"))
	if err != nil {
		return err
	}
	propose := func(kind, value, why string, from []int64) error {
		_, err := db.Run("INSERT INTO lessons(workspace_id,repo_id,kind,value,why,attempts,user_id,created_at) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(repo_id,kind,value) DO UPDATE SET why=excluded.why,attempts=excluded.attempts WHERE status='proposed'", repo.I("workspace_id"), repo.I("id"), kind, value, why, js(from), uid, s.now())
		return err
	}
	if remember != "" {
		if err := propose("guide", remember, "A reviewer wrote this down for the next attempts.", []int64{t.I("id")}); err != nil {
			return err
		}
	}
	fs, _ := patch.Parse(t.S("patch"))
	names := []string{}
	for _, f := range fs {
		if slices.Contains(files, f.Name) {
			names = append(names, f.Name)
		}
	}
	if len(names) > 0 {
		if err := note(db, t.I("issue_id"), uid, "marked", js(Row{"attempt": t.I("id"), "files": names}), s.now()); err != nil {
			return err
		}
	}
	// the same file, marked in two attempts, should perhaps be protected
	ms, err := db.All("SELECT n.body FROM notes n JOIN issues i ON i.id=n.issue_id WHERE i.repo_id=? AND n.kind='marked' ORDER BY n.id DESC LIMIT 500", repo.I("id"))
	if err != nil {
		return err
	}
	for _, name := range names {
		if patch.MatchAny(triage.Tidy(repo.S("protected")), name) != "" {
			continue
		}
		from := []int64{}
		for _, m := range ms {
			x := unjs[struct {
				Attempt int64
				Files   []string
			}](m.S("body"))
			if slices.Contains(x.Files, name) && !slices.Contains(from, x.Attempt) {
				from = append(from, x.Attempt)
			}
		}
		if len(from) >= 2 {
			if err := propose("protect", name, fmt.Sprintf("Reviewers did not want it touched in %d attempts.", len(from)), from); err != nil {
				return err
			}
		}
	}
	last, err := db.All("SELECT id,adds+dels AS lines FROM attempts WHERE repo_id=? AND status='sent_back' AND reason=? ORDER BY id DESC LIMIT 10", repo.I("id"), reason)
	if err != nil || len(last) < 2 {
		return err
	}
	ids, least := []int64{}, int64(1<<40)
	for _, l := range last {
		ids, least = append(ids, l.I("id")), min(least, l.I("lines"))
	}
	switch {
	case reason == "no-test" && !repo.B("need_test"):
		return propose("need_test", "1", fmt.Sprintf("%d attempts were sent back because a test was missing.", len(ids)), ids)
	case reason == "too-large" && least > 20 && least-1 < repo.I("max_lines"):
		return propose("max_lines", fmt.Sprint((least-1)/10*10), fmt.Sprintf("%d attempts were sent back as too large. The smallest had %d lines.", len(ids), least), ids)
	}
	return nil
}

func (s *service) lessonRoutes() {
	s.a.Member("POST /app/lessons/{id}", "manager", func(c *ctx) error {
		var repo int64
		msg := "Dismissed. It is not proposed again."
		err := s.tx(func(db store, _ func(func())) error {
			l, err := got(db.One("SELECT * FROM lessons WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID()))
			if err != nil {
				return err
			}
			repo = l.I("repo_id")
			if l.S("status") != "proposed" {
				return userErr("This proposal has already been decided.")
			}
			st := "dismissed"
			if c.F("do") == "accept" {
				st, msg = "accepted", "It is a rule of this repository now."
				r, err := db.One("SELECT * FROM repos WHERE id=?", repo)
				if err != nil {
					return err
				}
				switch v := l.S("value"); l.S("kind") {
				case "guide":
					if len([]rune(r.S("guide")+v)) > 4000 {
						return userErr("The notes for solvers are full. Shorten them first.")
					}
					_, err = db.Run("UPDATE repos SET guide=? WHERE id=?", strings.TrimSpace(r.S("guide")+"\n"+v), repo)
				case "protect":
					ps := append(triage.Tidy(r.S("protected")), escapePattern(v))
					if len(ps) > 60 {
						return userErr("The list of protected files is full.")
					}
					_, err = db.Run("UPDATE repos SET protected=? WHERE id=?", strings.Join(ps, "\n"), repo)
				case "need_test":
					_, err = db.Run("UPDATE repos SET need_test=1 WHERE id=?", repo)
				case "max_lines":
					_, err = db.Run("UPDATE repos SET max_lines=MIN(max_lines,?) WHERE id=?", l.I("value"), repo)
				}
				if err != nil {
					return err
				}
			}
			_, err = db.Run("UPDATE lessons SET status=?,user_id=?,ended_at=? WHERE id=?", st, c.UID(), s.now(), l.I("id"))
			return err
		})
		if err != nil {
			return err
		}
		c.Audit("lesson."+c.F("do"), fmt.Sprint(c.ID("id")))
		return c.Go(fmt.Sprintf("/app/repos/%d#lessons", repo), msg)
	})
}

// escapePattern makes a pattern that means exactly this file, also in the top folder.
func escapePattern(name string) string {
	p := strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(name)
	if !strings.Contains(p, "/") {
		return "/" + p
	}
	return p
}
