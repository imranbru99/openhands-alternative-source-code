package app

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/platform"
	"github.com/imranbru99/openhands-alternative-source-code/internal/wire"
)

// The patches were made by Git from a small real project, and the results of its tests are the ones shown.
//
//go:embed demo/*.patch
var demoPatches embed.FS

// play acts the demo out with the real functions, on a clock that is set back.
type play struct {
	s           *service
	ws, now     int64
	clock       int64
	who         map[string]int64
	loans, site Row
	boxes       map[string]Row
	err         error
}

// Seed loads the demo.
func Seed(a *platform.App, ws, owner int64) error { return seedAt(a, ws, owner, platform.Now()) }

func (p *play) ok(err error) {
	if err != nil && p.err == nil {
		p.err = err
	}
}

// ago sets the clock, always to working hours that lie in the past.
func (p *play) ago(days float64) { p.clock = p.now - int64(days*86400) }

func (p *play) pass(minutes int64) { p.clock = min(p.now, p.clock+minutes*60) }

func (p *play) file(repo Row, title, body, by, source string) int64 {
	var id int64
	p.ok(p.s.tx(func(db store, later func(func())) (err error) {
		x := arrival{title: title, body: body, source: source, reporter: by}
		switch source {
		case "github":
			x.ext = fmt.Sprint(180 + db.Int("SELECT COUNT(*) FROM issues"))
			x.url = "https://github.com/library/loans/issues/" + x.ext
		case "desk":
			x.user, x.reporter = p.who["editor"], ""
		}
		id, _, err = p.s.file(db, later, repo, x)
		return err
	}))
	return id
}

func (p *play) queue(issue int64, solver, person string) int64 {
	var id int64
	p.ok(p.s.tx(func(db store, later func(func())) (err error) {
		id, err = p.s.enqueue(db, later, p.ws, issue, solver, p.who[person], p.who["editor"])
		return err
	}))
	return id
}

// begin lets a worker take an attempt.
func (p *play) begin(box string, take int64) wire.Held {
	v, err := p.s.next(p.boxes[box], take)
	p.ok(err)
	j, ok := v.(*wire.Job)
	if !ok {
		p.ok(errors.New("demo: there was no work"))
		return wire.Held{}
	}
	return wire.Held{Attempt: j.Attempt, Lease: j.Lease}
}

func step(kind, title, detail, output string, exit, ms int64) wire.Step {
	return wire.Step{Kind: kind, Title: title, Detail: detail, Output: output, Exit: exit, Millis: ms}
}

func (p *play) act(box string, h wire.Held, steps ...wire.Step) {
	for k, x := range steps {
		x.Seq = int64(k + 1)
		b, _ := json.Marshal(wire.Report{Held: h, Steps: []wire.Step{x}})
		_, err := p.s.steps(p.boxes[box], b)
		p.ok(err)
		p.clock = min(p.now, p.clock+7+x.Millis/1000)
	}
}

func (p *play) hand(box string, h wire.Held, diff string, failed []string, why told3) {
	before := []patch.Result{{Name: "tests", Exit: 1, Failed: failed, Millis: 4200}, {Name: "vet", Millis: 900}}
	if failed == nil {
		before[0].Exit = 0
	}
	x := wire.Hand{Held: h, Base: demoSum("base"), Head: demoSum(fmt.Sprint("head", h.Attempt)), Patch: diff, Before: before, After: []patch.Result{{Name: "tests", Millis: 4100}, {Name: "vet", Millis: 900}}, Cause: why.cause, Change: why.change, Look: why.look}
	b, _ := json.Marshal(x)
	_, err := p.s.hand(p.boxes[box], b)
	p.ok(err)
}

type told3 struct{ cause, change, look string }

func demoSum(s string) string { return sum("demo " + s)[:40] }

func (p *play) used(attempt, requests, tokens int64) {
	_, err := p.s.a.DB.Run("UPDATE attempts SET requests=?,cost=? WHERE id=?", requests, charge(tokens, 300), attempt)
	p.ok(err)
	_, err = p.s.a.DB.Insert("asks", Row{"workspace_id": p.ws, "attempt_id": attempt, "seq": requests, "status": "ok", "tokens": tokens, "cost": charge(tokens, 300), "created_at": p.clock, "ended_at": p.clock})
	p.ok(err)
}

