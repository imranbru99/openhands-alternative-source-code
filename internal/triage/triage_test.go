package triage

import (
	"strings"
	"testing"
)

const demoAreas = "Timetable: internal/timetable/ | sailing, departure\nTickets: internal/tickets/, web/basket.js | ticket, basket"

func TestJudge(t *testing.T) {
	as, err := ParseAreas(demoAreas)
	if err != nil || len(as) != 2 {
		t.Fatal(err)
	}
	words := []Word{{"harbour master", "person", "ask Ines first"}, {"passengers waiting", "urgent", ""}}
	for _, c := range []struct {
		title, body, kind, area, size string
		fit                           bool
		missing                       string
	}{
		{"Last sailing is missing on Sundays", "When I open the timetable for a Sunday, the 22:10 is not there. It should be listed.", "bug", "Timetable", "small", true, ""},
		{"Basket is broken", "please fix", "bug", "Tickets", "small", false, "steps,expected,version"},
		{"How do I change a ticket?", "I bought one", "question", "Tickets", "medium", false, ""},
		{"Rewrite the timetable", "We need a new page. It should be redesigned from scratch and be faster on phones than it is now, for everybody.", "wish", "Timetable", "large", false, ""},
		{"Panic in fares", "panic: runtime error: index out of range [3] with length 3\ninternal/tickets/fare.go:31", "bug", "Tickets", "small", true, ""},
		{"Wrong price in basket", "1. Add two tickets. The login is fine. Total should be 20.", "bug", "Tickets", "small", false, ""},
		{"Wrong sailing", "When I open it the harbour master name is wrong, it should be Ines", "bug", "Timetable", "small", false, ""},
	} {
		v := Judge(c.title, c.body, as, []string{"db/"}, words)
		if v.Kind != c.kind || v.Area != c.area || v.Size != c.size || v.Fit != c.fit || strings.Join(v.Missing, ",") != c.missing {
			t.Errorf("%s: %+v", c.title, v)
		}
	}
	if v := Judge("Passengers waiting: departure wrong", "", as, nil, words); !v.Urgent {
		t.Error("urgent")
	}
	if v := Judge("Error in db/001.sql", "When I run it, it should work", as, []string{"db/"}, nil); v.Fit {
		t.Error("protected file")
	}
	Judge(strings.Repeat("İ", 400), "\u202eabc", as, nil, words)
	if _, err := ParseAreas("no colon"); err == nil {
		t.Error("areas")
	}
}

func TestSimilar(t *testing.T) {
	old := []Paper{{1, "Sunday sailings missing from timetable", "The 22:10 on Sunday is not shown"}, {2, "Basket forgets children", "Reload the basket and the child fare is gone"}, {3, "Crash", "panic: runtime error: index out of range [7] with length 7\nfoo"}, {4, "Typo on the contact page", "harbor / harbour"}}
	got := Similar(Paper{9, "Timetable: last Sunday sailing is missing", "The boat at 22:10 on Sundays does not appear in the timetable"}, old, 30)
	if len(got) == 0 || got[0].ID != 1 || got[0].Percent < 45 || len(got) > 1 {
		t.Errorf("%+v", got)
	}
	got = Similar(Paper{9, "Fares fall over", "panic: runtime error: index out of range [3] with length 3"}, old, 60)
	if len(got) != 1 || got[0].ID != 3 {
		t.Errorf("%+v", got)
	}
	if got := Similar(Paper{9, "", ""}, old, 1); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}
