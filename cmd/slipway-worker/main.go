// Command slipway-worker solves issues on a machine of your team.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/imranbru99/openhands-alternative-source-code/internal/worker"
)

func main() {
	file := flag.String("config", "worker.json", "settings of this worker")
	once := flag.Bool("once", false, "do the work that is waiting, then end")
	check := flag.Bool("check", false, "test the settings and end")
	take := flag.Int64("take", 0, "number of an attempt that you solve yourself")
	flag.Parse()
	c, err := worker.Load(*file)
	if err != nil {
		stop(err)
	}
	cx, done := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer done()
	w := worker.New(c, os.Stdin, os.Stdout)
	switch {
	case *check:
		err = w.Check(cx)
	case *take > 0:
		err = w.Take(cx, *take)
	default:
		err = w.Run(cx, *once)
	}
	if err != nil {
		stop(err)
	}
}

func stop(err error) { fmt.Fprintln(os.Stderr, "slipway-worker:", err); os.Exit(1) }
