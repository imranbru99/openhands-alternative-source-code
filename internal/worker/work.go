package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/wire"
)

// Version is reported to the desk.
const Version = "1.0"

// Worker takes one issue at a time.
type Worker struct {
	c    *Config
	d    *desk
	in   *bufio.Reader
	say  io.Writer
	lock *os.File
}

// New prepares the folders. Only one worker can use a folder at a time.
func New(c *Config, in io.Reader, say io.Writer) *Worker {
	return &Worker{c: c, d: newDesk(c), in: bufio.NewReader(in), say: say}
}

func (w *Worker) printf(f string, a ...any) { fmt.Fprintf(w.say, f+"\n", a...) }

func (w *Worker) begin() error {
	if err := os.MkdirAll(w.c.Work, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(w.c.Work, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		_ = f.Close()
		return errors.New("another worker is using the folder " + w.c.Work)
	}
	w.lock = f
	return nil
}

func (w *Worker) hello(cx context.Context) error {
	var out struct{ Name string }
	if err := w.d.send(cx, "hello", wire.Hello{Version: Version, Offers: w.c.Offers()}, &out); err != nil {
		return err
	}
	w.printf("Connected as “%s”.", patch.Clean(out.Name, 60))
	return nil
}

// Run works until cx ends, or until nothing is left when once is set.
func (w *Worker) Run(cx context.Context, once bool) error {
	if err := w.begin(); err != nil {
		return err
	}
	defer w.lock.Close()
	// what a killed worker has left behind
	runs := filepath.Join(w.c.Work, "runs")
	if ds, err := os.ReadDir(runs); err == nil {
		for _, d := range ds {
			remove(filepath.Join(runs, d.Name()))
		}
	}
	if err := w.hello(cx); err != nil {
		return err
	}
	told := time.Now()
	for cx.Err() == nil {
		var j wire.Job
		err := w.d.send(cx, "next", struct{}{}, &j)
		if err != nil {
			if cx.Err() != nil {
				return nil
			}
			return err
		}
		if j.Do == "" {
			if once {
				return nil
			}
			if time.Since(told) > 5*time.Minute { // the desk may have been set up anew
				if err := w.d.send(cx, "hello", wire.Hello{Version: Version, Offers: w.c.Offers()}, &struct{}{}); err != nil && cx.Err() == nil {
					return err
				}
				told = time.Now()
			}
			select {
			case <-cx.Done():
			case <-time.After(3 * time.Second):
			}
			continue
		}
		w.do(cx, j)
	}
	return nil
}

// Take does the attempt of a person: it prepares the folder and waits until the person is done.
func (w *Worker) Take(cx context.Context, attempt int64) error {
	if err := os.MkdirAll(w.c.Work, 0o700); err != nil {
		return err
	}
	if err := w.hello(cx); err != nil {
		return err
	}
	var j wire.Job
	if err := w.d.send(cx, "take", wire.Held{Attempt: attempt}, &j); err != nil {
		return err
	}
	w.do(cx, j)
	return nil
}

func (w *Worker) do(cx context.Context, j wire.Job) {
	h := wire.Held{Attempt: j.Attempt, Lease: j.Lease}
	in, stop := context.WithCancelCause(cx)
	defer stop(nil)
	t := w.d.talk(in, h, stop, func(s string) { w.printf("  %s", s) })
	repo, known := w.c.Repos[j.Repo]
	fail := func(err error) {
		if cause := context.Cause(in); errors.Is(cause, errGone) || errors.Is(cause, errRefuse) {
			w.printf("Given up: %v.", cause)
			return
		}
		if cx.Err() != nil {
			err = errors.New("the worker was stopped")
		}
		w.printf("Without a result: %v", err)
		out, done := context.WithTimeout(context.WithoutCancel(cx), 20*time.Second)
		defer done()
		_ = t.flush(out)
		if j.Do == "push" {
			_ = w.d.send(out, "pushed", wire.Pushed{Held: h, Error: err.Error()}, &wire.Go{})
			return
		}
		_ = w.d.send(out, "fail", wire.Fail{Held: h, Why: err.Error()}, &wire.Go{})
	}
	if !known || !wire.Own(j.Branch) || !wire.GoodSolver(j.Solver) && j.Do == "solve" {
		fail(errors.New("the desk asked for something this worker does not offer"))
		return
	}
	s, err := openStore(w.c, j.Repo, repo)
	if err != nil {
		fail(err)
		return
	}
	if j.Do == "push" {
		w.printf("Pushing %s of %s", j.Branch, j.Repo)
		link, err := w.push(in, s, repo, j, t)
		if err != nil {
			fail(err)
			return
		}
		_ = t.flush(in)
		if err := w.d.send(in, "pushed", wire.Pushed{Held: h, URL: link}, &wire.Go{}); err != nil {
			w.printf("The branch was pushed, but the desk could not be told: %v", err)
		}
		return
	}
	w.printf("Number %d of %s: %s", j.Issue.ID, j.Repo, patch.Clean(j.Issue.Title, 100))
	dir := filepath.Join(w.c.Work, "runs", fmt.Sprintf("issue-%d-%d", j.Issue.ID, j.Attempt))
	if j.Solver == "person" {
		dir = filepath.Join(w.c.Work, "people", fmt.Sprintf("issue-%d-%d", j.Issue.ID, j.Attempt))
	}
	remove(dir)
	keep := false
	defer func() {
		if !keep {
			remove(dir)
			s.clean(j.Attempt)
		}
		s.old()
	}()
	hand, err := w.solve(in, s, repo, j, dir, t)
	if err != nil {
		if keep = j.Solver == "person"; keep {
			w.printf("Your files stay in %s. Delete the folder when you no longer need it.", dir)
		}
		fail(err)
		return
	}
	hand.Held = h
	if err := t.flush(in); err != nil && context.Cause(in) == nil {
		_ = t.flush(in)
	}
	var state struct{ State string }
	if err := w.d.send(in, "hand", hand, &state); err != nil {
		fail(err)
		return
	}
	w.printf("Handed in: %s.", map[string]string{"review": "it waits for a review", "stopped": "a gate has stopped it"}[state.State])
}

func (w *Worker) env(r Repo, dir string, more ...string) []string {
	out := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + filepath.Join(dir, "home"), "TMPDIR=" + filepath.Join(dir, "tmp"), "LANG=C.UTF-8", "CI=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
	for _, k := range r.Env {
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
		}
	}
	return append(out, more...)
}

