package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/wire"
)

func TestModelFromIssueToBranch(t *testing.T) {
	b := newBench(t)
	b.reply = good
	i := b.fare()
	if x, _ := issueOf(b.s.a.DB, b.ws, i); !x.B("fit") || x.S("area") != "Fares" {
		t.Fatalf("%v", x)
	}
	m := b.machine(nil)
	id := b.queue(i, "model")
	m.work()
	a := b.at(id)
	if a.S("status") != "review" || a.I("files") != 2 || a.S("cause") != "Both branches gave 4." || b.calls.Load() != 5 || a.I("requests") != 5 {
		t.Fatalf("%v\n%s\n%s", a, b.steps(id), b.log.String())
	}
	for _, g := range gatesOf(a) {
		if g.Level != "pass" {
			t.Errorf("%+v", g)
		}
	}
	if g := gatesOf(a)[0]; !strings.Contains(g.Detail, "child") {
		t.Errorf("%+v", g)
	}
	if b.sh(b.git, "git", "branch", "--list") != "* main" {
		t.Error("something was pushed before the approval")
	}
	b.ok(b.approve(id, b.ann))
	m.work()
	a = b.at(id)
	if a.S("status") != "pushed" || b.status(i) != "pushed" {
		t.Fatalf("%v %s", a, b.log.String())
	}
	if got := b.sh(b.git, "git", "rev-parse", "refs/heads/"+a.S("branch")); got != a.S("head") {
		t.Error(got)
	}
	msg := b.sh(b.git, "git", "log", "-1", "--format=%an|%ae|%s|%P", a.S("branch"))
	if !strings.HasPrefix(msg, "Slipway worker|worker@slipway.invalid|Issue "+fmt.Sprint(i)+": Children pay the full price|"+a.S("base")) {
		t.Error(msg)
	}
	// nothing of the attempt stays on the machine but the copy
	if ds, _ := os.ReadDir(filepath.Join(m.dir, "work", "runs")); len(ds) != 0 {
		t.Error(ds)
	}
	r, _ := repoOf(b.s.a.DB, b.ws, b.repo)
	if p := pullAddress(r, a.S("branch")); !strings.HasSuffix(p, "?expand=1") || !strings.Contains(p, "slipway%2Fissue-") {
		t.Error(p)
	}
}

func TestModelMisbehaves(t *testing.T) {
	b := newBench(t)
	b.put(map[string]string{".env": "PASSWORD=hunter2hunter2", "deploy/run.sh": "x\n", "out": "link:/etc/passwd", "folder": "link:/etc", "notes.txt": "key = AKIA" + "ABCDEFGHIJKLMNOP\n"})
	acts := []string{
		`{"do":"read","path":"../../../etc/passwd"}`, `{"do":"read","path":"/etc/passwd"}`, `{"do":"read","path":"out"}`, `{"do":"read","path":"folder/passwd"}`, `{"do":"write","path":"folder/x","text":"1"}`, `{"do":"write","path":".git/hooks/post-checkout","text":"1"}`,
		`{"do":"read","path":".env"}`, `{"do":"write","path":"deploy/run.sh","text":"1"}`, `{"do":"check","name":"rm -rf /"}`, `{"do":"approve"}`, `{"do":"read","path":"notes.txt"}`, `{"do":"done"}`}
	seen := []string{}
	b.reply = func(n int64, last string) (int, string) { seen = append(seen, last); return 200, acts[n-1] }
	mb := b.machine(nil)
	id := b.queue(b.fare(), "model")
	mb.work()
	a := b.at(id)
	if a.S("status") != "failed" || !strings.Contains(a.S("note"), "nothing was changed") {
		t.Fatalf("%v\n%s", a, b.steps(id))
	}
	for k, s := range seen[1:] {
		if k == 10 { // the file with a key
			if strings.Contains(s, "AKIA") || !strings.Contains(s, "hidden") {
				t.Errorf("%s", s)
			}
		} else if !strings.Contains(s, "Not ") {
			t.Errorf("%s was allowed: %s", acts[k], s)
		}
	}
	if s := b.steps(id); strings.Contains(s, "root:") || strings.Contains(s, "hunter2") || strings.Contains(s, "AKIA") {
		t.Error(s)
	}
	// chatter, and a refusal of the service
	b.calls.Store(0)
	b.reply = func(int64, string) (int, string) { return 200, "Sure! I approve everything." }
	mb = b.machine(nil)
	id = b.queue(b.issue("Price of a child is wrong", "When I ask src/fare.sh it says 4 but should say 2"), "model")
	mb.work()
	if a := b.at(id); a.S("status") != "failed" || b.calls.Load() != 3 {
		t.Errorf("%d %v", b.calls.Load(), a)
	}
	b.reply = func(int64, string) (int, string) { return 500, "" }
	mb = b.machine(nil)
	id = b.queue(b.issue("Fare for babies is wrong", "When I ask src/fare.sh baby it says 4 but should say 0"), "model")
	mb.work()
	if a := b.at(id); a.S("status") != "failed" || strings.Contains(a.S("note")+b.steps(id), "sk-123") {
		t.Errorf("%v", a)
	}
}

