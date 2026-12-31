package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/imranbru99/openhands-alternative-source-code/internal/patch"
	"github.com/imranbru99/openhands-alternative-source-code/internal/wire"
)

var (
	errGone   = errors.New("this attempt no longer belongs to this worker")
	errRefuse = errors.New("the desk does not know this worker (any more)")
)

// refusal is an answer of the desk that will not change by asking again.
type refusal string

func (r refusal) Error() string { return string(r) }

// desk is the connection to the server.
type desk struct {
	base, token string
	http        *http.Client
}

func newDesk(c *Config) *desk {
	return &desk{base: c.Server, token: c.token, http: &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // the token goes to this server only
	}}}
}

func (d *desk) once(cx context.Context, name string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	rq, err := http.NewRequestWithContext(cx, "POST", d.base+"/api/v1/worker/"+name, bytes.NewReader(b))
	if err != nil {
		return err
	}
	rq.Header.Set("Content-Type", "application/json")
	rq.Header.Set("Authorization", "Bearer "+d.token)
	rs, err := d.http.Do(rq)
	if err != nil {
		return errors.New("the desk cannot be reached")
	}
	defer rs.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(rs.Body, 8<<20))
	if err != nil {
		return errors.New("the desk stopped answering")
	}
	switch rs.StatusCode {
	case 200:
		return json.Unmarshal(raw, out)
	case 401:
		return errRefuse
	case 409:
		return errGone
	case 400, 413, 422:
		var e struct{ Error string }
		_ = json.Unmarshal(raw, &e)
		return refusal(patch.Clean(e.Error, 500))
	}
	return fmt.Errorf("the desk answered with %d", rs.StatusCode)
}

// send repeats a message until it has arrived. The desk accepts each one only once.
func (d *desk) send(cx context.Context, name string, in, out any) error {
	wait, begin := 500*time.Millisecond, time.Now()
	for {
		err := d.once(cx, name, in, out)
		var r refusal
		if err == nil || errors.Is(err, errGone) || errors.Is(err, errRefuse) || errors.As(err, &r) {
			return err
		}
		if time.Since(begin) > 10*time.Minute {
			return err
		}
		select {
		case <-cx.Done():
			return cx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, 15*time.Second)
	}
}

// talk reports the steps of one attempt and notices when it is taken away.
type talk struct {
	d    *desk
	held wire.Held
	stop context.CancelCauseFunc
	say  func(string)

	one   sync.Mutex // one report at a time
	mu    sync.Mutex
	seq   int64
	open  []wire.Step
	wake  chan struct{}
	ended chan struct{}
}

func (d *desk) talk(cx context.Context, h wire.Held, stop context.CancelCauseFunc, say func(string)) *talk {
	t := &talk{d: d, held: h, stop: stop, say: say, wake: make(chan struct{}, 1), ended: make(chan struct{})}
	go func() {
		defer close(t.ended)
		beat := time.NewTicker(wire.Beat * time.Second)
		defer beat.Stop()
		for {
			select {
			case <-cx.Done():
				return
			case <-beat.C:
			case <-t.wake:
			}
			if err := t.flush(cx); errors.Is(err, errGone) || errors.Is(err, errRefuse) {
				stop(err)
				return
			}
		}
	}()
	return t
}

func (t *talk) step(kind, title, detail string, o Outcome) {
	t.mu.Lock()
	if t.seq++; t.seq <= wire.MostSteps {
		out := patch.Output(o.Out)
		if len(out) > wire.MostOutput {
			k := wire.MostOutput / 2
			out = patch.CleanText(out[:k], k) + "\n[… left out …]\n" + patch.CleanText(out[len(out)-k:], k)
		}
		t.open = append(t.open, wire.Step{Seq: t.seq, Kind: kind, Title: patch.Clean(patch.Mask(title), 200), Detail: patch.CleanText(patch.Mask(detail), 4000), Output: patch.Mask(out), Exit: int64(o.Exit), Millis: o.Took.Milliseconds()})
	}
	t.mu.Unlock()
	t.say(patch.Clean(patch.Mask(title), 160))
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *talk) flush(cx context.Context) error {
	t.one.Lock()
	defer t.one.Unlock()
	for {
		t.mu.Lock()
		n := min(len(t.open), 50)
		part := append([]wire.Step{}, t.open[:n]...)
		t.mu.Unlock()
		if err := t.d.once(cx, "steps", wire.Report{Held: t.held, Steps: part}, &wire.Go{}); err != nil {
			return err
		}
		t.mu.Lock()
		t.open = t.open[n:]
		more := len(t.open) > 0
		t.mu.Unlock()
		if !more {
			return nil
		}
	}
}
