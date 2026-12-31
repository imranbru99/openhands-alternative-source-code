// Package worker is the program that solves issues on a machine of the team.
//
// It is not a sandbox. Checks and scripts run as the user who started it. What it does is keep to a list: it starts only
// the commands in its own settings, without a shell, with a small environment, a limit for time, output and space, and
// it never lets a repository choose a hook, a filter or a setting of Git.
package worker

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Outcome of a program.
type Outcome struct {
	Exit int // -1 when it was stopped
	Out  string
	Err  string // only when it was kept apart
	Why  string // why it was stopped
	Took time.Duration
}

// tube keeps the beginning and the end of an output.
type tube struct {
	mu         sync.Mutex
	head, tail []byte
	most       int
	total      int64
}

func (t *tube) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(p)
	t.total += int64(n)
	if k := t.most - len(t.head); k > 0 {
		k = min(k, len(p))
		t.head, p = append(t.head, p[:k]...), p[k:]
	}
	if len(p) > t.most {
		p = p[len(p)-t.most:]
	}
	t.tail = append(t.tail, p...)
	if len(t.tail) > t.most {
		t.tail = append([]byte{}, t.tail[len(t.tail)-t.most:]...)
	}
	return n, nil
}

func (t *tube) size() int64 { t.mu.Lock(); defer t.mu.Unlock(); return t.total }

func (t *tube) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.total > int64(len(t.head)+len(t.tail)) {
		return string(t.head) + "\n[… some output was left out …]\n" + string(t.tail)
	}
	return string(t.head) + string(t.tail)
}

type command struct {
	args  []string
	dir   string
	env   []string
	in    string
	limit time.Duration
	most  int    // bytes of output to keep
	grow  string // folder that may not grow over space
	space int64
	apart bool // keep the messages apart from the output
}

// run starts a program without a shell, in a group of its own, and ends the whole group when a limit is reached.
func run(cx context.Context, c command) Outcome {
	if c.limit <= 0 {
		c.limit = time.Minute
	}
	if c.most <= 0 {
		c.most = 32 << 10
	}
	begin := time.Now()
	bin := c.args[0]
	if !strings.ContainsRune(bin, filepath.Separator) {
		p, err := lookPath(bin, c.env)
		if err != nil {
			return Outcome{Exit: 127, Out: "The program “" + bin + "” was not found on this machine.", Took: time.Since(begin)}
		}
		bin = p
	}
	x := exec.Command(bin, c.args[1:]...)
	x.Args[0] = c.args[0]
	out := &tube{most: c.most / 2}
	x.Dir, x.Env, x.Stdout, x.Stderr = c.dir, c.env, out, out
	errs := &tube{most: 4 << 10}
	if c.apart {
		x.Stderr = errs
	}
	x.Stdin = strings.NewReader(c.in)
	x.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	x.WaitDelay = 2 * time.Second
	if err := x.Start(); err != nil {
		return Outcome{Exit: 126, Out: "The program could not be started: " + plainError(err), Took: time.Since(begin)}
	}
	group := -x.Process.Pid
	done := make(chan error, 1)
	go func() { done <- x.Wait() }()
	stop, tick := time.NewTimer(c.limit), time.NewTicker(time.Second)
	defer stop.Stop()
	defer tick.Stop()
	why := ""
	kill := func(w string) {
		if why == "" {
			why = w
			_ = syscall.Kill(group, syscall.SIGKILL)
		}
	}
	over := cx.Done()
	for {
		select {
		case err := <-done:
			_ = syscall.Kill(group, syscall.SIGKILL) // helpers it has left behind
			o := Outcome{Out: out.String(), Err: errs.String(), Why: why, Took: time.Since(begin)}
			var ee *exec.ExitError
			switch {
			case why != "":
				o.Exit = -1
				o.Out += "\n[stopped: " + why + "]"
			case errors.As(err, &ee):
				if o.Exit = ee.ExitCode(); o.Exit < 0 {
					o.Exit = 128
				}
			case err != nil && !errors.Is(err, exec.ErrWaitDelay):
				o.Exit = 126
			}
			return o
		case <-stop.C:
			kill("it took longer than " + c.limit.String())
		case <-over:
			over = nil
			kill("the attempt was ended")
		case <-tick.C:
			if out.size() > 200<<20 {
				kill("it printed more than 200 MB")
			}
			if c.grow != "" && c.space > 0 && !within(c.grow, c.space) {
				kill("it used more space than allowed")
			}
		}
	}
}

func plainError(err error) string {
	var e *fs.PathError
	if errors.As(err, &e) {
		return e.Err.Error()
	}
	return err.Error()
}

func lookPath(name string, env []string) (string, error) {
	for _, e := range env {
		if p, ok := strings.CutPrefix(e, "PATH="); ok {
			for _, d := range filepath.SplitList(p) {
				if !filepath.IsAbs(d) {
					continue
				}
				f := filepath.Join(d, name)
				if s, err := os.Stat(f); err == nil && !s.IsDir() && s.Mode()&0o111 != 0 {
					return f, nil
				}
			}
		}
	}
	return "", exec.ErrNotFound
}

// within reports whether a folder is smaller than a limit. Links are not followed.
func within(dir string, most int64) bool {
	n := int64(0)
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // a file that has just gone
		}
		if i, err := d.Info(); err == nil && !d.IsDir() {
			if n += i.Size(); n > most {
				return errors.New("over")
			}
		}
		return nil
	})
	return err == nil
}

var failForms = [][2]string{{"--- FAIL: ", " "}, {"FAILED ", " - "}, {"not ok ", ""}, {"✕ ", ""}, {"✗ ", ""}, {"FAIL: ", ""}}

// failedNames finds the names of failed tests in the output of the usual tools. Without a name, the check itself counts.
func failedNames(out string) []string {
	got := []string{}
	for _, l := range bytes.Split([]byte(out), []byte("\n")) {
		s := strings.TrimSpace(string(l))
		for _, f := range failForms {
			n, ok := strings.CutPrefix(s, f[0])
			if !ok {
				continue
			}
			if f[1] != "" {
				n, _, _ = strings.Cut(n, f[1])
			}
			if n = strings.TrimSpace(n); n != "" && len(got) < 100 {
				if len(n) > 150 {
					n = strings.ToValidUTF8(n[:150], "")
				}
				got = append(got, n)
			}
			break
		}
	}
	return got
}
