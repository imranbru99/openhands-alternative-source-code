package app

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/platform"
	"github.com/imranbru99/openhands-alternative-source-code/internal/triage"
	"github.com/imranbru99/openhands-alternative-source-code/internal/wire"
)

var (
	repoForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,60}(/[A-Za-z0-9][A-Za-z0-9._-]{0,60}){0,3}$`)
	hosts    = []string{"none", "github", "gitlab", "gitea"}
)

// readRepo takes the settings of a repository from a form.
func readRepo(c *ctx) (Row, error) {
	num := func(k string, least, most int64) (int64, error) {
		n := Row{"n": c.F(k)}.I("n")
		if n < least || n > most {
			return 0, userErr(fmt.Sprintf("“%s” has to be between %d and %d.", strings.ReplaceAll(k, "_", " "), least, most))
		}
		return n, nil
	}
	r := Row{"name": c.F("name"), "host": c.F("host"), "web": strings.TrimRight(c.F("web"), "/"), "base": c.F("base"), "guide": patch.CleanText(c.F("guide"), 4000)}
	if !repoForm.MatchString(r.S("name")) || strings.Contains(r.S("name"), "..") {
		return nil, userErr("Write the name as on your Git host, for example “harbour/tickets”.")
	}
	if !contains(hosts, r.S("host")) {
		return nil, userErr("Choose one of the hosts.")
	}
	if r.S("base") == "" {
		r["base"] = "main"
	}
	if !wire.GoodBranch(r.S("base")) {
		return nil, userErr("This name of a branch cannot be used here.")
	}
	if w := r.S("web"); w != "" {
		u, err := url.Parse(w)
		if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(w) > 300 {
			return nil, userErr("Write the address of the repository as it is in the browser, without a password.")
		}
	}
	for _, k := range []string{"areas", "protected", "tests"} {
		l := triage.Tidy(c.F(k))
		if len(l) > 60 {
			return nil, userErr("Use at most 60 lines in each list.")
		}
		r[k] = strings.Join(l, "\n")
	}
	if _, err := triage.ParseAreas(r.S("areas")); err != nil {
		return nil, userErr(strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + ".")
	}
	var err error
	for _, k := range []struct {
		k           string
		least, most int64
	}{{"max_files", 1, 200}, {"max_lines", 1, 20000}, {"max_attempts", 1, 20}, {"max_requests", 1, 200}} {
		if r[k.k], err = num(k.k, k.least, k.most); err != nil {
			return nil, err
		}
	}
	if r["auto"] = c.F("auto"); r.S("auto") != "" && (!wire.GoodSolver(r.S("auto")) || r.S("auto") == "person") {
		return nil, userErr("Choose who gets suitable issues.")
	}
	for _, k := range []string{"need_test", "second"} {
		r[k] = Row{"n": c.F(k)}.I("n")
	}
	return r, nil
}

func (s *service) repoRoutes() {
	a := s.a
	a.Member("GET /app/repos", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT r.*,(SELECT COUNT(*) FROM issues i WHERE i.repo_id=r.id AND i.status NOT IN ('done','declined')) AS open,(SELECT COUNT(*) FROM issues i WHERE i.repo_id=r.id AND i.status='done') AS done,(SELECT COUNT(*) FROM lessons l WHERE l.repo_id=r.id AND l.status='proposed') AS tips FROM repos r WHERE r.workspace_id=? ORDER BY r.name", c.WSID())
		if err != nil {
			return err
		}
		ws, err := s.offers(c.WSID())
		if err != nil {
			return err
		}
		for _, r := range rs {
			n := 0
			for _, w := range ws {
				if w.offer(r.S("name")) != nil {
					n++
				}
			}
			r["workers"] = int64(n)
		}
		return c.Render("repos", Row{"Title": "Repositories", "Rows": rs})
	})
	blank := Row{"host": "none", "base": "main", "max_files": 8, "max_lines": 300, "max_attempts": 4, "max_requests": 25, "need_test": 1, "second": 1}
	form := func(c *ctx, title string, r Row, bad string) error {
		if bad != "" {
			c.W.WriteHeader(422)
		}
		who, err := s.solvers(c.WSID(), r.S("name"))
		if err != nil {
			return err
		}
		if x := r.S("auto"); x != "" && !contains(who, x) {
			who = append(who, x)
		}
		return c.Render("repoform", Row{"Who": who, "Title": title, "R": r, "Hosts": hosts, "Bad": bad, "Usual": strings.Join(patch.TestFiles, ", ")})
	}
	typed := func(c *ctx, id int64) Row {
		r := Row{"id": id}
		for _, k := range []string{"name", "host", "web", "base", "guide", "areas", "protected", "tests", "max_files", "max_lines", "max_attempts", "max_requests", "need_test", "second", "auto"} {
			r[k] = c.F(k)
		}
		return r
	}
	a.Member("GET /app/repos/add", "manager", func(c *ctx) error { return form(c, "Add a repository", blank, "") })
	a.Member("POST /app/repos", "manager", func(c *ctx) error {
		r, err := readRepo(c)
		var id int64
		if err == nil {
			id, err = s.addRepo(c.WSID(), c.UID(), c.App.PlanOf(c.WS), r)
		}
		if asUser(err) {
			return form(c, "Add a repository", typed(c, 0), err.Error())
		} else if err != nil {
			return err
		}
		c.Audit("repo.add", r.S("name"))
		return c.Go(fmt.Sprintf("/app/repos/%d", id), "Added. Now connect a worker that offers this repository, or report the first issue.")
	})
	a.Member("GET /app/repos/{id}", "viewer", func(c *ctx) error {
		r, err := repoOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		ls, err := a.DB.All("SELECT * FROM lessons WHERE repo_id=? ORDER BY status='proposed' DESC,id DESC LIMIT 60", r.I("id"))
		if err != nil {
			return err
		}
		is, err := a.DB.All("SELECT * FROM issues WHERE repo_id=? AND status NOT IN ('done','declined') ORDER BY urgent DESC,id DESC LIMIT 30", r.I("id"))
		if err != nil {
			return err
		}
		ws, err := s.offers(c.WSID())
		if err != nil {
			return err
		}
		type here struct {
			W Worker
			O *Offer
		}
		on := []here{}
		for _, w := range ws {
			if o := w.offer(r.S("name")); o != nil {
				on = append(on, here{w, o})
			}
		}
		areas, _ := triage.ParseAreas(r.S("areas"))
		d := Row{"Title": r.S("name"), "R": r, "Lessons": ls, "Issues": is, "On": on, "Areas": areas, "Protected": triage.Tidy(r.S("protected")), "Tests": triage.Tidy(r.S("tests")), "Base": a.Cfg.BaseURL}
		if c.Can("manager") && r.S("hook_token") != "" {
			d["Hook"] = a.Cfg.BaseURL + "/webhooks/issues/" + a.Open(r.S("hook_token"))
		}
		return c.Render("repo", d)
	})
	a.Member("GET /app/repos/{id}/edit", "manager", func(c *ctx) error {
		r, err := repoOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return form(c, "Settings of "+r.S("name"), r, "")
	})
	a.Member("POST /app/repos/{id}", "manager", func(c *ctx) error {
		old, err := repoOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		r, err := readRepo(c)
		if err == nil && r.S("name") != old.S("name") && a.DB.Int("SELECT COUNT(*) FROM repos WHERE workspace_id=? AND name=? AND id<>?", c.WSID(), r.S("name"), old.I("id")) > 0 {
			err = userErr("There is already a repository with this name.")
		}
		if err == nil && r.S("name") != old.S("name") && a.DB.Int("SELECT COUNT(*) FROM attempts WHERE repo_id=? AND status IN ('queued','running','approved','pushing')", old.I("id")) > 0 {
			err = userErr("The name can change when no attempt is under way.")
		}
		if err != nil {
			if asUser(err) {
				return form(c, "Settings of "+old.S("name"), typed(c, old.I("id")), err.Error())
			}
			return err
		}
		sets, args := []string{}, []any{}
		for k, v := range r {
			sets, args = append(sets, k+"=?"), append(args, v)
		}
		if _, err := a.DB.Run("UPDATE repos SET "+strings.Join(sets, ",")+" WHERE id=?", append(args, old.I("id"))...); err != nil {
			return err
		}
		c.Audit("repo.change", r.S("name"))
		return c.Go(fmt.Sprintf("/app/repos/%d", old.I("id")), "Saved. Attempts that are already handed in keep the result of the old rules.")
	})
	a.Member("POST /app/repos/{id}/hook", "manager", func(c *ctx) error {
		r, err := repoOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		to := fmt.Sprintf("/app/repos/%d#hook", r.I("id"))
		if c.F("do") == "off" {
			if _, err := a.DB.Run("UPDATE repos SET hook_hash='',hook_token='',hook_key='' WHERE id=?", r.I("id")); err != nil {
				return err
			}
			c.Audit("hook.off", r.S("name"))
			return c.Go(to, "The address no longer accepts anything.")
		}
		if r.S("host") == "none" {
			return userErr("Choose the host of this repository in its settings first.")
		}
		tok, key := platform.Token(20), platform.Token(24)
		if _, err := a.DB.Run("UPDATE repos SET hook_hash=?,hook_token=?,hook_key=? WHERE id=?", platform.Hash(tok), a.Seal(tok), a.Seal(key), r.I("id")); err != nil {
			return err
		}
		c.Audit("hook.new", r.S("name"))
		return c.Render("hook", Row{"Title": "Webhook for " + r.S("name"), "R": r, "Address": a.Cfg.BaseURL + "/webhooks/issues/" + tok, "Key": key})
	})
	a.Member("POST /app/repos/{id}/form", "manager", func(c *ctx) error {
		r, err := repoOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		t := platform.Token(12)
		if c.F("do") == "off" {
			t = ""
		}
		if _, err := a.DB.Run("UPDATE repos SET form_token=? WHERE id=?", t, r.I("id")); err != nil {
			return err
		}
		c.Audit("form.change", r.S("name"))
		return c.Go(fmt.Sprintf("/app/repos/%d#hook", r.I("id")), "Saved.")
	})
	a.Member("POST /app/repos/{id}/delete", "owner", func(c *ctx) error {
		r, err := repoOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		if c.F("name") != r.S("name") {
			return userErr("Type the name of the repository to delete it with all its issues.")
		}
		if _, err := a.DB.Run("DELETE FROM repos WHERE id=?", r.I("id")); err != nil {
			return err
		}
		c.Audit("repo.delete", r.S("name"))
		return c.Go("/app/repos", "Deleted, together with its issues and attempts. The Git repository itself was not touched.")
	})
}

func (s *service) addRepo(ws, uid int64, p platform.Plan, r Row) (int64, error) {
	r["workspace_id"], r["user_id"], r["created_at"] = ws, uid, s.now()
	var id int64
	return id, s.tx(func(db store, _ func(func())) (err error) {
		if lim, ok := p.Limits["repos"]; ok && lim >= 0 && db.Int("SELECT COUNT(*) FROM repos WHERE workspace_id=?", ws) >= lim {
			return userErr(fmt.Sprintf("Your plan includes %d repositories. Upgrade to add more.", lim))
		}
		if db.Int("SELECT COUNT(*) FROM repos WHERE workspace_id=? AND name=?", ws, r.S("name")) > 0 {
			return userErr("There is already a repository with this name.")
		}
		id, err = db.Insert("repos", r)
		return err
	})
}

// rulesOf are the gates of a repository for one issue.
func rulesOf(r, issue Row) patch.Rules {
	x := patch.Rules{Protected: triage.Tidy(r.S("protected")), Tests: triage.Tidy(r.S("tests")), MaxFiles: int(r.I("max_files")), MaxLines: int(r.I("max_lines")), NeedTest: r.B("need_test")}
	as, _ := triage.ParseAreas(r.S("areas"))
	for _, a := range as {
		if a.Name == issue.S("area") {
			x.Near = append(x.Near, a.Paths...)
		}
	}
	x.Near = append(x.Near, unjs[[]string](issue.S("files"))...)
	return x
}