func (p *play) approve(attempt int64, by string, seen ...string) {
	p.ok(p.s.tx(func(db store, later func(func())) error {
		t, err := attemptOf(db, p.ws, attempt)
		if err != nil {
			return err
		}
		return p.s.approve(db, later, t, p.who[by], sum(t.S("patch")), seen, "")
	}))
}

func (p *play) back(attempt int64, by, reason, text, remember string, files ...string) {
	p.ok(p.s.tx(func(db store, later func(func())) error {
		t, err := attemptOf(db, p.ws, attempt)
		if err != nil {
			return err
		}
		return p.s.back(db, later, t, p.who[by], reason, text, files, remember)
	}))
}

func (p *play) push(box string) {
	h := p.begin(box, 0)
	p.pass(1)
	b, _ := json.Marshal(wire.Pushed{Held: h})
	_, err := p.s.pushed(p.boxes[box], b)
	p.ok(err)
}

func (p *play) solved(issue int64) {
	p.ok(p.s.tx(func(db store, later func(func())) error {
		i, err := db.One("SELECT * FROM issues WHERE id=?", issue)
		if err != nil {
			return err
		}
		if _, err := db.Run("UPDATE attempts SET status='merged' WHERE issue_id=? AND status='pushed'", issue); err != nil {
			return err
		}
		return p.s.finish(db, later, i, 0, "The branch was merged.")
	}))
}

func (p *play) say(issue int64, by, text string, answer bool) {
	p.ok(p.s.tx(func(db store, later func(func())) error {
		i, err := db.One("SELECT * FROM issues WHERE id=?", issue)
		if err != nil {
			return err
		}
		return p.s.remark(db, later, i, p.who[by], text, answer)
	}))
}

func (p *play) state(issue int64, by, kind, text, status string, dup int64) {
	p.ok(p.s.tx(func(db store, later func(func())) error {
		i, err := db.One("SELECT * FROM issues WHERE id=?", issue)
		if err != nil {
			return err
		}
		if err := note(db, issue, p.who[by], kind, text, p.clock); err != nil {
			return err
		}
		if _, err := db.Run("UPDATE issues SET dup_of=? WHERE id=?", dup, issue); err != nil {
			return err
		}
		return p.s.touch(db, later, i, status)
	}))
}

func (p *play) diff(name string) string {
	b, err := demoPatches.ReadFile("demo/" + name + ".patch")
	p.ok(err)
	return string(b)
}

// swap is a change of one line.
func swap(file, old, now string) string {
	return fmt.Sprintf("diff --git a/%[1]s b/%[1]s\nindex %[4]s..%[5]s 100644\n--- a/%[1]s\n+++ b/%[1]s\n@@ -12 +12 @@\n-%[2]s\n+%[3]s\n", file, old, now, demoSum(old), demoSum(now))
}

const fresh = "Fetched “main”"

