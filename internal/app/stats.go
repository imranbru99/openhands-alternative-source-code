package app

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// mine is the first page of the panel: what waits for a person.
func (s *service) mine(c *ctx) (string, Row, error) {
	db, ws, uid := s.a.DB, c.WSID(), c.UID()
	d := Row{"Title": "Today", "Coins": coins, "Names": s.names(ws)}
	for k, q := range map[string]string{
		"Review": "SELECT t.id,t.n,t.status,t.solver,t.user_id,t.files,t.adds,t.dels,t.gates,t.ended_at,t.say,i.id AS issue_id,i.title,i.urgent,r.name AS repo,r.second FROM attempts t JOIN issues i ON i.id=t.issue_id JOIN repos r ON r.id=t.repo_id WHERE t.workspace_id=?1 AND t.status IN ('review','stopped') ORDER BY i.urgent DESC,t.ended_at LIMIT 12",
		"Yours":  "SELECT t.id,t.n,t.status,t.created_at,i.id AS issue_id,i.title,r.name AS repo FROM attempts t JOIN issues i ON i.id=t.issue_id JOIN repos r ON r.id=t.repo_id WHERE t.workspace_id=?1 AND t.user_id=?2 AND t.status IN ('queued','running') ORDER BY t.id LIMIT 12",
		"Runs":   "SELECT t.id,t.n,t.status,t.solver,t.started_at,i.id AS issue_id,i.title,r.name AS repo,w.name AS worker,(SELECT title FROM steps p WHERE p.attempt_id=t.id ORDER BY seq DESC LIMIT 1) AS now,(SELECT COUNT(*) FROM steps p WHERE p.attempt_id=t.id) AS steps FROM attempts t JOIN issues i ON i.id=t.issue_id JOIN repos r ON r.id=t.repo_id LEFT JOIN workers w ON w.id=t.worker_id WHERE t.workspace_id=?1 AND t.status IN ('running','pushing') ORDER BY t.started_at LIMIT 12",
		"New":    "SELECT i.id,i.title,i.kind,i.area,i.size,i.fit,i.urgent,i.missing,i.twins,i.created_at,r.name AS repo FROM issues i JOIN repos r ON r.id=i.repo_id WHERE i.workspace_id=?1 AND i.status='triage' ORDER BY i.urgent DESC,i.id DESC LIMIT 10",
	} {
		args := []any{ws}
		if k == "Yours" {
			args = append(args, uid)
		}
		rs, err := db.All(q, args...)
		if err != nil {
			return "", nil, err
		}
		d[k] = rs
	}
	counts := map[string]int64{}
	rs, err := db.All("SELECT status,COUNT(*) AS n FROM issues WHERE workspace_id=? GROUP BY status", ws)
	if err != nil {
		return "", nil, err
	}
	for _, r := range rs {
		counts[r.S("status")] = r.I("n")
	}
	d["Count"], d["Lanes"] = counts, boardNames
	d["Queued"] = db.Int("SELECT COUNT(*) FROM attempts WHERE workspace_id=? AND status='queued'", ws)
	d["Tips"] = db.Int("SELECT COUNT(*) FROM lessons WHERE workspace_id=? AND status='proposed'", ws)
	d["Repos"] = db.Int("SELECT COUNT(*) FROM repos WHERE workspace_id=?", ws)
	all, err := s.offers(ws)
	if err != nil {
		return "", nil, err
	}
	on := 0
	for _, w := range all {
		if w.Fresh {
			on++
		}
	}
	d["Workers"], d["On"] = len(all), on
	return "today", d, nil
}

// Line is a row of the statistics.
type Line struct {
	Name                                               string
	Tries, Taken, Back, Stopped, Failed, Reopened, Pct int64
	Cost                                               int64
	Half                                               string
}