func (w *Worker) tool(cx context.Context, r Repo, t Tool, dir, at string, more ...string) Outcome {
	sec := t.Seconds
	if sec <= 0 {
		sec = 300
	}
	return run(cx, command{args: t.Run, dir: at, env: w.env(r, dir, more...), limit: time.Duration(sec) * time.Second, grow: dir, space: r.MaxMB << 20, most: 64 << 10})
}

func (w *Worker) check(cx context.Context, r Repo, name, dir, at string) (patch.Result, Outcome) {
	o := w.tool(cx, r, r.Checks[name], dir, at)
	x := patch.Result{Name: name, Exit: o.Exit, Millis: o.Took.Milliseconds()}
	if o.Exit != 0 {
		x.Failed = failedNames(patch.Output(o.Out))
		tail := patch.Output(o.Out)
		if len(tail) > 3000 {
			tail = strings.ToValidUTF8(tail[len(tail)-3000:], "")
		}
		x.Tail = patch.Mask(tail)
	}
	return x, o
}

func word(o Outcome) string {
	switch {
	case o.Exit == 0:
		return "passed"
	case o.Exit < 0:
		return "stopped"
	}
	return fmt.Sprintf("failed (%d)", o.Exit)
}

type told struct{ Cause, Change, Look string }

func (w *Worker) solve(cx context.Context, s *store, r Repo, j wire.Job, dir string, t *talk) (*wire.Hand, error) {
	for _, d := range []string{"home", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	begin := time.Now()
	base, err := s.fetch(cx, j.Base, j.Attempt)
	if err != nil {
		return nil, err
	}
	t.step("git", "Fetched “"+j.Base+"” at "+base[:10], "", Outcome{Took: time.Since(begin)})
	begin = time.Now()
	tr, err := s.tree(cx, filepath.Join(dir, "work"), base)
	if err != nil {
		return nil, err
	}
	defer tr.root.Close()
	t.step("git", "Set up a folder of its own for "+j.Branch, "", Outcome{Took: time.Since(begin)})
	if r.Prepare != nil {
		o := w.tool(cx, r, *r.Prepare, dir, tr.dir)
		t.step("check", "Preparation "+word(o), strings.Join(r.Prepare.Run, " "), o)
		if o.Exit != 0 {
			return nil, errors.New("the preparation of the folder failed")
		}
	}
	var why told
	switch {
	case j.Solver == "model":
		why, err = w.model(cx, r, j, dir, tr, t)
	case j.Solver == "person":
		why, err = w.person(cx, j, tr, t)
	default:
		why, err = w.script(cx, r, j, dir, tr, t)
	}
	if cx.Err() != nil {
		return nil, context.Cause(cx)
	}
	if err != nil {
		return nil, err
	}
	head, err := s.commit(cx, tr, base, j.Branch, j.Subject+"\n\n"+j.Text+"\n")
	if err != nil {
		return nil, err
	}
	d, err := s.diff(cx, base, head)
	if err != nil {
		return nil, err
	}
	t.step("git", "Wrote the change as "+head[:10], "", Outcome{})
	before, after, err := w.prove(cx, s, r, j, dir, base, head, d, t)
	if err != nil {
		return nil, err
	}
	return &wire.Hand{Base: base, Head: head, Patch: d, Before: before, After: after, Cause: why.Cause, Change: why.Change, Look: why.Look}, nil
}

// prove runs the checks twice in a fresh folder: the old code with the new tests, then the whole change.
func (w *Worker) prove(cx context.Context, s *store, r Repo, j wire.Job, dir, base, head, d string, t *talk) (before, after []patch.Result, err error) {
	before, after = []patch.Result{}, []patch.Result{}
	if len(r.Checks) == 0 {
		return before, after, nil
	}
	fs, err := patch.Parse(d)
	if err != nil {
		return nil, nil, err
	}
	tr, err := s.tree(cx, filepath.Join(dir, "proof"), base)
	if err != nil {
		return nil, nil, err
	}
	defer tr.root.Close()
	tests := []string{}
	for _, f := range fs {
		if patch.MatchAny(j.Tests, f.Name) == "" || f.Link() || f.Module() {
			continue
		}
		if f.What == "removed" {
			_ = tr.root.Remove(f.Name)
			continue
		}
		tests = append(tests, f.Name)
	}
	if len(tests) > 0 {
		if _, err := s.call(cx, gitCall{tree: tr, args: append([]string{"checkout", "-q", "--force", head, "--"}, tests...)}); err != nil {
			return nil, nil, err
		}
	}
	round := func(label string) ([]patch.Result, error) {
		if r.Prepare != nil {
			if o := w.tool(cx, r, *r.Prepare, dir, tr.dir); o.Exit != 0 {
				t.step("check", "Preparation "+word(o), "", o)
				return nil, errors.New("the preparation of the folder failed")
			}
		}
		out := []patch.Result{}
		for _, n := range names(r.Checks) {
			x, o := w.check(cx, r, n, dir, tr.dir)
			t.step("check", label+": “"+n+"” "+word(o), strings.Join(x.Failed, "\n"), o)
			out = append(out, x)
			if cx.Err() != nil {
				return nil, context.Cause(cx)
			}
		}
		return out, nil
	}
	label := "Old code"
	if len(tests) > 0 {
		label = "Old code with the new tests"
	}
	if before, err = round(label); err != nil {
		return nil, nil, err
	}
	if _, err := s.call(cx, gitCall{tree: tr, args: []string{"checkout", "-q", "--force", "--detach", head, "--"}}); err != nil {
		return nil, nil, err
	}
	if _, err := s.call(cx, gitCall{tree: tr, args: []string{"clean", "-q", "-f", "-d"}}); err != nil {
		return nil, nil, err
	}
	after, err = round("With the change")
	return before, after, err
}

func (w *Worker) script(cx context.Context, r Repo, j wire.Job, dir string, tr *tree, t *talk) (told, error) {
	name := strings.TrimPrefix(j.Solver, "script:")
	tool, ok := r.Scripts[name]
	if !ok {
		return told{}, errors.New("this worker has no script with this name")
	}
	in, out := filepath.Join(dir, "issue.json"), filepath.Join(dir, "result.json")
	b, err := json.MarshalIndent(j.Issue, "", "  ")
	if err != nil {
		return told{}, err
	}
	if err := os.WriteFile(in, b, 0o600); err != nil {
		return told{}, err
	}
	o := w.tool(cx, r, tool, dir, tr.dir, "SLIPWAY_ISSUE="+in, "SLIPWAY_RESULT="+out, "SLIPWAY_BRANCH="+j.Branch)
	t.step("check", "Script “"+name+"” "+word(o), "", o)
	if o.Exit != 0 {
		return told{}, fmt.Errorf("the script “%s” ended with %s", name, word(o))
	}
	why := told{Change: "Made by the script “" + name + "” on the machine of the worker."}
	if i, err := os.Lstat(out); err == nil && i.Mode().IsRegular() && i.Size() < 100<<10 {
		if b, err := os.ReadFile(out); err == nil {
			_ = json.Unmarshal(b, &why)
		}
	}
	return why, nil
}

func (w *Worker) person(cx context.Context, j wire.Job, tr *tree, t *talk) (told, error) {
	t.step("note", "A person works in the folder", "", Outcome{})
	w.printf("\nThe folder is ready:\n  %s\n\nChange what is needed there. Then come back and write “done”, or “stop” to give the issue back.", tr.dir)
	line := func() (string, error) {
		ch := make(chan struct {
			s   string
			err error
		}, 1)
		go func() {
			s, err := w.in.ReadString('\n')
			ch <- struct {
				s   string
				err error
			}{s, err}
		}()
		select {
		case <-cx.Done():
			return "", context.Cause(cx)
		case x := <-ch:
			return strings.TrimSpace(x.s), x.err
		}
	}
	for {
		s, err := line()
		if err != nil {
			return told{}, errors.New("the person has closed the worker")
		}
		if s == "stop" {
			return told{}, errors.New("the person has given the issue back")
		}
		if s == "done" {
			break
		}
		w.printf("Write “done” or “stop”.")
	}
	why := told{}
	for _, q := range []struct {
		q  string
		to *string
	}{{"Why did it happen?", &why.Cause}, {"What did you change?", &why.Change}, {"What should a reviewer look at closely?", &why.Look}} {
		w.printf("%s (one line)", q.q)
		s, err := line()
		if err != nil {
			break
		}
		*q.to = s
	}
	return why, nil
}

func (w *Worker) model(cx context.Context, r Repo, j wire.Job, dir string, tr *tree, t *talk) (told, error) {
	turns, bad := []wire.Turn{}, 0
	for seq := 1; seq <= max(1, j.Requests); seq++ {
		var a wire.Answer
		begin, wait := time.Now(), 50*time.Millisecond
		for {
			if err := w.d.send(cx, "ask", wire.Ask{Held: wire.Held{Attempt: j.Attempt, Lease: j.Lease}, Seq: int64(seq), Checks: names(r.Checks), Turns: turns}, &a); err != nil {
				return told{}, err
			}
			if a.State != "sent" {
				break
			}
			select {
			case <-cx.Done():
				return told{}, context.Cause(cx)
			case <-time.After(wait):
			}
			wait = min(2*wait, time.Second)
		}
		if a.State != "ok" {
			if a.Text == "" {
				a.Text = "the answer of the model was lost"
			}
			return told{}, errors.New(a.Text)
		}
		took := Outcome{Took: time.Since(begin)}
		x, err := readAction(a.Text)
		if err != nil {
			t.step("ask", "The model answered in another form", patch.CleanText(a.Text, 1000), took)
			if bad++; bad >= 3 {
				return told{}, errors.New("the model did not keep to the agreed form")
			}
			turns = append(turns, wire.Turn{Action: patch.CleanText(a.Text, 2000), Result: "Not accepted: " + err.Error() + "."})
			continue
		}
		result := ""
		switch x.Do {
		case "done":
			t.step("ask", "The model is done", x.Change, took)
			return told{x.Cause, x.Change, x.Look}, nil
		case "give_up":
			t.step("ask", "The model gives up", x.Why, took)
			return told{}, errors.New("the model gave up: " + patch.Clean(x.Why, 500))
		case "check":
			if !slices.Contains(names(r.Checks), x.Name) {
				t.step("ask", "The model asked for a check this machine does not allow", x.Name, took)
				result = "Not accepted: there is no check with this name."
				break
			}
			res, o := w.check(cx, r, x.Name, dir, tr.dir)
			t.step("check", "Check “"+x.Name+"” "+word(o), strings.Join(res.Failed, "\n"), o)
			out := patch.Output(o.Out)
			if len(out) > 9000 {
				out = out[:3000] + "\n[…]\n" + out[len(out)-6000:]
			}
			result = "The check " + word(o) + ".\n" + out
		default:
			out, err := tr.act(x, j.Protected)
			kind, detail := "read", ""
			if x.Do != "list" && x.Do != "find" && x.Do != "read" {
				kind = "write"
				detail = x.Text
				if x.Do == "replace" {
					detail = "Old:\n" + x.Old + "\n\nNew:\n" + x.New
				}
			}
			title := map[string]string{"list": "Listed", "find": "Looked for “" + patch.Clean(x.Text, 60) + "” in", "read": "Read", "write": "Wrote", "replace": "Changed", "remove": "Removed"}[x.Do]
			if title == "" {
				title = "Asked for an unknown action"
			}
			at := x.Path
			if at == "" {
				at = "the whole project"
			}
			if err != nil {
				t.step(kind, "Refused: "+strings.ToLower(title[:1])+title[1:]+" "+at, err.Error(), Outcome{Exit: 1, Took: took.Took})
				result = "Not done: " + err.Error() + "."
			} else {
				t.step(kind, title+" "+at, detail, took)
				result = out
			}
		}
		turns = append(turns, wire.Turn{Action: patch.CleanText(a.Text, 20000), Result: patch.CleanText(result, 20000)})
	}
	return told{}, errors.New("the model was not finished after the allowed number of requests")
}

// push sends the approved commit. It is compared with what the person has seen.
func (w *Worker) push(cx context.Context, s *store, r Repo, j wire.Job, t *talk) (string, error) {
	if !r.Push {
		return "", errors.New("this worker may not push to this repository; its settings say so")
	}
	if !wire.GoodSum(j.Head) {
		return "", errors.New("the desk named no commit")
	}
	at, err := s.git(cx, "rev-parse", "--verify", "refs/heads/"+j.Branch+"^{commit}")
	if err != nil {
		return "", errors.New("this worker no longer has the branch; download the patch at the desk instead")
	}
	if at != j.Head {
		return "", errors.New("the branch on this machine is not the approved one")
	}
	base, err := s.git(cx, "rev-parse", "--verify", j.Head+"^")
	if err != nil {
		return "", err
	}
	d, err := s.diff(cx, base, j.Head)
	if err != nil {
		return "", err
	}
	if sum(d) != j.Sum {
		return "", errors.New("the change on this machine is not the one that was approved")
	}
	begin := time.Now()
	if err := s.push(cx, j.Head, j.Branch); err != nil {
		return "", err
	}
	t.step("git", "Pushed "+j.Branch, "", Outcome{Took: time.Since(begin)})
	link := ""
	if r.After != nil {
		dir := filepath.Join(w.c.Work, "runs", fmt.Sprintf("push-%d", j.Attempt))
		defer remove(dir)
		for _, d := range []string{"home", "tmp"} {
			if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
				return "", nil
			}
		}
		text := filepath.Join(dir, "text.md")
		if err := os.WriteFile(text, []byte(j.Text), 0o600); err != nil {
			return "", nil
		}
		o := w.tool(cx, r, *r.After, dir, dir, "SLIPWAY_BRANCH="+j.Branch, "SLIPWAY_BASE="+j.Base, "SLIPWAY_TITLE="+j.Subject, "SLIPWAY_TEXT="+text)
		t.step("check", "Command after the push "+word(o), "", o)
		for _, f := range strings.Fields(patch.Output(o.Out)) {
			if o.Exit == 0 && strings.HasPrefix(f, "https://") {
				link = f
				break
			}
		}
	}
	_, _ = s.git(cx, "update-ref", "-d", "refs/heads/"+j.Branch)
	return link, nil
}

// Check tests the settings without taking work.
func (w *Worker) Check(cx context.Context) error {
	if err := os.MkdirAll(w.c.Work, 0o700); err != nil {
		return err
	}
	if err := w.hello(cx); err != nil {
		return err
	}
	bad := 0
	for _, o := range w.c.Offers() {
		r := w.c.Repos[o.Repo]
		s, err := openStore(w.c, o.Repo, r)
		if err == nil {
			_, err = s.git(cx, "ls-remote", "-q", "--heads", "--", r.URL)
		}
		if err != nil {
			bad++
			w.printf("%s: cannot be reached. %v", o.Repo, err)
			continue
		}
		w.printf("%s: reached. Checks: %s. Scripts: %s. Model: %v. Push: %v.", o.Repo, list(o.Checks), list(o.Scripts), o.Model, o.Push)
	}
	if bad > 0 {
		return errors.New("not every repository could be reached")
	}
	return nil
}

func list(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}