func seedAt(a *platform.App, ws, owner, now int64) error {
	p := &play{ws: ws, now: now, who: map[string]int64{}, boxes: map[string]Row{}}
	p.s = newService(context.Background(), a)
	p.s.now = func() int64 { return p.clock }
	for _, n := range []string{"owner", "manager", "editor"} {
		p.who[n] = a.DB.Int("SELECT id FROM users WHERE email=?", n+"@demo.test")
	}
	p.ago(70)
	p.ok(p.s.starter(ws, owner))
	for _, w := range [][3]string{{"works council", "person", "Letters to staff are agreed with them first"}, {"all branches", "urgent", ""}, {"data protection", "person", "Ask the officer"}} {
		_, err := a.DB.Insert("words", Row{"workspace_id": ws, "created_by": owner, "word": w[0], "effect": w[1], "note": w[2], "created_at": p.clock, "updated_at": p.clock})
		p.ok(err)
	}
	_, err := a.DB.Insert("prefs", Row{"workspace_id": ws, "price": 300, "month_cost": 4000, "keep_days": 90})
	p.ok(err)
	plan := platform.Plan{}
	l, err := p.s.addRepo(ws, owner, plan, Row{"name": "library/loans", "host": "github", "web": "https://github.com/library/loans", "areas": "Reminders: internal/reminders/ | reminder, letter, overdue\nFees: internal/fees/ | fee, fine, cents, charge\nCatalogue: internal/catalogue/ | search, title, author, shelf", "protected": "deploy/\n*.sql\n/go.mod", "guide": "Go without extra packages. Dates are in the time of the library, not in UTC.\nMoney is counted in cents, never with a decimal point.", "form_token": "demo-library-report"})
	p.ok(err)
	w, err := p.s.addRepo(ws, p.who["manager"], plan, Row{"name": "library/website", "host": "gitlab", "web": "https://gitlab.com/library/website", "areas": "Opening hours: src/hours/ | opening, hours, closed, holiday\nEvents: src/events/ | event, reading, calendar", "protected": "config/", "need_test": 0})
	p.ok(err)
	if p.err != nil {
		return p.err
	}
	p.loans, _ = a.DB.One("SELECT * FROM repos WHERE id=?", l)
	p.site, _ = a.DB.One("SELECT * FROM repos WHERE id=?", w)
	for _, x := range []struct {
		name   string
		offers []Offer
	}{
		{"build machine", []Offer{{Repo: "library/loans", Checks: []string{"tests", "vet"}, Scripts: []string{"format"}, Model: true, Push: true}, {Repo: "library/website", Checks: []string{"tests"}, Model: true, Push: true}}},
		{"Mara's laptop", []Offer{{Repo: "library/loans", Checks: []string{"tests", "vet"}, Push: true}}},
	} {
		id, err := a.DB.Insert("workers", Row{"workspace_id": ws, "name": x.name, "hash": platform.Hash(platform.Token(24)), "offers": js(x.offers), "version": "1.0", "user_id": p.who["manager"], "seen_at": now, "created_at": p.clock})
		p.ok(err)
		p.boxes[x.name], _ = a.DB.One("SELECT * FROM workers WHERE id=?", id)
	}
	const box = "build machine"

	// the first issue: sent back once, then solved
	p.ago(41.2)
	sunday := p.file(p.loans, "Reminders are sent on Sundays", "Anna borrowed a book on 28 February. The reminder came on 15 March, a Sunday. When I call on Sunday, nobody is there.\n\nIt should come on Monday instead.", "R. Okafor", "github")
	p.pass(50)
	p.queue(sunday, "model", "")
	h := p.begin(box, 0)
	p.act(box, h, step("git", fresh, "", "", 0, 900), step("read", "Looked for “Sunday” in the whole project", "", "", 0, 2400), step("read", "Read internal/reminders/due.go", "", "", 0, 2100), step("write", "Changed internal/reminders/due.go", "Old:\n\treturn day\n\nNew:\n\tif day.Weekday() == time.Sunday {\n\t\tday = day.AddDate(0, 0, -1)\n\t}\n\treturn day", "", 0, 3300), step("write", "Changed docs/README.md", "", "", 0, 3600), step("check", "Check “tests” passed", "", "ok  \tlibrary/loans/internal/reminders\t0.001s", 0, 4100), step("ask", "The model is done", "", "", 0, 1500))
	p.used(h.Attempt, 6, 11800)
	p.hand(box, h, p.diff("sunday1"), []string{"TestReminderOnSunday"}, told3{"The day of the reminder is counted without looking at the day of the week.", "A reminder that would fall on a Sunday is sent on Saturday. The readme mentions it.", "Whether Saturday is right."})
	p.pass(95)
	p.back(h.Attempt, "manager", "wrong", "The issue says Monday, not Saturday. And please leave the readme alone.", "Change the documentation only when the issue asks for it.", "docs/README.md")
	p.queue(sunday, "model", "")
	h = p.begin(box, 0)
	p.act(box, h, step("git", fresh, "", "", 0, 800), step("read", "Read internal/reminders/due.go", "", "", 0, 2000), step("write", "Changed internal/reminders/due_test.go", "", "", 0, 3000), step("check", "Check “tests” failed (1)", "TestReminderOnSunday", "--- FAIL: TestReminderOnSunday (0.00s)\n    due_test.go:26: got Sunday 2026-03-15\nFAIL", 1, 4200), step("write", "Changed internal/reminders/due.go", "", "", 0, 2900), step("check", "Check “tests” passed", "", "ok  \tlibrary/loans/internal/reminders\t0.001s", 0, 4100))
	p.used(h.Attempt, 6, 10300)
	p.hand(box, h, p.diff("sunday2"), []string{"TestReminderOnSunday"}, told3{"The day of the reminder is counted without looking at the day of the week.", "A reminder that would fall on a Sunday is sent on the Monday after it.", "Public holidays are not handled. The issue does not ask for them."})
	p.pass(30)
	p.approve(h.Attempt, "manager")
	p.push(box)
	p.pass(200)
	p.solved(sunday)

	// older work, so that the numbers mean something
	type old struct {
		days                             float64
		site                             bool
		title, body, file, before, after string
		test                             string
		solver, end                      string
	}
	for k, x := range []old{
		{38, false, "Letter says “1 days late”", "When a book is one day late, the letter says 1 days. It should say 1 day.", "internal/reminders/text.go", "\treturn fmt.Sprintf(\"%d days late\", n)", "\treturn plural(n, \"day\") + \" late\"", "TestOneDay", "model", "merged"},
		{36, true, "Reading hour is shown twice", "When I open the event calendar in May, the reading hour is there twice. It should be there once.", "src/events/list.js", "  return own.concat(shared)", "  return [...new Set([...own, ...shared])]", "shows each event once", "model", "merged"},
		{33, false, "Fee of a lost book has no cents", "When I print the bill, the fee is 12 instead of 12.50. It should show the cents.", "internal/fees/print.go", "\treturn strconv.Itoa(cents / 100)", "\treturn fmt.Sprintf(\"%d.%02d\", cents/100, cents%100)", "TestPrintCents", "model", "merged"},
		{31, false, "Long titles are cut in the middle of a letter", "When a title has an umlaut at the end of the line, the letter shows a strange sign. It should be cut between letters.", "internal/reminders/text.go", "\treturn title[:40]", "\treturn string([]rune(title)[:40])", "TestCutUmlaut", "model", "wrong"},
		{30, false, "Search ignores the second word", "When I search for kafka trial, I get everything by Kafka. I expected only The Trial.", "internal/catalogue/words.go", "\treturn strings.Fields(q)[:1]", "\treturn strings.Fields(q)", "TestTwoWords", "person", "merged"},
		{27, true, "Closed days are missing in the footer", "When I look at the footer in December, the 24th is not shown as closed. It should be.", "src/hours/footer.js", "  const days = week(now)", "  const days = week(now).map(withHolidays)", "footer shows holidays", "model", "merged"},
		{24, false, "Spaces at the end of an author name", "When I open the shelf list, some authors have a space at the end, so they are listed twice. They should be one.", "internal/catalogue/list.go", "\tname := row[2]", "\tname := strings.TrimSpace(row[2])", "TestAuthorSpaces", "script:format", "merged"},
		{21, false, "Letters to the same address are not joined", "When a family has three overdue books, three letters go out. I expected one.", "internal/reminders/batch.go", "\tkey := loan.ID", "\tkey := loan.Address", "TestOneLetter", "model", "undone"},
		{17, false, "Fee grows on closed days", "When the library is closed for a holiday, the fee still grows. It should stand still.", "internal/fees/days.go", "\treturn days", "\treturn days - closed(from, to)", "TestClosedDays", "model", "other"},
		{12, true, "Time of an event is one hour late", "When I open an event in summer, it says 19:00 instead of 18:00. It should be the local time.", "src/events/time.js", "  return d.toISOString().slice(11, 16)", "  return d.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit', timeZone: zone })", "summer time", "model", "merged"},
	} {
		p.ago(x.days)
		r, src := p.loans, []string{"github", "form", "desk"}[k%3]
		if x.site {
			if r = p.site; src == "github" {
				src = "api"
			}
		}
		i := p.file(r, x.title, x.body, []string{"R. Okafor", "Lena Voss", ""}[k%3], src)
		p.pass(int64(25 + 13*k))
		person, on := "", box
		if x.solver == "person" {
			person, on = "editor", "Mara's laptop"
		}
		id := p.queue(i, x.solver, person)
		take := int64(0)
		if person != "" {
			take = id
		}
		h := p.begin(on, take)
		p.act(on, h, step("git", fresh, "", "", 0, 900), step("write", "Changed "+x.file, "", "", 0, 2600))
		p.pass(int64(1 + k%4))
		if x.solver == "model" {
			p.used(h.Attempt, int64(5+k), int64(8200+1900*k))
		}
		p.hand(on, h, swap(x.file, x.before, x.after), []string{x.test}, told3{change: "One line in " + x.file + "."})
		p.pass(int64(40 + 7*k))
		switch x.end {
		case "wrong", "other":
			p.back(h.Attempt, "manager", x.end, map[string]string{"wrong": "Titles shorter than forty letters crash now.", "other": "Good, but we decided to change the rule for fees next year. Not now."}[x.end], "")
			if x.end == "wrong" {
				p.state(i, "manager", "done", "Solved by hand together with the new template.", "done", 0)
			} else {
				p.state(i, "manager", "declined", "The rule for fees changes next year.", "declined", 0)
			}
		default:
			by := "manager"
			p.approve(h.Attempt, by, "near", "tests")
			p.push(on)
			p.pass(120)
			p.solved(i)
			if x.end == "undone" {
				p.pass(3 * 1440)
				p.ok(p.s.tx(func(db store, later func(func())) error {
					o, err := db.One("SELECT * FROM issues WHERE id=?", i)
					if err != nil {
						return err
					}
					return p.s.reopen(db, later, o, p.who["editor"], "Two families in the same house got one letter together.")
				}))
			}
		}
	}

	// approved this morning
	p.ago(1.9)
	fee := p.file(p.loans, "Fee is charged for the last allowed day", "When somebody brings a book back on the day it is due, internal/fees/fee.go charges 20 cents. It should be free. One day later it should be 20 cents, not 40.", "R. Okafor", "github")
	p.pass(35)
	p.queue(fee, "model", "")
	h = p.begin(box, 0)
	p.act(box, h, step("git", fresh, "", "", 0, 800), step("read", "Read internal/fees/fee.go", "", "", 0, 1900), step("write", "Changed internal/fees/fee_test.go", "", "", 0, 3100), step("check", "Check “tests” failed (1)", "TestReturnOnTheLastDayIsFree\nTestOneDayLate", "", 1, 4000), step("write", "Changed internal/fees/fee.go", "", "", 0, 2500), step("check", "Check “tests” passed", "", "", 0, 4100))
	p.used(h.Attempt, 6, 9700)
	p.hand(box, h, p.diff("fee"), []string{"TestReturnOnTheLastDayIsFree", "TestOneDayLate"}, told3{"The day on which the book is due was counted as late.", "Only the days after it count.", "Bills that were already sent are not corrected."})
	p.pass(400)
	p.approve(h.Attempt, "manager")
	p.push(box)

	// two attempts that wait to be compared
	p.ago(.9)
	accent := p.file(p.loans, "Search does not find authors with an accent", "When I type perec, nothing is found. With Pérec, with the accent, the book is there. I expected to find it both ways, like in internal/catalogue/search.go for capitals.", "Lena Voss", "form")
	p.say(accent, "editor", "Happens at the desk every day. Nobody types the accent.", false)
	p.pass(20)
	p.queue(accent, "person", "editor")
	mine := a.DB.Int("SELECT MAX(id) FROM attempts")
	h = p.begin("Mara's laptop", mine)
	p.act("Mara's laptop", h, step("git", fresh, "", "", 0, 900), step("note", "A person works in the folder", "", "", 0, 0))
	p.pass(18)
	p.hand("Mara's laptop", h, p.diff("accent2"), []string{"TestFindWithoutAccent"}, told3{"Only capitals were made equal.", "é counts as e, in the shelf and in the words.", "Other accents are not covered."})
	p.pass(25)
	p.queue(accent, "model", "")
	h = p.begin(box, 0)
	p.act(box, h, step("git", fresh+" at "+demoSum("base")[:10], "", "", 0, 900), step("git", "Set up a folder of its own for slipway/issue-"+fmt.Sprint(accent)+"-2", "", "", 0, 300),
		step("read", "Listed the whole project", "", "", 0, 1800), step("read", "Read internal/catalogue/search.go", "", "", 0, 2100), step("read", "Read internal/catalogue/search_test.go", "", "", 0, 1700),
		step("write", "Changed internal/catalogue/search_test.go", "Three ways to type the name, each with one result.", "", 0, 4300),
		step("check", "Check “tests” failed (1)", "TestFindWithoutAccent", "--- FAIL: TestFindWithoutAccent (0.00s)\n    search_test.go:16: perec: got []\n    search_test.go:16: PEREC: got []\nFAIL\nFAIL\tlibrary/loans/internal/catalogue\t0.001s", 1, 3900),
		step("write", "Changed internal/catalogue/search.go", "", "", 0, 5200), step("check", "Check “tests” passed", "", "ok  \tlibrary/loans/internal/catalogue\t0.001s", 0, 4000), step("ask", "The model is done", "", "", 0, 1600),
		step("git", "Wrote the change as "+demoSum("head" + fmt.Sprint(h.Attempt))[:10], "", "", 0, 100), step("check", "Old code with the new tests: “tests” failed (1)", "TestFindWithoutAccent", "", 1, 3900), step("check", "Old code with the new tests: “vet” passed", "", "", 0, 900), step("check", "With the change: “tests” passed", "", "", 0, 4000), step("check", "With the change: “vet” passed", "", "", 0, 900))
	p.used(h.Attempt, 7, 14900)
	p.hand(box, h, p.diff("accent1"), []string{"TestFindWithoutAccent"}, told3{"Find compares small letters, but é and e are different small letters.", "Before comparing, common accents are taken off, in the shelf and in the words that were typed. A new test looks for the author in three spellings.", "ä, ö and ü stay as they are, because in German names they are letters of their own."})

	// a gate that stops a person, too
	p.ago(.4)
	empty := p.file(p.loans, "Empty search shows the whole catalogue", "When I press Enter in the search without typing anything, the page loads all 80,000 books and times out. It should show nothing.", "R. Okafor", "github")
	p.pass(10)
	const laptop = "Mara's laptop"
	p.queue(empty, "person", "editor")
	h = p.begin(laptop, a.DB.Int("SELECT MAX(id) FROM attempts"))
	p.act(laptop, h, step("git", fresh, "", "", 0, 900), step("note", "A person works in the folder", "", "", 0, 0))
	p.pass(12)
	p.hand(laptop, h, p.diff("empty"), []string{"TestEmptySearchFindsNothing"}, told3{"An empty text is part of every title.", "An empty search finds nothing. The time limit of the server is set as well.", ""})

	p.ago(.35)
	x := p.file(p.loans, "Reminder letters are not in the same font", "When I print letters, internal/reminders/text.go and the others are formatted differently. The code should be formatted like the rest.", "", "desk")
	p.pass(10)
	p.ago(.2)
	hours := p.file(p.site, "Opening hours show yesterday after midnight", "When I open src/hours/today.js at 00:30, the page says “today” with the hours of the day before. I expected the new day.", "Lena Voss", "form")
	p.ago(.006)
	p.queue(hours, "model", "")
	h = p.begin(box, 0)
	p.act(box, h, step("git", fresh, "", "", 0, 900), step("read", "Read src/hours/today.js", "", "", 0, 2100), step("write", "Changed src/hours/today.test.js", "", "", 0, 2900), step("check", "Check “tests” failed (1)", "shows the new day after midnight", "", 1, 5200), step("write", "Changed src/hours/today.js", "", "", 0, 2700))
	p.used(h.Attempt, 5, 7600)
	running := h.Attempt
	p.queue(x, "script:format", "")

	// what has just come in
	p.ago(.31)
	p.file(p.loans, "Books are broken", "Please fix soon, this is annoying.", "T. Lindqvist", "form")
	p.ago(.25)
	asked := p.file(p.loans, "Letter went to the wrong person", "My neighbour got my letter.", "Paula Reis", "form")
	p.pass(15)
	p.state(asked, "editor", "question", "Which address was on the letter, and do you still live there? The exact words of the first line help.", "asked", 0)
	p.ago(.15)
	p.file(p.loans, "perec not found in search", "When I search for the author perec, nothing is found. I expected the books by Pérec.", "T. Lindqvist", "form")
	p.ago(.11)
	p.file(p.site, "Holiday is missing in the opening hours", "When I look at src/hours/ for 6 January, the page says open. It should say closed, all branches are closed that day.", "R. Okafor", "api")
	p.ago(.08)
	p.file(p.loans, "Letter shows the fee without the currency", "When I print a reminder, the fee is “2.40”. It should be “2.40 €”. See internal/reminders/text.go.", "Lena Voss", "form")
	p.ago(.05)
	p.file(p.loans, "Should we send reminders by text message?", "Not sure if people want that. What do you think? It would need their numbers, so data protection has to look at it.", "", "desk")

	// the repository of examples/setup.sh
	e, err := p.s.addRepo(ws, owner, plan, Row{"name": "example/fares", "areas": "Fares: src/ | fare, price, ticket, pays", "second": 0})
	p.ok(err)
	fares, err := a.DB.One("SELECT * FROM repos WHERE id=?", e)
	p.ok(err)
	p.pass(20)
	p.file(fares, "A child pays as much as an adult", "When I run “sh src/fare.sh child”, it says 4. It should be 2.", "", "desk")
	if p.err != nil {
		return p.err
	}

	d := time.Unix(now, 0).UTC()
	a.Meter(ws, "attempts", a.DB.Int("SELECT COUNT(*) FROM attempts WHERE workspace_id=? AND created_at>=?", ws, time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC).Unix()))
	p.clock = now
	for _, q := range []struct {
		q    string
		args []any
	}{
		{"UPDATE attempts SET lease_until=? WHERE id=?", []any{now + 3650*86400, running}},
		{"UPDATE workers SET seen_at=? WHERE workspace_id=?", []any{now, ws}},
		{"DELETE FROM notifications WHERE user_id IN (SELECT user_id FROM members WHERE workspace_id=?) AND id NOT IN (SELECT id FROM notifications ORDER BY id DESC LIMIT 6)", []any{ws}},
	} {
		if _, err := a.DB.Run(q.q, q.args...); err != nil {
			return err
		}
	}
	return p.s.propose(l, p.who["manager"])
}

