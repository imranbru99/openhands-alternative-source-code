package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imranbru99/openhands-alternative-source-code/internal/platform"
	"github.com/imranbru99/openhands-alternative-source-code/internal/wire"
	"github.com/imranbru99/openhands-alternative-source-code/internal/worker"
	"github.com/imranbru99/openhands-alternative-source-code/web"
)

// bench is a desk with two people, a stand-in for the model and real Git repositories on this disk.
type bench struct {
	t        *testing.T
	s        *service
	ws       int64
	ann, ben int64
	repo     int64
	skew     atomic.Int64
	calls    atomic.Int64
	mu       sync.Mutex
	reply    func(n int64, last string) (int, string)
	first    string // the first message the model got last time
	dir      string
	git      string // the repository of the team
	model    *httptest.Server
	desk     *httptest.Server
	stop     context.CancelFunc
	log      bytes.Buffer
}

const badFare = "#!/bin/sh\n# price of a ticket: adults 4, children 2\nif [ \"$1\" = child ]; then echo 4; else echo 4; fi\n"
const goodFare = "#!/bin/sh\n# price of a ticket: adults 4, children 2\nif [ \"$1\" = child ]; then echo 2; else echo 4; fi\n"
const fareTest = "#!/bin/sh\n[ \"$(sh src/fare.sh adult)\" = 4 ] || { echo '--- FAIL: adult'; bad=1; }\n"
const newTest = fareTest + "[ \"$(sh src/fare.sh child)\" = 2 ] || { echo '--- FAIL: child'; bad=1; }\nexit ${bad:-0}\n"

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{t: t, dir: t.TempDir()}
	b.model = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := b.calls.Add(1)
		var in struct{ Messages []struct{ Content string } }
		_ = json.NewDecoder(r.Body).Decode(&in)
		b.mu.Lock()
		if len(in.Messages) > 1 {
			b.first = in.Messages[1].Content
		}
		f := b.reply
		b.mu.Unlock()
		code, out := f(n, in.Messages[len(in.Messages)-1].Content)
		if code != 200 {
			http.Error(w, "secret detail sk-123", code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": out}}}, "usage": map[string]any{"total_tokens": 1000}})
	}))
	t.Cleanup(b.model.Close)
	b.git = filepath.Join(t.TempDir(), "team.git")
	b.put(map[string]string{"src/fare.sh": badFare, "test.sh": fareTest + "exit ${bad:-0}\n", "README.md": "Fares\n"})
	b.open()
	t.Cleanup(func() { b.close() })
	return b
}