func (s *service) statRoutes() {
	a := s.a
	a.Member("GET /app/numbers", "viewer", func(c *ctx) error {
		days := int64(90)
		if n := (Row{"n": c.F("days")}).I("n"); n == 30 || n == 365 {
			days = n
		}
		from := s.now() - days*86400
		ts, err := a.DB.All("SELECT t.solver,t.status,t.reason,t.cost,t.created_at,t.started_at,t.ended_at,t.reviewed_at,t.issue_id,i.area,r.name AS repo FROM attempts t JOIN issues i ON i.id=t.issue_id JOIN repos r ON r.id=t.repo_id WHERE t.workspace_id=? AND t.created_at>=? ORDER BY t.id LIMIT 50000", c.WSID(), from)
		if err != nil {
			return err
		}
		is, err := a.DB.All("SELECT status,reopened,created_at,closed_at,dup_of FROM issues WHERE workspace_id=? AND (created_at>=? OR closed_at>=?)", c.WSID(), from, from)
		if err != nil {
			return err
		}
		group := func(key func(Row) string) []Line {
			by, times := map[string]*Line{}, map[string][]int64{}
			for _, t := range ts {
				k := key(t)
				l := by[k]
				if l == nil {
					l = &Line{Name: k}
					by[k] = l
				}
				l.Tries++
				l.Cost += t.I("cost")
				switch t.S("status") {
				case "approved", "pushing", "pushed", "merged":
					l.Taken++
				case "undone":
					l.Taken, l.Reopened = l.Taken+1, l.Reopened+1
				case "sent_back":
					l.Back++
				case "stopped":
					l.Stopped++
				case "failed", "lost":
					l.Failed++
				}
				if t.I("ended_at") > t.I("started_at") && t.I("started_at") > 0 && t.S("status") != "withdrawn" {
					times[k] = append(times[k], t.I("ended_at")-t.I("started_at"))
				}
			}
			out := []Line{}
			for k, l := range by {
				if n := l.Taken + l.Back; n > 0 {
					l.Pct = l.Taken * 100 / n
				}
				l.Half = span(middle(times[k]))
				out = append(out, *l)
			}
			slices.SortFunc(out, func(x, y Line) int { return cmp.Or(cmp.Compare(y.Tries, x.Tries), cmp.Compare(x.Name, y.Name)) })
			return out
		}
		solved, again, dups, declined := int64(0), int64(0), int64(0), int64(0)
		waits := []int64{}
		for _, i := range is {
			switch {
			case i.S("status") == "done" && i.I("closed_at") >= from:
				solved++
				waits = append(waits, i.I("closed_at")-i.I("created_at"))
			case i.I("dup_of") > 0:
				dups++
			case i.S("status") == "declined":
				declined++
			}
			if i.I("reopened") > 0 {
				again++
			}
		}
		cost, paid := int64(0), map[int64]bool{}
		for _, t := range ts {
			cost += t.I("cost")
			if t.I("cost") > 0 {
				paid[t.I("issue_id")] = true
			}
		}
		per := int64(0)
		if len(paid) > 0 {
			per = cost / int64(len(paid))
		}
		why := []Row{}
		for _, x := range Causes {
			n := int64(0)
			for _, t := range ts {
				if t.S("status") == "sent_back" && t.S("reason") == x[0] {
					n++
				}
			}
			if n > 0 {
				why = append(why, Row{"label": x[1], "n": n})
			}
		}
		slices.SortStableFunc(why, func(x, y Row) int { return cmp.Compare(y.I("n"), x.I("n")) })
		pre := s.prefs(a.DB, c.WSID())
		return c.Render("numbers", Row{"Title": "Numbers", "Coins": coins, "Days": days, "Solved": solved, "Again": again, "Dups": dups, "Declined": declined, "Wait": span(middle(waits)), "Cost": cost, "Per": per, "Why": why,
			"Solvers": group(func(t Row) string {
				return strings.ToUpper(solverName(t.S("solver"))[:1]) + solverName(t.S("solver"))[1:]
			}), "Repos": group(func(t Row) string { return t.S("repo") }), "Areas": group(func(t Row) string {
				if t.S("area") == "" {
					return "without an area"
				}
				return t.S("area")
			}), "Prefs": pre, "Price": shown(pre.I("price")), "Month": shown(pre.I("month_cost"))})
	})
	a.Member("POST /app/numbers/limits", "manager", func(c *ctx) error {
		read := func(k string, most int64) (int64, error) {
			n, ok := cents(c.F(k))
			if !ok || n > most {
				return 0, userErr("Write the amounts as numbers, for example 2.50.")
			}
			return n, nil
		}
		price, err := read("price", 100000)
		if err != nil {
			return err
		}
		month, err := read("month_cost", 100000000)
		if err != nil {
			return err
		}
		keep := Row{"n": c.F("keep_days")}.I("n")
		if keep < 7 || keep > 730 {
			return userErr("Keep the steps between 7 and 730 days.")
		}
		if month > 0 && price == 0 {
			return userErr("A monthly limit needs the price of the model.")
		}
		if _, err := a.DB.Run("INSERT INTO prefs(workspace_id,price,month_cost,keep_days) VALUES(?,?,?,?) ON CONFLICT(workspace_id) DO UPDATE SET price=excluded.price,month_cost=excluded.month_cost,keep_days=excluded.keep_days", c.WSID(), price, month, keep); err != nil {
			return err
		}
		c.Audit("limits.change", fmt.Sprintf("price %s, month %s, %d days", c.F("price"), c.F("month_cost"), keep))
		return c.Go("/app/numbers#limits", "Saved.")
	})
}

func solverName(s string) string {
	if n, ok := strings.CutPrefix(s, "script:"); ok {
		return "script " + n
	}
	if s == "model" {
		return "the model"
	}
	return "people"
}

// cents reads an amount such as "2.50" or "2,5".
func cents(s string) (int64, bool) {
	s = strings.Replace(strings.TrimSpace(s), ",", ".", 1)
	if s == "" {
		return 0, true
	}
	a, b, _ := strings.Cut(s, ".")
	if len(a) > 8 || len(b) > 2 || strings.Trim(a+b, "0123456789") != "" || a+b == "" {
		return 0, false
	}
	for len(b) < 2 {
		b += "0"
	}
	return Row{"n": a}.I("n")*100 + Row{"n": b}.I("n"), true
}

func shown(n int64) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%d.%02d", n/100, n%100)
}

func middle(l []int64) int64 {
	if len(l) == 0 {
		return -1
	}
	slices.Sort(l)
	return l[len(l)/2]
}

func span(n int64) string {
	switch {
	case n < 0:
		return "–"
	case n < 90:
		return fmt.Sprintf("%d s", n)
	case n < 5400:
		return fmt.Sprintf("%d min", (n+30)/60)
	case n < 172800:
		return fmt.Sprintf("%d h", (n+1800)/3600)
	}
	return fmt.Sprintf("%d days", (n+43200)/86400)
}