// propose decides one lesson and leaves two open, as they would come out of a few weeks of work.
func (s *service) propose(repo, by int64) error {
	first := s.a.DB.Int("SELECT id FROM lessons WHERE repo_id=? AND kind='guide' ORDER BY id LIMIT 1", repo)
	if first == 0 {
		return errors.New("demo: nothing was learnt")
	}
	r, err := s.a.DB.One("SELECT * FROM repos WHERE id=?", repo)
	if err != nil {
		return err
	}
	l, err := s.a.DB.One("SELECT * FROM lessons WHERE id=?", first)
	if err != nil {
		return err
	}
	if _, err := s.a.DB.Run("UPDATE repos SET guide=? WHERE id=?", strings.TrimSpace(r.S("guide")+"\n"+l.S("value")), repo); err != nil {
		return err
	}
	at := s.now() - 40*int64((24*time.Hour).Seconds())
	if _, err := s.a.DB.Run("UPDATE lessons SET status='accepted',user_id=?,ended_at=? WHERE id=?", by, at, first); err != nil {
		return err
	}
	ws := r.I("workspace_id")
	for _, x := range []Row{
		{"kind": "guide", "value": "Titles can be shorter than the space for them. Test the short case too.", "why": "A reviewer wrote this down for the next attempts.", "attempts": js([]int64{5})},
	} {
		x["workspace_id"], x["repo_id"], x["user_id"], x["created_at"] = ws, repo, by, s.now()-31*86400
		if _, err := s.a.DB.Insert("lessons", x); err != nil {
			return err
		}
	}
	return nil
}