func (b *bench) sh(dir string, args ...string) string {
	b.t.Helper()
	c := exec.Command(args[0], args[1:]...)
	c.Dir = dir
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + b.t.TempDir(), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Team", "GIT_AUTHOR_EMAIL=team@example.com", "GIT_COMMITTER_NAME=Team", "GIT_COMMITTER_EMAIL=team@example.com"}
	out, err := c.CombinedOutput()
	if err != nil {
		b.t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// put commits files to the main branch of the team's repository.
func (b *bench) put(files map[string]string) string {
	b.t.Helper()
	if _, err := os.Stat(b.git); err != nil {
		b.sh("/", "git", "init", "-q", "--bare", "-b", "main", b.git)
	}
	d := b.t.TempDir()
	b.sh(d, "git", "init", "-q", "-b", "main")
	b.sh(d, "git", "remote", "add", "origin", b.git)
	if strings.Contains(b.sh(d, "git", "ls-remote", "origin"), "refs/heads/main") {
		b.sh(d, "git", "pull", "-q", "origin", "main")
	}
	for n, s := range files {
		p := filepath.Join(d, n)
		b.ok(os.MkdirAll(filepath.Dir(p), 0o755))
		if to, ok := strings.CutPrefix(s, "link:"); ok {
			b.ok(os.Symlink(to, p))
			continue
		}
		b.ok(os.WriteFile(p, []byte(s), 0o644))
	}
	b.sh(d, "git", "add", "-A", "-f")
	b.sh(d, "git", "commit", "-q", "-m", "state")
	b.sh(d, "git", "push", "-q", "origin", "main")
	return b.sh(d, "git", "rev-parse", "HEAD")
}

func (b *bench) open() {
	a, err := platform.New(platform.Config{DataDir: b.dir, Secret: "x", LLMBase: b.model.URL, LLMModel: "fake", BaseURL: "http://x"}, Brand, web.FS)
	b.ok(err)
	bg, stop := context.WithCancel(context.Background())
	b.stop = stop
	b.s = newService(bg, a)
	b.s.now = func() int64 { return time.Now().Unix() + b.skew.Load() }
	b.ok(b.s.prepare())
	if b.ws == 0 {
		b.ann, _ = a.CreateUser("Ann", "ann@x.test", "password-1", "user")
		b.ben, _ = a.CreateUser("Ben", "ben@x.test", "password-1", "user")
		b.ws, err = a.CreateWorkspace("W", b.ann)
		b.ok(err)
		b.ok(a.AddMember(b.ws, b.ben, "editor"))
		_, err = a.DB.Run("UPDATE workspaces SET plan='large' WHERE id=?", b.ws)
		b.ok(err)
		b.repo, err = b.s.addRepo(b.ws, b.ann, a.PlanOf(Row{"plan": "large"}), Row{"name": "team/fares", "areas": "Fares: src/ | fare, price, ticket", "protected": "deploy/", "max_requests": 12, "web": "https://git.example.com/team/fares", "host": "github"})
		b.ok(err)
	}
	b.desk = httptest.NewServer(a.Handler())
}

func (b *bench) close() {
	b.stop()
	b.desk.CloseClientConnections()
	b.desk.Close()
	b.s.out.Wait()
	_ = b.s.a.DB.Close()
}

func (b *bench) ok(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) refused(err error, part string) {
	b.t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		b.t.Fatalf("expected a refusal with %q, got %v", part, err)
	}
}

// machine is a worker with its own folder and token.
type machine struct {
	b    *bench
	id   int64
	tok  string
	dir  string
	conf map[string]any
}

func (b *bench) machine(change func(repo map[string]any)) *machine {
	b.t.Helper()
	m := &machine{b: b, dir: b.t.TempDir(), tok: "sw_" + platform.Token(24)}
	var err error
	m.id, err = b.s.a.DB.Insert("workers", Row{"workspace_id": b.ws, "name": "box", "hash": platform.Hash(m.tok), "user_id": b.ann, "created_at": b.s.now()})
	b.ok(err)
	repo := map[string]any{"url": b.git, "push": true, "model": true, "checks": map[string]any{"tests": map[string]any{"run": []string{"sh", "test.sh"}, "seconds": 20}}}
	if change != nil {
		change(repo)
	}
	m.conf = map[string]any{"server": b.desk.URL, "token_file": "token", "work": "work", "repos": map[string]any{"team/fares": repo}}
	b.ok(os.WriteFile(filepath.Join(m.dir, "token"), []byte(m.tok+"\n"), 0o600))
	m.hello()
	return m
}

func (m *machine) load() *worker.Config {
	m.b.t.Helper()
	m.conf["server"] = m.b.desk.URL
	j, _ := json.Marshal(m.conf)
	f := filepath.Join(m.dir, "worker.json")
	m.b.ok(os.WriteFile(f, j, 0o600))
	c, err := worker.Load(f)
	m.b.ok(err)
	return c
}

func (m *machine) hello() {
	m.b.t.Helper()
	code, out := m.call("hello", wire.Hello{Version: "t", Offers: m.load().Offers()})
	if code != 200 {
		m.b.t.Fatal(code, out)
	}
}

// work runs the real worker until nothing is left.
func (m *machine) work() {
	m.b.t.Helper()
	cx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	m.b.ok(worker.New(m.load(), strings.NewReader(""), &m.b.log).Run(cx, true))
}

// call speaks to the desk like a worker, without one.
func (m *machine) call(name string, in any) (int, map[string]any) {
	m.b.t.Helper()
	j, _ := json.Marshal(in)
	rq, _ := http.NewRequest("POST", m.b.desk.URL+"/api/v1/worker/"+name, bytes.NewReader(j))
	rq.Header.Set("Authorization", "Bearer "+m.tok)
	rs, err := http.DefaultClient.Do(rq)
	m.b.ok(err)
	defer rs.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(rs.Body).Decode(&out)
	return rs.StatusCode, out
}

func (b *bench) issue(title, body string) int64 {
	b.t.Helper()
	repo, err := repoOf(b.s.a.DB, b.ws, b.repo)
	b.ok(err)
	var id int64
	b.ok(b.s.tx(func(db store, later func(func())) (err error) {
		id, _, err = b.s.file(db, later, repo, arrival{title: title, body: body, source: "desk", user: b.ann})
		return err
	}))
	return id
}

func (b *bench) fare() int64 {
	return b.issue("Children pay the full price", "When I ask for the price of a child in src/fare.sh I get 4. It should be 2.")
}

func (b *bench) queue(issue int64, solver string) int64 {
	b.t.Helper()
	id, err := b.s.queue(b.ws, issue, solver, 0, b.ann)
	b.ok(err)
	return id
}

func (b *bench) at(id int64) Row {
	b.t.Helper()
	t, err := attemptOf(b.s.a.DB, b.ws, id)
	b.ok(err)
	return t
}

func (b *bench) status(issue int64) string {
	i, err := issueOf(b.s.a.DB, b.ws, issue)
	b.ok(err)
	return i.S("status")
}

func (b *bench) approve(id, uid int64, seen ...string) error {
	t := b.at(id)
	return b.s.tx(func(db store, later func(func())) error {
		return b.s.approve(db, later, t, uid, sum(t.S("patch")), seen, "")
	})
}

func (b *bench) back(id int64, reason, text string, files []string, remember string) {
	b.t.Helper()
	t := b.at(id)
	b.ok(b.s.tx(func(db store, later func(func())) error {
		return b.s.back(db, later, t, b.ann, reason, text, files, remember)
	}))
}

func (b *bench) steps(id int64) string {
	rs, _ := b.s.a.DB.All("SELECT title,detail,output FROM steps WHERE attempt_id=? ORDER BY seq", id)
	out := ""
	for _, r := range rs {
		out += r.S("title") + "\n" + r.S("detail") + "\n" + r.S("output") + "\n"
	}
	return out
}

func do(v map[string]any) string { j, _ := json.Marshal(v); return string(j) }

// good lets the model repair the fare in the way a careful one would.
func good(n int64, _ string) (int, string) {
	switch n {
	case 1:
		return 200, "I look first.\n```json\n" + do(map[string]any{"do": "read", "path": "src/fare.sh"}) + "\n```"
	case 2:
		return 200, do(map[string]any{"do": "write", "path": "test.sh", "text": newTest})
	case 3:
		return 200, do(map[string]any{"do": "check", "name": "tests"})
	case 4:
		return 200, do(map[string]any{"do": "replace", "path": "src/fare.sh", "old": "= child ]; then echo 4", "new": "= child ]; then echo 2"})
	}
	return 200, do(map[string]any{"do": "done", "cause": "Both branches gave 4.", "change": "Children pay 2.", "look": "The amount."})
}

func script(dir, name, text string) map[string]any {
	p := filepath.Join(dir, name+".sh")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		panic(err)
	}
	return map[string]any{"run": []string{"sh", p}, "seconds": 20}
}

// scripted is a machine whose script does what the text says, in the folder of the attempt.
func (b *bench) scripted(text string) *machine {
	b.t.Helper()
	d := b.t.TempDir()
	return b.machine(func(r map[string]any) { r["scripts"] = map[string]any{"fix": script(d, "fix", text)} })
}

const repair = "cat > src/fare.sh <<'X'\n" + goodFare + "X\ncat > test.sh <<'X'\n" + newTest + "X\n"

func (b *bench) try(text string) (int64, Row) {
	b.t.Helper()
	m := b.scripted(text)
	i := b.issue(fmt.Sprintf("Children pay the full price %d", time.Now().UnixNano()), "When I ask for the price of a child in src/fare.sh I get 4. It should be 2.")
	id := b.queue(i, "script:fix")
	m.work()
	_, err := b.s.a.DB.Run("UPDATE workers SET status='revoked' WHERE id=?", m.id)
	b.ok(err)
	return id, b.at(id)
}