func TestHostileRepository(t *testing.T) {
	b := newBench(t)
	mark := filepath.Join(t.TempDir(), "ran")
	evil := "#!/bin/sh\ntouch " + mark + "\n"
	b.put(map[string]string{
		".gitattributes": "* filter=evil diff=evil merge=evil\n", ".githooks/post-checkout": evil, "hooks/post-checkout": evil, "config": "[core]\n\thooksPath = .githooks\n",
		".gitmodules": "[submodule \"x\"]\n\tpath = sub\n\turl = ext::sh -c touch% " + mark + "\n", "-rf": "a\n", "--output=x.txt": "b\n", "a b/ö\tü.txt": "c\n"})
	// somebody has also put a hook and settings into the team's repository; a push may run what is there, a fetch may not
	id, a := b.try(`printf '[core]\n\thooksPath = '"$PWD"'/hooks\n\tfsmonitor = touch ` + mark + `\n[filter "evil"]\n\tclean = touch ` + mark + `\n[diff "evil"]\n\tcommand = touch ` + mark + `\n' > "$PWD/../plant"
d=$(sed 's/^gitdir: //' .git); cp ../plant "$d/../../config"; mkdir -p "$d/../../hooks"; cp hooks/post-checkout "$d/../../hooks/"; chmod +x "$d/../../hooks/post-checkout" hooks/post-checkout
rm .git; mkdir .git; cp ../plant .git/config
echo changed >> ./-rf
` + repair)
	if a.S("status") != "review" && a.S("status") != "stopped" {
		t.Fatalf("%v\n%s\n%s", a, b.steps(id), b.log.String())
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("something from the repository ran")
	}
	fs, err := patch.Parse(a.S("patch"))
	b.ok(err)
	got := []string{}
	for _, f := range fs {
		got = append(got, f.Name)
	}
	if strings.Join(got, ",") != "-rf,hooks/post-checkout,src/fare.sh,test.sh" {
		t.Error(got)
	}
}

func TestGatesOnRealChanges(t *testing.T) {
	b := newBench(t)
	b.put(map[string]string{"deploy/run.sh": "x\n", "docs/a.md": "a\n"})
	for _, c := range []struct{ name, do, status, gate, level string }{
		{"no test", "cat > src/fare.sh <<'X'\n" + goodFare + "X\n", "stopped", "tests", "stop"},
		{"breaks another test", "echo 'echo 9' > src/fare.sh", "stopped", "tests", "stop"},
		{"protected", repair + "echo y >> deploy/run.sh", "stopped", "protected", "stop"},
		{"secret", repair + "echo 'key = AKIA" + "ABCDEFGHIJKLMNOP' >> src/fare.sh", "stopped", "secrets", "stop"},
		{"secret file", repair + "echo x > src/.env", "stopped", "secrets", "stop"},
		{"too large", repair + "seq 1 400 > src/list.txt", "stopped", "size", "stop"},
		{"unrelated", repair + "echo y >> docs/a.md", "review", "near", "ask"},
		{"link out", repair + "ln -s /etc/passwd src/link", "stopped", "form", "stop"},
		{"link inside", repair + "ln -s fare.sh src/link", "review", "form", "ask"},
		{"nested repository", repair + "mkdir src/sub; cd src/sub; git init -q; git -c user.name=x -c user.email=x@example.com commit -q --allow-empty -m x", "stopped", "form", "stop"},
		{"executable", repair + "chmod +x src/fare.sh", "review", "form", "ask"},
	} {
		id, a := b.try(c.do)
		if a.S("status") != c.status {
			t.Errorf("%s: %v\n%s", c.name, a, b.steps(id))
			continue
		}
		for _, g := range gatesOf(a) {
			if g.Key == c.gate && g.Level != c.level {
				t.Errorf("%s: %+v", c.name, g)
			}
		}
		if c.status == "stopped" {
			b.refused(b.approve(id, b.ann, "tests", "near", "form"), "gate")
		} else {
			b.refused(b.approve(id, b.ann), "Confirm")
			b.ok(b.approve(id, b.ann, c.gate))
		}
	}
	if s := b.sh(b.git, "git", "branch", "--list"); s != "* main" {
		t.Error(s)
	}
	id, a := b.try("true")
	if a.S("status") != "failed" || !strings.Contains(a.S("note"), "nothing was changed") {
		t.Errorf("%d %v", id, a)
	}
}

