package app

import (
	"encoding/json"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/triage"
)

func apiIssue(i Row) Row {
	return Row{"id": i.I("id"), "repository": i.S("repo"), "title": i.S("title"), "text": i.S("body"), "status": i.S("status"), "kind": i.S("kind"), "area": i.S("area"), "size": i.S("size"), "urgent": i.B("urgent"), "suitable_for_a_worker": i.B("fit"), "missing": unjs[[]string](i.S("missing")), "files": unjs[[]string](i.S("files")), "duplicate_of": i.I("dup_of"), "address": i.S("ext_url"), "created_at": i.I("created_at"), "closed_at": i.I("closed_at")}
}

func apiAttempt(t Row) Row {
	return Row{"id": t.I("id"), "issue": t.I("issue_id"), "number": t.I("n"), "solver": t.S("solver"), "status": t.S("status"), "branch": t.S("branch"), "commit": t.S("head"), "files": t.I("files"), "added": t.I("adds"), "removed": t.I("dels"), "cause": t.S("cause"), "change": t.S("change"), "look": t.S("look"), "note": t.S("note"), "gates": unjs[[]patch.Gate](t.S("gates")), "before": unjs[[]patch.Result](t.S("before")), "after": unjs[[]patch.Result](t.S("after")), "requests": t.I("requests"), "cost": coins(t.I("cost")), "created_at": t.I("created_at"), "ended_at": t.I("ended_at")}
}

func (s *service) apiRoutes() {
	a := s.a
	const list = "SELECT i.*,r.name AS repo FROM issues i JOIN repos r ON r.id=i.repo_id WHERE i.workspace_id=?"
	a.API("GET /api/v1/issues", "viewer", func(c *ctx) error {
		q, args := list, []any{c.WSID()}
		if v := c.F("status"); v != "" {
			q, args = q+" AND i.status=?", append(args, v)
		}
		if v := c.F("repository"); v != "" {
			q, args = q+" AND r.name=?", append(args, v)
		}
		pg := max(1, Row{"n": c.F("page")}.I("n"))
		rs, err := a.DB.All(q+" ORDER BY i.id DESC LIMIT 50 OFFSET ?", append(args, (pg-1)*50)...)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, r := range rs {
			out = append(out, apiIssue(r))
		}
		return c.JSON(200, Row{"data": out, "page": pg})
	})
	a.API("POST /api/v1/issues", "editor", func(c *ctx) error {
		var in struct{ Repository, Title, Text, Reporter, Reference string }
		if json.NewDecoder(c.R.Body).Decode(&in) != nil {
			return userErr("Send a JSON object with repository, title and text.")
		}
		repo, err := a.DB.One("SELECT * FROM repos WHERE workspace_id=? AND name=?", c.WSID(), in.Repository)
		if err != nil {
			return err
		}
		if repo == nil {
			return userErr("There is no repository with this name.")
		}
		ref, code := patch.Clean(in.Reference, 80), 201
		if ref != "" {
			ref = "api:" + ref
		}
		var id int64
		if err := s.tx(func(db store, later func(func())) error {
			if ref != "" {
				// the same reference again gives the same issue
				if id = db.Int("SELECT id FROM issues WHERE repo_id=? AND ext_id=?", repo.I("id"), ref); id > 0 {
					code = 200
					return nil
				}
			}
			var err error
			id, _, err = s.file(db, later, repo, arrival{title: in.Title, body: in.Text, source: "api", ext: ref, reporter: in.Reporter, user: c.UID()})
			return err
		}); err != nil {
			return err
		}
		if code == 201 {
			s.auto(id)
		}
		i, err := issueOf(a.DB, c.WSID(), id)
		if err != nil {
			return err
		}
		return c.JSON(code, apiIssue(i))
	})
	a.API("GET /api/v1/issues/{id}", "viewer", func(c *ctx) error {
		i, err := issueOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		ts, err := a.DB.All("SELECT * FROM attempts WHERE issue_id=? ORDER BY n", i.I("id"))
		if err != nil {
			return err
		}
		out := []Row{}
		for _, t := range ts {
			out = append(out, Row{"id": t.I("id"), "number": t.I("n"), "solver": t.S("solver"), "status": t.S("status"), "branch": t.S("branch")})
		}
		d := apiIssue(i)
		d["attempts"], d["reasons"] = out, unjs[[]triage.Reason](i.S("reasons"))
		tw := []Row{}
		for _, t := range unjs[[]Twin](i.S("twins")) {
			tw = append(tw, Row{"id": t.ID, "percent": t.Percent, "shared": t.Shared})
		}
		d["similar"] = tw
		return c.JSON(200, d)
	})
	a.API("POST /api/v1/issues/{id}/answers", "editor", func(c *ctx) error {
		var in struct{ Text string }
		if json.NewDecoder(c.R.Body).Decode(&in) != nil {
			return userErr("Send a JSON object with text.")
		}
		if err := s.tx(func(db store, later func(func())) error {
			i, err := issueOf(db, c.WSID(), c.ID("id"))
			if err != nil {
				return err
			}
			return s.remark(db, later, i, c.UID(), in.Text, true)
		}); err != nil {
			return err
		}
		i, err := issueOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return c.JSON(201, apiIssue(i))
	})
	a.API("POST /api/v1/issues/{id}/attempts", "editor", func(c *ctx) error {
		var in struct{ Solver string }
		if json.NewDecoder(c.R.Body).Decode(&in) != nil || in.Solver == "person" {
			return userErr("Send a JSON object with solver: “model” or “script:” and its name.")
		}
		id, err := s.queue(c.WSID(), c.ID("id"), in.Solver, 0, c.UID())
		if err != nil {
			return err
		}
		t, err := attemptOf(a.DB, c.WSID(), id)
		if err != nil {
			return err
		}
		return c.JSON(201, apiAttempt(t))
	})
	a.API("GET /api/v1/attempts/{id}", "viewer", func(c *ctx) error {
		t, err := attemptOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return c.JSON(200, apiAttempt(t))
	})
	a.API("GET /api/v1/attempts/{id}/patch", "viewer", func(c *ctx) error {
		t, err := attemptOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return sendPatch(c, t)
	})
}