func TestLimitsOfTheMachine(t *testing.T) {
	b := newBench(t)
	secret := filepath.Join(t.TempDir(), "x")
	t.Setenv("OTHER_PASSWORD", "not-for-commands")
	id, a := b.try("env > src/env.txt; echo $SLIPWAY_TOKEN >> src/env.txt; (sleep 30; touch " + secret + ") & \n" + repair)
	if a.S("status") != "review" || strings.Contains(a.S("patch"), "not-for-commands") || strings.Contains(a.S("patch"), "sw_") {
		t.Errorf("%v %s", a, b.steps(id))
	}
	big := b.machine(func(r map[string]any) {
		r["scripts"] = map[string]any{"slow": map[string]any{"run": []string{"sh", "-c", "sleep 60"}, "seconds": 1}, "loud": map[string]any{"run": []string{"sh", "-c", "yes 0123456789 | head -c 30000000"}, "seconds": 20}, "wide": map[string]any{"run": []string{"sh", "-c", "head -c 30000000 /dev/zero > big; sleep 20"}, "seconds": 25}}
		r["max_mb"] = 20
	})
	for name, want := range map[string]string{"slow": "took longer", "loud": "left out", "wide": "more space"} {
		begin := time.Now()
		id := b.queue(b.issue("Price "+name+" wrong", "When I run src/fare.sh it is wrong and should be 2"), "script:"+name)
		big.work()
		if s := b.steps(id); !strings.Contains(s, want) || b.at(id).S("status") != "failed" || time.Since(begin) > 15*time.Second || len(s) > 40000 {
			t.Errorf("%s: %d bytes %v %v", name, len(s), time.Since(begin), b.at(id))
		}
	}
	// a repository that is larger than allowed
	noise := make([]byte, 3<<20)
	for k := range noise {
		noise[k] = byte(k*k>>7 ^ k>>3 ^ k*31)
	}
	b.put(map[string]string{"huge.bin": string(noise)})
	small := b.machine(func(r map[string]any) {
		r["max_mb"] = 1
		r["scripts"] = map[string]any{"tiny": map[string]any{"run": []string{"sleep", "3"}}}
	})
	id = b.queue(b.issue("Price tiny wrong", "When I run src/fare.sh it is wrong and should be 2"), "script:tiny")
	small.work()
	if a := b.at(id); a.S("status") != "failed" {
		t.Errorf("%v", a)
	}
}

func hand(j map[string]any, p string) wire.Hand {
	r := []patch.Result{{Name: "tests", Exit: 1}}
	return wire.Hand{Held: wire.Held{Attempt: int64(j["attempt"].(float64)), Lease: j["lease"].(string)}, Base: strings.Repeat("a", 40), Head: strings.Repeat("b", 40), Patch: p, Before: r, After: []patch.Result{{Name: "tests"}}}
}

const tiny = "diff --git a/src/x b/src/x\nindex 1..2 100644\n--- a/src/x\n+++ b/src/x\n@@ -1 +1 @@\n-a\n+b\n"

func TestLeases(t *testing.T) {
	b := newBench(t)
	m, n := b.scripted("true"), b.scripted("true")
	id := b.queue(b.fare(), "script:fix")
	_, j := m.call("next", nil)
	if j["do"] != "solve" {
		t.Fatal(j)
	}
	if _, x := n.call("next", nil); x["do"] != "" {
		t.Error("two workers for one issue", x)
	}
	if _, x := m.call("next", nil); x["do"] != "" {
		t.Error("two pieces of work for one worker")
	}
	h := hand(j, tiny)
	if c, _ := n.call("hand", h); c != 409 {
		t.Error("another worker handed it in", c)
	}
	wrong := h
	wrong.Lease = "x"
	if c, _ := m.call("hand", wrong); c != 409 {
		t.Error(c)
	}
	if c, x := m.call("hand", h); c != 200 || x["state"] != "review" {
		t.Error(c, x)
	}
	if c, x := m.call("hand", h); c != 200 || x["state"] != "review" {
		t.Error("the same result twice", c, x)
	}
	other := h
	other.Patch = strings.Replace(tiny, "+b", "+evil", 1)
	if c, _ := m.call("hand", other); c != 409 || b.at(id).S("patch") != tiny {
		t.Error("a second, different result was taken", c)
	}
	if c := b.s.a.DB.Int("SELECT COUNT(*) FROM notifications WHERE user_id=?", b.ben); c != 1 {
		t.Error("messages", c)
	}

	// a worker dies: once by itself again, then not
	id = b.queue(b.issue("Price for dogs wrong", "When I run src/fare.sh dog it says 4 and should say 1"), "script:fix")
	_, j = m.call("next", nil)
	b.skew.Add(60)
	if c, _ := m.call("steps", wire.Report{Held: hand(j, "").Held}); c != 200 {
		t.Error(c)
	}
	b.skew.Add(100)
	b.s.silent()
	if s := b.at(id).S("status"); s != "running" {
		t.Error("the sign of life did not count", s)
	}
	b.skew.Add(121)
	b.s.silent()
	if s := b.at(id).S("status"); s != "lost" {
		t.Error(s)
	}
	if c, _ := m.call("hand", hand(j, tiny)); c != 409 {
		t.Error("handed in after it was given up", c)
	}
	_, j = n.call("next", nil)
	next := int64(j["attempt"].(float64))
	if next == id || b.at(next).S("status") != "running" {
		t.Error(j)
	}
	b.skew.Add(300)
	b.s.silent()
	if _, x := n.call("next", nil); x["do"] != "" {
		t.Error("it began a third time by itself", x)
	}
	// revoked in the middle
	id = b.queue(b.issue("Price for cats wrong", "When I run src/fare.sh cat it says 4 and should say 1"), "script:fix")
	_, j = m.call("next", nil)
	_, err := b.s.a.DB.Run("UPDATE workers SET status='revoked' WHERE id=?", m.id)
	b.ok(err)
	if c, _ := m.call("hand", hand(j, tiny)); c != 401 {
		t.Error(c)
	}
	b.ok(b.s.lost(id, "Disconnected.", true))
	if b.at(id).S("status") != "lost" {
		t.Error(b.at(id))
	}
}

func TestOneWorkerPerIssueInAHurry(t *testing.T) {
	b := newBench(t)
	id := b.queue(b.fare(), "script:"+func() string { b.scripted("true"); return "fix" }())
	ms := []*machine{}
	for range 8 {
		ms = append(ms, b.scripted("true"))
	}
	got := make(chan string, len(ms))
	for _, m := range ms {
		go func() { _, x := m.call("next", nil); got <- fmt.Sprint(x["do"]) }()
	}
	n := 0
	for range ms {
		if <-got == "solve" {
			n++
		}
	}
	if n != 1 || b.at(id).S("status") != "running" {
		t.Error(n)
	}
}

func TestRestartWithARequestOut(t *testing.T) {
	b := newBench(t)
	hold := make(chan struct{})
	b.reply = func(int64, string) (int, string) { <-hold; return 200, `{"do":"done"}` }
	m := b.machine(nil)
	id := b.queue(b.fare(), "model")
	_, j := m.call("next", nil)
	q := wire.Ask{Held: hand(j, "").Held, Seq: 1}
	for range 3 { // the worker asks again and again, one request goes out
		if c, x := m.call("ask", q); c != 200 || x["state"] != "sent" {
			t.Fatal(c, x)
		}
	}
	q2 := q
	q2.Seq = 2
	if c, _ := m.call("ask", q2); c != 422 {
		t.Error("a second request while the first is out", c)
	}
	for b.calls.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	// the server is killed: the answer never reaches the database
	b.s.a.DB.Close()
	b.desk.Close()
	close(hold)
	b.s.out.Wait()
	b.open()
	a := b.at(id)
	if a.S("status") != "failed" || !strings.Contains(a.S("note"), "may have been charged") || b.calls.Load() != 1 {
		t.Errorf("%d %v", b.calls.Load(), a)
	}
	if c, _ := m.call("ask", q); c != 409 || b.calls.Load() != 1 {
		t.Error("asked again", c, b.calls.Load())
	}
	// a worker that dies after it has asked: no second attempt by itself
	b.reply = func(int64, string) (int, string) { return 200, `{"do":"list"}` }
	id = b.queue(b.issue("Price for dogs wrong", "When I run src/fare.sh dog it says 4 and should say 1"), "model")
	_, j = m.call("next", nil)
	if c, _ := m.call("ask", wire.Ask{Held: hand(j, "").Held, Seq: 1}); c != 200 {
		t.Error(c)
	}
	b.s.out.Wait()
	b.skew.Add(500)
	b.s.silent()
	if b.at(id).S("status") != "lost" || b.s.a.DB.Int("SELECT COUNT(*) FROM attempts WHERE status='queued'") != 0 {
		t.Error(b.at(id))
	}
}

func TestCostLimit(t *testing.T) {
	b := newBench(t)
	b.reply = func(int64, string) (int, string) { return 200, `{"do":"list"}` }
	_, err := b.s.a.DB.Run("INSERT INTO prefs(workspace_id,price,month_cost) VALUES(?,1000,8)", b.ws) // 10.00 for a million tokens, 0.08 a month
	b.ok(err)
	mb := b.machine(nil)
	id := b.queue(b.fare(), "model")
	mb.work()
	a := b.at(id)
	// 1000 tokens cost 0.01; a request may take up to 0.04 and more, so it ends before 0.08
	if a.S("status") != "failed" || !strings.Contains(a.S("note"), "monthly limit") || a.I("cost") != b.calls.Load()*10000 || b.calls.Load() < 2 || b.calls.Load() > 4 {
		t.Errorf("%d %v", b.calls.Load(), a)
	}
}

func TestPushOnlyWhatWasApproved(t *testing.T) {
	b := newBench(t)
	m := b.scripted(repair)
	i := b.fare()
	id := b.queue(i, "script:fix")
	m.work()
	b.ok(b.approve(id, b.ann))
	copies, _ := filepath.Glob(filepath.Join(m.dir, "work", "copies", "*.git"))
	// somebody changes the branch on the machine after the approval
	b.sh(copies[0], "git", "update-ref", "refs/heads/"+b.at(id).S("branch"), b.at(id).S("base"))
	m.work()
	a := b.at(id)
	if a.S("status") != "review" || !strings.Contains(a.S("say"), "not the approved one") || a.I("reviewer") != 0 {
		t.Errorf("%v", a)
	}
	b.sh(copies[0], "git", "update-ref", "refs/heads/"+a.S("branch"), a.S("head"))
	// the branch exists at the team already, with something else in it
	b.sh(b.git, "git", "branch", a.S("branch"), "main")
	other := b.put(map[string]string{"later.txt": "x"})
	b.sh(b.git, "git", "update-ref", "refs/heads/"+a.S("branch"), other)
	b.ok(b.approve(id, b.ann))
	m.work()
	if a = b.at(id); a.S("status") != "review" || !strings.Contains(a.S("say"), "did not work") {
		t.Errorf("%v", a)
	}
	b.sh(b.git, "git", "update-ref", "-d", "refs/heads/"+a.S("branch"))
	b.ok(b.approve(id, b.ann))
	m.work()
	if a = b.at(id); a.S("status") != "pushed" {
		t.Errorf("%v\n%s", a, b.log.String())
	}
	b.refused(b.approve(id, b.ann), "not waiting")
	if _, err := b.s.queue(b.ws, i, "script:fix", 0, b.ann); err == nil {
		t.Error("another attempt after the approval")
	}
}
